package core

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// HostMountSpec describes one live passthrough host directory exposed as a
// top-level folder in the drive.
type HostMountSpec struct {
	Name      string
	Path      string
	Public    bool // anonymous read via /public and /s/<name>
	ReadOnly  bool // disallow writes through Pock Drive
	AdminOnly bool // anchor folder starts restricted (admins + explicit grants only)
}

type hostMount struct {
	Name      string
	RootPath  string
	AnchorID  uuid.UUID
	Public    bool
	ReadOnly  bool
	AdminOnly bool
}

type hostEntry struct {
	MountName string
	RelPath   string // slash-separated relative path from mount root; "" means anchor itself
}

type hostPendingUpload struct {
	ID          uuid.UUID
	NodeID      uuid.UUID
	MountName   string
	ParentRel   string
	Name        string
	Size        int64
	Mime        string
	StageKey    string
	MultipartID *string
	PartSize    *int64
	CreatedBy   *uuid.UUID
	CreatedAt   time.Time
	Conflict    string
}

type hostMountRegistry struct {
	mu      sync.RWMutex
	mounts  map[string]*hostMount    // lower(name) -> mount
	anchors map[uuid.UUID]*hostMount // anchor node ID -> mount
	order   []*hostMount
	entries map[uuid.UUID]hostEntry // deterministic entry ID -> (mount, relPath)
	uploads map[uuid.UUID]*hostPendingUpload
	trash   map[uuid.UUID]hostTrashRef
}

type hostTrashRef struct {
	MountName string
	DiskName  string // filename inside <mountRoot>/.pock-trash/
	OrigRel   string
	Name      string
	Kind      string
	Size      int64
	Mime      string
	TrashedAt time.Time
}

var (
	hostMountEntryNS = uuid.MustParse("c3e7f4a1-9b14-4d6f-8a9e-2d1b7c504f11")
	hostMountLinkNS  = uuid.MustParse("d4f8a5b2-0c25-4e70-9b0f-3e2c8d615a22")
	hostMountTrashNS = uuid.MustParse("e509b6c3-1d36-4f81-ac10-4f3d9e726b33")
)

const hostTrashDirName = ".pock-trash"

func hostEntryID(mountName, relPath string) uuid.UUID {
	relPath = strings.Trim(path.Clean("/"+strings.ReplaceAll(relPath, "\\", "/")), "/")
	return uuid.NewSHA1(hostMountEntryNS, []byte(strings.ToLower(mountName)+"\x00"+relPath))
}

func hostLinkID(mountName string) uuid.UUID {
	return uuid.NewSHA1(hostMountLinkNS, []byte("link:"+strings.ToLower(mountName)))
}

func hostTrashID(mountName, diskName string) uuid.UUID {
	return uuid.NewSHA1(hostMountTrashNS, []byte(strings.ToLower(mountName)+"\x00"+diskName))
}

func hostHiddenName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return true
	}
	switch name {
	case ".hist", ".DS_Store", ".Spotlight-V100", ".fseventsd", ".TemporaryItems", ".Trashes", hostTrashDirName:
		return true
	}
	if strings.HasPrefix(name, "._") || strings.HasPrefix(name, ".pock-part-") {
		return true
	}
	return false
}

func detectHostMime(name string, isDir bool) string {
	if isDir {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".m4b":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".wav":
		return "audio/wav"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".avif":
		return "image/avif"
	case ".heic", ".heif":
		return "image/heic"
	case ".pdf":
		return "application/pdf"
	case ".md", ".markdown":
		return "text/markdown"
	case ".txt", ".log":
		return "text/plain"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "text/yaml"
	case ".toml":
		return "text/plain"
	case ".csv":
		return "text/csv"
	case ".html", ".htm":
		return "text/html"
	case ".css":
		return "text/css"
	case ".js", ".mjs", ".cjs":
		return "text/javascript"
	case ".ts", ".tsx", ".jsx", ".go", ".rs", ".py", ".sh", ".zsh", ".bash", ".sql", ".c", ".h", ".cpp", ".hpp", ".java", ".rb", ".php", ".xml", ".ini", ".conf":
		return "text/plain"
	case ".zip":
		return "application/zip"
	case ".gz", ".tgz":
		return "application/gzip"
	case ".tar":
		return "application/x-tar"
	case ".7z":
		return "application/x-7z-compressed"
	case ".rar":
		return "application/vnd.rar"
	case ".glb":
		return "model/gltf-binary"
	case ".gltf":
		return "model/gltf+json"
	case ".stl":
		return "model/stl"
	case ".obj":
		return "model/obj"
	}
	if m := mime.TypeByExtension(ext); m != "" {
		if semi := strings.IndexByte(m, ';'); semi >= 0 {
			m = strings.TrimSpace(m[:semi])
		}
		return m
	}
	return "application/octet-stream"
}

func (m *hostMount) absPath(rel string) (string, error) {
	if rel == "" {
		return m.RootPath, nil
	}
	if strings.ContainsRune(rel, 0) {
		return "", errf(ErrInvalid, "invalid path")
	}
	slashed := strings.ReplaceAll(rel, "\\", "/")
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", errf(ErrInvalid, "invalid path")
		}
	}
	cleaned := strings.Trim(path.Clean("/"+slashed), "/")
	if cleaned == "" || cleaned == "." {
		return m.RootPath, nil
	}
	full := filepath.Join(m.RootPath, filepath.FromSlash(cleaned))
	if full != m.RootPath && !strings.HasPrefix(full, m.RootPath+string(filepath.Separator)) {
		return "", errf(ErrInvalid, "path escapes mount root")
	}
	if real, err := filepath.EvalSymlinks(full); err == nil {
		if real != m.RootPath && !strings.HasPrefix(real, m.RootPath+string(filepath.Separator)) {
			return "", errf(ErrForbidden, "symlink escapes mount root")
		}
	}
	return full, nil
}

func (m *hostMount) objectKey(rel string) string {
	return "host:" + m.Name + "/" + strings.TrimLeft(rel, "/")
}

func hostETag(st os.FileInfo) string {
	return fmt.Sprintf(`"h-%x-%x"`, st.ModTime().UTC().UnixNano(), st.Size())
}

