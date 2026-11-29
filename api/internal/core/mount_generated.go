package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/transform"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Generated folders on the mount (docs/mount.md, docs/transforms.md). The
// manifest lists each item's generated folders, never their files, so a large
// library stays under the entry cap; a folder's entries are listed on demand
// and its files read through the content endpoint, building as the HTTP API
// does. Access is the same rule as everywhere else, with the reader's own
// access only (an admin's override never reaches a mount).

// manifestGenerated adds the top generated folder of each winning binding of
// every folder already in the manifest. Its cost is a fixed number of
// queries however many items there are: the per-folder lookups the listing
// does (bindings, sources) are done here for all folders at once.
func (s *Service) manifestGenerated(ctx context.Context, a Actor, m *Manifest) error {
	if err := s.manifestPublicationShortcuts(ctx, a, m); err != nil {
		return err
	}
	folderPath := map[uuid.UUID]string{}
	var folders []uuid.UUID
	for _, e := range m.Entries {
		if e.Kind == "folder" && !e.Generated {
			folderPath[e.ID] = e.Path
			folders = append(folders, e.ID)
		}
	}
	if len(folders) == 0 {
		return nil
	}
	frozen, err := s.manifestFrozen(ctx, a, m, folderPath, folders)
	if err != nil {
		return err
	}
	folders = slices.DeleteFunc(folders, func(id uuid.UUID) bool { return frozen[id] })
	if len(folders) == 0 {
		return nil
	}
	bindings, err := s.allBindings(ctx, s.DB)
	if err != nil || len(bindings) == 0 {
		return err
	}
	winners, err := s.bindingsForFolders(ctx, s.DB, folders, bindings, nil)
	if err != nil || len(winners) == 0 {
		return err
	}
	items := make([]uuid.UUID, 0, len(winners))
	var all []resolvedBinding
	for id, bs := range winners {
		items = append(items, id)
		all = append(all, bs...)
	}
	slices.SortFunc(items, func(x, y uuid.UUID) int { return strings.Compare(x.String(), y.String()) })
	sources, err := s.itemSourcesBulk(ctx, s.DB, a, items, sourcePatterns(all))
	if err != nil {
		return err
	}
	reg, err := s.registry(ctx, s.DB)
	if err != nil {
		return err
	}
	var roots []*Node
	var added []ManifestEntry
	for _, id := range items {
		item := Node{ID: id, Kind: "folder", Can: Can{Read: true}, rank: RankViewer, isAdmin: a.User != nil && a.User.IsAdmin()}
		for _, p := range s.planBindings(a, item, winners[id], sources[id], reg) {
			root := p.root
			roots = append(roots, &root)
			parent := id
			added = append(added, ManifestEntry{ID: root.ID, ParentID: &parent, Path: folderPath[id] + "/" + root.Name,
				Kind: "folder", Modified: root.UpdatedAt, Generated: true})
		}
	}
	slices.SortFunc(added, func(x, y ManifestEntry) int { return strings.Compare(x.Path, y.Path) })
	m.Entries = append(m.Entries, added...)
	if len(m.Entries) > manifestMaxEntries {
		return nil // the caller refuses an oversized manifest
	}
	// Record the ids handed out, so they resolve by id afterwards.
	return recordGenerated(ctx, s.DB, roots)
}

