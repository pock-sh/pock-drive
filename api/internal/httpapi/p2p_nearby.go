package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

type nearbyBrowserPeer struct {
	DeviceID  string    `json:"device_id"`
	Kind      string    `json:"kind"` // "web" | "desktop"
	Name      string    `json:"name"`
	OS        string    `json:"os"`
	Browser   string    `json:"browser"`
	KemPubB64 string    `json:"kem_pub_b64"`
	UserID    string    `json:"user_id"`
	UserName  string    `json:"user_name"`
	ClientIP  string    `json:"-"`
	SameWiFi  bool      `json:"same_wifi"`
	LastSeen  time.Time `json:"-"`
}

type nearbyBrowserOffer struct {
	OfferID      string    `json:"offer_id"`
	Mode         string    `json:"mode"` // "webrtc" | "relay"
	FromDeviceID string    `json:"from_device_id"`
	FromName     string    `json:"from_name"`
	ToDeviceID   string    `json:"to_device_id"`
	Code         string    `json:"code"`
	SessionID    string    `json:"session_id"`
	KemCtB64     string    `json:"kem_ct_b64"`
	FileName     string    `json:"file_name"`
	FileSize     int64     `json:"file_size"`
	CreatedAt    time.Time `json:"created_at"`
}

type relayBlobEntry struct {
	ID        string
	Path      string
	UserID    string
	ClientIP  string
	Size      int64
	CreatedAt time.Time
}

type nearbyHub struct {
	mu     sync.Mutex
	peers  map[string]*nearbyBrowserPeer
	offers map[string]*nearbyBrowserOffer
	relays map[string]*relayBlobEntry
}

var globalNearbyHub = &nearbyHub{
	peers:  make(map[string]*nearbyBrowserPeer),
	offers: make(map[string]*nearbyBrowserOffer),
	relays: make(map[string]*relayBlobEntry),
}