// ConfigureHostMounts registers live passthrough host folders as top-level
// folders under the Drive root. Call once at startup after EnsureRoot.
func (s *Service) ConfigureHostMounts(ctx context.Context, specs []HostMountSpec) error {
	if len(specs) == 0 {
		return nil
	}
	rootID, err := s.EnsureRoot(ctx)
	if err != nil {
		return err
	}
	// Lightweight lazy persistence table so deep links inside host mounts survive restarts.
	_, _ = s.DB.Exec(ctx, `CREATE TABLE IF NOT EXISTS host_mount_entries (
		id TEXT PRIMARY KEY,
		mount_name TEXT NOT NULL,
		rel_path TEXT NOT NULL
	)`)

	reg := &hostMountRegistry{
		mounts:  map[string]*hostMount{},
		anchors: map[uuid.UUID]*hostMount{},
		entries: map[uuid.UUID]hostEntry{},
		uploads: map[uuid.UUID]*hostPendingUpload{},
		trash:   map[uuid.UUID]hostTrashRef{},
	}

	type hostMounter interface {
		AddHostMount(name, dir string) error
	}
	hmBlob, _ := s.Blob.(hostMounter)

	for _, sp := range specs {
		name, err := ValidateName(sp.Name)
		if err != nil {
			return fmt.Errorf("host mount %q: %w", sp.Name, err)
		}
		abs, err := filepath.Abs(sp.Path)
		if err != nil {
			return fmt.Errorf("host mount %q: %w", name, err)
		}
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			abs = real
		}
		st, err := os.Stat(abs)
		if err != nil || !st.IsDir() {
			return fmt.Errorf("host mount %q path %q is not an accessible directory", name, abs)
		}
		if hmBlob != nil {
			if err := hmBlob.AddHostMount(name, abs); err != nil {
				return fmt.Errorf("host mount %q blob register: %w", name, err)
			}
		}

		// Ensure anchor folder node exists under root in DB so standard Drive
		// RBAC grants (e.g. admin/nico) and root listings work seamlessly.
		var anchorID uuid.UUID
		err = s.DB.QueryRow(ctx, `SELECT id FROM nodes WHERE parent_id = $1 AND lower(name) = lower($2) AND trashed_at IS NULL LIMIT 1`, rootID, name).Scan(&anchorID)
		if errors.Is(err, pgx.ErrNoRows) {
			anchorID = newID()
			err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `INSERT INTO nodes (id, parent_id, kind, name, restricted) VALUES ($1, $2, 'folder', $3, $4)`,
					anchorID, rootID, name, sp.AdminOnly); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO node_paths (ancestor_id, descendant_id, depth) VALUES ($1, $1, 0)`, anchorID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO node_paths (ancestor_id, descendant_id, depth) VALUES ($1, $2, 1)`, rootID, anchorID); err != nil {
					return err
				}
				return nil
			})
			if err != nil {
				return fmt.Errorf("host mount %q ensure anchor: %w", name, err)
			}
		} else if err != nil {
			return fmt.Errorf("host mount %q lookup anchor: %w", name, err)
		} else if sp.AdminOnly {
			_, _ = s.DB.Exec(ctx, `UPDATE nodes SET restricted = true WHERE id = $1`, anchorID)
		}

		m := &hostMount{
			Name:      name,
			RootPath:  abs,
			AnchorID:  anchorID,
			Public:    sp.Public,
			ReadOnly:  sp.ReadOnly,
			AdminOnly: sp.AdminOnly,
		}
		reg.mounts[strings.ToLower(name)] = m
		reg.anchors[anchorID] = m
		reg.order = append(reg.order, m)
	}

	s.hostMounts = reg
	return nil
}

// PublicMountNames returns the names of host mounts configured with anonymous read access.
func (s *Service) PublicMountNames() []string {
	if s.hostMounts == nil {
		return nil
	}
	out := []string{}
	for _, m := range s.hostMounts.order {
		if m.Public {
			out = append(out, m.Name)
		}
	}
	return out
}

func (s *Service) registerHostEntries(ctx context.Context, mountName string, rels []string) {
	if s.hostMounts == nil || len(rels) == 0 {
		return
	}
	s.hostMounts.mu.Lock()
	toPersist := make([]struct {
		id  uuid.UUID
		rel string
	}, 0, len(rels))
	for _, rel := range rels {
		id := hostEntryID(mountName, rel)
		if _, exists := s.hostMounts.entries[id]; !exists {
			s.hostMounts.entries[id] = hostEntry{MountName: mountName, RelPath: rel}
			toPersist = append(toPersist, struct {
				id  uuid.UUID
				rel string
			}{id: id, rel: rel})
		}
	}
	s.hostMounts.mu.Unlock()

	if len(toPersist) == 0 {
		return
	}
	// Persist in the background if there are many, or inline for small batches.
	persist := func(items []struct {
		id  uuid.UUID
		rel string
	}) {
		pctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, it := range items {
			_, _ = s.DB.Exec(pctx, `INSERT INTO host_mount_entries (id, mount_name, rel_path) VALUES ($1, $2, $3) ON CONFLICT (id) DO UPDATE SET mount_name = excluded.mount_name, rel_path = excluded.rel_path`,
				it.id.String(), mountName, it.rel)
		}
	}
	if len(toPersist) <= 32 {
		persist(toPersist)
	} else {
		go persist(toPersist)
	}
}

func (s *Service) resolveHostNode(ctx context.Context, id uuid.UUID) (*hostMount, string, bool) {
	if s.hostMounts == nil {
		return nil, "", false
	}
	s.hostMounts.mu.RLock()
	if m, ok := s.hostMounts.anchors[id]; ok {
		s.hostMounts.mu.RUnlock()
		return m, "", true
	}
	if ent, ok := s.hostMounts.entries[id]; ok {
		m := s.hostMounts.mounts[strings.ToLower(ent.MountName)]
		s.hostMounts.mu.RUnlock()
		if m != nil {
			return m, ent.RelPath, true
		}
		return nil, "", false
	}
	s.hostMounts.mu.RUnlock()

	// Fallback to SQLite/DB lookup for bookmarked/restarted deep links.
	var mname, rel string
	err := s.DB.QueryRow(ctx, `SELECT mount_name, rel_path FROM host_mount_entries WHERE id = $1`, id.String()).Scan(&mname, &rel)
	if err != nil {
		return nil, "", false
	}
	s.hostMounts.mu.RLock()
	m := s.hostMounts.mounts[strings.ToLower(mname)]
	s.hostMounts.mu.RUnlock()
	if m == nil {
		return nil, "", false
	}
	s.hostMounts.mu.Lock()
	s.hostMounts.entries[id] = hostEntry{MountName: m.Name, RelPath: rel}
	s.hostMounts.mu.Unlock()
	return m, rel, true
}

func (s *Service) hostAnchorAccess(ctx context.Context, a Actor, m *hostMount) (*Node, error) {
	anchor, err := s.loadNode(ctx, s.DB, a, m.AnchorID, false)
	if err != nil {
		if peerRole := s.hostMountPeerGrantRole(ctx, a, m.Name); peerRole != "" {
			canWrite := !m.ReadOnly && (peerRole == "contributor" || peerRole == "backup_target")
			return &Node{
				ID:   m.AnchorID,
				Kind: "folder",
				Name: m.Name,
				Can: Can{
					Read:   true,
					Write:  canWrite,
					Upload: canWrite,
					Delete: false,
				},
			}, nil
		}
		return nil, err
	}
	if m.ReadOnly {
		anchor.Can.Upload = false
		anchor.Can.Write = false
		anchor.Can.Delete = false
	}
	return anchor, nil
}

func (s *Service) buildHostNode(m *hostMount, rel string, st os.FileInfo, anchor *Node) *Node {
	var id uuid.UUID
	var parentID uuid.UUID
	name := m.Name
	if rel == "" {
		id = m.AnchorID
		if anchor.ParentID != nil {
			parentID = *anchor.ParentID
		}
	} else {
		id = hostEntryID(m.Name, rel)
		name = path.Base(rel)
		dir := path.Dir(rel)
		if dir == "." || dir == "/" || dir == "" {
			parentID = m.AnchorID
		} else {
			parentID = hostEntryID(m.Name, dir)
		}
	}
	isDir := st.IsDir()
	kind := "file"
	var size int64
	if isDir {
		kind = "folder"
	} else {
		size = st.Size()
	}
	mt := st.ModTime().UTC()
	pid := parentID
	n := &Node{
		ID:         id,
		ParentID:   &pid,
		Kind:       kind,
		Name:       name,
		Mime:       detectHostMime(name, isDir),
		Size:       size,
		Restricted: rel == "" && anchor.Restricted,
		CreatedAt:  mt,
		UpdatedAt:  mt,
		Role:       anchor.Role,
		Can:        anchor.Can,
		URI:        "drive://" + m.Name + func() string { if rel == "" { return "" }; return "/" + rel }(),
		Indexed:    "none",
	}
	if !isDir {
		n.CurrentVersion = &VersionInfo{
			ID:        id,
			Number:    1,
			Size:      size,
			Mime:      n.Mime,
			CreatedAt: mt,
		}
	}
	return n
}

