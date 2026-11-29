package core

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Geo is where a file or folder is, in WGS 84 degrees. Source says how
// the drive knows: "manual" (someone set it) or what the worker read it from
// ("photo" GPS, a "video" location tag, an "ifc" site, a "usd" scene's
// Cesium georeference). Someone's own
// setting wins over what the file says.
type Geo struct {
	Lat       float64   `json:"lat"`
	Lon       float64   `json:"lon"`
	Alt       *float64  `json:"alt,omitempty"`
	Label     string    `json:"label,omitempty"`
	Source    string    `json:"source"`
	UpdatedAt time.Time `json:"updated_at"`
	// Placement of a 3D model on the map (hand-set locations only): which
	// way it faces (degrees clockwise from north), a fix for wrong units,
	// and which of its points is at lat/lon ("center": the middle of its
	// base; "origin": its 0,0,0). Alt is then its height above the ground.
	Heading *float64 `json:"heading,omitempty"`
	Scale   *float64 `json:"scale,omitempty"`
	Anchor  string   `json:"anchor,omitempty"`
	// ModelSize: the current version has a 3D copy (GLB) the map can draw,
	// this many bytes. ModelFile: that copy is the file itself (a .glb the
	// worker keeps no copy of), not its `model` derivative.
	ModelSize *int64 `json:"model_size,omitempty"`
	ModelFile bool   `json:"model_file,omitempty"`
}

type GeoIn struct {
	Lat     *float64 `json:"lat"`
	Lon     *float64 `json:"lon"`
	Label   string   `json:"label"`
	Alt     *float64 `json:"alt"`
	Heading *float64 `json:"heading"`
	Scale   *float64 `json:"scale"`
	Anchor  string   `json:"anchor"`
}

const maxLocationLabel = 200

// Place is a located node on the map: enough to draw a pin and open it.
type Place struct {
	Node *Node `json:"node"`
	Geo  Geo   `json:"geo"`
}

type Places struct {
	Items []Place `json:"items"`
	// Truncated: more located items match than were returned (zoom in).
	Truncated bool `json:"truncated"`
}

// BBox is a map view: south-west and north-east corners. West > East
// crosses the antimeridian.
type BBox struct {
	South, West, North, East float64
}

const maxPlaces = 2000

// locationSQL picks one location per node: the hand-set one if any.
const locationSQL = `SELECT DISTINCT ON (l.node_id) l.node_id, l.lat, l.lon, l.alt, l.label,
	CASE WHEN l.source = 'manual' THEN 'manual' ELSE coalesce(l.read_from, 'file') END, l.updated_at,
	l.heading, l.scale,
	-- A USD scene's georeference is where its own origin stands.
	coalesce(l.anchor, CASE WHEN l.source = 'file' AND l.read_from = 'usd' THEN 'origin' END),
	(SELECT coalesce(d.size, CASE WHEN m.name ~* '\.glb$' THEN v.size END) FROM nodes m
		JOIN versions v ON v.id = m.current_version_id
		LEFT JOIN derivatives d ON d.version_id = v.id AND d.kind = 'model' WHERE m.id = l.node_id),
	coalesce((SELECT d.version_id IS NULL AND m.name ~* '\.glb$' FROM nodes m
		LEFT JOIN derivatives d ON d.version_id = m.current_version_id AND d.kind = 'model'
		WHERE m.id = l.node_id AND m.current_version_id IS NOT NULL), false)
FROM node_locations l `

func scanLocation(r scanner) (uuid.UUID, Geo, error) {
	var (
		id     uuid.UUID
		loc    Geo
		label  *string
		anchor *string
	)
	err := r.Scan(&id, &loc.Lat, &loc.Lon, &loc.Alt, &label, &loc.Source, &loc.UpdatedAt,
		&loc.Heading, &loc.Scale, &anchor, &loc.ModelSize, &loc.ModelFile)
	loc.Label = deref(label)
	loc.Anchor = deref(anchor)
	return id, loc, err
}

// sharesGeo: locations stay inside the drive. Public link visitors
// don't see them (a photo's GPS can be someone's home).
func sharesGeo(a Actor) bool {
	return a.LinkID == nil && a.Channel != "link"
}

