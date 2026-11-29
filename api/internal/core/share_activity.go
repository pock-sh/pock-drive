package core

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ShareActivity is what happened through share links: on the links of one
// folder (or file) and everything inside it, or on every link (admins). A
// link is a filter on it, not a dashboard of its own.
//
// Visits by signed-in members (someone who could open the item anyway, like
// the person checking their own link) are listed but left out of the counts,
// the map and the charts.
type ShareActivity struct {
	Since     time.Time       `json:"since"`
	Days      int             `json:"days"`
	Links     []LinkActivity  `json:"links"`
	Totals    ActivityTotals  `json:"totals"`
	Daily     []ActivityDay   `json:"daily"`
	Places    []ActivityPlace `json:"places"`
	Countries []ActivityCount `json:"countries"`
	Files     []ActivityFile  `json:"files"`
	Browsers  []ActivityCount `json:"browsers"`
	Systems   []ActivityCount `json:"systems"`
	Devices   []ActivityCount `json:"devices"`
	Events    []ActivityEvent `json:"events"`
	Truncated bool            `json:"truncated"`
	Geo       bool            `json:"geo"` // places are looked up (a database is configured)
}

// LinkActivity is a link with its own counts in the window.
type LinkActivity struct {
	Link
	Opens     int        `json:"opens"`
	Visitors  int        `json:"visitors"`
	Previews  int        `json:"previews"`
	Downloads int        `json:"downloads"`
	Uploads   int        `json:"uploads"`
	Failed    int        `json:"failed_passwords"`
	LastAt    *time.Time `json:"last_at"`
}

type ActivityTotals struct {
	Opens      int        `json:"opens"`
	Visitors   int        `json:"visitors"`
	Previews   int        `json:"previews"`
	Downloads  int        `json:"downloads"`
	Uploads    int        `json:"uploads"`
	Failed     int        `json:"failed_passwords"`
	Countries  int        `json:"countries"`
	LastAt     *time.Time `json:"last_at"`
	LastPlace  *GeoPlace  `json:"last_place"`
	LastClient *Client    `json:"last_client"`
}

type ActivityDay struct {
	Day       string `json:"day"` // YYYY-MM-DD, UTC
	Opens     int    `json:"opens"`
	Previews  int    `json:"previews"`
	Downloads int    `json:"downloads"`
	Visitors  int    `json:"visitors"`
}

type ActivityPlace struct {
	GeoPlace
	Opens     int `json:"opens"`
	Previews  int `json:"previews"`
	Downloads int `json:"downloads"`
	Visitors  int `json:"visitors"`
}

type ActivityCount struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

type ActivityFile struct {
	NodeID    uuid.UUID `json:"node_id"`
	Name      string    `json:"name"`
	Previews  int       `json:"previews"`
	Downloads int       `json:"downloads"`
	Visitors  int       `json:"visitors"`
}

// ActivityEvent is one row of the activity feed.
type ActivityEvent struct {
	At       time.Time  `json:"at"`
	Kind     string     `json:"kind"` // open | preview | download | upload | failed_password
	LinkID   uuid.UUID  `json:"link_id"`
	NodeID   *uuid.UUID `json:"node_id"`
	NodeName string     `json:"node_name,omitempty"`
	Zip      bool       `json:"zip,omitempty"`
	IP       string     `json:"ip"`
	Visitor  string     `json:"visitor"`
	Place    *GeoPlace  `json:"place"`
	Client   Client     `json:"client"`
	Member   *UserRef   `json:"member,omitempty"`
}

// ShareActivityQuery picks the links and the window.
type ShareActivityQuery struct {
	Days   int
	LinkID *uuid.UUID
}

const activityEventCap = 20000

// NodeShareActivity is the activity on the links of a node and everything
// inside it, for whoever may share that node.
func (s *Service) NodeShareActivity(ctx context.Context, a Actor, nodeID uuid.UUID, q ShareActivityQuery) (*ShareActivity, error) {
	if _, err := s.require(ctx, s.DB, a, nodeID, func(c Can) bool { return c.Share || c.Manage }); err != nil {
		return nil, err
	}
	return s.shareActivity(ctx, a, `l.node_id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)`, []any{nodeID}, q)
}

// AdminShareActivity is the activity on every link in the drive.
func (s *Service) AdminShareActivity(ctx context.Context, a Actor, q ShareActivityQuery) (*ShareActivity, error) {
	if !a.User.IsAdmin() {
		return nil, ErrForbidden
	}
	return s.shareActivity(ctx, a, `true`, nil, q)
}

