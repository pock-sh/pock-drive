package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/geocode"
)

func (h *Server) setGeo(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.GeoIn
		if err := decode(r, &in); err != nil {
			return err
		}
		n, err := h.S.SetGeo(r.Context(), a, id, in)
		return send(w, 200, n, err)
	})(w, r)
}

func (h *Server) clearGeo(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		n, err := h.S.ClearGeo(r.Context(), a, id)
		return send(w, 200, n, err)
	})(w, r)
}

// places: GET /nodes/{folder}/places?bbox=south,west,north,east
func (h *Server) places(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		box, err := parseBBox(r.URL.Query().Get("bbox"))
		if err != nil {
			return err
		}
		p, err := h.S.Places(r.Context(), a, id, box)
		return send(w, 200, p, err)
	})(w, r)
}

func parseBBox(s string) (*core.BBox, error) {
	if s == "" {
		return nil, nil
	}
	bad := &core.Error{Code: core.ErrInvalid, Msg: "bbox is south,west,north,east in degrees"}
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return nil, bad
	}
	var f [4]float64
	for i, p := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || v != v {
			return nil, bad
		}
		f[i] = v
	}
	b := &core.BBox{South: f[0], West: f[1], North: f[2], East: f[3]}
	if b.South > b.North || b.South < -90 || b.North > 90 {
		return nil, bad
	}
	// A view wider than the world (zoomed right out) is the whole world.
	if b.East-b.West >= 360 {
		b.West, b.East = -180, 180
	}
	b.West, b.East = wrapLon(b.West), wrapLon(b.East)
	return b, nil
}

// wrapLon brings a longitude the map scrolled past ±180 back into range.
func wrapLon(v float64) float64 {
	if v >= -180 && v <= 180 {
		return v
	}
	for v > 180 {
		v -= 360
	}
	for v < -180 {
		v += 360
	}
	return v
}

// geocode: GET /geocode?q= finds an address (for setting a location).
func (h *Server) geocode(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.Channel == "link" {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	if !h.limiter.allow("geocode:" + a.User.ID.String()) {
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	out, err := h.Geocoder.Search(r.Context(), a.User.ID.String(), r.URL.Query().Get("q"), r.Header.Get("Accept-Language"))
	switch {
	case errors.Is(err, geocode.ErrOff):
		err = &core.Error{Code: core.ErrNotConfigured, Msg: "address search is off on this drive"}
	case errors.Is(err, geocode.ErrBusy):
		err = &core.Error{Code: core.ErrRateLimited, Msg: err.Error()}
	case errors.Is(err, geocode.ErrQuery):
		err = &core.Error{Code: core.ErrInvalid, Msg: err.Error()}
	case err != nil:
		h.Log.Warn("address search failed", "err", err)
		err = &core.Error{Code: core.ErrAccessDown, Msg: "address search isn’t answering: paste coordinates or drop a pin instead"}
	}
	h.reply(w, r, 200, map[string]any{"items": out, "results": out}, err) // results: spec S-20's name (F3)
}