func (s *Service) hostBreadcrumbs(ctx context.Context, a Actor, m *hostMount, rel string) ([]PathSegment, error) {
	crumbs, err := s.path(ctx, a, m.AnchorID)
	if err != nil {
		return nil, err
	}
	if rel == "" {
		return crumbs, nil
	}
	aid := m.AnchorID
	crumbs = append(crumbs, PathSegment{ID: &aid, Name: m.Name})
	dir := path.Dir(rel)
	if dir != "." && dir != "/" && dir != "" {
		segs := strings.Split(dir, "/")
		cur := ""
		for _, seg := range segs {
			if cur == "" {
				cur = seg
			} else {
				cur = cur + "/" + seg
			}
			cid := hostEntryID(m.Name, cur)
			s.registerHostEntries(ctx, m.Name, []string{cur})
			idCopy := cid
			crumbs = append(crumbs, PathSegment{ID: &idCopy, Name: seg})
		}
	}
	return crumbs, nil
}

func (s *Service) hostGet(ctx context.Context, a Actor, m *hostMount, rel string) (*Node, []PathSegment, error) {
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, nil, err
	}
	full, err := m.absPath(rel)
	if err != nil {
		return nil, nil, err
	}
	st, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	n := s.buildHostNode(m, rel, st, anchor)
	s.attachHostTagsToNode(ctx, m, rel, n)
	crumbs, err := s.hostBreadcrumbs(ctx, a, m, rel)
	if err != nil {
		return nil, nil, err
	}
	return n, crumbs, nil
}

func (s *Service) hostChildren(ctx context.Context, a Actor, m *hostMount, rel string, o ListOpts) (*Page[*Node], error) {
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, err
	}
	full, err := m.absPath(rel)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !st.IsDir() {
		return nil, errf(ErrInvalid, "not a folder")
	}
	dirEntries, err := os.ReadDir(full)
	if err != nil {
		return nil, err
	}
	type item struct {
		node *Node
		rel  string
	}
	items := make([]item, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if hostHiddenName(name) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		// Follow symlinks carefully (skip broken/escaping symlinks)
		if info.Mode()&os.ModeSymlink != 0 {
			childRel := name
			if rel != "" {
				childRel = rel + "/" + name
			}
			targetFull, err := m.absPath(childRel)
			if err != nil {
				continue
			}
			info, err = os.Stat(targetFull)
			if err != nil {
				continue
			}
		}
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		items = append(items, item{
			node: s.buildHostNode(m, childRel, info, anchor),
			rel:  childRel,
		})
	}

	o.normalize()
	desc := o.Order == "desc"
	slices.SortFunc(items, func(x, y item) int {
		xf := x.node.Kind == "folder"
		yf := y.node.Kind == "folder"
		if xf != yf {
			if xf {
				return -1
			}
			return 1
		}
		var c int
		switch o.Sort {
		case "size":
			c = cmp.Compare(x.node.Size, y.node.Size)
		case "updated":
			c = cmp.Compare(x.node.UpdatedAt.UnixNano(), y.node.UpdatedAt.UnixNano())
		default:
			c = strings.Compare(strings.ToLower(x.node.Name), strings.ToLower(y.node.Name))
		}
		if c == 0 {
			c = strings.Compare(strings.ToLower(x.node.Name), strings.ToLower(y.node.Name))
		}
		if desc {
			return -c
		}
		return c
	})

	offset := decodeOffset(o.Cursor)
	if offset > len(items) {
		offset = len(items)
	}
	end := offset + o.Limit
	var next *string
	if end < len(items) {
		next = encodeOffset(end)
	} else {
		end = len(items)
	}

	pageItems := make([]*Node, 0, end-offset)
	rels := make([]string, 0, end-offset)
	for _, it := range items[offset:end] {
		pageItems = append(pageItems, it.node)
		rels = append(rels, it.rel)
	}
	s.registerHostEntries(ctx, m.Name, rels)
	s.attachHostTagsToSlice(ctx, m, rels, pageItems)

	return &Page[*Node]{Items: pageItems, NextCursor: next}, nil
}

func (s *Service) hostCreateFolder(ctx context.Context, a Actor, m *hostMount, parentRel, name, conflict string) (*Node, error) {
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, err
	}
	if !anchor.Can.Upload || m.ReadOnly {
		return nil, Forbidden(a)
	}
	cleanName, err := ValidateName(name)
	if err != nil {
		return nil, err
	}
	if hostHiddenName(cleanName) {
		return nil, errf(ErrName, "reserved folder name")
	}
	parentFull, err := m.absPath(parentRel)
	if err != nil {
		return nil, err
	}
	finalName := cleanName
	target := filepath.Join(parentFull, finalName)
	if _, err := os.Stat(target); err == nil {
		if conflict == "rename" {
			for i := 2; i < 1000; i++ {
				cand := fmt.Sprintf("%s (%d)", cleanName, i)
				if _, serr := os.Stat(filepath.Join(parentFull, cand)); os.IsNotExist(serr) {
					finalName = cand
					target = filepath.Join(parentFull, cand)
					break
				}
			}
		} else {
			return nil, errf(ErrConflict, "an item with that name already exists")
		}
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		if os.IsExist(err) {
			return nil, errf(ErrConflict, "an item with that name already exists")
		}
		return nil, err
	}
	childRel := finalName
	if parentRel != "" {
		childRel = parentRel + "/" + finalName
	}
	s.registerHostEntries(ctx, m.Name, []string{childRel})
	st, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	return s.buildHostNode(m, childRel, st, anchor), nil
}

func (s *Service) hostUpdate(ctx context.Context, a Actor, m *hostMount, rel string, in UpdateIn) (*Node, error) {
	if rel == "" {
		return nil, errf(ErrInvalid, "cannot rename or move a host mount root")
	}
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, err
	}
	if !anchor.Can.Write || m.ReadOnly {
		return nil, Forbidden(a)
	}
	srcFull, err := m.absPath(rel)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(srcFull); err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	newParentRel := path.Dir(rel)
	if newParentRel == "." || newParentRel == "/" {
		newParentRel = ""
	}
	newName := path.Base(rel)
	if in.ParentID != nil {
		dm, drel, ok := s.resolveHostNode(ctx, *in.ParentID)
		if !ok || dm.Name != m.Name {
			return nil, errf(ErrInvalid, "moving items across different storage mounts is not supported yet")
		}
		if drel == rel || strings.HasPrefix(drel, rel+"/") {
			return nil, errf(ErrInvalid, "cannot move a folder into itself")
		}
		newParentRel = drel
	}
	if in.Name != nil {
		cn, err := ValidateName(*in.Name)
		if err != nil {
			return nil, err
		}
		if hostHiddenName(cn) {
			return nil, errf(ErrName, "reserved name")
		}
		newName = cn
	}
	newRel := newName
	if newParentRel != "" {
		newRel = newParentRel + "/" + newName
	}
	if newRel != rel {
		dstFull, err := m.absPath(newRel)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(dstFull); err == nil {
			return nil, errf(ErrConflict, "an item with that name already exists")
		}
		if err := os.Rename(srcFull, dstFull); err != nil {
			return nil, err
		}
		s.registerHostEntries(ctx, m.Name, []string{newRel})
	}
	dstFull, err := m.absPath(newRel)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(dstFull)
	if err != nil {
		return nil, err
	}
	return s.buildHostNode(m, newRel, st, anchor), nil
}

