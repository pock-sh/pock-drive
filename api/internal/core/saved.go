package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SavedSearch is a search kept under a name: a smart folder. It is only a
// definition. Running it searches as whoever opens it, with their own
// access, so sharing one shares the question, never the answers.
type SavedSearch struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Q    string    `json:"q"`
	// Types are search type filters, any of.
	Types []string `json:"type"`
	// ModifiedWithinDays keeps the search live: "modified in the last N days".
	ModifiedWithinDays *int `json:"modified_within_days"`
	// Owner is "me" (whoever runs it), a user id, or null.
	Owner     *string  `json:"owner"`
	OwnerUser *UserRef `json:"owner_user,omitempty"`
	// Folder is where it looks (null: everywhere). Its id and name are
	// hidden from people who can't open it.
	Folder *PathSegment `json:"folder"`
	// Tags are tag filters (canonical); Columns are tag names shown as
	// columns; GroupBy is a tag name to group or board by ("" none).
	Tags       []string      `json:"tags"`
	Columns    []string      `json:"columns"`
	GroupBy    string        `json:"group_by"`
	Pinned     bool          `json:"pinned"`
	Mine       bool          `json:"mine"`
	CreatedBy  UserRef       `json:"created_by"`
	SharedWith []SearchShare `json:"shared_with,omitempty"` // the owner sees these
	CreatedAt  time.Time     `json:"created_at"`
	UpdatedAt  time.Time     `json:"updated_at"`

	def savedDef
}

// SearchShare is someone a saved search's definition is shared with.
type SearchShare struct {
	PrincipalType string     `json:"principal_type"` // user | group | all_staff
	PrincipalID   *uuid.UUID `json:"principal_id"`
	Principal     *Principal `json:"principal,omitempty"`
}

// SavedSearchIn creates or changes a saved search. On update, absent
// fields stay as they are; "" (owner, folder_id) and 0 (days) clear.
type SavedSearchIn struct {
	Name               *string        `json:"name"`
	Q                  *string        `json:"q"`
	Types              *[]string      `json:"type"`
	ModifiedWithinDays *int           `json:"modified_within_days"`
	Owner              *string        `json:"owner"`
	FolderID           *string        `json:"folder_id"`
	Tags               *[]string      `json:"tags"`
	Columns            *[]string      `json:"columns"`
	GroupBy            *string        `json:"group_by"`
	SharedWith         *[]SearchShare `json:"shared_with"`
	Pinned             *bool          `json:"pinned"` // create only; then use the pin endpoints
}

type SavedSearchResult struct {
	Search *SavedSearch `json:"search"`
	SearchResult
}

type savedDef struct {
	name     string
	q        string
	types    []string
	days     *int
	ownerMe  bool
	ownerID  *uuid.UUID
	folderID *uuid.UUID
	tags     []string
	columns  []string
	groupBy  string
}

const (
	maxSavedSearches = 100
	maxSavedShares   = 100
	maxSavedPins     = 50
	maxSavedColumns  = 12
)

const savedSelect = `SELECT s.id, s.user_id, u.name, s.name, s.q, s.types, s.modified_within_days,
	s.owner_me, s.owner_id, ou.name, s.folder_id, s.tags, s.columns, s.group_by, s.created_at, s.updated_at, p.search_id IS NOT NULL
FROM saved_searches s
JOIN users u ON u.id = s.user_id
LEFT JOIN users ou ON ou.id = s.owner_id
LEFT JOIN saved_search_pins p ON p.search_id = s.id AND p.user_id = $1 `

// savedVisible: the caller ($1 user, $2 is_staff) owns it or it is shared with them.
const savedVisible = `(s.user_id = $1 OR EXISTS (SELECT 1 FROM saved_search_shares sh WHERE sh.search_id = s.id AND (
	(sh.principal_type = 'user' AND sh.principal_id = $1) OR (sh.principal_type = 'all_staff' AND $2) OR
	(sh.principal_type = 'group' AND sh.principal_id IN (SELECT group_id FROM group_members WHERE user_id = $1)))))`