func randOfferID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func isSafeRelayID(s string) bool {
	if len(s) < 6 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (n *nearbyHub) pruneLocked(now time.Time) {
	for id, p := range n.peers {
		if now.Sub(p.LastSeen) > 18*time.Second {
			delete(n.peers, id)
		}
	}
	for id, o := range n.offers {
		if now.Sub(o.CreatedAt) > 5*time.Minute {
			delete(n.offers, id)
		}
	}
	for id, r := range n.relays {
		if now.Sub(r.CreatedAt) > 10*time.Minute {
			_ = os.Remove(r.Path)
			delete(n.relays, id)
		}
	}
}

func (h *Server) p2pNearbyHeartbeat(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 24*1024)
	var in struct {
		DeviceID  string `json:"device_id"`
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		OS        string `json:"os"`
		Browser   string `json:"browser"`
		KemPubB64 string `json:"kem_pub_b64"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	devID := strings.TrimSpace(in.DeviceID)
	if devID == "" || len(devID) > 96 {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	kind := strings.TrimSpace(in.Kind)
	if kind != "desktop" {
		kind = "web"
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Device"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	osName := strings.TrimSpace(in.OS)
	if len(osName) > 32 {
		osName = osName[:32]
	}
	browser := strings.TrimSpace(in.Browser)
	if len(browser) > 32 {
		browser = browser[:32]
	}
	kemPub := strings.TrimSpace(in.KemPubB64)
	if len(kemPub) > 4096 {
		kemPub = ""
	}

	ip := clientIP(r)
	uid := a.User.ID.String()
	uname := a.User.Name
	if uname == "" {
		uname = a.User.Email
	}
	now := time.Now()

	globalNearbyHub.mu.Lock()
	globalNearbyHub.pruneLocked(now)
	globalNearbyHub.peers[devID] = &nearbyBrowserPeer{
		DeviceID:  devID,
		Kind:      kind,
		Name:      name,
		OS:        osName,
		Browser:   browser,
		KemPubB64: kemPub,
		UserID:    uid,
		UserName:  uname,
		ClientIP:  ip,
		LastSeen:  now,
	}

	peersOut := make([]nearbyBrowserPeer, 0)
	for id, p := range globalNearbyHub.peers {
		if id == devID {
			continue
		}
		sameWiFi := ip != "" && p.ClientIP == ip
		sameUser := p.UserID == uid
		// Treat RFC1918 LAN clients talking directly to mac-mini as same-Wi-Fi with the same user's devices
		if !sameWiFi && sameUser && (isPrivateIPStr(ip) || isPrivateIPStr(p.ClientIP)) {
			sameWiFi = true
		}
		if !sameWiFi && !sameUser {
			continue
		}
		cp := *p
		cp.SameWiFi = sameWiFi
		peersOut = append(peersOut, cp)
	}
	sort.Slice(peersOut, func(i, j int) bool {
		if peersOut[i].SameWiFi != peersOut[j].SameWiFi {
			return peersOut[i].SameWiFi
		}
		if peersOut[i].Kind != peersOut[j].Kind {
			return peersOut[i].Kind == "desktop"
		}
		return peersOut[i].Name < peersOut[j].Name
	})

	offersOut := make([]nearbyBrowserOffer, 0)
	for _, o := range globalNearbyHub.offers {
		if o.ToDeviceID == devID {
			offersOut = append(offersOut, *o)
		}
	}
	sort.Slice(offersOut, func(i, j int) bool {
		return offersOut[i].CreatedAt.After(offersOut[j].CreatedAt)
	})
	globalNearbyHub.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"self_id": devID,
		"peers":   peersOut,
		"offers":  offersOut,
	})
}

func isPrivateIPStr(ip string) bool {
	return strings.HasPrefix(ip, "192.168.") || strings.HasPrefix(ip, "10.") || strings.HasPrefix(ip, "127.") || strings.HasPrefix(ip, "172.16.") || strings.HasPrefix(ip, "172.17.") || strings.HasPrefix(ip, "172.18.") || strings.HasPrefix(ip, "172.19.") || strings.HasPrefix(ip, "172.2") || strings.HasPrefix(ip, "172.30.") || strings.HasPrefix(ip, "172.31.")
}

func (h *Server) p2pNearbyOffer(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 24*1024)
	var in struct {
		Mode         string `json:"mode"`
		FromDeviceID string `json:"from_device_id"`
		FromName     string `json:"from_name"`
		ToDeviceID   string `json:"to_device_id"`
		Code         string `json:"code"`
		SessionID    string `json:"session_id"`
		KemCtB64     string `json:"kem_ct_b64"`
		FileName     string `json:"file_name"`
		FileSize     int64  `json:"file_size"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	toID := strings.TrimSpace(in.ToDeviceID)
	code := strings.TrimSpace(in.Code)
	if toID == "" || (code == "" && strings.TrimSpace(in.SessionID) == "") {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	mode := strings.TrimSpace(in.Mode)
	if mode != "relay" {
		mode = "webrtc"
	}
	ip := clientIP(r)
	uid := a.User.ID.String()

	globalNearbyHub.mu.Lock()
	defer globalNearbyHub.mu.Unlock()
	globalNearbyHub.pruneLocked(time.Now())
	target, ok := globalNearbyHub.peers[toID]
	if !ok {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	if target.UserID != uid && (ip == "" || target.ClientIP != ip) {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	oid := randOfferID()
	fromName := strings.TrimSpace(in.FromName)
	if fromName == "" {
		fromName = "Nearby Device"
	}
	fname := strings.TrimSpace(in.FileName)
	if fname == "" {
		fname = "file"
	}
	offer := &nearbyBrowserOffer{
		OfferID:      oid,
		Mode:         mode,
		FromDeviceID: strings.TrimSpace(in.FromDeviceID),
		FromName:     fromName,
		ToDeviceID:   toID,
		Code:         code,
		SessionID:    strings.TrimSpace(in.SessionID),
		KemCtB64:     strings.TrimSpace(in.KemCtB64),
		FileName:     fname,
		FileSize:     in.FileSize,
		CreatedAt:    time.Now(),
	}
	globalNearbyHub.offers[oid] = offer
	writeJSON(w, http.StatusOK, offer)
}

func (h *Server) p2pNearbyDismiss(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var in struct {
		OfferID  string `json:"offer_id"`
		DeviceID string `json:"device_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	globalNearbyHub.mu.Lock()
	if o, ok := globalNearbyHub.offers[in.OfferID]; ok {
		if in.DeviceID == "" || o.ToDeviceID == in.DeviceID {
			delete(globalNearbyHub.offers, in.OfferID)
		}
	}
	globalNearbyHub.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// p2pRelayUpload stores an opaque X-Wing PQ encrypted stream temporarily for Desktop <-> Browser transfers.
func (h *Server) p2pRelayUpload(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if !isSafeRelayID(id) {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	// Cap relay blob to 1 GB
	const maxRelayBytes = 1024 * 1024 * 1024
	r.Body = http.MaxBytesReader(w, r.Body, maxRelayBytes)

	tmpPath := filepath.Join(os.TempDir(), "pock-pq-relay-"+id+".enc")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	n, cpErr := io.Copy(f, r.Body)
	clErr := f.Close()
	if cpErr != nil || clErr != nil {
		_ = os.Remove(tmpPath)
		if cpErr != nil {
			h.fail(w, r, cpErr)
		} else {
			h.fail(w, r, clErr)
		}
		return
	}

	globalNearbyHub.mu.Lock()
	globalNearbyHub.pruneLocked(time.Now())
	globalNearbyHub.relays[id] = &relayBlobEntry{
		ID:        id,
		Path:      tmpPath,
		UserID:    a.User.ID.String(),
		ClientIP:  clientIP(r),
		Size:      n,
		CreatedAt: time.Now(),
	}
	globalNearbyHub.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"id": id, "bytes": n})
}

// p2pRelayDownload streams the opaque X-Wing PQ encrypted payload to the authorized peer and deletes it cleanly.
func (h *Server) p2pRelayDownload(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if !isSafeRelayID(id) {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	ip := clientIP(r)
	uid := a.User.ID.String()

	globalNearbyHub.mu.Lock()
	entry, ok := globalNearbyHub.relays[id]
	if ok {
		if entry.UserID != uid && (ip == "" || entry.ClientIP != ip) {
			globalNearbyHub.mu.Unlock()
			h.fail(w, r, core.ErrForbidden)
			return
		}
		delete(globalNearbyHub.relays, id)
	}
	globalNearbyHub.mu.Unlock()

	if !ok {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	defer os.Remove(entry.Path)

	f, err := os.Open(entry.Path)
	if err != nil {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}