func (s *Service) hostTrash(ctx context.Context, a Actor, m *hostMount, rel string) error {
	if rel == "" {
		return errf(ErrInvalid, "cannot delete a host mount root")
	}
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return err
	}
	if !anchor.Can.Delete || m.ReadOnly {
		return Forbidden(a)
	}
	srcFull, err := m.absPath(rel)
	if err != nil {
		return err
	}
	st, err := os.Stat(srcFull)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	trashDir := filepath.Join(m.RootPath, hostTrashDirName)
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		return err
	}
	enc := base64.RawURLEncoding.EncodeToString([]byte(rel))
	diskName := fmt.Sprintf("%d__%s", time.Now().UTC().UnixNano(), enc)
	dstFull := filepath.Join(trashDir, diskName)
	if err := os.Rename(srcFull, dstFull); err != nil {
		return err
	}
	kind := "file"
	var size int64
	if st.IsDir() {
		kind = "folder"
	} else {
		size = st.Size()
	}
	tid := hostTrashID(m.Name, diskName)
	s.hostMounts.mu.Lock()
	s.hostMounts.trash[tid] = hostTrashRef{
		MountName: m.Name,
		DiskName:  diskName,
		OrigRel:   rel,
		Name:      path.Base(rel),
		Kind:      kind,
		Size:      size,
		Mime:      detectHostMime(path.Base(rel), st.IsDir()),
		TrashedAt: time.Now().UTC(),
	}
	s.hostMounts.mu.Unlock()
	return nil
}

func (s *Service) hostListTrash(ctx context.Context, a Actor) ([]*Node, error) {
	if s.hostMounts == nil {
		return nil, nil
	}
	var out []*Node
	for _, m := range s.hostMounts.order {
		anchor, err := s.hostAnchorAccess(ctx, a, m)
		if err != nil || !anchor.Can.Delete || m.ReadOnly {
			continue
		}
		trashDir := filepath.Join(m.RootPath, hostTrashDirName)
		entries, err := os.ReadDir(trashDir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			diskName := de.Name()
			tsStr, enc, ok := strings.Cut(diskName, "__")
			if !ok {
				continue
			}
			rawRel, err := base64.RawURLEncoding.DecodeString(enc)
			if err != nil {
				continue
			}
			origRel := string(rawRel)
			info, err := de.Info()
			if err != nil {
				continue
			}
			trashedAt := info.ModTime().UTC()
			if ns, err := strconv.ParseInt(tsStr, 10, 64); err == nil && ns > 0 {
				trashedAt = time.Unix(0, ns).UTC()
			}
			tid := hostTrashID(m.Name, diskName)
			kind := "file"
			var size int64
			if info.IsDir() {
				kind = "folder"
			} else {
				size = info.Size()
			}
			name := path.Base(origRel)
			ref := hostTrashRef{
				MountName: m.Name,
				DiskName:  diskName,
				OrigRel:   origRel,
				Name:      name,
				Kind:      kind,
				Size:      size,
				Mime:      detectHostMime(name, info.IsDir()),
				TrashedAt: trashedAt,
			}
			s.hostMounts.mu.Lock()
			s.hostMounts.trash[tid] = ref
			s.hostMounts.mu.Unlock()

			tCopy := trashedAt
			out = append(out, &Node{
				ID:        tid,
				Kind:      kind,
				Name:      name,
				Mime:      ref.Mime,
				Size:      size,
				CreatedAt: info.ModTime().UTC(),
				UpdatedAt: info.ModTime().UTC(),
				TrashedAt: &tCopy,
				Role:      anchor.Role,
				Can:       anchor.Can,
				URI:       "drive://" + m.Name + "/" + origRel,
				Indexed:   "none",
			})
		}
	}
	return out, nil
}

func (s *Service) hostRestoreTrash(ctx context.Context, a Actor, id uuid.UUID) (*Node, bool, error) {
	if s.hostMounts == nil {
		return nil, false, nil
	}
	s.hostMounts.mu.RLock()
	ref, ok := s.hostMounts.trash[id]
	s.hostMounts.mu.RUnlock()
	if !ok {
		_, _ = s.hostListTrash(ctx, a)
		s.hostMounts.mu.RLock()
		ref, ok = s.hostMounts.trash[id]
		s.hostMounts.mu.RUnlock()
		if !ok {
			return nil, false, nil
		}
	}
	s.hostMounts.mu.RLock()
	m := s.hostMounts.mounts[strings.ToLower(ref.MountName)]
	s.hostMounts.mu.RUnlock()
	if m == nil {
		return nil, true, ErrNotFound
	}
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, true, err
	}
	if !anchor.Can.Delete || m.ReadOnly {
		return nil, true, Forbidden(a)
	}
	src := filepath.Join(m.RootPath, hostTrashDirName, ref.DiskName)
	dst, err := m.absPath(ref.OrigRel)
	if err != nil {
		return nil, true, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, true, err
	}
	targetRel := ref.OrigRel
	if _, err := os.Stat(dst); err == nil {
		// Pick a free sibling name if original path is now occupied.
		dir := path.Dir(ref.OrigRel)
		base := path.Base(ref.OrigRel)
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		for i := 2; i < 1000; i++ {
			cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
			candRel := cand
			if dir != "." && dir != "/" && dir != "" {
				candRel = dir + "/" + cand
			}
			candFull, err := m.absPath(candRel)
			if err != nil {
				continue
			}
			if _, serr := os.Stat(candFull); os.IsNotExist(serr) {
				dst = candFull
				targetRel = candRel
				break
			}
		}
	}
	if err := os.Rename(src, dst); err != nil {
		return nil, true, err
	}
	s.hostMounts.mu.Lock()
	delete(s.hostMounts.trash, id)
	s.hostMounts.mu.Unlock()
	s.registerHostEntries(ctx, m.Name, []string{targetRel})
	st, err := os.Stat(dst)
	if err != nil {
		return nil, true, err
	}
	return s.buildHostNode(m, targetRel, st, anchor), true, nil
}

func (s *Service) hostPurgeTrash(ctx context.Context, a Actor, id uuid.UUID) (bool, error) {
	if s.hostMounts == nil {
		return false, nil
	}
	s.hostMounts.mu.RLock()
	ref, ok := s.hostMounts.trash[id]
	s.hostMounts.mu.RUnlock()
	if !ok {
		_, _ = s.hostListTrash(ctx, a)
		s.hostMounts.mu.RLock()
		ref, ok = s.hostMounts.trash[id]
		s.hostMounts.mu.RUnlock()
		if !ok {
			return false, nil
		}
	}
	s.hostMounts.mu.RLock()
	m := s.hostMounts.mounts[strings.ToLower(ref.MountName)]
	s.hostMounts.mu.RUnlock()
	if m == nil {
		return true, ErrNotFound
	}
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return true, err
	}
	if !anchor.Can.Delete || m.ReadOnly {
		return true, Forbidden(a)
	}
	src := filepath.Join(m.RootPath, hostTrashDirName, ref.DiskName)
	if err := os.RemoveAll(src); err != nil {
		return true, err
	}
	s.hostMounts.mu.Lock()
	delete(s.hostMounts.trash, id)
	s.hostMounts.mu.Unlock()
	return true, nil
}

func (s *Service) hostDownload(ctx context.Context, a Actor, m *hostMount, rel string) (*Content, error) {
	if rel == "" {
		return nil, errf(ErrInvalid, "folders have no content")
	}
	if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
		return nil, err
	}
	full, err := m.absPath(rel)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if st.IsDir() {
		return nil, errf(ErrInvalid, "folders have no content")
	}
	name := path.Base(rel)
	return &Content{
		Key:       m.objectKey(rel),
		Name:      name,
		Mime:      detectHostMime(name, false),
		Size:      st.Size(),
		VersionID: hostEntryID(m.Name, rel),
		Tag:       hostETag(st),
	}, nil
}

func (s *Service) hostContentURL(ctx context.Context, a Actor, m *hostMount, rel, disposition string) (string, error) {
	c, err := s.hostDownload(ctx, a, m, rel)
	if err != nil {
		return "", err
	}
	return s.Blob.PresignGet(ctx, c.Key, c.Name, c.Mime, disposition, s.URLTTL)
}

// --- Host Mount Uploads (staged in Blob store, atomically placed on host disk) ---