// addGeo fills Geo on files and folders.
func (s *Service) addGeo(ctx context.Context, q querier, a Actor, nodes []*Node) error {
	if !sharesGeo(a) {
		return nil
	}
	byID := map[uuid.UUID]*Node{}
	var ids []uuid.UUID
	for _, n := range nodes {
		if n.Kind != "shortcut" {
			byID[n.ID] = n
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, locationSQL+`WHERE l.node_id = ANY($1) ORDER BY l.node_id, (l.source = 'manual') DESC`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		id, loc, err := scanLocation(rows)
		if err != nil {
			return err
		}
		if n := byID[id]; n != nil {
			l := loc
			n.Geo = &l
		}
	}
	return rows.Err()
}

type geoRow struct {
	lat, lon            float64
	alt, heading, scale *float64
	label, anchor       string
}

func validGeo(in GeoIn) (geoRow, error) {
	bad := func(msg string) (geoRow, error) { return geoRow{}, &Error{Code: ErrInvalid, Msg: msg} }
	if in.Lat == nil || in.Lon == nil {
		return bad("lat and lon are required")
	}
	g := geoRow{lat: *in.Lat, lon: *in.Lon, alt: in.Alt, scale: in.Scale, anchor: in.Anchor}
	if math.IsNaN(g.lat) || math.IsNaN(g.lon) || g.lat < -90 || g.lat > 90 || g.lon < -180 || g.lon > 180 {
		return bad("lat must be within ±90 and lon within ±180")
	}
	g.label = strings.TrimSpace(in.Label)
	if utf8.RuneCountInString(g.label) > maxLocationLabel {
		return bad("label is too long (200 characters at most)")
	}
	if g.alt != nil && (math.IsNaN(*g.alt) || *g.alt <= -12000 || *g.alt >= 100000) {
		return bad("alt is a height in metres (between -12000 and 100000)")
	}
	if in.Heading != nil {
		h := *in.Heading
		if math.IsNaN(h) || math.IsInf(h, 0) {
			return bad("heading is in degrees")
		}
		h = math.Mod(h, 360)
		if h < 0 {
			h += 360
		}
		if h >= 360 { // -1e-20 + 360 rounds to 360
			h = 0
		}
		g.heading = &h
	}
	if g.scale != nil && (math.IsNaN(*g.scale) || *g.scale <= 0 || *g.scale > 1000) {
		return bad("scale must be above 0 and at most 1000")
	}
	if g.anchor != "" && g.anchor != "center" && g.anchor != "origin" {
		return bad(`anchor is "center" or "origin"`)
	}
	return g, nil
}

// SetGeo sets where a file or folder is, by hand (editors and up). It
// replaces the whole hand-set location, placement included.
func (s *Service) SetGeo(ctx context.Context, a Actor, id uuid.UUID, in GeoIn) (*Node, error) {
	g, err := validGeo(in)
	if err != nil {
		return nil, err
	}
	n, err := s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Write })
	if err != nil {
		return nil, err
	}
	if n.Kind == "shortcut" {
		return nil, &Error{Code: ErrInvalid, Msg: "a shortcut has no location of its own: set it on what it points at"}
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO node_locations (node_id, source, lat, lon, label, set_by, alt, heading, scale, anchor)
			VALUES ($1, 'manual', $2, $3, nullif($4, ''), $5, $6, $7, $8, nullif($9, ''))
			ON CONFLICT (node_id, source) DO UPDATE SET lat = EXCLUDED.lat, lon = EXCLUDED.lon,
				label = EXCLUDED.label, set_by = EXCLUDED.set_by, alt = EXCLUDED.alt, heading = EXCLUDED.heading,
				scale = EXCLUDED.scale, anchor = EXCLUDED.anchor, updated_at = now()`,
			id, g.lat, g.lon, g.label, a.userID(), g.alt, g.heading, g.scale, g.anchor); err != nil {
			return err
		}
		data := map[string]any{"lat": g.lat, "lon": g.lon}
		if g.label != "" {
			data["label"] = g.label
		}
		for k, v := range map[string]*float64{"alt": g.alt, "heading": g.heading, "scale": g.scale} {
			if v != nil {
				data[k] = *v
			}
		}
		if g.anchor != "" {
			data["anchor"] = g.anchor
		}
		return s.emit(ctx, tx, a, EventIn{Type: "node.location_set", NodeID: &id, Data: data, Override: n.overrideFor(RankEditor)})
	})
	if err != nil {
		return nil, err
	}
	out, _, err := s.Get(ctx, a, id)
	return out, err
}

// ClearGeo removes the hand-set location; what the file says (if
// anything) shows again.
func (s *Service) ClearGeo(ctx context.Context, a Actor, id uuid.UUID) (*Node, error) {
	n, err := s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Write })
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM node_locations WHERE node_id = $1 AND source = 'manual'`, id)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "node.location_removed", NodeID: &id, Override: n.overrideFor(RankEditor)})
	})
	if err != nil {
		return nil, err
	}
	out, _, err := s.Get(ctx, a, id)
	return out, err
}