// Apply the outermost publication traversed on a real mount path. Shortcut
// entries in the manifest remain links to a target path (see linkShortcuts).
func (s *Service) manifestFrozen(ctx context.Context, a Actor, m *Manifest, paths map[uuid.UUID]string, folders []uuid.UUID) (map[uuid.UUID]bool, error) {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `WITH publications AS (
 SELECT DISTINCT ON(p.descendant_id) p.descendant_id AS item,f.id,f.folder_id,f.captured_at
 FROM transform_freezes f JOIN node_paths p ON p.ancestor_id=f.folder_id
 WHERE p.descendant_id=ANY($1) AND f.state='ready' AND (f.folder_id=ANY($1) OR EXISTS(SELECT FROM nodes root WHERE root.id=f.folder_id AND root.parent_id IS NULL AND drive_access_rank($2,$3,$4,root.id)>0))
 ORDER BY p.descendant_id,p.depth DESC
 ) SELECT p.item,root.id,root.concrete_name,p.captured_at FROM publications p
 LEFT JOIN LATERAL (SELECT n.id,r.concrete_name FROM transform_freeze_rules r JOIN transform_frozen n USING(freeze_id,item_id,binding_id,concrete_name)
 WHERE r.freeze_id=p.id AND r.item_id=p.item AND r.listed AND n.parent_id=p.item
 AND NOT EXISTS(SELECT FROM nodes c WHERE c.parent_id=p.item AND c.trashed_at IS NULL AND lower(c.name)=lower(r.concrete_name))
 AND transform_frozen_sources_ok(r.freeze_id,r.sources,p.folder_id,$2,$3,$4,$5)
 ) root ON true ORDER BY p.item,root.concrete_name`, folders, uid, staff, a.User.IsAdmin(), scopeRoot(a))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	frozen := map[uuid.UUID]bool{}
	for rows.Next() {
		var item uuid.UUID
		var id *uuid.UUID
		var name *string
		var at time.Time
		if err := rows.Scan(&item, &id, &name, &at); err != nil {
			return nil, err
		}
		frozen[item] = true
		if id != nil {
			m.Entries = append(m.Entries, ManifestEntry{ID: *id, ParentID: &item, Path: paths[item] + "/" + *name, Kind: "folder", Modified: at, Generated: true})
		}
	}
	return frozen, rows.Err()
}