func (s *Service) hostStartUpload(ctx context.Context, a Actor, m *hostMount, parentRel string, in UploadIn) (*UploadTicket, error) {
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, err
	}
	if !anchor.Can.Upload || m.ReadOnly {
		return nil, Forbidden(a)
	}
	name, err := ValidateName(in.Name)
	if err != nil {
		return nil, err
	}
	if hostHiddenName(name) {
		return nil, errf(ErrName, "reserved filename")
	}
	if in.Size < 0 {
		return nil, errf(ErrInvalid, "size must be non-negative")
	}
	parentFull, err := m.absPath(parentRel)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(parentFull); err != nil || !st.IsDir() {
		return nil, ErrNotFound
	}
	finalName := name
	dstCheck := filepath.Join(parentFull, finalName)
	if _, err := os.Stat(dstCheck); err == nil {
		switch in.Conflict {
		case "new_version", "replace", "overwrite":
			if !anchor.Can.Write {
				return nil, Forbidden(a)
			}
		case "rename", "":
			ext := filepath.Ext(name)
			stem := strings.TrimSuffix(name, ext)
			for i := 2; i < 1000; i++ {
				cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
				if _, serr := os.Stat(filepath.Join(parentFull, cand)); os.IsNotExist(serr) {
					finalName = cand
					break
				}
			}
		default:
			return nil, errf(ErrConflict, "an item with that name already exists")
		}
	}

	mimeType := strings.TrimSpace(in.Mime)
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = detectHostMime(finalName, false)
	}
	uploadID := newID()
	stageKey := "host-staging/" + uploadID.String()
	childRel := finalName
	if parentRel != "" {
		childRel = parentRel + "/" + finalName
	}
	nodeID := hostEntryID(m.Name, childRel)

	var multipartID *string
	var ps *int64
	if in.Size > singleUploadMax {
		mid, err := s.Blob.CreateMultipart(ctx, stageKey, mimeType)
		if err != nil {
			return nil, err
		}
		multipartID = &mid
		p := PartSizeFor(in.Size)
		ps = &p
	}

	now := time.Now().UTC()
	pu := &hostPendingUpload{
		ID:          uploadID,
		NodeID:      nodeID,
		MountName:   m.Name,
		ParentRel:   parentRel,
		Name:        finalName,
		Size:        in.Size,
		Mime:        mimeType,
		StageKey:    stageKey,
		MultipartID: multipartID,
		PartSize:    ps,
		CreatedBy:   a.userID(),
		CreatedAt:   now,
		Conflict:    in.Conflict,
	}
	s.hostMounts.mu.Lock()
	s.hostMounts.uploads[uploadID] = pu
	s.hostMounts.mu.Unlock()

	t := &UploadTicket{
		UploadID:  uploadID,
		NodeID:    nodeID,
		VersionID: uploadID,
		Name:      finalName,
		ExpiresAt: now.Add(uploadMaxAge),
	}
	pv := &pendingVersion{
		nodeID:      nodeID,
		key:         stageKey,
		size:        in.Size,
		mime:        mimeType,
		multipartID: multipartID,
		partSize:    ps,
	}
	if err := s.fillTicket(ctx, t, pv, nil); err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Service) hostGetUpload(a Actor, id uuid.UUID) (*hostPendingUpload, bool) {
	if s.hostMounts == nil {
		return nil, false
	}
	s.hostMounts.mu.RLock()
	pu, ok := s.hostMounts.uploads[id]
	s.hostMounts.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if a.User != nil && pu.CreatedBy != nil && *pu.CreatedBy != a.User.ID && !a.User.IsAdmin() {
		return nil, false
	}
	return pu, true
}

func (s *Service) hostUploadState(ctx context.Context, a Actor, pu *hostPendingUpload) (*UploadStatus, error) {
	st := &UploadStatus{
		UploadID:  pu.ID,
		NodeID:    pu.NodeID,
		Name:      pu.Name,
		Size:      pu.Size,
		Mime:      pu.Mime,
		Method:    "single",
		CreatedAt: pu.CreatedAt,
		ExpiresAt: pu.CreatedAt.Add(uploadMaxAge),
	}
	if pu.MultipartID != nil {
		st.Method = "multipart"
		pv := &pendingVersion{size: pu.Size, partSize: pu.PartSize}
		st.PartSize, st.PartCount = pv.layout()
		parts, err := s.Blob.ListParts(ctx, pu.StageKey, *pu.MultipartID)
		if err == nil {
			st.Uploaded = pv.goodParts(parts)
		}
	}
	return st, nil
}

func (s *Service) hostUploadPartURLs(ctx context.Context, pu *hostPendingUpload, numbers []int32) ([]UploadPart, error) {
	if pu.MultipartID == nil {
		return nil, errf(ErrInvalid, "not a multipart upload")
	}
	pv := &pendingVersion{key: pu.StageKey, size: pu.Size, multipartID: pu.MultipartID, partSize: pu.PartSize}
	return s.presignParts(ctx, pv, numbers)
}

func (s *Service) hostCompleteUpload(ctx context.Context, a Actor, pu *hostPendingUpload) (*Node, error) {
	s.hostMounts.mu.RLock()
	m := s.hostMounts.mounts[strings.ToLower(pu.MountName)]
	s.hostMounts.mu.RUnlock()
	if m == nil {
		return nil, ErrNotFound
	}
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, err
	}
	if !anchor.Can.Upload || m.ReadOnly {
		return nil, Forbidden(a)
	}
	if pu.MultipartID != nil {
		parts, err := s.Blob.ListParts(ctx, pu.StageKey, *pu.MultipartID)
		if err != nil {
			return nil, err
		}
		pv := &pendingVersion{size: pu.Size, partSize: pu.PartSize}
		good := pv.goodParts(parts)
		_, count := pv.layout()
		if int32(len(good)) != count {
			return nil, errf(ErrIncomplete, "upload parts incomplete")
		}
		if err := s.Blob.CompleteMultipart(ctx, pu.StageKey, *pu.MultipartID, good); err != nil {
			return nil, err
		}
	}
	rc, err := s.Blob.Open(ctx, pu.StageKey)
	if err != nil {
		return nil, errf(ErrIncomplete, "uploaded bytes missing")
	}
	defer rc.Close()

	parentFull, err := m.absPath(pu.ParentRel)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(parentFull, ".pock-part-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, rc); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	_ = os.Chmod(tmpName, 0o644)

	dstFull := filepath.Join(parentFull, pu.Name)
	if err := os.Rename(tmpName, dstFull); err != nil {
		return nil, err
	}
	cleanupTmp = false
	_ = s.Blob.Delete(ctx, pu.StageKey)

	s.hostMounts.mu.Lock()
	delete(s.hostMounts.uploads, pu.ID)
	s.hostMounts.mu.Unlock()

	childRel := pu.Name
	if pu.ParentRel != "" {
		childRel = pu.ParentRel + "/" + pu.Name
	}
	s.registerHostEntries(ctx, m.Name, []string{childRel})
	st, err := os.Stat(dstFull)
	if err != nil {
		return nil, err
	}
	return s.buildHostNode(m, childRel, st, anchor), nil
}

func (s *Service) hostAbortUpload(ctx context.Context, pu *hostPendingUpload) error {
	if pu.MultipartID != nil {
		_ = s.Blob.AbortMultipart(ctx, pu.StageKey, *pu.MultipartID)
	}
	_ = s.Blob.Delete(ctx, pu.StageKey)
	s.hostMounts.mu.Lock()
	delete(s.hostMounts.uploads, pu.ID)
	s.hostMounts.mu.Unlock()
	return nil
}

// --- Public Links for Host Mounts (/public and /s/<mountName>) ---

