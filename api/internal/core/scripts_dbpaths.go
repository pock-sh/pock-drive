package core

// Review 2, Medium 5: a db.run right names its databases by a path
// pattern (scriptdecl.DBRunScope), held strictly at call time
// (scriptHost.inScope, dbActor), and the approval and binding screens list
// the databases it matches now, with DBLaterNote: the pattern matches at
// each call, so a database a person later places at that path is covered
// too (a script's own rename or move never brings one under it:
// entersScope).

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// DBLaterNote ends what the screens say of a db.run right's databases.
const DBLaterNote = "and any database later placed at that path"

// maxMatchedDBs: the databases listed per binding and right; the rest are
// counted in the note.
const maxMatchedDBs = 50

// MatchedDatabase is a database a db.run right covers now, through one
// binding.
type MatchedDatabase struct {
	BindingID uuid.UUID `json:"binding_id"`
	Folder    string    `json:"folder"` // the bound folder's name
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"` // below the bound folder, by "/"
}

// dbRunRights: the db.run rights a call can use (a path pattern).
func dbRunRights(rights []scriptdecl.Right) []scriptdecl.Right {
	var out []scriptdecl.Right
	for _, r := range rights {
		if r.Name == "db.run" && scriptdecl.DBRunScope(r.Scope) {
			out = append(out, r)
		}
	}
	return out
}

// dbRunMatches lists the databases below the binding's folder, within its
// own reach (no restricted folder it doesn't cross: ownReach), that any of
// rights' path patterns matches now. more counts those past the cap.
func (s *Service) dbRunMatches(ctx context.Context, binding, anchor uuid.UUID, folder string, rights []scriptdecl.Right) (out []MatchedDatabase, more int, err error) {
	rs := dbRunRights(rights)
	if len(rs) == 0 {
		return nil, 0, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT d.node_id, n.name,
		(SELECT array_agg(x.name ORDER BY p2.depth DESC) FROM node_paths p2 JOIN nodes x ON x.id = p2.ancestor_id
			WHERE p2.descendant_id = d.node_id AND p2.depth < p.depth)
		FROM databases d JOIN nodes n ON n.id = d.node_id
		JOIN node_paths p ON p.descendant_id = d.node_id AND p.ancestor_id = $1 AND p.depth > 0
		WHERE n.trashed_at IS NULL AND NOT EXISTS (SELECT 1 FROM node_paths q JOIN nodes x ON x.id = q.ancestor_id
			JOIN node_paths a ON a.descendant_id = q.ancestor_id AND a.ancestor_id = $1 AND a.depth > 0
			WHERE q.descendant_id = d.node_id AND (x.trashed_at IS NOT NULL
				OR x.restricted AND NOT EXISTS (SELECT 1 FROM script_binding_reach r WHERE r.binding_id = $2 AND r.node_id = x.id)))
		LIMIT 5000`, anchor, binding)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var m MatchedDatabase
		var rel []string
		if err := rows.Scan(&m.ID, &m.Name, &rel); err != nil {
			return nil, 0, err
		}
		if !slices.ContainsFunc(rs, func(r scriptdecl.Right) bool {
			return scriptdecl.MatchGlob(strings.TrimPrefix(r.Scope, "binding:"), rel)
		}) {
			continue
		}
		m.BindingID, m.Folder, m.Path = binding, folder, strings.Join(rel, "/")
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	slices.SortFunc(out, func(a, b MatchedDatabase) int { return strings.Compare(a.Path, b.Path) })
	if len(out) > maxMatchedDBs {
		more, out = len(out)-maxMatchedDBs, out[:maxMatchedDBs]
	}
	return out, more, nil
}

// dbRunNote is the binding screen's sentence for its db.run rights: the
// patterns, what is listed, and DBLaterNote ("" with no db.run right).
func dbRunNote(rights []scriptdecl.Right, listed, more int) string {
	rs := dbRunRights(rights)
	if len(rs) == 0 {
		return ""
	}
	var pats []string
	for _, r := range rs {
		pats = append(pats, "“"+strings.TrimPrefix(r.Scope, "binding:")+"”")
	}
	slices.Sort(pats)
	pats = slices.Compact(pats)
	what := "no database matches it now"
	switch {
	case listed == 1 && more == 0:
		what = "it changes the database listed"
	case listed > 0 && more == 0:
		what = "it changes the databases listed"
	case more > 0:
		what = fmt.Sprintf("it changes the databases listed and %d more", more)
	}
	return "Its databases are those at " + strings.Join(pats, ", ") + " under this folder: " + what + ", " + DBLaterNote + "."
}