// allBindings loads every binding with its transform's graph, once per manifest.
func (s *Service) allBindings(ctx context.Context, q querier) ([]resolvedBinding, error) {
	rows, err := q.Query(ctx, `SELECT to_jsonb(b), t.graph, t.name FROM transform_bindings b
		JOIN transforms t ON t.id=b.transform_id ORDER BY b.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []resolvedBinding
	for rows.Next() {
		var b resolvedBinding
		if err := rows.Scan(&b.Binding, &b.Graph, &b.TransformName); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// bindingsForFolders applies bindingsFor's precedence to many folders at
// once: for each folder name the nearest anchor wins, then more literal
// segments; an off winner means no folder; a real child of that name (a
// clash) hides it. It returns the visible winners by folder.
func (s *Service) bindingsForFolders(ctx context.Context, q querier, folders []uuid.UUID, bindings []resolvedBinding, requested map[uuid.UUID][]string) (map[uuid.UUID][]resolvedBinding, error) {
	byAnchor := map[uuid.UUID][]resolvedBinding{}
	var anchors []uuid.UUID
	maxDepth := 0 // 0: unbounded (a ** pattern)
	deep := false
	for _, b := range bindings {
		if _, ok := byAnchor[b.AnchorID]; !ok {
			anchors = append(anchors, b.AnchorID)
		}
		byAnchor[b.AnchorID] = append(byAnchor[b.AnchorID], b) // ordered by id, as bindingsFor
		if strings.Contains(b.Pattern, "**") {
			deep = true
		}
		maxDepth = max(maxDepth, strings.Count(b.Pattern, "/")+1)
	}
	if deep {
		maxDepth = 0
	}
	// Each folder's path below each anchor above it, nearest anchor first.
	rows, err := q.Query(ctx, `WITH pairs AS (
			SELECT p.descendant_id AS folder, p.ancestor_id AS anchor, p.depth FROM node_paths p
			WHERE p.descendant_id=ANY($1) AND p.ancestor_id=ANY($2) AND p.depth>0 AND ($3=0 OR p.depth<=$3))
		SELECT pr.folder, pr.anchor, (SELECT string_agg(n.name, '/' ORDER BY x.depth DESC)
			FROM node_paths x JOIN nodes n ON n.id=x.ancestor_id WHERE x.descendant_id=pr.folder AND x.depth<pr.depth),pr.depth
		FROM pairs pr ORDER BY pr.folder, pr.depth`, folders, anchors, maxDepth)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules := map[uuid.UUID][]resolvedBinding{}
	for rows.Next() {
		var folder, anchor uuid.UUID
		var rel string
		var depth int
		if err := rows.Scan(&folder, &anchor, &rel, &depth); err != nil {
			return nil, err
		}
		for _, b := range byAnchor[anchor] {
			if (transform.Selector{Pattern: b.Pattern}).Match(rel) {
				b.depth = depth
				rules[folder] = append(rules[folder], b)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]resolvedBinding{}
	var candidates []uuid.UUID
	names := map[string]bool{}
	for folder, bs := range rules {
		winners, err := bindingWinners(bs, requested[folder])
		if err != nil {
			return nil, err
		}
		if len(winners) == 0 {
			continue
		}
		out[folder] = winners
		candidates = append(candidates, folder)
		for _, b := range winners {
			names[strings.ToLower(b.FolderName)] = true
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	rows, err = q.Query(ctx, `SELECT parent_id, lower(name) FROM nodes
		WHERE parent_id=ANY($1) AND trashed_at IS NULL AND lower(name)=ANY($2)`, candidates, slicesKeys(names))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	clash := map[uuid.UUID]map[string]bool{}
	for rows.Next() {
		var parent uuid.UUID
		var name string
		if err := rows.Scan(&parent, &name); err != nil {
			return nil, err
		}
		if clash[parent] == nil {
			clash[parent] = map[string]bool{}
		}
		clash[parent][name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for folder, bs := range out {
		bs = slices.DeleteFunc(bs, func(b resolvedBinding) bool { return clash[folder][strings.ToLower(b.FolderName)] })
		if len(bs) == 0 {
			delete(out, folder)
			continue
		}
		slices.SortFunc(bs, func(x, y resolvedBinding) int { return strings.Compare(x.FolderName, y.FolderName) })
		out[folder] = bs
	}
	return out, nil
}

func slicesKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// MountGeneratedEntry is one entry of a generated folder on the mount.
type MountGeneratedEntry struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Size      int64     `json:"size"`
	SizeExact bool      `json:"size_exact"`
	ResultKey string    `json:"result_key"`
	// ETag is a built file's result ETag, as content reads answer it.
	ETag     string    `json:"etag,omitempty"`
	State    string    `json:"state"`
	Offline  bool      `json:"offline"` // a file not built yet: opening it builds it
	Modified time.Time `json:"modified"`
	// WriteBack is "signal" or "capture" when this mount's user may send
	// writes here (docs/transforms.md, "Write-backs"); the entry stays
	// read-only to the mount either way.
	WriteBack string `json:"write_back,omitempty"`
}

type MountGeneratedListing struct {
	Entries []MountGeneratedEntry `json:"entries"`
	ETag    string                `json:"-"`
}

// mountGenerated loads a generated entry this mount may see. ok is false
// when id isn't a generated id at all.
func (s *Service) mountGenerated(ctx context.Context, a Actor, id uuid.UUID) (*Node, bool, error) {
	n, ok, err := s.loadGenerated(ctx, s.DB, a, id)
	if !ok || err != nil {
		return nil, ok, err
	}
	if n.overrideFor(RankViewer) {
		return nil, true, ErrNotFound
	}
	return &n, true, nil
}

// MountGenerated is a generated entry as listed, never built (for HEAD).
func (s *Service) MountGenerated(ctx context.Context, a Actor, id uuid.UUID) (*Node, bool, error) {
	return s.mountGenerated(ctx, a, id)
}

// MountGeneratedList lists one generated folder's direct entries. It never
// builds: unbuilt files are offline with an estimated size.
func (s *Service) MountGeneratedList(ctx context.Context, a Actor, id uuid.UUID) (*MountGeneratedListing, error) {
	ctx = s.WithGeneratedListing(ctx, a)
	n, ok, err := s.mountGenerated(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if !ok || n.Kind != "folder" {
		return nil, ErrNotFound
	}
	children, err := s.generatedChildren(ctx, s.DB, a, *n)
	if err != nil {
		return nil, err
	}
	ptrs := make([]*Node, len(children))
	for i := range children {
		ptrs[i] = &children[i]
	}
	if err := recordGenerated(ctx, s.DB, ptrs); err != nil {
		return nil, err
	}
	l := &MountGeneratedListing{Entries: make([]MountGeneratedEntry, 0, len(children))}
	for _, c := range children {
		g := c.Generated
		size, exact := c.GeneratedSize()
		l.Entries = append(l.Entries, MountGeneratedEntry{ID: c.ID, Name: c.Name, Kind: c.Kind, Size: size, SizeExact: exact,
			ResultKey: g.ResultKey, ETag: g.ETag, State: g.State, Offline: c.Kind == "file" && !g.Built, Modified: c.UpdatedAt, WriteBack: g.WriteBack})
	}
	slices.SortFunc(l.Entries, func(x, y MountGeneratedEntry) int {
		return cmp.Or(strings.Compare(x.Name, y.Name), strings.Compare(x.ID.String(), y.ID.String()))
	})
	b, _ := json.Marshal(l.Entries)
	sum := sha256.Sum256(b)
	l.ETag = `"g-` + hex.EncodeToString(sum[:12]) + `"`
	return l, nil
}

// mountGeneratedContent reads a generated file for the mount, building it on
// a miss exactly as the HTTP API does. ok is false when id isn't generated.
func (s *Service) mountGeneratedContent(ctx context.Context, a Actor, id uuid.UUID, version *uuid.UUID) (*Content, bool, error) {
	if id.Version() != 5 {
		return nil, false, nil
	}
	ctx = freshGeneratedRead(ctx)
	n, ok, err := s.mountGenerated(ctx, a, id)
	if !ok || err != nil {
		return nil, ok, err
	}
	if n.Kind != "file" {
		return nil, true, ErrNotFound
	}
	if version != nil {
		return nil, true, GeneratedNoVersions()
	}
	c, err := s.generatedContent(ctx, a, n, "")
	return c, true, err
}

// A publication shared by shortcut must hold its own frozen results on the
// mount as over HTTP and WebDAV. A symlink to the target's path would show
// the target's results, so inside a frozen folder a folder shortcut is a
// directory of that publication instead, listed lazily by
// MountPublicationList so the manifest stays bounded. Elsewhere shortcuts
// stay symlinks (linkShortcuts).

// publicationEntryID names the mount directory reached by path (the nodes
// named from a shortcut inside the frozen folder down) in one freeze. The
// first directory, the shortcut in the frozen folder, takes the shortcut's
// own id, so the manifest needs no record of it.
func publicationEntryID(freeze uuid.UUID, path []uuid.UUID) uuid.UUID {
	if len(path) == 1 {
		return path[0]
	}
	b := []byte("publication-entry")
	for _, id := range path {
		b = append(b, id[:]...)
	}
	return uuid.NewSHA1(freeze, b)
}

// manifestPublicationShortcuts turns each folder shortcut under a ready
// frozen folder (the outermost one, as for real paths) into that
// publication's directory, when the reader can read the frozen folder and
// the target. It writes nothing.
func (s *Service) manifestPublicationShortcuts(ctx context.Context, a Actor, m *Manifest) error {
	at := map[uuid.UUID]int{}
	var ids []uuid.UUID
	for i, e := range m.Entries {
		if e.Kind == "shortcut" && e.targetID != nil {
			at[e.ID] = i
			ids = append(ids, e.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (s.id) s.id,f.folder_id FROM nodes s
 JOIN nodes t ON t.id=s.target_id AND t.kind='folder' AND t.trashed_at IS NULL
 JOIN node_paths p ON p.descendant_id=s.id AND p.depth>0 JOIN transform_freezes f ON f.folder_id=p.ancestor_id AND f.state='ready'
 WHERE s.id=ANY($1) AND drive_access_rank($2,$3,false,t.id)>0 AND drive_access_rank($2,$3,false,f.folder_id)>0
 ORDER BY s.id,p.depth DESC`, ids, uid, staff)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var shortcut, folder uuid.UUID
		if err := rows.Scan(&shortcut, &folder); err != nil {
			return err
		}
		e := &m.Entries[at[shortcut]]
		e.Kind, e.Publication, e.ViaShortcut, e.targetID = "folder", &folder, true, nil
		e.Writable, e.CanUpload = false, false
	}
	return rows.Err()
}