func (s *Service) querySaved(ctx context.Context, a Actor, where string, args ...any) ([]*SavedSearch, error) {
	rows, err := s.DB.Query(ctx, savedSelect+`WHERE `+savedVisible+where+` ORDER BY p.position NULLS LAST, lower(s.name), s.id`,
		append([]any{a.User.ID, a.User.IsStaff}, args...)...)
	if err != nil {
		return nil, err
	}
	out := []*SavedSearch{}
	for rows.Next() {
		var (
			ss        SavedSearch
			ownerName *string
		)
		d := &ss.def
		if err := rows.Scan(&ss.ID, &ss.CreatedBy.ID, &ss.CreatedBy.Name, &d.name, &d.q, &d.types, &d.days,
			&d.ownerMe, &d.ownerID, &ownerName, &d.folderID, &d.tags, &d.columns, &d.groupBy, &ss.CreatedAt, &ss.UpdatedAt, &ss.Pinned); err != nil {
			rows.Close()
			return nil, err
		}
		ss.Name, ss.Q, ss.Types, ss.ModifiedWithinDays = d.name, d.q, d.types, d.days
		ss.Tags, ss.Columns, ss.GroupBy = d.tags, d.columns, d.groupBy
		ss.Mine = ss.CreatedBy.ID == a.User.ID
		switch {
		case d.ownerMe:
			ss.Owner = ptr("me")
		case d.ownerID != nil:
			ss.Owner = ptr(d.ownerID.String())
			ss.OwnerUser = &UserRef{ID: *d.ownerID, Name: deref(ownerName)}
		}
		out = append(out, &ss)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Folder names, as breadcrumbs show them; shares, for the owner.
	var folders, mine []uuid.UUID
	for _, ss := range out {
		if ss.def.folderID != nil {
			folders = append(folders, *ss.def.folderID)
		}
		if ss.Mine {
			mine = append(mine, ss.ID)
		}
	}
	names, err := s.folderNames(ctx, a, folders)
	if err != nil {
		return nil, err
	}
	shares, err := s.searchShares(ctx, mine)
	if err != nil {
		return nil, err
	}
	for _, ss := range out {
		if f := ss.def.folderID; f != nil {
			ss.Folder = &PathSegment{Name: "…"}
			if name, ok := names[*f]; ok {
				id := *f
				ss.Folder = &PathSegment{ID: &id, Name: name}
			}
		}
		if ss.Mine {
			ss.SharedWith = shares[ss.ID]
			if ss.SharedWith == nil {
				ss.SharedWith = []SearchShare{}
			}
		}
	}
	return out, nil
}

func ptr[T any](v T) *T { return &v }

func (s *Service) searchShares(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]SearchShare, error) {
	out := map[uuid.UUID][]SearchShare{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT sh.search_id, sh.principal_type, sh.principal_id,
			coalesce(pu.name, pg.name, 'All staff'), coalesce(pu.email, '')
		FROM saved_search_shares sh
		LEFT JOIN users pu ON sh.principal_type = 'user' AND pu.id = sh.principal_id
		LEFT JOIN groups pg ON sh.principal_type = 'group' AND pg.id = sh.principal_id
		WHERE sh.search_id = ANY($1) ORDER BY sh.created_at, sh.principal_type`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			sid         uuid.UUID
			sh          SearchShare
			name, email string
		)
		if err := rows.Scan(&sid, &sh.PrincipalType, &sh.PrincipalID, &name, &email); err != nil {
			return nil, err
		}
		if sh.PrincipalID != nil {
			sh.Principal = &Principal{ID: *sh.PrincipalID, Name: name, Email: email}
		}
		out[sid] = append(out[sid], sh)
	}
	return out, rows.Err()
}

// SavedSearches lists the caller's own saved searches and those shared with
// them: pinned first in their order, then by name.
func (s *Service) SavedSearches(ctx context.Context, a Actor) ([]*SavedSearch, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	return s.querySaved(ctx, a, "")
}

// SavedSearch returns one saved search the caller owns or was shared.
func (s *Service) SavedSearch(ctx context.Context, a Actor, id uuid.UUID) (*SavedSearch, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	got, err := s.querySaved(ctx, a, ` AND s.id = $3`, id)
	if err != nil {
		return nil, err
	}
	if len(got) == 0 {
		return nil, ErrNotFound
	}
	return got[0], nil
}

// apply copies the fields that are set. Only what changed is checked again,
// so a folder the owner has since lost access to doesn't block a rename.
func (s *Service) applySaved(ctx context.Context, a Actor, d *savedDef, in SavedSearchIn) error {
	if in.Name != nil {
		d.name = strings.TrimSpace(*in.Name)
		if d.name == "" || utf8.RuneCountInString(d.name) > 100 {
			return errf(ErrInvalid, "name must be 1 to 100 characters")
		}
	}
	if in.Q != nil {
		d.q = strings.TrimSpace(*in.Q)
		if len(d.q) > 500 {
			return errf(ErrInvalid, "query is too long")
		}
	}
	if in.Types != nil {
		d.types = []string{}
		for _, t := range *in.Types {
			if typeFilters[t] == "" {
				return errf(ErrInvalid, "type must be one of "+strings.Join(TypeFilters(), ", "))
			}
			if !slices.Contains(d.types, t) {
				d.types = append(d.types, t)
			}
		}
	}
	if in.ModifiedWithinDays != nil {
		switch days := *in.ModifiedWithinDays; {
		case days == 0:
			d.days = nil
		case days < 1 || days > 3660:
			return errf(ErrInvalid, "modified_within_days must be 1 to 3660 (0 clears it)")
		default:
			d.days = &days
		}
	}
	if in.Owner != nil {
		d.ownerMe, d.ownerID = false, nil
		switch o := strings.TrimSpace(*in.Owner); o {
		case "":
		case "me":
			d.ownerMe = true
		default:
			id, err := uuid.Parse(o)
			if err != nil {
				return errf(ErrInvalid, "owner must be me or a user id")
			}
			var exists bool
			if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, id).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return errf(ErrInvalid, "unknown person")
			}
			d.ownerID = &id
		}
	}
	if in.FolderID != nil {
		d.folderID = nil
		if f := strings.TrimSpace(*in.FolderID); f != "" {
			id, err := uuid.Parse(f)
			if err != nil {
				return errf(ErrInvalid, "folder_id is not a valid id")
			}
			n, err := s.loadNode(ctx, s.DB, a, id, false)
			if errors.Is(err, ErrNotFound) {
				return errf(ErrInvalid, "folder not found")
			}
			if err != nil {
				return err
			}
			if n.Kind != "folder" || n.overrideFor(RankViewer) {
				return errf(ErrInvalid, "folder_id must be a folder you can open")
			}
			d.folderID = &id
		}
	}
	if in.Tags != nil {
		if len(*in.Tags) > maxTagFilters {
			return errf(ErrInvalid, "at most 20 tag filters")
		}
		d.tags = []string{}
		for _, t := range *in.Tags {
			f, err := ParseTagFilter(t)
			if err != nil {
				return err
			}
			if c := f.String(); !slices.Contains(d.tags, c) {
				d.tags = append(d.tags, c)
			}
		}
	}
	if in.Q != nil || in.Tags != nil {
		// tag: tokens in q are filters too: a saved search must never be
		// stored in a state that fails every run.
		_, toks := SplitQueryTags(d.q)
		if _, err := parseTagFilters(toks); err != nil {
			return err
		}
		if len(toks)+len(d.tags) > maxTagFilters {
			return errf(ErrInvalid, "at most 20 tag filters, counting tag: in the query")
		}
	}
	if in.Columns != nil {
		if len(*in.Columns) > maxSavedColumns {
			return errf(ErrInvalid, "at most 12 columns")
		}
		d.columns = []string{}
		for _, c := range *in.Columns {
			name, err := parseTagName(c)
			if err != nil {
				return err
			}
			if !slices.Contains(d.columns, name) {
				d.columns = append(d.columns, name)
			}
		}
	}
	if in.GroupBy != nil {
		d.groupBy = ""
		if g := strings.TrimSpace(*in.GroupBy); g != "" {
			name, err := parseTagName(g)
			if err != nil {
				return err
			}
			d.groupBy = name
		}
	}
	if d.q == "" && len(d.types) == 0 && d.days == nil && !d.ownerMe && d.ownerID == nil && d.folderID == nil && len(d.tags) == 0 {
		return errf(ErrInvalid, "a saved search needs words or at least one filter")
	}
	return nil
}

// checkShares validates principals and drops the caller (they own it).
func (s *Service) checkShares(ctx context.Context, a Actor, in []SearchShare) ([]SearchShare, error) {
	if len(in) > maxSavedShares {
		return nil, errf(ErrInvalid, "a saved search can be shared with up to 100 people and groups")
	}
	out := []SearchShare{}
	for _, sh := range in {
		var exists bool
		switch sh.PrincipalType {
		case "all_staff":
			sh.PrincipalID, exists = nil, true
		case "user", "group":
			if sh.PrincipalID == nil {
				return nil, errf(ErrInvalid, "principal_id is required")
			}
			if sh.PrincipalType == "user" && *sh.PrincipalID == a.User.ID {
				continue
			}
			q := `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND disabled_at IS NULL)`
			if sh.PrincipalType == "group" {
				q = `SELECT EXISTS (SELECT 1 FROM groups WHERE id = $1)`
			}
			if err := s.DB.QueryRow(ctx, q, *sh.PrincipalID).Scan(&exists); err != nil {
				return nil, err
			}
		default:
			return nil, errf(ErrInvalid, "principal_type must be user, group or all_staff")
		}
		if !exists {
			return nil, errf(ErrInvalid, "unknown "+sh.PrincipalType)
		}
		sh.Principal = nil
		out = append(out, sh)
	}
	return out, nil
}

func writeShares(ctx context.Context, tx pgx.Tx, id uuid.UUID, shares []SearchShare) error {
	if _, err := tx.Exec(ctx, `DELETE FROM saved_search_shares WHERE search_id = $1`, id); err != nil {
		return err
	}
	for _, sh := range shares {
		if _, err := tx.Exec(ctx, `INSERT INTO saved_search_shares (search_id, principal_type, principal_id)
			VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, id, sh.PrincipalType, sh.PrincipalID); err != nil {
			return err
		}
	}
	return nil
}