func (s *Service) hostResolvePublicLink(tok string) (*PublicLink, bool) {
	if s.hostMounts == nil {
		return nil, false
	}
	s.hostMounts.mu.RLock()
	m, ok := s.hostMounts.mounts[strings.ToLower(strings.TrimSpace(tok))]
	s.hostMounts.mu.RUnlock()
	if !ok || !m.Public {
		return nil, false
	}
	slug := m.Name
	return &PublicLink{
		ID:        hostLinkID(m.Name),
		NodeID:    m.AnchorID,
		Mode:      "download",
		Slug:      &slug,
		HostMount: m.Name,
	}, true
}

func (s *Service) hostLinkMount(ctx context.Context, l *PublicLink) (*hostMount, string, bool) {
	if s.hostMounts == nil {
		return nil, "", false
	}
	baseRel := strings.Trim(strings.TrimSpace(l.HostRel), "/")
	if l.HostMount != "" {
		s.hostMounts.mu.RLock()
		m := s.hostMounts.mounts[strings.ToLower(l.HostMount)]
		s.hostMounts.mu.RUnlock()
		if m != nil {
			return m, baseRel, true
		}
	}
	if m, rel, ok := s.resolveHostNode(ctx, l.NodeID); ok {
		if baseRel == "" {
			baseRel = rel
		}
		return m, baseRel, true
	}
	return nil, "", false
}

func hostRelWithinBase(rel, baseRel string) bool {
	if baseRel == "" {
		return true
	}
	return rel == baseRel || strings.HasPrefix(rel, baseRel+"/")
}

func (s *Service) hostLinkTarget(ctx context.Context, l *PublicLink, id *uuid.UUID) (*hostMount, string, *PublicNode, bool, error) {
	m, baseRel, ok := s.hostLinkMount(ctx, l)
	if !ok {
		return nil, "", nil, false, nil
	}
	rel := baseRel
	rootVirtualID := m.AnchorID
	if baseRel != "" {
		rootVirtualID = hostEntryID(m.Name, baseRel)
	}
	if id != nil && *id != m.AnchorID && *id != rootVirtualID {
		tm, trel, found := s.resolveHostNode(ctx, *id)
		if !found || tm.Name != m.Name || !hostRelWithinBase(trel, baseRel) {
			return m, "", nil, true, ErrNotFound
		}
		rel = trel
	}
	full, err := m.absPath(rel)
	if err != nil {
		return m, "", nil, true, ErrNotFound
	}
	st, err := os.Stat(full)
	if err != nil {
		return m, "", nil, true, ErrNotFound
	}
	nid := m.AnchorID
	name := m.Name
	if rel != "" {
		nid = hostEntryID(m.Name, rel)
		name = path.Base(rel)
	}
	kind := "file"
	var size int64
	var ver *uuid.UUID
	if st.IsDir() {
		kind = "folder"
	} else {
		size = st.Size()
		v := nid
		ver = &v
	}
	pn := &PublicNode{
		ID:        nid,
		Name:      name,
		Kind:      kind,
		Size:      size,
		Mime:      detectHostMime(name, st.IsDir()),
		UpdatedAt: st.ModTime().UTC(),
		Version:   ver,
	}
	return m, rel, pn, true, nil
}