// MountPublicationEntry is one entry of a publication directory on the mount.
type MountPublicationEntry struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Size        int64      `json:"size"`
	SHA256      *string    `json:"sha256"`
	VersionID   *uuid.UUID `json:"version_id"`
	Version     int        `json:"version"`
	Modified    time.Time  `json:"modified"`
	Writable    bool       `json:"writable"`
	CanUpload   bool       `json:"can_upload"`
	Generated   bool       `json:"generated,omitempty"`
	Publication *uuid.UUID `json:"publication,omitempty"`
	ViaShortcut bool       `json:"via_shortcut,omitempty"`
}

type MountPublicationListing struct {
	Entries []MountPublicationEntry `json:"entries"`
	ETag    string                  `json:"-"`
}

// publicationDir checks a recorded publication path for this reader, on
// the nodes of the path alone: each is live and readable, each follows the
// last (a shortcut's target, or a folder's child), the first lies under the
// frozen folder, and shortcuts point at readable folders without a cycle.
// It returns the folder the path names, the folders on the way, and the
// shortcuts crossed.
func (s *Service) publicationDir(ctx context.Context, a Actor, folder uuid.UUID, path []uuid.UUID) (uuid.UUID, map[uuid.UUID]bool, int, error) {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `SELECT n.id,n.kind,n.parent_id,n.target_id,t.kind='folder' AND t.trashed_at IS NULL AND drive_access_rank($2,$3,false,t.id)>0,
 n.trashed_at IS NULL AND drive_access_rank($2,$3,false,n.id)>0,
 EXISTS(SELECT FROM node_paths WHERE ancestor_id=$4 AND descendant_id=n.id AND depth>0)
 FROM unnest($1::uuid[]) WITH ORDINALITY x(id,i) JOIN nodes n ON n.id=x.id LEFT JOIN nodes t ON t.id=n.target_id
 WHERE EXISTS(SELECT FROM nodes r WHERE r.id=$4 AND r.trashed_at IS NULL AND drive_access_rank($2,$3,false,r.id)>0)
 ORDER BY x.i`, path, uid, staff, folder)
	if err != nil {
		return uuid.Nil, nil, 0, err
	}
	type step struct {
		id, parent     uuid.UUID
		kind           string
		target         *uuid.UUID
		targetOK, ok   bool
		underPublished bool
	}
	steps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (step, error) {
		var st step
		var parent *uuid.UUID
		var targetOK *bool
		err := row.Scan(&st.id, &st.kind, &parent, &st.target, &targetOK, &st.ok, &st.underPublished)
		if parent != nil {
			st.parent = *parent
		}
		st.targetOK = targetOK != nil && *targetOK
		return st, err
	})
	if err != nil {
		return uuid.Nil, nil, 0, err
	}
	if len(steps) != len(path) || len(path) == 0 || !steps[0].underPublished {
		return uuid.Nil, nil, 0, ErrNotFound
	}
	seen := map[uuid.UUID]bool{folder: true}
	hops := 0
	var dir uuid.UUID
	for i, st := range steps {
		if !st.ok || (i > 0 && st.parent != dir) {
			return uuid.Nil, nil, 0, ErrNotFound
		}
		switch {
		case st.kind == "shortcut" && st.target != nil && st.targetOK:
			hops++
			if seen[*st.target] || hops > MaxShortcutHops {
				return uuid.Nil, nil, 0, ErrNotFound
			}
			dir = *st.target
		case st.kind == "folder":
			dir = st.id
		default:
			return uuid.Nil, nil, 0, ErrNotFound
		}
		seen[dir] = true
	}
	return dir, seen, hops, nil
}