func savedLock(ctx context.Context, tx pgx.Tx, kind string, user uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || ':' || $2::text, 0))`, kind, user)
	return err
}

func (s *Service) CreateSavedSearch(ctx context.Context, a Actor, in SavedSearchIn) (*SavedSearch, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	if in.Name == nil {
		return nil, errf(ErrInvalid, "name is required")
	}
	d := savedDef{types: []string{}, tags: []string{}, columns: []string{}}
	if err := s.applySaved(ctx, a, &d, in); err != nil {
		return nil, err
	}
	var shares []SearchShare
	if in.SharedWith != nil {
		var err error
		if shares, err = s.checkShares(ctx, a, *in.SharedWith); err != nil {
			return nil, err
		}
	}
	id := newID()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := savedLock(ctx, tx, "saved", a.User.ID); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM saved_searches WHERE user_id = $1`, a.User.ID).Scan(&count); err != nil {
			return err
		}
		if count >= maxSavedSearches {
			return errf(ErrInvalid, "you can keep up to 100 saved searches")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO saved_searches (id, user_id, name, q, types, modified_within_days, owner_me, owner_id, folder_id, tags, columns, group_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`, id, a.User.ID, d.name, d.q, d.types, d.days, d.ownerMe, d.ownerID, d.folderID,
			d.tags, d.columns, d.groupBy); err != nil {
			return err
		}
		if err := writeShares(ctx, tx, id, shares); err != nil {
			return err
		}
		if in.Pinned != nil && *in.Pinned {
			if err := pinSaved(ctx, tx, a.User.ID, id); err != nil {
				return err
			}
		}
		return s.emit(ctx, tx, a, EventIn{Type: "saved_search.created", Data: map[string]any{"saved_search_id": id, "name": d.name, "shared": len(shares)}})
	})
	if err != nil {
		return nil, err
	}
	return s.SavedSearch(ctx, a, id)
}

// ownSaved locks a saved search for a change by its owner: not found when
// the caller can't see it, forbidden when it was only shared with them.
func (s *Service) ownSaved(ctx context.Context, tx pgx.Tx, a Actor, id uuid.UUID) (*SavedSearch, error) {
	ss, err := s.SavedSearch(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if !ss.Mine {
		return nil, errf(ErrForbidden, "only the person who saved this search can change it")
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM saved_searches WHERE id = $1 FOR UPDATE`, id); err != nil {
		return nil, err
	}
	return ss, nil
}