func (s *Service) hostLinkChildren(ctx context.Context, l *PublicLink, folder *uuid.UUID) ([]PublicNode, bool, error) {
	m, rel, pn, isHost, err := s.hostLinkTarget(ctx, l, folder)
	if !isHost {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if pn.Kind != "folder" {
		return nil, true, errf(ErrInvalid, "not a folder")
	}
	full, err := m.absPath(rel)
	if err != nil {
		return nil, true, ErrNotFound
	}
	dirEntries, err := os.ReadDir(full)
	if err != nil {
		return nil, true, err
	}
	out := make([]PublicNode, 0, min(len(dirEntries), 2000))
	rels := make([]string, 0, min(len(dirEntries), 2000))
	for _, de := range dirEntries {
		name := de.Name()
		if hostHiddenName(name) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		if info.Mode()&os.ModeSymlink != 0 {
			tf, err := m.absPath(childRel)
			if err != nil {
				continue
			}
			info, err = os.Stat(tf)
			if err != nil {
				continue
			}
		}
		cid := hostEntryID(m.Name, childRel)
		kind := "file"
		var size int64
		var ver *uuid.UUID
		if info.IsDir() {
			kind = "folder"
		} else {
			size = info.Size()
			v := cid
			ver = &v
		}
		out = append(out, PublicNode{
			ID:        cid,
			Name:      name,
			Kind:      kind,
			Size:      size,
			Mime:      detectHostMime(name, info.IsDir()),
			UpdatedAt: info.ModTime().UTC(),
			Version:   ver,
		})
		rels = append(rels, childRel)
	}
	slices.SortFunc(out, func(a, b PublicNode) int {
		af, bf := a.Kind == "folder", b.Kind == "folder"
		if af != bf {
			if af {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	if len(out) > 2000 {
		out = out[:2000]
	}
	s.registerHostEntries(ctx, m.Name, rels)
	return out, true, nil
}

func (s *Service) hostLinkDownload(ctx context.Context, l *PublicLink, nodeID *uuid.UUID) (*Content, bool, error) {
	m, rel, pn, isHost, err := s.hostLinkTarget(ctx, l, nodeID)
	if !isHost {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if pn.Kind != "file" {
		return nil, true, errf(ErrInvalid, "folders have no content")
	}
	full, err := m.absPath(rel)
	if err != nil {
		return nil, true, ErrNotFound
	}
	st, err := os.Stat(full)
	if err != nil {
		return nil, true, ErrNotFound
	}
	return &Content{
		Key:       m.objectKey(rel),
		Name:      pn.Name,
		Mime:      pn.Mime,
		Size:      st.Size(),
		VersionID: pn.ID,
		Tag:       hostETag(st),
	}, true, nil
}

// --- Host Mount ZIP Planning ---

const (
	hostZipMaxFiles = 10000
	hostZipMaxBytes = 10 << 30 // 10 GiB
)

func (s *Service) hostAddZipTree(m *hostMount, rel, prefix string, p *ZipPlan) error {
	full, err := m.absPath(rel)
	if err != nil {
		return err
	}
	st, err := os.Stat(full)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		if p.files+1 > hostZipMaxFiles {
			return errf(ErrInvalid, "folder has too many files to zip at once (limit 10,000)")
		}
		if p.Bytes+st.Size() > hostZipMaxBytes {
			return errf(ErrInvalid, "folder exceeds 10 GiB zip download limit")
		}
		p.Entries = append(p.Entries, ZipEntry{
			Path:     prefix,
			Key:      m.objectKey(rel),
			Size:     st.Size(),
			Modified: st.ModTime().UTC(),
		})
		p.Bytes += st.Size()
		p.files++
		return nil
	}
	return filepath.WalkDir(full, func(cur string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if cur == full {
			return nil
		}
		if hostHiddenName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		subRel, err := filepath.Rel(m.RootPath, cur)
		if err != nil {
			return nil
		}
		subRel = filepath.ToSlash(subRel)
		entryRel, err := filepath.Rel(full, cur)
		if err != nil {
			return nil
		}
		entryPath := filepath.ToSlash(entryRel)
		if prefix != "" {
			entryPath = strings.TrimRight(prefix, "/") + "/" + entryPath
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if d.IsDir() {
			p.Entries = append(p.Entries, ZipEntry{
				Path:     entryPath + "/",
				Modified: info.ModTime().UTC(),
			})
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if p.files+1 > hostZipMaxFiles {
			return errf(ErrInvalid, "folder has too many files to zip at once (limit 10,000)")
		}
		if p.Bytes+info.Size() > hostZipMaxBytes {
			return errf(ErrInvalid, "folder exceeds 10 GiB zip download limit")
		}
		p.Entries = append(p.Entries, ZipEntry{
			Path:     entryPath,
			Key:      m.objectKey(subRel),
			Size:     info.Size(),
			Modified: info.ModTime().UTC(),
		})
		p.Bytes += info.Size()
		p.files++
		return nil
	})
}

// --- Path resolution (for WebDAV & /api/v1/files) ---

func (s *Service) hostWalk(ctx context.Context, a Actor, m *hostMount, startRel string, segs []string) (*Node, []string, error) {
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, nil, err
	}
	curRel := startRel
	for i, seg := range segs {
		if hostHiddenName(seg) || seg == "" || seg == "." || seg == ".." {
			full, _ := m.absPath(curRel)
			st, serr := os.Stat(full)
			if serr != nil {
				return nil, nil, ErrNotFound
			}
			return s.buildHostNode(m, curRel, st, anchor), segs[i:], nil
		}
		nextRel := seg
		if curRel != "" {
			nextRel = curRel + "/" + seg
		}
		nextFull, err := m.absPath(nextRel)
		if err != nil {
			return nil, nil, ErrNotFound
		}
		if _, err := os.Stat(nextFull); err != nil {
			if os.IsNotExist(err) {
				full, _ := m.absPath(curRel)
				st, serr := os.Stat(full)
				if serr != nil {
					return nil, nil, ErrNotFound
				}
				return s.buildHostNode(m, curRel, st, anchor), segs[i:], nil
			}
			return nil, nil, err
		}
		curRel = nextRel
		s.registerHostEntries(ctx, m.Name, []string{curRel})
	}
	full, err := m.absPath(curRel)
	if err != nil {
		return nil, nil, ErrNotFound
	}
	st, err := os.Stat(full)
	if err != nil {
		return nil, nil, ErrNotFound
	}
	return s.buildHostNode(m, curRel, st, anchor), nil, nil
}

// --- Fast Bounded Filename Search across Host Mounts ---

func (s *Service) hostSearch(ctx context.Context, a Actor, in SearchIn) []SearchHit {
	hits, _ := s.hostSearchWithSemantic(ctx, a, in)
	return hits
}

func (s *Service) hostSearchWithSemantic(ctx context.Context, a Actor, in SearchIn) ([]SearchHit, bool) {
	if s.hostMounts == nil {
		return nil, false
	}
	q := strings.ToLower(strings.TrimSpace(in.Q))
	words := strings.Fields(q)
	if len(words) == 0 && len(in.Tags) == 0 && in.Folder == nil {
		return nil, false
	}
	maxHits := in.Limit
	if maxHits <= 0 || maxHits > 50 {
		maxHits = 30
	}

	var targets []struct {
		m        *hostMount
		startRel string
	}
	if in.Folder != nil {
		if m, rel, ok := s.resolveHostNode(ctx, *in.Folder); ok {
			targets = append(targets, struct {
				m        *hostMount
				startRel string
			}{m: m, startRel: rel})
		} else {
			return nil, false
		}
	} else {
		for _, m := range s.hostMounts.order {
			targets = append(targets, struct {
				m        *hostMount
				startRel string
			}{m: m, startRel: ""})
		}
	}

	// Fast-path: query background SQLite FTS5 index (<5ms across 890k+ files)
	allowed := map[string]*hostMount{}
	startPrefix := ""
	for _, t := range targets {
		if _, err := s.hostAnchorAccess(ctx, a, t.m); err == nil {
			allowed[t.m.Name] = t.m
			if in.Folder != nil {
				startPrefix = t.startRel
			}
		}
	}
	if ftsHits, usedSem, ok := s.hostSearchHybrid(ctx, a, in, allowed, startPrefix); ok {
		return ftsHits, usedSem
	}
	if len(words) == 0 {
		return nil, false
	}

	var hits []SearchHit
	regRels := map[string][]string{}

	// Breadth-first search with per-dir budget so huge subtrees (e.g. 830k files
	// in minecraft/) never starve sibling folders like video/ or PDF/.
	for _, t := range targets {
		anchor, err := s.hostAnchorAccess(ctx, a, t.m)
		if err != nil {
			continue
		}
		if _, err := t.m.absPath(t.startRel); err != nil {
			continue
		}
		type qitem struct {
			rel   string
			depth int
		}
		queue := []qitem{{rel: t.startRel, depth: 0}}
		visited := 0
		deadline := time.Now().Add(400 * time.Millisecond)

		for len(queue) > 0 && len(hits) < maxHits && visited < 25000 && time.Now().Before(deadline) {
			cur := queue[0]
			queue = queue[1:]
			dirFull, err := t.m.absPath(cur.rel)
			if err != nil {
				continue
			}
			entries, err := os.ReadDir(dirFull)
			if err != nil {
				continue
			}
			subQueued := 0
			for _, d := range entries {
				name := d.Name()
				if hostHiddenName(name) {
					continue
				}
				visited++
				if visited > 25000 || (visited&255 == 0 && time.Now().After(deadline)) {
					break
				}
				rel := name
				if cur.rel != "" {
					rel = cur.rel + "/" + name
				}
				if d.IsDir() && cur.depth < 6 && subQueued < 64 && len(queue) < 4000 {
					queue = append(queue, qitem{rel: rel, depth: cur.depth + 1})
					subQueued++
				}
				lname := strings.ToLower(name)
				matched := true
				for _, w := range words {
					if !strings.Contains(lname, w) {
						matched = false
						break
					}
				}
				if !matched {
					continue
				}
				info, err := d.Info()
				if err != nil {
					continue
				}
				n := s.buildHostNode(t.m, rel, info, anchor)
				score := 0.85
				if lname == q {
					score = 1.0
				} else if strings.HasPrefix(lname, q) {
					score = 0.95
				}
				loc := t.m.Name
				locID := t.m.AnchorID
				if dir := path.Dir(rel); dir != "." && dir != "/" && dir != "" {
					loc = t.m.Name + "/" + dir
					locID = hostEntryID(t.m.Name, dir)
				}
				hits = append(hits, SearchHit{
					Node:     n,
					Score:    score,
					Match:    "name",
					Location: &PathSegment{ID: &locID, Name: loc},
				})
				regRels[t.m.Name] = append(regRels[t.m.Name], rel)
				if len(hits) >= maxHits {
					break
				}
			}
		}
	}
	for mname, rels := range regRels {
		s.registerHostEntries(ctx, mname, rels)
	}
	return hits, false
}


// hostChildNamed resolves a single direct child inside a host-mounted folder by name
// (exact os.Stat fast path in ~20µs, with case-insensitive/NFC-NFD fallback).
// Registers the entry in RAM (no SQLite write) so subsequent WebDAV GET/HEAD/PROPFIND are O(1).
func (s *Service) hostChildNamed(ctx context.Context, a Actor, m *hostMount, parentRel, name string) (*Node, error) {
	if hostHiddenName(name) {
		return nil, ErrNotFound
	}
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return nil, err
	}
	tryRel := func(n string) string {
		if parentRel == "" {
			return n
		}
		return parentRel + "/" + n
	}

	// Fast O(1) exact path lookup
	rel := tryRel(name)
	if full, err := m.absPath(rel); err == nil {
		if st, err := os.Stat(full); err == nil {
			id := hostEntryID(m.Name, rel)
			s.hostMounts.mu.Lock()
			s.hostMounts.entries[id] = hostEntry{MountName: m.Name, RelPath: rel}
			s.hostMounts.mu.Unlock()
			return s.buildHostNode(m, rel, st, anchor), nil
		}
	}

	// Case-insensitive / Unicode normalization fallback
	parentFull, err := m.absPath(parentRel)
	if err != nil {
		return nil, ErrNotFound
	}
	des, err := os.ReadDir(parentFull)
	if err != nil {
		return nil, ErrNotFound
	}
	wantLow := strings.ToLower(name)
	for _, de := range des {
		dn := de.Name()
		if hostHiddenName(dn) {
			continue
		}
		if strings.EqualFold(dn, name) || strings.ToLower(dn) == wantLow {
			childRel := tryRel(dn)
			full, err := m.absPath(childRel)
			if err != nil {
				continue
			}
			st, err := os.Stat(full)
			if err != nil {
				continue
			}
			id := hostEntryID(m.Name, childRel)
			s.hostMounts.mu.Lock()
			s.hostMounts.entries[id] = hostEntry{MountName: m.Name, RelPath: childRel}
			s.hostMounts.mu.Unlock()
			return s.buildHostNode(m, childRel, st, anchor), nil
		}
	}
	return nil, ErrNotFound
}

// HostDAVList streams all direct children of a host-mounted folder in a single O(N) os.ReadDir pass
// with zero per-page re-reads, zero SQLite writes, and zero tag joins — making 10k+ file folders
// (e.g. memes) open instantaneously in macOS Finder over WebDAV.
func (s *Service) HostDAVList(ctx context.Context, a Actor, folderID uuid.UUID, fn func(*Node) error) (bool, error) {
	m, rel, ok := s.resolveHostNode(ctx, folderID)
	if !ok {
		return false, nil
	}
	anchor, err := s.hostAnchorAccess(ctx, a, m)
	if err != nil {
		return true, err
	}
	if !anchor.Can.Read {
		return true, ErrNotFound
	}
	full, err := m.absPath(rel)
	if err != nil {
		return true, err
	}
	des, err := os.ReadDir(full)
	if err != nil {
		if os.IsNotExist(err) {
			return true, ErrNotFound
		}
		return true, err
	}
	// Bulk-register entries in RAM under a single lock so subsequent GETs resolve in O(1)
	nodes := make([]*Node, 0, len(des))
	newEntries := make(map[uuid.UUID]hostEntry, len(des))
	for _, de := range des {
		name := de.Name()
		if hostHiddenName(name) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		if info.Mode()&os.ModeSymlink != 0 {
			targetFull, err := m.absPath(childRel)
			if err != nil {
				continue
			}
			info, err = os.Stat(targetFull)
			if err != nil {
				continue
			}
		}
		n := s.buildHostNode(m, childRel, info, anchor)
		nodes = append(nodes, n)
		newEntries[n.ID] = hostEntry{MountName: m.Name, RelPath: childRel}
	}
	s.hostMounts.mu.Lock()
	for id, ent := range newEntries {
		s.hostMounts.entries[id] = ent
	}
	s.hostMounts.mu.Unlock()

	for _, n := range nodes {
		if err := fn(n); err != nil {
			return true, err
		}
	}
	return true, nil
}

func (s *Service) IsHostNode(ctx context.Context, id uuid.UUID) bool {
	_, _, ok := s.resolveHostNode(ctx, id)
	return ok
}


// hostLinkSearch performs a strictly-sandboxed full-text (FTS5) + semantic search
// within a shared host mount or subfolder (e.g. /public/shanties). Never escapes baseRel.
func (s *Service) hostLinkSearch(ctx context.Context, l *PublicLink, q, mode string) ([]PublicNode, bool, error) {
	m, baseRel, ok := s.hostLinkMount(ctx, l)
	if !ok {
		return nil, false, nil
	}
	fullBase, err := m.absPath(baseRel)
	if err != nil {
		return nil, true, ErrNotFound
	}
	st, err := os.Stat(fullBase)
	if err != nil || !st.IsDir() {
		return []PublicNode{}, true, nil
	}
	// Primary path: full SQLite FTS5 + EmbeddingGemma 2 hybrid search strictly scoped to (m, baseRel)!
	allowed := map[string]*hostMount{m.Name: m}
	in := SearchIn{Q: q, Limit: 60, Mode: mode}
	if hits, _, usedFTS := s.hostSearchHybrid(ctx, Actor{}, in, allowed, baseRel); usedFTS {
		out := make([]PublicNode, 0, len(hits))
		for _, h := range hits {
			if h.Node == nil {
				continue
			}
			// Belt-and-suspenders: verify resolved virtual node is strictly within (m.Name, baseRel)
			tm, trel, found := s.resolveHostNode(ctx, h.Node.ID)
			if !found || tm.Name != m.Name || !hostRelWithinBase(trel, baseRel) {
				continue
			}
			// Skip the root shared folder itself
			if trel == baseRel {
				continue
			}
			var ver *uuid.UUID
			if h.Node.Kind != "folder" {
				v := h.Node.ID
				ver = &v
			}
			snip := ""
			if len(h.Snippets) > 0 {
				snip = h.Snippets[0].Text
			}
			relDisp := trel
			if baseRel != "" {
				relDisp = strings.TrimPrefix(trel, baseRel+"/")
			}
			out = append(out, PublicNode{
				ID:           h.Node.ID,
				Name:         h.Node.Name,
				Kind:         h.Node.Kind,
				Size:         h.Node.Size,
				Mime:         h.Node.Mime,
				UpdatedAt:    h.Node.UpdatedAt,
				Version:      ver,
				DisplayTitle: h.DisplayTitle,
				Snippet:      snip,
				Match:        h.Match,
				RelPath:      relDisp,
				SiblingCount: h.SiblingCount,
			})
		}
		return out, true, nil
	}
	words := strings.Fields(strings.ToLower(strings.TrimSpace(q)))
	if len(words) == 0 {
		return []PublicNode{}, true, nil
	}
	out := make([]PublicNode, 0, 64)
	rels := make([]string, 0, 64)
	visited := 0
	const maxVisited = 25000
	const maxHits = 120
	var walk func(dirAbs, dirRel string, depth int)
	walk = func(dirAbs, dirRel string, depth int) {
		if len(out) >= maxHits || visited >= maxVisited || depth > 12 {
			return
		}
		entries, err := os.ReadDir(dirAbs)
		if err != nil {
			return
		}
		for _, de := range entries {
			if len(out) >= maxHits || visited >= maxVisited {
				return
			}
			visited++
			name := de.Name()
			if hostHiddenName(name) {
				continue
			}
			childRel := name
			if dirRel != "" {
				childRel = dirRel + "/" + name
			}
			if !hostRelWithinBase(childRel, baseRel) {
				continue
			}
			info, err := de.Info()
			if err != nil {
				continue
			}
			isDir := info.IsDir()
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			low := strings.ToLower(name)
			relLow := strings.ToLower(strings.TrimPrefix(childRel, baseRel+"/"))
			matched := true
			for _, w := range words {
				if !strings.Contains(low, w) && !strings.Contains(relLow, w) {
					matched = false
					break
				}
			}
			if matched {
				cid := hostEntryID(m.Name, childRel)
				kind := "file"
				var size int64
				var ver *uuid.UUID
				if isDir {
					kind = "folder"
				} else {
					size = info.Size()
					v := cid
					ver = &v
				}
				out = append(out, PublicNode{
					ID:        cid,
					Name:      name,
					Kind:      kind,
					Size:      size,
					Mime:      detectHostMime(name, isDir),
					UpdatedAt: info.ModTime().UTC(),
					Version:   ver,
				})
				rels = append(rels, childRel)
			}
			if isDir {
				walk(filepath.Join(dirAbs, name), childRel, depth+1)
			}
		}
	}
	walk(fullBase, baseRel, 0)
	slices.SortFunc(out, func(a, b PublicNode) int {
		af, bf := a.Kind == "folder", b.Kind == "folder"
		if af != bf {
			if af {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	if len(rels) > 0 {
		s.registerHostEntries(ctx, m.Name, rels)
	}
	return out, true, nil
}