// MountPublicationList lists a publication directory: its folder's real
// children and that folder's frozen generated folders. Folders and folder
// shortcuts below are directories of the same publication; real files keep
// their own ids (their bytes don't depend on the publication). Everything
// in it is read-only on the mount.
func (s *Service) MountPublicationList(ctx context.Context, a Actor, id uuid.UUID) (*MountPublicationListing, error) {
	var freeze, folder uuid.UUID
	var path []uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT e.freeze_id,f.folder_id,e.path FROM transform_publication_entries e JOIN transform_freezes f ON f.id=e.freeze_id AND f.state='ready' WHERE e.id=$1`, id).Scan(&freeze, &folder, &path)
	if errors.Is(err, pgx.ErrNoRows) {
		// The first directory is the shortcut itself, in the outermost
		// ready frozen folder above it.
		path = []uuid.UUID{id}
		err = s.DB.QueryRow(ctx, `SELECT f.id,f.folder_id FROM nodes s JOIN node_paths p ON p.descendant_id=s.id AND p.depth>0
 JOIN transform_freezes f ON f.folder_id=p.ancestor_id AND f.state='ready' WHERE s.id=$1 AND s.kind='shortcut' ORDER BY p.depth DESC LIMIT 1`, id).Scan(&freeze, &folder)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	dir, seen, hops, err := s.publicationDir(ctx, a, folder, path)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, publicationKey{}, freeze)
	l := &MountPublicationListing{Entries: []MountPublicationEntry{}}
	var newIDs, lasts []uuid.UUID
	sub := func(n *Node) uuid.UUID {
		id := publicationEntryID(freeze, append(slices.Clone(path), n.ID))
		newIDs, lasts = append(newIDs, id), append(lasts, n.ID)
		return id
	}
	var nested []*Node
	for o := (ListOpts{Sort: "name", Limit: 500}); ; {
		page, err := s.Children(ctx, a, dir, o)
		if err != nil {
			return nil, err
		}
		for _, n := range page.Items {
			if n.overrideFor(RankViewer) || !n.OwnCan(a).Read {
				continue
			}
			e := MountPublicationEntry{Name: n.Name, Kind: n.Kind, Modified: n.UpdatedAt}
			switch {
			case n.Generated != nil:
				e.ID, e.Generated = n.ID, true
				if n.Kind == "file" { // not expected at an item's top
					continue
				}
			case n.Kind == "folder":
				// A path never revisits a folder already on it.
				if seen[n.ID] {
					continue
				}
				e.ID, e.Publication = sub(n), &folder
			case n.Kind == "shortcut" && n.Target != nil && n.Target.Kind == "folder":
				nested = append(nested, n)
				continue
			case n.Kind == "shortcut" && n.Target != nil && n.Target.Kind == "file":
				t := n.Target
				e.ID, e.Kind, e.Size = t.ID, "file", t.Size
				if t.CurrentVersion == nil {
					continue
				}
				e.VersionID, e.Version, e.SHA256, e.Size = &t.CurrentVersion.ID, t.CurrentVersion.Number, t.CurrentVersion.SHA256, t.CurrentVersion.Size
			case n.Kind == "file" && n.CurrentVersion != nil:
				e.ID = n.ID
				e.VersionID, e.Version, e.SHA256, e.Size = &n.CurrentVersion.ID, n.CurrentVersion.Number, n.CurrentVersion.SHA256, n.CurrentVersion.Size
			default:
				continue
			}
			l.Entries = append(l.Entries, e)
		}
		if page.NextCursor == nil {
			break
		}
		o.Cursor = *page.NextCursor
	}
	// A shortcut back to a folder on the path ends a cycle.
	for _, n := range nested {
		if seen[n.Target.ID] || hops >= MaxShortcutHops {
			continue
		}
		l.Entries = append(l.Entries, MountPublicationEntry{ID: sub(n), Name: n.Name, Kind: "folder", Modified: n.UpdatedAt, Publication: &folder, ViaShortcut: true})
	}
	if err := s.recordPublicationEntries(ctx, freeze, path, newIDs, lasts); err != nil {
		return nil, err
	}
	slices.SortFunc(l.Entries, func(x, y MountPublicationEntry) int {
		return cmp.Or(strings.Compare(x.Name, y.Name), strings.Compare(x.ID.String(), y.ID.String()))
	})
	b, _ := json.Marshal(l.Entries)
	sum := sha256.Sum256(b)
	l.ETag = `"p-` + hex.EncodeToString(sum[:12]) + `"`
	return l, nil
}

// recordPublicationEntries records the directories a listing returns, so
// their ids resolve. A freeze records at most publicationEntriesMax: past
// it the listing fails and the freeze records the problem.
func (s *Service) recordPublicationEntries(ctx context.Context, freeze uuid.UUID, path, ids, lasts []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	max := s.publicationEntriesMax()
	var recorded, fresh int
	if err := s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM transform_publication_entries WHERE freeze_id=$1),
 (SELECT count(*) FROM unnest($2::uuid[]) x WHERE NOT EXISTS(SELECT FROM transform_publication_entries WHERE id=x))`, freeze, ids).Scan(&recorded, &fresh); err != nil {
		return err
	}
	if fresh == 0 {
		return nil
	}
	if recorded+fresh > max {
		msg := fmt.Sprintf("the mount reached more than %d folders through shortcuts in this publication; a freeze records at most %d. Remove shortcuts that link each other.", max, max)
		if _, err := s.DB.Exec(ctx, "UPDATE transform_freezes SET problem=$2 WHERE id=$1 AND problem IS DISTINCT FROM $2", freeze, msg); err != nil {
			return err
		}
		return errf(ErrTooManyEntries, msg)
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO transform_publication_entries(id,freeze_id,path)
 SELECT x.id,$2,$3::uuid[]||x.last FROM unnest($1::uuid[],$4::uuid[]) x(id,last) ORDER BY 1 ON CONFLICT DO NOTHING`, ids, freeze, path, lasts)
	return err
}