func (s *Service) UpdateSavedSearch(ctx context.Context, a Actor, id uuid.UUID, in SavedSearchIn) (*SavedSearch, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	if in.Pinned != nil {
		return nil, errf(ErrInvalid, "pin or unpin with PUT/DELETE …/pin")
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		ss, err := s.ownSaved(ctx, tx, a, id)
		if err != nil {
			return err
		}
		d := ss.def
		if err := s.applySaved(ctx, a, &d, in); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE saved_searches SET name = $2, q = $3, types = $4, modified_within_days = $5,
			owner_me = $6, owner_id = $7, folder_id = $8, tags = $9, columns = $10, group_by = $11, updated_at = now() WHERE id = $1`,
			id, d.name, d.q, d.types, d.days, d.ownerMe, d.ownerID, d.folderID, d.tags, d.columns, d.groupBy); err != nil {
			return err
		}
		data := map[string]any{"saved_search_id": id, "name": d.name}
		if in.SharedWith != nil {
			shares, err := s.checkShares(ctx, a, *in.SharedWith)
			if err != nil {
				return err
			}
			if err := writeShares(ctx, tx, id, shares); err != nil {
				return err
			}
			data["shared"] = len(shares)
		}
		return s.emit(ctx, tx, a, EventIn{Type: "saved_search.updated", Data: data})
	})
	if err != nil {
		return nil, err
	}
	return s.SavedSearch(ctx, a, id)
}

func (s *Service) DeleteSavedSearch(ctx context.Context, a Actor, id uuid.UUID) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		ss, err := s.ownSaved(ctx, tx, a, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM saved_searches WHERE id = $1`, id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "saved_search.deleted", Data: map[string]any{"saved_search_id": id, "name": ss.Name}})
	})
}