type eventClient struct {
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	Visitor   string    `json:"visitor"`
	Place     *GeoPlace `json:"place"`
}

// shareActivity reports the links in scope whose item the caller can read
// (as loadNode decides: grants, the admin override, a token's root), and only
// their visits: a manager of a folder sees nothing of links, URLs or
// visitors inside a restricted area below it they can't open. A file opened
// through a visible link but lying in such an area stays anonymous.
func (s *Service) shareActivity(ctx context.Context, a Actor, scope string, args []any, q ShareActivityQuery) (*ShareActivity, error) {
	days := q.Days
	if days <= 0 {
		days = 30
	}
	if days > 365 {
		days = 365
	}
	now := time.Now().UTC()
	since := now.Truncate(24*time.Hour).AddDate(0, 0, -(days - 1))
	n := len(args)
	all, err := s.queryLinks(ctx, scope+fmt.Sprintf(` AND (l.revoked_at IS NULL OR l.revoked_at >= $%d)`, n+1), append(args, since)...)
	if err != nil {
		return nil, err
	}
	linkNodes := make([]uuid.UUID, 0, len(all))
	for _, l := range all {
		linkNodes = append(linkNodes, l.NodeID)
	}
	readable, err := s.readableIDs(ctx, s.DB, a, linkNodes)
	if err != nil {
		return nil, err
	}
	links := make([]Link, 0, len(all))
	for _, l := range all {
		if readable[l.NodeID] {
			links = append(links, l)
		}
	}
	out := &ShareActivity{Since: since, Days: days, Links: []LinkActivity{}, Daily: []ActivityDay{}, Places: []ActivityPlace{},
		Countries: []ActivityCount{}, Files: []ActivityFile{}, Browsers: []ActivityCount{}, Systems: []ActivityCount{}, Devices: []ActivityCount{},
		Events: []ActivityEvent{}, Geo: s.Geo != nil}
	ids := []uuid.UUID{}
	byLink := map[uuid.UUID]*LinkActivity{}
	for _, l := range links {
		out.Links = append(out.Links, LinkActivity{Link: l})
	}
	for i := range out.Links {
		l := &out.Links[i]
		if q.LinkID != nil && l.ID != *q.LinkID {
			continue
		}
		ids = append(ids, l.ID)
		byLink[l.ID] = l
	}
	if q.LinkID != nil && len(ids) == 0 {
		return nil, ErrNotFound
	}
	if len(ids) == 0 {
		out.Daily = fillDays(since, days, nil)
		return out, nil
	}

	rows, err := s.DB.Query(ctx, `SELECT e.at, e.type, e.link_id, e.node_id, e.actor_id, e.data, e.client, coalesce(nd.name, '')
		FROM events e LEFT JOIN nodes nd ON nd.id = e.node_id
		WHERE e.link_id = ANY($1) AND e.at >= $2
		AND e.type IN ('link.opened', 'link.used', 'download.zip', 'link.password_failed', 'file.created')
		ORDER BY e.seq DESC LIMIT `+fmt.Sprint(activityEventCap+1), ids, since)
	if err != nil {
		return nil, err
	}
	type row struct {
		ActivityEvent
		actor *uuid.UUID
	}
	var evs []row
	located := map[string]*GeoPlace{}
	for rows.Next() {
		var (
			r      row
			typ    string
			data   []byte
			client []byte
			linkID uuid.UUID
		)
		if err := rows.Scan(&r.At, &typ, &linkID, &r.NodeID, &r.actor, &data, &client, &r.NodeName); err != nil {
			rows.Close()
			return nil, err
		}
		r.LinkID = linkID
		var d struct {
			Action string `json:"action"`
			Name   string `json:"name"`
		}
		_ = json.Unmarshal(data, &d)
		switch typ {
		case "link.opened":
			r.Kind, r.NodeName = "open", ""
		case "link.used":
			r.Kind = map[bool]string{true: "download", false: "preview"}[d.Action == "download"]
		case "download.zip":
			r.Kind, r.Zip = "download", true
			if d.Name != "" {
				r.NodeName = d.Name
			}
		case "link.password_failed":
			r.Kind, r.NodeName = "failed_password", ""
		default:
			r.Kind = "upload"
		}
		var c eventClient
		_ = json.Unmarshal(client, &c)
		r.IP, r.Client = c.IP, ParseUserAgent(c.UserAgent)
		r.Visitor = visitorKey(c.Visitor, c.IP, c.UserAgent)
		r.Place = c.Place
		if r.Place == nil && c.IP != "" && s.Geo != nil {
			// Recorded before places were: look it up now.
			p, ok := located[c.IP]
			if !ok {
				p = s.locate(c.IP)
				located[c.IP] = p
			}
			r.Place = p
		}
		evs = append(evs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(evs) > activityEventCap {
		evs, out.Truncated = evs[:activityEventCap], true
	}
	// Files opened through a visible link that the caller can't read
	// themselves: the visit counts, the file stays unnamed.
	var evNodes []uuid.UUID
	for _, e := range evs {
		if e.NodeID != nil && !readable[*e.NodeID] {
			evNodes = append(evNodes, *e.NodeID)
		}
	}
	more, err := s.readableIDs(ctx, s.DB, a, evNodes)
	if err != nil {
		return nil, err
	}
	for i := range evs {
		if id := evs[i].NodeID; id != nil && !readable[*id] && !more[*id] {
			evs[i].NodeID, evs[i].NodeName = nil, ""
		}
	}

	// Members: anyone recorded as a signed-in person, and everything else
	// that visitor (same browser) did.
	members := map[string]uuid.UUID{}
	actorIDs := map[uuid.UUID]bool{}
	for _, e := range evs {
		if e.actor != nil {
			members[e.Visitor] = *e.actor
			actorIDs[*e.actor] = true
		}
	}
	names := map[uuid.UUID]string{}
	if len(actorIDs) > 0 {
		list := make([]uuid.UUID, 0, len(actorIDs))
		for id := range actorIDs {
			list = append(list, id)
		}
		nr, err := s.DB.Query(ctx, `SELECT id, name FROM users WHERE id = ANY($1)`, list)
		if err != nil {
			return nil, err
		}
		for nr.Next() {
			var id uuid.UUID
			var name string
			if err := nr.Scan(&id, &name); err != nil {
				nr.Close()
				return nil, err
			}
			names[id] = name
		}
		nr.Close()
	}

	type tally struct {
		opens, previews, downloads, visitors int
		seen                                 map[string]bool
	}
	visitors := map[string]bool{}
	linkVisitors := map[uuid.UUID]map[string]bool{}
	dayTally := map[string]*tally{}
	placeTally := map[string]*ActivityPlace{}
	placeSeen := map[string]map[string]bool{}
	countryVisitors := map[string]map[string]bool{}
	countryNames := map[string]string{}
	fileTally := map[uuid.UUID]*ActivityFile{}
	fileSeen := map[uuid.UUID]map[string]bool{}
	clientOf := map[string]Client{} // visitor -> their latest browser
	for i := range evs {
		e := &evs[i]
		if id, ok := members[e.Visitor]; ok {
			e.Member = &UserRef{ID: id, Name: names[id]}
		}
		if len(out.Events) < 300 {
			out.Events = append(out.Events, e.ActivityEvent)
		}
		if e.Member != nil {
			continue
		}
		l := byLink[e.LinkID]
		if l.LastAt == nil {
			at := e.At
			l.LastAt = &at
		}
		if out.Totals.LastAt == nil {
			at := e.At
			out.Totals.LastAt, out.Totals.LastPlace = &at, e.Place
			c := e.Client
			out.Totals.LastClient = &c
		}
		if e.Kind == "failed_password" {
			out.Totals.Failed++
			l.Failed++
			continue
		}
		visitors[e.Visitor] = true
		if linkVisitors[e.LinkID] == nil {
			linkVisitors[e.LinkID] = map[string]bool{}
		}
		linkVisitors[e.LinkID][e.Visitor] = true
		if _, ok := clientOf[e.Visitor]; !ok {
			clientOf[e.Visitor] = e.Client
		}
		day := e.At.UTC().Format("2006-01-02")
		dt := dayTally[day]
		if dt == nil {
			dt = &tally{seen: map[string]bool{}}
			dayTally[day] = dt
		}
		if !dt.seen[e.Visitor] {
			dt.seen[e.Visitor] = true
			dt.visitors++
		}
		var pt *ActivityPlace
		if e.Place != nil {
			key := e.Place.Country + "|" + e.Place.Region + "|" + e.Place.City
			pt = placeTally[key]
			if pt == nil {
				pt = &ActivityPlace{GeoPlace: *e.Place}
				placeTally[key], placeSeen[key] = pt, map[string]bool{}
			}
			if !placeSeen[key][e.Visitor] {
				placeSeen[key][e.Visitor] = true
				pt.Visitors++
			}
			if countryVisitors[e.Place.Country] == nil {
				countryVisitors[e.Place.Country] = map[string]bool{}
			}
			countryVisitors[e.Place.Country][e.Visitor] = true
			countryNames[e.Place.Country] = e.Place.CountryName
		}
		switch e.Kind {
		case "open":
			out.Totals.Opens++
			l.Opens++
			dt.opens++
			if pt != nil {
				pt.Opens++
			}
		case "preview", "download":
			if e.Kind == "preview" {
				out.Totals.Previews++
				l.Previews++
				dt.previews++
				if pt != nil {
					pt.Previews++
				}
			} else {
				out.Totals.Downloads++
				l.Downloads++
				dt.downloads++
				if pt != nil {
					pt.Downloads++
				}
			}
			if e.NodeID != nil {
				f := fileTally[*e.NodeID]
				if f == nil {
					f = &ActivityFile{NodeID: *e.NodeID, Name: e.NodeName}
					fileTally[*e.NodeID], fileSeen[*e.NodeID] = f, map[string]bool{}
				}
				if e.Kind == "preview" {
					f.Previews++
				} else {
					f.Downloads++
				}
				if !fileSeen[*e.NodeID][e.Visitor] {
					fileSeen[*e.NodeID][e.Visitor] = true
					f.Visitors++
				}
			}
		case "upload":
			out.Totals.Uploads++
			l.Uploads++
		}
	}
	out.Totals.Visitors = len(visitors)
	out.Totals.Countries = len(countryVisitors)
	for id, v := range linkVisitors {
		byLink[id].Visitors = len(v)
	}
	out.Daily = fillDays(since, days, func(day string) ActivityDay {
		d := ActivityDay{Day: day}
		if t := dayTally[day]; t != nil {
			d.Opens, d.Previews, d.Downloads, d.Visitors = t.opens, t.previews, t.downloads, t.visitors
		}
		return d
	})
	for _, p := range placeTally {
		out.Places = append(out.Places, *p)
	}
	sort.Slice(out.Places, func(i, j int) bool {
		a, b := out.Places[i], out.Places[j]
		if wa, wb := a.Opens+a.Previews+a.Downloads, b.Opens+b.Previews+b.Downloads; wa != wb {
			return wa > wb
		}
		return a.City < b.City
	})
	for c, v := range countryVisitors {
		out.Countries = append(out.Countries, ActivityCount{Key: c, Label: countryNames[c], Count: len(v)})
	}
	sortCounts(out.Countries)
	for _, f := range fileTally {
		out.Files = append(out.Files, *f)
	}
	sort.Slice(out.Files, func(i, j int) bool {
		a, b := out.Files[i], out.Files[j]
		if wa, wb := a.Previews+a.Downloads, b.Previews+b.Downloads; wa != wb {
			return wa > wb
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	if len(out.Files) > 50 {
		out.Files = out.Files[:50]
	}
	browsers, systems, devices := map[string]int{}, map[string]int{}, map[string]int{}
	for _, c := range clientOf {
		browsers[c.Browser]++
		systems[c.OS]++
		devices[c.Device]++
	}
	out.Browsers, out.Systems, out.Devices = countsOf(browsers), countsOf(systems), countsOf(devices)
	return out, nil
}

func fillDays(since time.Time, days int, f func(day string) ActivityDay) []ActivityDay {
	out := make([]ActivityDay, 0, days)
	for i := 0; i < days; i++ {
		day := since.AddDate(0, 0, i).Format("2006-01-02")
		if f == nil {
			out = append(out, ActivityDay{Day: day})
		} else {
			out = append(out, f(day))
		}
	}
	return out
}

func countsOf(m map[string]int) []ActivityCount {
	out := make([]ActivityCount, 0, len(m))
	for k, v := range m {
		out = append(out, ActivityCount{Key: k, Label: k, Count: v})
	}
	sortCounts(out)
	return out
}

func sortCounts(c []ActivityCount) {
	sort.Slice(c, func(i, j int) bool {
		if c[i].Count != c[j].Count {
			return c[i].Count > c[j].Count
		}
		return c[i].Label < c[j].Label
	})
}