// Places lists the located files and folders inside a folder (any depth,
// the folder itself included) that the caller can read on their own
// account, optionally within a map view. Admin overrides don't reach in:
// the map isn't a way into restricted areas.
func (s *Service) Places(ctx context.Context, a Actor, folderID uuid.UUID, box *BBox) (*Places, error) {
	out := &Places{Items: []Place{}}
	if !sharesGeo(a) {
		return out, nil
	}
	folder, err := s.require(ctx, s.DB, a, folderID, func(c Can) bool { return c.Read })
	if err != nil {
		return nil, err
	}
	if folder.Kind != "folder" {
		return nil, &Error{Code: ErrInvalid, Msg: "places are listed for a folder"}
	}
	where := `JOIN node_paths p ON p.descendant_id = l.node_id AND p.ancestor_id = $1
		JOIN nodes n ON n.id = l.node_id AND n.trashed_at IS NULL AND n.kind <> 'shortcut'`
	args := []any{folderID}
	if box != nil {
		args = append(args, box.South, box.North, box.West, box.East)
		where += ` WHERE l.lat BETWEEN $2::float8 AND $3::float8 AND
			(($4::float8 <= $5::float8 AND l.lon BETWEEN $4 AND $5) OR ($4 > $5 AND (l.lon >= $4 OR l.lon <= $5)))`
	}
	// Newest first, so a crowded view keeps what people are working on.
	rows, err := s.DB.Query(ctx, `SELECT * FROM (`+locationSQL+where+` ORDER BY l.node_id, (l.source = 'manual') DESC) x
		ORDER BY x.updated_at DESC LIMIT `+itoa(maxPlaces*2), args...)
	if err != nil {
		return nil, err
	}
	locs := map[uuid.UUID]Geo{}
	var ids []uuid.UUID
	for rows.Next() {
		id, loc, err := scanLocation(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		locs[id] = loc
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return out, nil
	}
	uid, staff := userArgs(a)
	nrows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.id = ANY($3) AND (n.kind = 'folder' OR n.current_version_id IS NOT NULL)`, uid, staff, ids)
	if err != nil {
		return nil, err
	}
	type found struct {
		n   *Node
		inR bool
	}
	var fs []found
	for nrows.Next() {
		n, inR, err := scanNode(nrows)
		if err != nil {
			nrows.Close()
			return nil, err
		}
		fs = append(fs, found{n, inR})
	}
	nrows.Close()
	if err := nrows.Err(); err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]*Node{}
	for _, f := range fs {
		if err := s.finish(ctx, s.DB, a, f.n, f.inR); err != nil {
			return nil, err
		}
		if f.n.rank < RankViewer || f.n.overrideFor(RankViewer) {
			continue
		}
		byID[f.n.ID] = f.n
	}
	for _, id := range ids { // keep the newest-first order
		n := byID[id]
		if n == nil {
			continue
		}
		if len(out.Items) == maxPlaces {
			out.Truncated = true
			break
		}
		loc := locs[id]
		n.Geo = &loc
		out.Items = append(out.Items, Place{Node: n, Geo: loc})
	}
	if len(ids) == maxPlaces*2 {
		out.Truncated = true
	}
	return out, nil
}