// SavedRun pages and sorts one run, as SearchIn does.
type SavedRun struct {
	Limit  int
	Cursor string
	Sort   string
	Desc   bool
}

// RunSavedSearch runs the definition now, as the caller: "me" is them, the
// modified window counts back from now, and only what they can read shows.
func (s *Service) RunSavedSearch(ctx context.Context, a Actor, id uuid.UUID, run SavedRun) (*SavedSearchResult, error) {
	ss, err := s.SavedSearch(ctx, a, id)
	if err != nil {
		return nil, err
	}
	d := ss.def
	tags, err := parseTagFilters(d.tags)
	if err != nil {
		return nil, err
	}
	in := SearchIn{Q: d.q, Types: d.types, Folder: d.folderID, Owner: d.ownerID, Tags: tags,
		Limit: run.Limit, Cursor: run.Cursor, Sort: run.Sort, Desc: run.Desc}
	if d.ownerMe {
		in.Owner = &a.User.ID
	}
	if d.days != nil {
		after := time.Now().Add(-time.Duration(*d.days) * 24 * time.Hour)
		in.After = &after
	}
	res, err := s.Search(ctx, a, in)
	if err != nil {
		return nil, err
	}
	return &SavedSearchResult{Search: ss, SearchResult: *res}, nil
}

func pinSaved(ctx context.Context, tx pgx.Tx, user, id uuid.UUID) error {
	if err := savedLock(ctx, tx, "saved-pins", user); err != nil {
		return err
	}
	var count int
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT count(*), coalesce(bool_or(search_id = $2), false) FROM saved_search_pins WHERE user_id = $1`, user, id).
		Scan(&count, &exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	if count >= maxSavedPins {
		return errf(ErrInvalid, "you can pin up to 50 saved searches")
	}
	_, err := tx.Exec(ctx, `INSERT INTO saved_search_pins (user_id, search_id, position)
		VALUES ($1, $2, (SELECT coalesce(max(position), 0) + 1 FROM saved_search_pins WHERE user_id = $1))`, user, id)
	return err
}

// PinSavedSearch adds a saved search the caller can see to the end of their
// sidebar (again is a no-op). Pins are each person's own.
func (s *Service) PinSavedSearch(ctx context.Context, a Actor, id uuid.UUID) error {
	if _, err := s.SavedSearch(ctx, a, id); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return pinSaved(ctx, tx, a.User.ID, id) })
}

func (s *Service) UnpinSavedSearch(ctx context.Context, a Actor, id uuid.UUID) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	_, err := s.DB.Exec(ctx, `DELETE FROM saved_search_pins WHERE user_id = $1 AND search_id = $2`, a.User.ID, id)
	return err
}

// ReorderSavedPins puts the listed pins first, in that order, like ReorderPins.
func (s *Service) ReorderSavedPins(ctx context.Context, a Actor, ids []uuid.UUID) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	if len(ids) > maxSavedPins*2 {
		return errf(ErrInvalid, "too many ids")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := savedLock(ctx, tx, "saved-pins", a.User.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `WITH wanted AS (SELECT id, ord FROM unnest($2::uuid[]) WITH ORDINALITY AS w(id, ord)),
			ranked AS (
				SELECT p.search_id, row_number() OVER (ORDER BY w.ord NULLS LAST, p.position, p.created_at) AS pos
				FROM saved_search_pins p LEFT JOIN wanted w ON w.id = p.search_id WHERE p.user_id = $1)
			UPDATE saved_search_pins p SET position = r.pos FROM ranked r WHERE p.user_id = $1 AND p.search_id = r.search_id`, a.User.ID, ids)
		return err
	})
}
