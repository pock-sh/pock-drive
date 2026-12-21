package core

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"mime"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const hostFTSMaxContentBytes = 64 * 1024

var (
	hostEmbedUnhealthyUntil atomic.Int64 // unix nanos until which interactive embed queries fail-fast
	hostSearchActiveCount   atomic.Int32 // >0 while interactive search is active so background indexing yields
)

func shouldSkipHostDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "@eaDir", "__pycache__", "venv", ".venv", "target":
		return true
	}
	return false
}


type hostEmbMemItem struct {
	mount        string
	rel          string
	name         string
	kind         string
	size         int64
	mtime        int64
	mime         string
	content      string
	displayTitle string
	vec          []float32
}

var hostEmbCacheMu sync.RWMutex
var hostEmbCacheItems []hostEmbMemItem
var hostEmbCacheLoaded bool

func invalidateHostEmbCache() {
	hostEmbCacheMu.Lock()
	hostEmbCacheLoaded = false
	hostEmbCacheItems = nil
	hostEmbCacheMu.Unlock()
}

func (s *Service) getHostEmbCache(ctx context.Context) []hostEmbMemItem {
	hostEmbCacheMu.RLock()
	if hostEmbCacheLoaded {
		items := hostEmbCacheItems
		hostEmbCacheMu.RUnlock()
		return items
	}
	hostEmbCacheMu.RUnlock()

	if s.DB == nil || !s.DB.IsSQLite() {
		return nil
	}
	rows, err := s.DB.Query(ctx, `
		SELECT e.mount, e.rel_path, idx.name, idx.kind, idx.size, idx.mtime_unix, idx.mime, idx.content, e.vec
		FROM host_mount_embeddings e
		JOIN host_mount_index idx ON idx.mount = e.mount AND idx.rel_path = e.rel_path
	`)
	if err != nil {
		return nil
	}
	var items []hostEmbMemItem
	for rows.Next() {
		var it hostEmbMemItem
		var raw []byte
		if rows.Scan(&it.mount, &it.rel, &it.name, &it.kind, &it.size, &it.mtime, &it.mime, &it.content, &raw) == nil {
			v := unpackFloat32s(raw)
			if len(v) == 768 {
				it.vec = v
				it.displayTitle = extractDisplayTitle(it.name, it.rel, it.kind, it.content)
				items = append(items, it)
			}
		}
	}
	rows.Close()

	hostEmbCacheMu.Lock()
	hostEmbCacheItems = items
	hostEmbCacheLoaded = true
	hostEmbCacheMu.Unlock()
	return items
}

var hostQueryVecMu sync.RWMutex
var hostQueryVecCache = map[string][]float32{}

func isHostTextExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown", ".mdx", ".txt", ".json", ".yaml", ".yml", ".toml", ".csv",
		".go", ".rs", ".py", ".ts", ".tsx", ".js", ".jsx", ".html", ".css", ".sql", ".sh", ".xml":
		return true
	}
	return false
}

func readHostTextContent(absPath string, sz int64) string {
	if sz <= 0 || sz > hostFTSMaxContentBytes*4 {
		return ""
	}
	f, err := os.Open(absPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, hostFTSMaxContentBytes)
	n, _ := f.Read(buf)
	if n <= 0 {
		return ""
	}
	b := buf[:n]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}

func packFloat32s(v []float32) []byte {
	out := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(f))
	}
	return out
}

func unpackFloat32s(b []byte) []float32 {
	if len(b)%4 != 0 || len(b) == 0 {
		return nil
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

func dotFloat32(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var sum float64
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}

func (s *Service) ensureHostFTSSchema(ctx context.Context) error {
	if s.DB == nil || !s.DB.IsSQLite() {
		return nil
	}

	hasContent := false
	tableExists := false
	rows, err := s.DB.Query(ctx, `PRAGMA table_info(host_mount_index)`)
	if err == nil {
		for rows.Next() {
			var cid int
			var cname, ctype string
			var notnull, pk int
			var dflt any
			if rows.Scan(&cid, &cname, &ctype, &notnull, &dflt, &pk) == nil {
				tableExists = true
				if cname == "content" {
					hasContent = true
				}
			}
		}
		rows.Close()
	}

	if tableExists && !hasContent {
		for _, drop := range []string{
			`DROP TRIGGER IF EXISTS host_mount_index_ai`,
			`DROP TRIGGER IF EXISTS host_mount_index_ad`,
			`DROP TRIGGER IF EXISTS host_mount_index_au`,
			`DROP TABLE IF EXISTS host_mount_fts`,
			`ALTER TABLE host_mount_index ADD COLUMN content TEXT NOT NULL DEFAULT ''`,
		} {
			_, _ = s.DB.Exec(ctx, drop)
		}
		_, _ = s.DB.Exec(ctx, `UPDATE host_mount_index SET mtime_unix = 0 WHERE kind = 'file'`)
	}

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS host_mount_index (
			rowid INTEGER PRIMARY KEY AUTOINCREMENT,
			mount TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			name TEXT NOT NULL,
			kind TEXT NOT NULL,
			size INTEGER NOT NULL,
			mtime_unix INTEGER NOT NULL,
			mime TEXT NOT NULL,
			content TEXT NOT NULL DEFAULT '',
			UNIQUE(mount, rel_path)
		)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS host_mount_fts USING fts5(
			name,
			rel_path,
			content,
			content='host_mount_index',
			content_rowid='rowid',
			tokenize='unicode61'
		)`,
		`CREATE TRIGGER IF NOT EXISTS host_mount_index_ai AFTER INSERT ON host_mount_index BEGIN
			INSERT INTO host_mount_fts(rowid, name, rel_path, content) VALUES (new.rowid, new.name, new.rel_path, new.content);
		END`,
		`CREATE TRIGGER IF NOT EXISTS host_mount_index_ad AFTER DELETE ON host_mount_index BEGIN
			INSERT INTO host_mount_fts(host_mount_fts, rowid, name, rel_path, content) VALUES('delete', old.rowid, old.name, old.rel_path, old.content);
		END`,
		`CREATE TRIGGER IF NOT EXISTS host_mount_index_au AFTER UPDATE ON host_mount_index BEGIN
			INSERT INTO host_mount_fts(host_mount_fts, rowid, name, rel_path, content) VALUES('delete', old.rowid, old.name, old.rel_path, old.content);
			INSERT INTO host_mount_fts(rowid, name, rel_path, content) VALUES (new.rowid, new.name, new.rel_path, new.content);
		END`,
		`CREATE TABLE IF NOT EXISTS host_mount_embeddings (
			mount TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			mtime_unix INTEGER NOT NULL,
			model TEXT NOT NULL,
			vec BLOB NOT NULL,
			PRIMARY KEY(mount, rel_path)
		)`,
		`CREATE TABLE IF NOT EXISTS host_mount_tags (
			mount TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			tag TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			PRIMARY KEY(mount, rel_path, tag)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_host_mount_tags_tag ON host_mount_tags(tag)`,
	}
	for _, q := range stmts {
		if _, err := s.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	if tableExists && !hasContent {
		_, _ = s.DB.Exec(ctx, `INSERT INTO host_mount_fts(host_mount_fts) VALUES('rebuild')`)
	}
	_ = s.ensureExtensionsV2Schema(ctx)
	return nil
}

// RunHostMountIndexer incrementally indexes host-mounted folders (names, paths, text contents,
// and EmbeddingGemma 2 semantic vectors) into SQLite so hybrid search runs in milliseconds.
func (s *Service) RunHostMountIndexer(ctx context.Context, log *slog.Logger) {
	if s.hostMounts == nil || s.DB == nil || !s.DB.IsSQLite() {
		return
	}
	if log == nil {
		log = slog.Default()
	}
	if err := s.ensureHostFTSSchema(ctx); err != nil {
		log.Warn("host-fts schema init failed; keeping live BFS fallback", "err", err)
		return
	}

	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
	}

	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()

	const fullWalkInterval = 60 * time.Minute
	var lastFullWalk time.Time

	for {
		// Pass 1: fast incremental priority pass over explicitly tagged subtrees (e.g. shanties) so
		// curated collections are content-indexed & embedded within seconds of boot.
		s.indexTaggedHostSubtreesOnce(ctx, log)
		if s.Embed != nil && s.Embed.Enabled() {
			s.embedHostMountDocsOnce(ctx, log)
		}
		// Pass 2: full incremental walk across all host mounts on boot and hourly thereafter
		// so huge static archives (e.g. hundreds of thousands of world files) do not thrash disk every 10m.
		if lastFullWalk.IsZero() || time.Since(lastFullWalk) >= fullWalkInterval {
			s.indexAllHostMountsOnce(ctx, log)
			lastFullWalk = time.Now()
			if s.Embed != nil && s.Embed.Enabled() {
				s.embedHostMountDocsOnce(ctx, log)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type hostIndexRow struct {
	mount   string
	rel     string
	name    string
	kind    string
	size    int64
	mtime   int64
	mime    string
	content string
}

func (s *Service) indexHostSubtree(ctx context.Context, m *hostMount, subRel string) int {
	root := m.RootPath
	cleanSub := strings.Trim(filepath.ToSlash(subRel), "/")
	if cleanSub != "" {
		root = filepath.Join(m.RootPath, filepath.FromSlash(cleanSub))
	}
	type prevMeta struct {
		mtime   int64
		size    int64
		hasText bool
	}
	existing := map[string]prevMeta{}
	var qRows interface {
		Next() bool
		Scan(...any) error
		Close()
	}
	var qErr error
	if cleanSub == "" {
		qRows, qErr = s.DB.Query(ctx, `SELECT rel_path, mtime_unix, size, length(content) > 0 FROM host_mount_index WHERE mount = $1`, m.Name)
	} else {
		lo := cleanSub + "/"
		hi := cleanSub + "0" // '/' (0x2f) + 1 = '0' (0x30) for index-backed prefix range scan
		qRows, qErr = s.DB.Query(ctx, `SELECT rel_path, mtime_unix, size, length(content) > 0 FROM host_mount_index WHERE mount = $1 AND (rel_path = $2 OR (rel_path >= $3 AND rel_path < $4))`, m.Name, cleanSub, lo, hi)
	}
	if qErr == nil && qRows != nil {
		for qRows.Next() {
			var r string
			var mt, sz int64
			var ht bool
			if qRows.Scan(&r, &mt, &sz, &ht) == nil {
				existing[r] = prevMeta{mtime: mt, size: sz, hasText: ht}
			}
		}
		qRows.Close()
	}

	batch := make([]hostIndexRow, 0, 200)
	total := 0
	flush := func() {
		if len(batch) == 0 {
			return
		}
		tx, err := s.DB.Begin(ctx)
		if err != nil {
			batch = batch[:0]
			return
		}
		for _, r := range batch {
			_, _ = tx.Exec(ctx, `
				INSERT INTO host_mount_index (mount, rel_path, name, kind, size, mtime_unix, mime, content)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				ON CONFLICT(mount, rel_path) DO UPDATE SET
					name=excluded.name, kind=excluded.kind, size=excluded.size,
					mtime_unix=excluded.mtime_unix, mime=excluded.mime, content=excluded.content
			`, r.mount, r.rel, r.name, r.kind, r.size, r.mtime, r.mime, r.content)
		}
		_ = tx.Commit(ctx)
		total += len(batch)
		batch = batch[:0]
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil || p == m.RootPath {
			return nil
		}
		name := d.Name()
		if shouldSkipHostDir(name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(m.RootPath, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		kind := "file"
		mimeStr := hostFTSMime(name)
		sz := info.Size()
		mt := info.ModTime().Unix()
		if d.IsDir() {
			kind = "folder"
			mimeStr = ""
			sz = 0
		}
		wantText := kind == "file" && isHostTextExt(name)
		if prev, ok := existing[rel]; ok && prev.mtime == mt && prev.size == sz && (!wantText || prev.hasText || sz == 0) {
			return nil
		}
		content := ""
		if wantText {
			content = readHostTextContent(p, sz)
		}
		batch = append(batch, hostIndexRow{
			mount:   m.Name,
			rel:     rel,
			name:    name,
			kind:    kind,
			size:    sz,
			mtime:   mt,
			mime:    mimeStr,
			content: content,
		})
		if len(batch) >= 200 {
			flush()
		}
		return nil
	})
	flush()
	return total
}

func (s *Service) indexTaggedHostSubtreesOnce(ctx context.Context, log *slog.Logger) {
	all := s.loadAllHostTags(ctx)
	if len(all) == 0 {
		return
	}
	start := time.Now()
	total := 0
	for mName, byRel := range all {
		s.hostMounts.mu.RLock()
		m := s.hostMounts.mounts[strings.ToLower(mName)]
		s.hostMounts.mu.RUnlock()
		if m == nil {
			continue
		}
		for rel := range byRel {
			total += s.indexHostSubtree(ctx, m, rel)
		}
	}
	if total > 0 {
		log.Info("host-fts priority tagged pass complete", "entries", total, "elapsed_ms", time.Since(start).Milliseconds())
	}
}

func (s *Service) indexAllHostMountsOnce(ctx context.Context, log *slog.Logger) {
	s.hostMounts.mu.RLock()
	mounts := append([]*hostMount(nil), s.hostMounts.order...)
	s.hostMounts.mu.RUnlock()
	if len(mounts) == 0 {
		return
	}
	start := time.Now()
	totalIndexed := 0

	for _, m := range mounts {
		if ctx.Err() != nil {
			return
		}
		type prevMeta struct {
			mtime   int64
			size    int64
			hasText bool
		}
		existing := map[string]prevMeta{}
		if erows, err := s.DB.Query(ctx, `SELECT rel_path, mtime_unix, size, length(content) > 0 FROM host_mount_index WHERE mount = $1`, m.Name); err == nil {
			for erows.Next() {
				var r string
				var mt, sz int64
				var ht bool
				if erows.Scan(&r, &mt, &sz, &ht) == nil {
					existing[r] = prevMeta{mtime: mt, size: sz, hasText: ht}
				}
			}
			erows.Close()
		}

		batch := make([]hostIndexRow, 0, 250)
		flush := func() {
			if len(batch) == 0 {
				return
			}
			tx, err := s.DB.Begin(ctx)
			if err != nil {
				batch = batch[:0]
				return
			}
			for _, r := range batch {
				_, _ = tx.Exec(ctx, `
					INSERT INTO host_mount_index (mount, rel_path, name, kind, size, mtime_unix, mime, content)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
					ON CONFLICT(mount, rel_path) DO UPDATE SET
						name=excluded.name, kind=excluded.kind, size=excluded.size,
						mtime_unix=excluded.mtime_unix, mime=excluded.mime, content=excluded.content
				`, r.mount, r.rel, r.name, r.kind, r.size, r.mtime, r.mime, r.content)
			}
			_ = tx.Commit(ctx)
			totalIndexed += len(batch)
			batch = batch[:0]
			select {
			case <-ctx.Done():
			case <-time.After(15 * time.Millisecond):
			}
		}

		_ = filepath.WalkDir(m.RootPath, func(p string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return filepath.SkipAll
			}
			if err != nil || p == m.RootPath {
				return nil
			}
			name := d.Name()
			if shouldSkipHostDir(name) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			rel, rerr := filepath.Rel(m.RootPath, p)
			if rerr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			kind := "file"
			mimeStr := hostFTSMime(name)
			sz := info.Size()
			mt := info.ModTime().Unix()
			if d.IsDir() {
				kind = "folder"
				mimeStr = ""
				sz = 0
			}
			wantText := kind == "file" && isHostTextExt(name)
			if prev, ok := existing[rel]; ok && prev.mtime == mt && prev.size == sz && (!wantText || prev.hasText || sz == 0) {
				return nil
			}
			content := ""
			if wantText {
				content = readHostTextContent(p, sz)
			}
			batch = append(batch, hostIndexRow{
				mount:   m.Name,
				rel:     rel,
				name:    name,
				kind:    kind,
				size:    sz,
				mtime:   mt,
				mime:    mimeStr,
				content: content,
			})
			if len(batch) >= 250 {
				flush()
			}
			return nil
		})
		flush()
	}
	if totalIndexed > 0 {
		log.Info("host-fts index pass complete", "entries", totalIndexed, "elapsed_ms", time.Since(start).Milliseconds())
	}
}

func (s *Service) embedHostMountDocsOnce(ctx context.Context, log *slog.Logger) {
	if s.DB == nil || !s.DB.IsSQLite() || s.Embed == nil || !s.Embed.Enabled() {
		return
	}
	if err := s.Embed.Health(ctx); err != nil {
		log.Warn("host-embed skipped: embedder unhealthy", "err", err)
		return
	}
	model := s.Embed.Model()
	type pendingDoc struct {
		mount   string
		rel     string
		name    string
		mtime   int64
		content string
	}
	rows, err := s.DB.Query(ctx, `
		SELECT idx.mount, idx.rel_path, idx.name, idx.mtime_unix, idx.content
		FROM host_mount_index idx
		LEFT JOIN host_mount_embeddings e
			ON e.mount = idx.mount AND e.rel_path = idx.rel_path
		WHERE idx.kind = 'file'
			AND length(idx.content) > 10
			AND (lower(idx.name) LIKE '%.md' OR lower(idx.name) LIKE '%.markdown' OR lower(idx.name) LIKE '%.txt')
			AND idx.rel_path NOT LIKE 'minecraft/%'
			AND idx.rel_path NOT LIKE 'backup_brady_vm/%'
			AND (e.rel_path IS NULL OR e.mtime_unix != idx.mtime_unix OR e.model != $1)
		ORDER BY idx.rel_path
	`, model)
	if err != nil {
		return
	}
	var pending []pendingDoc
	for rows.Next() {
		var d pendingDoc
		if rows.Scan(&d.mount, &d.rel, &d.name, &d.mtime, &d.content) == nil {
			pending = append(pending, d)
		}
	}
	rows.Close()
	if len(pending) == 0 {
		return
	}
	start := time.Now()
	log.Info("host-embed starting EmbeddingGemma pass", "docs", len(pending), "model", model)
	embedded := 0
	const batchSize = 2
	for i := 0; i < len(pending); i += batchSize {
		if ctx.Err() != nil {
			return
		}
		// Yield briefly to interactive user searches so single-worker gemma_server doesn't return 429.
		for waitTry := 0; waitTry < 15 && hostSearchActiveCount.Load() > 0; waitTry++ {
			select {
			case <-ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
		end := i + batchSize
		if end > len(pending) {
			end = len(pending)
		}
		chunk := pending[i:end]
		texts := make([]string, len(chunk))
		for j, d := range chunk {
			folder := path.Dir(d.rel)
			if folder == "." {
				folder = ""
			}
			texts[j] = "File: " + d.name + "\nFolder: " + folder + "\n\n" + d.content
		}
		vecs, err := s.Embed.EmbedDocuments(ctx, texts)
		if err != nil {
			log.Warn("host-embed batch failed", "offset", i, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(1 * time.Second):
			}
			continue
		}
		tx, err := s.DB.Begin(ctx)
		if err != nil {
			continue
		}
		for j, d := range chunk {
			if j < len(vecs) && len(vecs[j]) == 768 {
				_, _ = tx.Exec(ctx, `
					INSERT INTO host_mount_embeddings (mount, rel_path, mtime_unix, model, vec)
					VALUES ($1, $2, $3, $4, $5)
					ON CONFLICT(mount, rel_path) DO UPDATE SET
						mtime_unix=excluded.mtime_unix, model=excluded.model, vec=excluded.vec
				`, d.mount, d.rel, d.mtime, model, packFloat32s(vecs[j]))
				embedded++
			}
		}
		_ = tx.Commit(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(120 * time.Millisecond):
		}
		if embedded%40 == 0 || end == len(pending) {
			invalidateAllVectorCaches()
			log.Info("host-embed progress", "embedded", embedded, "total", len(pending), "elapsed_ms", time.Since(start).Milliseconds())
		}
	}
	if embedded > 0 {
		invalidateAllVectorCaches()
	}
}

// ── Host-Mount Tagging (with folder inheritance) ─────────────────────────────

func hostAncestorRels(rel string) []string {
	rel = strings.Trim(rel, "/")
	out := []string{""}
	if rel == "" {
		return out
	}
	parts := strings.Split(rel, "/")
	cur := ""
	for _, p := range parts {
		if cur == "" {
			cur = p
		} else {
			cur = cur + "/" + p
		}
		out = append(out, cur)
	}
	return out
}

func (s *Service) loadAllHostTags(ctx context.Context) map[string]map[string][]string {
	res := map[string]map[string][]string{}
	if s.DB == nil || !s.DB.IsSQLite() {
		return res
	}
	rows, err := s.DB.Query(ctx, `SELECT mount, rel_path, tag FROM host_mount_tags ORDER BY mount, rel_path, tag`)
	if err != nil {
		return res
	}
	for rows.Next() {
		var m, r, t string
		if rows.Scan(&m, &r, &t) == nil {
			if res[m] == nil {
				res[m] = map[string][]string{}
			}
			res[m][r] = append(res[m][r], t)
		}
	}
	rows.Close()
	return res
}

func hostEffectiveTagsFromMap(m *hostMount, rel string, byRel map[string][]string) []Tag {
	if len(byRel) == 0 {
		return nil
	}
	ancs := hostAncestorRels(rel)
	seen := map[string]bool{}
	var out []Tag
	for i := len(ancs) - 1; i >= 0; i-- {
		anc := ancs[i]
		tags := byRel[anc]
		for _, tname := range tags {
			if seen[tname] {
				continue
			}
			seen[tname] = true
			t := Tag{Tag: tname, Name: tname, Source: "user"}
			if i < len(ancs)-1 {
				var aid uuid.UUID
				var aname string
				if anc == "" {
					aid = m.AnchorID
					aname = m.Name
				} else {
					aid = hostEntryID(m.Name, anc)
					aname = path.Base(anc)
				}
				t.InheritedFrom = &TagOrigin{ID: &aid, Name: aname}
			}
			out = append(out, t)
		}
	}
	return out
}

func (s *Service) attachHostTagsToNode(ctx context.Context, m *hostMount, rel string, n *Node) {
	if n == nil || s.DB == nil || !s.DB.IsSQLite() {
		return
	}
	all := s.loadAllHostTags(ctx)
	if tags := hostEffectiveTagsFromMap(m, rel, all[m.Name]); len(tags) > 0 {
		n.Tags = tags
	}
}

func (s *Service) attachHostTagsToSlice(ctx context.Context, m *hostMount, rels []string, nodes []*Node) {
	if len(nodes) == 0 || s.DB == nil || !s.DB.IsSQLite() {
		return
	}
	all := s.loadAllHostTags(ctx)
	byRel := all[m.Name]
	if len(byRel) == 0 {
		return
	}
	for i, n := range nodes {
		if i < len(rels) {
			if tags := hostEffectiveTagsFromMap(m, rels[i], byRel); len(tags) > 0 {
				n.Tags = tags
			}
		}
	}
}

func (s *Service) applyHostTags(ctx context.Context, a Actor, uniq []uuid.UUID, ops tagOps) (map[uuid.UUID][]Tag, bool, error) {
	if s.hostMounts == nil || s.DB == nil || !s.DB.IsSQLite() {
		return nil, false, nil
	}
	type target struct {
		id  uuid.UUID
		m   *hostMount
		rel string
	}
	var targets []target
	for _, id := range uniq {
		if m, rel, ok := s.resolveHostNode(ctx, id); ok {
			targets = append(targets, target{id: id, m: m, rel: rel})
		}
	}
	if len(targets) == 0 {
		return nil, false, nil
	}
	if err := s.ensureHostFTSSchema(ctx); err != nil {
		return nil, true, err
	}
	for _, t := range targets {
		if _, err := s.hostAnchorAccess(ctx, a, t.m); err != nil {
			return nil, true, err
		}
	}
	now := time.Now().Unix()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, true, err
	}
	for _, t := range targets {
		for _, rm := range ops.remove {
			_, _ = tx.Exec(ctx, `DELETE FROM host_mount_tags WHERE mount = $1 AND rel_path = $2 AND tag = $3`, t.m.Name, t.rel, rm.String())
		}
		for _, st := range ops.set {
			_, _ = tx.Exec(ctx, `INSERT OR REPLACE INTO host_mount_tags (mount, rel_path, tag, created_at) VALUES ($1, $2, $3, $4)`, t.m.Name, t.rel, st.String(), now)
		}
		for _, ad := range ops.add {
			_, _ = tx.Exec(ctx, `INSERT OR IGNORE INTO host_mount_tags (mount, rel_path, tag, created_at) VALUES ($1, $2, $3, $4)`, t.m.Name, t.rel, ad.String(), now)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, true, err
	}
	all := s.loadAllHostTags(ctx)
	out := make(map[uuid.UUID][]Tag, len(targets))
	for _, t := range targets {
		tags := hostEffectiveTagsFromMap(t.m, t.rel, all[t.m.Name])
		if tags == nil {
			tags = []Tag{}
		}
		out[t.id] = tags
	}
	return out, true, nil
}

func (s *Service) hostTagNodesSQLite(ctx context.Context, a Actor, prefix string) []TagNode {
	if s.DB == nil || !s.DB.IsSQLite() || s.hostMounts == nil {
		return nil
	}
	all := s.loadAllHostTags(ctx)
	if len(all) == 0 {
		return nil
	}
	counts := map[string]int{}
	for mName, byRel := range all {
		s.hostMounts.mu.RLock()
		m := s.hostMounts.mounts[strings.ToLower(mName)]
		s.hostMounts.mu.RUnlock()
		if m == nil {
			continue
		}
		if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
			continue
		}
		for rel, tags := range byRel {
			var n int64
			if rel == "" {
				_ = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM host_mount_index WHERE mount = $1`, m.Name).Scan(&n)
			} else {
				_ = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM host_mount_index WHERE mount = $1 AND (rel_path = $2 OR rel_path LIKE $3)`, m.Name, rel, rel+"/%").Scan(&n)
			}
			if n == 0 {
				n = 1
			}
			for _, t := range tags {
				if prefix != "" && !strings.HasPrefix(t, prefix+".") {
					continue
				}
				counts[t] += int(n)
			}
		}
	}
	out := make([]TagNode, 0, len(counts))
	for name, cnt := range counts {
		seg := name
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			seg = name[i+1:]
		}
		out = append(out, TagNode{Name: name, Segment: seg, Count: cnt})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ── Hybrid FTS5 + EmbeddingGemma 2 Search across Host Mounts ─────────────────

func hostTagsMatchFilters(tags []Tag, filters []TagFilter) bool {
	if len(filters) == 0 {
		return true
	}
	has := map[string]bool{}
	for _, t := range tags {
		has[strings.ToLower(t.Tag)] = true
		has[strings.ToLower(t.Name)] = true
	}
	for _, f := range filters {
		want := strings.ToLower(f.Name)
		if f.Value != "" {
			want = strings.ToLower(TagRef{Name: f.Name, Value: f.Value}.String())
		}
		matched := has[want]
		if f.Neg {
			if matched {
				return false
			}
		} else {
			if !matched {
				return false
			}
		}
	}
	return true
}

func (s *Service) cachedEmbedQuery(ctx context.Context, q string) []float32 {
	if s.Embed == nil || !s.Embed.Enabled() {
		return nil
	}
	key := strings.ToLower(strings.TrimSpace(q))
	hostQueryVecMu.RLock()
	if v, ok := hostQueryVecCache[key]; ok {
		hostQueryVecMu.RUnlock()
		return v
	}
	hostQueryVecMu.RUnlock()

	// Fast-fail circuit breaker if embedder was recently unreachable (prevents multi-second stalls).
	if time.Now().UnixNano() < hostEmbedUnhealthyUntil.Load() {
		return nil
	}

	ectx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	vec, err := s.Embed.EmbedQuery(ectx, q)
	if err != nil || len(vec) != 768 {
		if err != nil && !strings.Contains(err.Error(), "429") && ctx.Err() == nil {
			hostEmbedUnhealthyUntil.Store(time.Now().Add(20 * time.Second).UnixNano())
		}
		return nil
	}
	hostEmbedUnhealthyUntil.Store(0)
	hostQueryVecMu.Lock()
	if len(hostQueryVecCache) > 256 {
		hostQueryVecCache = map[string][]float32{}
	}
	hostQueryVecCache[key] = vec
	hostQueryVecMu.Unlock()
	return vec
}


type mediaStructuredFilters struct {
	person   string
	song     string
	artist   string
	emotion  string
	template string
	cleanQ   string
}

func parseMediaStructuredFilters(raw string) mediaStructuredFilters {
	var f mediaStructuredFilters
	var keep []string
	// Simple quote-aware tokenizer
	i := 0
	for i < len(raw) {
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '	') {
			i++
		}
		if i >= len(raw) {
			break
		}
		start := i
		inQuote := false
		for i < len(raw) {
			if raw[i] == '"' {
				inQuote = !inQuote
				i++
				continue
			}
			if !inQuote && (raw[i] == ' ' || raw[i] == '	') {
				break
			}
			i++
		}
		tok := raw[start:i]
		lt := strings.ToLower(tok)
		unq := func(v string) string { return strings.Trim(strings.TrimSpace(v), `"`) }
		switch {
		case strings.HasPrefix(lt, "person:"):
			f.person = strings.ToLower(unq(tok[7:]))
		case strings.HasPrefix(lt, "song:"):
			f.song = strings.ToLower(unq(tok[5:]))
		case strings.HasPrefix(lt, "artist:"):
			f.artist = strings.ToLower(unq(tok[7:]))
		case strings.HasPrefix(lt, "emotion:"):
			f.emotion = strings.ToLower(unq(tok[8:]))
		case strings.HasPrefix(lt, "template:"):
			f.template = strings.ToLower(unq(tok[9:]))
		default:
			keep = append(keep, tok)
		}
	}
	f.cleanQ = strings.TrimSpace(strings.Join(keep, " "))
	return f
}

func (f mediaStructuredFilters) active() bool {
	return f.person != "" || f.song != "" || f.artist != "" || f.emotion != "" || f.template != ""
}

func (s *Service) resolveStructuredFilterSet(ctx context.Context, f mediaStructuredFilters) map[string]bool {
	if !f.active() || s.DB == nil || !s.DB.IsSQLite() {
		return nil
	}
	var allowed map[string]bool
	intersect := func(next map[string]bool) {
		if allowed == nil {
			allowed = next
			return
		}
		for k := range allowed {
			if !next[k] {
				delete(allowed, k)
			}
		}
	}
	if f.person != "" {
		m := map[string]bool{}
		var rows interface {
			Next() bool
			Scan(...any) error
			Close()
		}
		var err error
		if cid, perr := strconv.ParseInt(f.person, 10, 64); perr == nil {
			rows, err = s.DB.Query(ctx, `SELECT DISTINCT mount, rel_path FROM node_entities WHERE cluster_id = $1 AND rejected = 0`, cid)
		} else {
			like := "%" + f.person + "%"
			rows, err = s.DB.Query(ctx, `
				SELECT DISTINCT ne.mount, ne.rel_path
				FROM node_entities ne JOIN entity_clusters c ON c.id = ne.cluster_id
				WHERE ne.rejected = 0 AND (LOWER(c.name) LIKE $1 OR LOWER(c.auto_name) LIKE $1)
			`, like)
		}
		if err == nil {
			for rows.Next() {
				var mn, rl string
				if rows.Scan(&mn, &rl) == nil {
					m[mn+"\x00"+rl] = true
				}
			}
			rows.Close()
		}
		intersect(m)
	}
	if f.song != "" || f.artist != "" || f.emotion != "" || f.template != "" {
		m := map[string]bool{}
		var conds []string
		var args []any
		addA := func(v any) string {
			args = append(args, v)
			return "$" + itoa(len(args))
		}
		if f.song != "" {
			p := addA("%" + f.song + "%")
			conds = append(conds, "LOWER(music_json) LIKE "+p)
		}
		if f.artist != "" {
			p := addA("%" + f.artist + "%")
			conds = append(conds, "LOWER(music_json) LIKE "+p)
		}
		if f.emotion != "" {
			p := addA("%" + f.emotion + "%")
			conds = append(conds, "LOWER(emotion) LIKE "+p)
		}
		if f.template != "" {
			p := addA("%" + f.template + "%")
			conds = append(conds, "LOWER(template_name) LIKE "+p)
		}
		rows, err := s.DB.Query(ctx, `SELECT mount, rel_path FROM node_enrichments WHERE `+strings.Join(conds, " AND "), args...)
		if err == nil {
			for rows.Next() {
				var mn, rl string
				if rows.Scan(&mn, &rl) == nil {
					m[mn+"\x00"+rl] = true
				}
			}
			rows.Close()
		}
		intersect(m)
	}
	if allowed == nil {
		return map[string]bool{}
	}
	return allowed
}

func (s *Service) hostSearchFTS(ctx context.Context, a Actor, in SearchIn, allowedMounts map[string]*hostMount, startPrefix string) ([]SearchHit, bool) {
	hits, _, ok := s.hostSearchHybrid(ctx, a, in, allowedMounts, startPrefix)
	return hits, ok
}

func (s *Service) hostSearchHybrid(ctx context.Context, a Actor, in SearchIn, allowedMounts map[string]*hostMount, startPrefix string) ([]SearchHit, bool, bool) {
	if s.DB == nil || !s.DB.IsSQLite() || len(allowedMounts) == 0 {
		return nil, false, false
	}
	var indexed int64
	if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM host_mount_index LIMIT 1`).Scan(&indexed); err != nil || indexed == 0 {
		return nil, false, false
	}

	mf := parseMediaStructuredFilters(strings.TrimSpace(in.Q))
	pq := parseRichSearchQuery(mf.cleanQ)
	q := pq.CleanText
	words := pq.ContentWords
	structuredSet := s.resolveStructuredFilterSet(ctx, mf)
	if mf.active() && len(structuredSet) == 0 {
		return nil, false, true
	}
	limit := in.Limit
	if limit <= 0 || limit > 100 {
		limit = 30
	}

	allTags := s.loadAllHostTags(ctx)

	type candidate struct {
		mount        string
		rel          string
		name         string
		kind         string
		size         int64
		mtime        int64
		mime         string
		content      string
		score        float64
		match        string
		sim          float64
		hasPhrase    bool
		hasName      bool
		hasAllWords  bool
		hasPartial   bool
		hasFuzzy     bool
		hasSem       bool
		hasVis       bool
		matchedTerms int
	}
	cands := map[string]*candidate{}
	addCand := func(c candidate) *candidate {
		k := c.mount + "\x00" + c.rel
		if ex, ok := cands[k]; ok {
			if ex.content == "" && c.content != "" {
				ex.content = c.content
			}
			return ex
		}
		cp := c
		cands[k] = &cp
		return &cp
	}

	// Build SQL pre-filters for mount, folder prefix, and tag scopes so FTS5
	// searches DIRECTLY inside the active tag/folder (never starved by 890k other files!).
	buildScopeConds := func(alias string, startArgIdx int) ([]string, []any, bool) {
		var conds []string
		var args []any
		nextArg := func(v any) string {
			args = append(args, v)
			return fmt.Sprintf("$%d", startArgIdx+len(args)-1)
		}
		mountPhs := make([]string, 0, len(allowedMounts))
		for mn := range allowedMounts {
			mountPhs = append(mountPhs, nextArg(mn))
		}
		if len(mountPhs) > 0 {
			conds = append(conds, alias+".mount IN ("+strings.Join(mountPhs, ",")+")")
		}
		if startPrefix != "" {
			pR := nextArg(startPrefix)
			pP := nextArg(startPrefix + "/%")
			conds = append(conds, "("+alias+".rel_path = "+pR+" OR "+alias+".rel_path LIKE "+pP+")")
		}
		if len(in.Tags) > 0 {
			var tagScopes []string
			for mn, relTags := range allTags {
				if _, ok := allowedMounts[mn]; !ok {
					continue
				}
				for rel, tlist := range relTags {
					matched := false
					for _, f := range in.Tags {
						if f.Neg {
							continue
						}
						want := strings.ToLower(f.Name)
						for _, t := range tlist {
							if strings.ToLower(t) == want {
								matched = true
								break
							}
						}
					}
					if matched {
						pM := nextArg(mn)
						if rel == "" {
							tagScopes = append(tagScopes, alias+".mount = "+pM)
						} else {
							pR := nextArg(rel)
							pP := nextArg(rel + "/%")
							tagScopes = append(tagScopes, "("+alias+".mount = "+pM+" AND ("+alias+".rel_path = "+pR+" OR "+alias+".rel_path LIKE "+pP+"))")
						}
					}
				}
			}
			if len(tagScopes) == 0 {
				return nil, nil, false
			}
			conds = append(conds, "("+strings.Join(tagScopes, " OR ")+")")
		}
		return conds, args, true
	}

	if len(words) == 0 {
		if mf.active() {
			i := 0
			for k := range structuredSet {
				parts := strings.SplitN(k, "\x00", 2)
				if len(parts) != 2 {
					continue
				}
				mn, rl := parts[0], parts[1]
				m, ok := allowedMounts[mn]
				if !ok {
					continue
				}
				if startPrefix != "" && rl != startPrefix && !strings.HasPrefix(rl, startPrefix+"/") {
					continue
				}
				eff := hostEffectiveTagsFromMap(m, rl, allTags[mn])
				if !hostTagsMatchFilters(eff, in.Tags) {
					continue
				}
				var c candidate
				if s.DB.QueryRow(ctx, `SELECT mount, rel_path, name, kind, size, mtime_unix, mime, substr(content, 1, 600) FROM host_mount_index WHERE mount = $1 AND rel_path = $2`, mn, rl).Scan(&c.mount, &c.rel, &c.name, &c.kind, &c.size, &c.mtime, &c.mime, &c.content) == nil {
					if !pq.matchesFilters(c.name, c.rel, c.kind, c.mime, c.content) {
						continue
					}
					c.score = 1.0 - float64(i)*0.0001
					c.match = "metadata"
					addCand(c)
					i++
					if i >= limit {
						break
					}
				}
			}
		} else if len(in.Tags) == 0 && startPrefix == "" && !pq.hasOperators() {
			return nil, false, false
		}
		if scopeConds, scopeArgs, okScope := buildScopeConds("idx", 1); okScope {
			whereSQL := ""
			if len(scopeConds) > 0 {
				whereSQL = "WHERE " + strings.Join(scopeConds, " AND ")
			}
			limCap := limit * 4
			if pq.hasOperators() {
				limCap = 2000
			}
			scopeArgs = append(scopeArgs, limCap)
			pLim := fmt.Sprintf("$%d", len(scopeArgs))
			rows, err := s.DB.Query(ctx, `
				SELECT idx.mount, idx.rel_path, idx.name, idx.kind, idx.size, idx.mtime_unix, idx.mime, substr(idx.content, 1, 600)
				FROM host_mount_index idx
				`+whereSQL+`
				ORDER BY (idx.kind = 'folder') DESC, idx.rel_path ASC
				LIMIT `+pLim, scopeArgs...)
			if err != nil {
				return nil, false, false
			}
			var list []candidate
			for rows.Next() {
				var c candidate
				if rows.Scan(&c.mount, &c.rel, &c.name, &c.kind, &c.size, &c.mtime, &c.mime, &c.content) == nil {
					list = append(list, c)
				}
			}
			rows.Close()
			for i, c := range list {
				m, ok := allowedMounts[c.mount]
				if !ok {
					continue
				}
				if startPrefix != "" && c.rel != startPrefix && !strings.HasPrefix(c.rel, startPrefix+"/") {
					continue
				}
				eff := hostEffectiveTagsFromMap(m, c.rel, allTags[c.mount])
				if !hostTagsMatchFilters(eff, in.Tags) {
					continue
				}
				if !pq.matchesFilters(c.name, c.rel, c.kind, c.mime, c.content) {
					continue
				}
				c.score = 1.0 - float64(i)*0.0001
				if pq.hasOperators() {
					c.match = "filter"
				} else {
					c.match = "tag"
				}
				addCand(c)
				if len(cands) >= limit {
					break
				}
			}
		}
	} else if in.Mode != "semantic" {
		// Helper to evaluate a candidate against exact phrase + meaningful word boundaries
		evalTextHit := func(ex *candidate, tier string, rank int, weight float64) {
			ln := strings.ToLower(ex.name)
			lr := strings.ToLower(ex.rel)
			dtLow := strings.ToLower(extractDisplayTitle(ex.name, ex.rel, ex.kind, ex.content))
			lc := strings.ToLower(ex.content)

			// Count meaningful words matched at word boundaries
			titleMatched := 0
			anyMatched := 0
			for _, w := range words {
				inTitle := containsWordBoundary(ln, w) || containsWordBoundary(lr, w) || containsWordBoundary(dtLow, w)
				inBody := inTitle || containsWordBoundary(lc, w)
				if inTitle {
					titleMatched++
				}
				if inBody {
					anyMatched++
				}
			}
			if anyMatched > ex.matchedTerms {
				ex.matchedTerms = anyMatched
			}

			// Check exact full phrase & explicit quoted phrases
			phraseHit := false
			if pq.FullPhrase != "" {
				if containsWordBoundary(dtLow, pq.FullPhrase) || containsWordBoundary(ln, pq.FullPhrase) || containsWordBoundary(lc, pq.FullPhrase) {
					phraseHit = true
				}
			}
			for _, ph := range pq.Phrases {
				if containsWordBoundary(dtLow, ph) || containsWordBoundary(ln, ph) || containsWordBoundary(lc, ph) {
					phraseHit = true
				}
			}

			rrf := weight / float64(18+rank+1)
			if phraseHit || tier == "phrase" {
				ex.hasPhrase = true
				rrf += 0.58
			}
			if titleMatched == len(words) && len(words) > 0 {
				ex.hasName = true
				rrf += 0.34
			} else if len(words) == 1 && titleMatched == 1 {
				ex.hasName = true
				rrf += 0.34
			}
			if anyMatched == len(words) && len(words) > 0 {
				ex.hasAllWords = true
				rrf += 0.22 * weight
			} else if anyMatched > 0 {
				ex.hasPartial = true
				cov := float64(anyMatched) / float64(max(1, len(words)))
				rrf += 0.08 * weight * cov
			}
			ex.score += rrf
		}

		runFTS := func(ftsQuery string, tier string, weight float64) int {
			if ftsQuery == "" {
				return 0
			}
			scopeConds, scopeArgs, okScope := buildScopeConds("idx", 2)
			if !okScope {
				return 0
			}
			allArgs := make([]any, 0, len(scopeArgs)+2)
			allArgs = append(allArgs, ftsQuery)
			allArgs = append(allArgs, scopeArgs...)
			limPh := fmt.Sprintf("$%d", len(allArgs)+1)
			allArgs = append(allArgs, limit*6)
			extraWhere := ""
			if len(scopeConds) > 0 {
				extraWhere = " AND " + strings.Join(scopeConds, " AND ")
			}
			rows, err := s.DB.Query(ctx, `
				SELECT idx.mount, idx.rel_path, idx.name, idx.kind, idx.size, idx.mtime_unix, idx.mime, idx.content, bm25(host_mount_fts, 8.0, 4.0, 1.0)
				FROM host_mount_fts f
				JOIN host_mount_index idx ON idx.rowid = f.rowid
				WHERE host_mount_fts MATCH $1`+extraWhere+`
				ORDER BY bm25(host_mount_fts, 8.0, 4.0, 1.0) ASC
				LIMIT `+limPh, allArgs...)
			if err != nil {
				return 0
			}
			var fetched []candidate
			for rows.Next() {
				var c candidate
				var bm float64
				if rows.Scan(&c.mount, &c.rel, &c.name, &c.kind, &c.size, &c.mtime, &c.mime, &c.content, &bm) == nil {
					fetched = append(fetched, c)
				}
			}
			rows.Close()

			added := 0
			for rank, c := range fetched {
				m, ok := allowedMounts[c.mount]
				if !ok {
					continue
				}
				if startPrefix != "" && c.rel != startPrefix && !strings.HasPrefix(c.rel, startPrefix+"/") {
					continue
				}
				eff := hostEffectiveTagsFromMap(m, c.rel, allTags[c.mount])
				if !hostTagsMatchFilters(eff, in.Tags) {
					continue
				}
				if !pq.matchesFilters(c.name, c.rel, c.kind, c.mime, c.content) {
					continue
				}
				// Verify explicit quoted phrases actually appear
				if len(pq.Phrases) > 0 {
					ln := strings.ToLower(c.name + " " + c.rel + " " + c.content)
					okAllPh := true
					for _, ph := range pq.Phrases {
						if !containsWordBoundary(ln, ph) {
							okAllPh = false
							break
						}
					}
					if !okAllPh {
						continue
					}
				}
				// For partial tier, require at least 1 genuine word-boundary match of a meaningful word!
				if tier == "partial" {
					hay := strings.ToLower(c.name + " " + c.rel + " " + c.content)
					hitOne := false
					for _, w := range words {
						if containsWordBoundary(hay, w) {
							hitOne = true
							break
						}
					}
					if !hitOne {
						continue
					}
				}
				ex := addCand(c)
				evalTextHit(ex, tier, rank, weight)
				added++
			}
			return added
		}

		// TIER 1: Exact Phrase FTS5 pass (huge precision boost!)
		if len(pq.Phrases) > 0 {
			phParts := make([]string, 0, len(pq.Phrases))
			for _, ph := range pq.Phrases {
				cleanPh := strings.ReplaceAll(ph, `"`, "")
				if cleanPh != "" {
					phParts = append(phParts, `"`+cleanPh+`"`)
				}
			}
			if len(phParts) > 0 {
				runFTS(strings.Join(phParts, " "), "phrase", 3.2)
			}
		} else if pq.FullPhrase != "" {
			cleanPh := strings.ReplaceAll(pq.FullPhrase, `"`, "")
			if cleanPh != "" {
				runFTS(`"`+cleanPh+`"`, "phrase", 3.2)
			}
		}

		// TIER 2: All meaningful words (AND — stop-words excluded!)
		contentParts := make([]string, 0, len(words))
		for _, w := range words {
			clean := strings.ReplaceAll(w, `"`, "")
			if clean != "" {
				contentParts = append(contentParts, `"`+clean+`"*`)
			}
		}
		if len(contentParts) > 0 {
			runFTS(strings.Join(contentParts, " "), "and", 1.5)
		}

		// TIER 3: Partial meaningful words (OR over meaningful words ONLY — NEVER stop-words!)
		// Only run if we don't already have strong exact phrase / AND coverage.
		if len(cands) < 12 && len(contentParts) > 1 && len(pq.Phrases) == 0 {
			runFTS(strings.Join(contentParts, " OR "), "partial", 0.36)
		}

		// Fast FTS5 column-scoped filename/path pass (<3ms via inverted index instead of 850k-row full-table LIKE scan!).
		if len(contentParts) > 0 {
			runFTS("{name rel_path} : "+strings.Join(contentParts, " "), "and", 2.2)
		}

		// Substring name/path LIKE fallback ONLY when scoped to a subfolder and FTS5 returned 0 hits
		// (uses the UNIQUE(mount, rel_path) B-tree prefix scan; never full-scans 850k rows!).
		if len(cands) == 0 && startPrefix != "" {
			if scopeConds, scopeArgs, okScope := buildScopeConds("idx", 1); okScope {
				likeConds := make([]string, 0, len(words))
				for _, w := range words {
					clean := strings.ReplaceAll(strings.ReplaceAll(w, "%", ""), "_", "")
					if clean == "" {
						continue
					}
					scopeArgs = append(scopeArgs, "%"+clean+"%")
					ph := fmt.Sprintf("$%d", len(scopeArgs))
					likeConds = append(likeConds, "(lower(idx.name) LIKE "+ph+" OR lower(idx.rel_path) LIKE "+ph+")")
				}
				if len(likeConds) > 0 {
					allConds := append(scopeConds, likeConds...)
					scopeArgs = append(scopeArgs, limit*2)
					limPh := fmt.Sprintf("$%d", len(scopeArgs))
					rows, err := s.DB.Query(ctx, `
						SELECT idx.mount, idx.rel_path, idx.name, idx.kind, idx.size, idx.mtime_unix, idx.mime, substr(idx.content, 1, 1200)
						FROM host_mount_index idx
						WHERE `+strings.Join(allConds, " AND ")+`
						ORDER BY (idx.kind = 'folder') DESC, length(idx.name) ASC
						LIMIT `+limPh, scopeArgs...)
					if err == nil {
						var direct []candidate
						for rows.Next() {
							var c candidate
							if rows.Scan(&c.mount, &c.rel, &c.name, &c.kind, &c.size, &c.mtime, &c.mime, &c.content) == nil {
								direct = append(direct, c)
							}
						}
						rows.Close()
						for rank, c := range direct {
							m, ok := allowedMounts[c.mount]
							if !ok {
								continue
							}
							eff := hostEffectiveTagsFromMap(m, c.rel, allTags[c.mount])
							if !hostTagsMatchFilters(eff, in.Tags) {
								continue
							}
							if !pq.matchesFilters(c.name, c.rel, c.kind, c.mime, c.content) {
								continue
							}
							ex := addCand(c)
							ex.hasName = true
							ex.hasAllWords = true
							ex.score += 0.34 + (0.04 / float64(10+rank+1))
						}
					}
				}
			}
		}

		// TIER 4: Typo-tolerant Fuzzy Fallback (when exact FTS returned 0 matches!)
		// Avoid scanning hundreds of thousands of static Minecraft archive rows when unscoped.
		if len(cands) == 0 && len(words) > 0 {
			if scopeConds, scopeArgs, okScope := buildScopeConds("idx", 1); okScope {
				if startPrefix == "" {
					scopeConds = append(scopeConds, "idx.rel_path NOT LIKE 'minecraft/%'", "(idx.kind = 'folder' OR length(idx.content) > 0)")
				}
				whereSQL := ""
				if len(scopeConds) > 0 {
					whereSQL = "WHERE " + strings.Join(scopeConds, " AND ")
				}
				scopeArgs = append(scopeArgs, 1500)
				limPh := fmt.Sprintf("$%d", len(scopeArgs))
				rows, err := s.DB.Query(ctx, `
					SELECT idx.mount, idx.rel_path, idx.name, idx.kind, idx.size, idx.mtime_unix, idx.mime, substr(idx.content, 1, 800)
					FROM host_mount_index idx
					`+whereSQL+`
					LIMIT `+limPh, scopeArgs...)
				if err == nil {
					var scanned []candidate
					for rows.Next() {
						var c candidate
						if rows.Scan(&c.mount, &c.rel, &c.name, &c.kind, &c.size, &c.mtime, &c.mime, &c.content) == nil {
							scanned = append(scanned, c)
						}
					}
					rows.Close()
					for _, c := range scanned {
						m, ok := allowedMounts[c.mount]
						if !ok {
							continue
						}
						eff := hostEffectiveTagsFromMap(m, c.rel, allTags[c.mount])
						if !hostTagsMatchFilters(eff, in.Tags) {
							continue
						}
						if !pq.matchesFilters(c.name, c.rel, c.kind, c.mime, c.content) {
							continue
						}
						dt := extractDisplayTitle(c.name, c.rel, c.kind, c.content)
						tm, tq := fuzzyMatchWords(dt+" "+c.name+" "+c.rel, words)
						bm, bq := fuzzyMatchWords(c.content, words)
						bestM, bestQ := tm, tq*1.3
						if bm > bestM || (bm == bestM && bq > bestQ) {
							bestM, bestQ = bm, bq
						}
						needM := 1
						if len(words) >= 2 {
							needM = (len(words) + 1) / 2
						}
						if bestM >= needM && bestQ >= 0.45 {
							ex := addCand(c)
							ex.hasFuzzy = true
							ex.score += 0.16 + bestQ*0.08
						}
					}
				}
			}
		}
	}

	hasStrongExact := false
	hasAnyPhrase := false
	for _, c := range cands {
		if c.hasPhrase {
			hasAnyPhrase = true
			hasStrongExact = true
		}
		if c.hasName || c.hasAllWords {
			hasStrongExact = true
		}
	}

	usedSemantic := false
	if len(words) > 0 && !in.Quick && in.Mode != "exact" {
		hostSearchActiveCount.Add(1)
		defer hostSearchActiveCount.Add(-1)
		var wg sync.WaitGroup
		var qTextVec, qVisVec []float32
		if s.Embed != nil && s.Embed.Enabled() {
			wg.Add(1)
			go func() {
				defer wg.Done()
				qTextVec = s.cachedEmbedQuery(ctx, q)
			}()
		}
		visPool := s.getNodeVecCache(ctx, "visual_clip")
		if len(visPool) > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				qVisVec = s.cachedVisualQueryEmbed(ctx, q)
			}()
		}
		wg.Wait()

		scoreSpace := func(pool []nodeVecMemItem, qvec []float32, floor float64, rrfWeight float64, label string) {
			if len(qvec) == 0 || len(pool) == 0 {
				return
			}
			type scored struct {
				item *nodeVecMemItem
				sim  float64
			}
			var top []scored
			for idx := range pool {
				er := &pool[idx]
				if len(er.vec) != len(qvec) {
					continue
				}
				m, ok := allowedMounts[er.mount]
				if !ok {
					continue
				}
				if startPrefix != "" && er.rel != startPrefix && !strings.HasPrefix(er.rel, startPrefix+"/") {
					continue
				}
				if len(in.Tags) > 0 {
					eff := hostEffectiveTagsFromMap(m, er.rel, allTags[er.mount])
					if !hostTagsMatchFilters(eff, in.Tags) {
						continue
					}
				}
				if !pq.matchesFilters(er.name, er.rel, er.kind, er.mime, er.content) {
					continue
				}
				sim := dotFloat32(qvec, er.vec)
				if sim >= floor {
					top = append(top, scored{item: er, sim: sim})
				}
			}
			if len(top) == 0 {
				return
			}
			usedSemantic = true
			sort.Slice(top, func(i, j int) bool { return top[i].sim > top[j].sim })
			capN := limit * 2
			if hasStrongExact && in.Mode != "semantic" {
				capN = min(capN, 12)
			}
			if len(top) > capN {
				top = top[:capN]
			}
			for rank, sc := range top {
				er := sc.item
				ex := addCand(candidate{
					mount:   er.mount,
					rel:     er.rel,
					name:    er.name,
					kind:    er.kind,
					size:    er.size,
					mtime:   er.mtime,
					mime:    er.mime,
					content: er.content,
				})
				if sc.sim > ex.sim {
					ex.sim = sc.sim
				}
				if label == "visual" {
					ex.hasVis = true
				} else {
					ex.hasSem = true
				}
				bonus := sc.sim * 0.03
				if strings.HasPrefix(strings.TrimSpace(er.content), "---") && len(er.content) < 1600 {
					bonus -= 0.004
				}
				ex.score += (rrfWeight / float64(25+rank+1)) + bonus
			}
		}

		// Higher semantic floor when strong exact/phrase matches already exist so we don't drown precision in noise!
		textFloor := 0.30
		if hasAnyPhrase && in.Mode != "semantic" {
			textFloor = 0.44
		} else if hasStrongExact && in.Mode != "semantic" {
			textFloor = 0.36
		}
		scoreSpace(s.getNodeVecCache(ctx, "text_semantic"), qTextVec, textFloor, 0.9, "semantic")
		scoreSpace(visPool, qVisVec, 0.14, 0.85, "visual")
	}

	// Assign honest, crystal-clear match labels so users immediately see WHY each item matched!
	for _, c := range cands {
		if c.match != "" {
			continue
		}
		if !c.hasPhrase && !c.hasName && !c.hasAllWords && !c.hasPartial && !c.hasFuzzy && len(words) > 0 {
			ln := strings.ToLower(c.name)
			lr := strings.ToLower(c.rel)
			dt := strings.ToLower(extractDisplayTitle(c.name, c.rel, c.kind, c.content))
			lc := strings.ToLower(c.content)
			if pq.FullPhrase != "" && (containsWordBoundary(dt, pq.FullPhrase) || containsWordBoundary(lc, pq.FullPhrase)) {
				c.hasPhrase = true
				c.score += 0.48
			}
			allName, allText, anyText := true, true, false
			for _, w := range words {
				inT := containsWordBoundary(ln, w) || containsWordBoundary(lr, w) || containsWordBoundary(dt, w)
				inB := inT || containsWordBoundary(lc, w)
				if !inT {
					allName = false
				}
				if !inB {
					allText = false
				} else {
					anyText = true
				}
			}
			if allName {
				c.hasName = true
				c.score += 0.20
			} else if allText {
				c.hasAllWords = true
				c.score += 0.12
			} else if anyText {
				c.hasPartial = true
				c.score += 0.04
			}
		}
		pct := int(c.sim*100 + 0.5)
		hasAI := c.hasSem || c.hasVis
		switch {
		case c.hasPhrase && hasAI:
			c.match = "exact phrase + AI"
		case c.hasPhrase:
			c.match = "exact phrase"
		case c.hasName && hasAI:
			c.match = "exact title + AI"
		case c.hasName:
			c.match = "exact title"
		case c.hasAllWords && hasAI:
			c.match = "exact text + AI"
		case c.hasAllWords:
			c.match = "exact text"
		case c.hasPartial && hasAI:
			c.match = "partial match + AI"
		case c.hasPartial:
			c.match = "partial match"
		case c.hasFuzzy && hasAI:
			c.match = "fuzzy match + AI"
		case c.hasFuzzy:
			c.match = "fuzzy match"
		case c.hasSem && c.hasVis:
			if pct > 0 {
				c.match = fmt.Sprintf("semantic + visual %d%%", pct)
			} else {
				c.match = "semantic + visual"
			}
		case c.hasVis:
			if pct > 0 {
				c.match = fmt.Sprintf("visual %d%%", pct)
			} else {
				c.match = "visual"
			}
		case c.hasSem:
			if pct > 0 {
				c.match = fmt.Sprintf("semantic %d%%", pct)
			} else {
				c.match = "semantic"
			}
		default:
			c.match = "text"
		}
	}
	if len(cands) == 0 {
		return nil, usedSemantic, true
	}

	ranked := make([]*candidate, 0, len(cands))
	for k, c := range cands {
		if structuredSet != nil && !structuredSet[k] {
			continue
		}
		if !pq.matchesFilters(c.name, c.rel, c.kind, c.mime, c.content) {
			continue
		}
		ranked = append(ranked, c)
	}
	if len(ranked) == 0 {
		return nil, usedSemantic, true
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].rel < ranked[j].rel
	})
	maxScore := ranked[0].score
	if maxScore <= 0 {
		maxScore = 1
	}

	// Smart tail pruning: if we have exact phrase hits, don't pad out 50 noisy weak partial/AI hits!
	if hasAnyPhrase && in.Mode != "semantic" {
		pruned := make([]*candidate, 0, len(ranked))
		for _, c := range ranked {
			if c.hasPhrase || c.hasName || c.hasAllWords || c.sim >= 0.48 || len(pruned) < 8 && c.score >= maxScore*0.28 {
				pruned = append(pruned, c)
			}
		}
		if len(pruned) > 0 {
			ranked = pruned
		}
	}

	var hits []SearchHit
	regRels := map[string][]string{}
	folderHitIdx := map[string]int{}
	allowCollapse := pq.ExtFilter == "" && !strings.Contains(strings.ToLower(q), "metadata") && !strings.Contains(strings.ToLower(q), "lyrics")

	for _, c := range ranked {
		m, ok := allowedMounts[c.mount]
		if !ok {
			continue
		}
		parentRel := path.Dir(c.rel)
		if parentRel == "." {
			parentRel = ""
		}
		// Collapse sibling generic docs inside the same leaf folder (e.g. lyrics.md + metadata.md -> strongest hit with +1 in folder!)
		if allowCollapse && c.kind == "file" && parentRel != "" && isGenericDocName(c.name) {
			folderKey := c.mount + "|" + parentRel
			if existingIdx, exists := folderHitIdx[folderKey]; exists {
				hits[existingIdx].SiblingCount++
				continue
			}
		}
		abs := filepath.Join(m.RootPath, filepath.FromSlash(c.rel))
		if _, serr := os.Stat(abs); serr != nil {
			continue
		}
		pid := m.AnchorID
		if parentRel != "" {
			pid = hostEntryID(m.Name, parentRel)
		}
		t := time.Unix(c.mtime, 0).UTC()
		effTags := hostEffectiveTagsFromMap(m, c.rel, allTags[c.mount])
		node := &Node{
			ID:        hostEntryID(m.Name, c.rel),
			ParentID:  &pid,
			Kind:      c.kind,
			Name:      c.name,
			Size:      c.size,
			Mime:      c.mime,
			CreatedAt: t,
			UpdatedAt: t,
			Tags:      effTags,
		}
		if c.sim > 0 {
			node.Indexed = IndexIndexed
		}
		loc := m.Name
		locID := m.AnchorID
		if parentRel != "" {
			loc = m.Name + "/" + parentRel
			locID = hostEntryID(m.Name, parentRel)
		}
		snips := []Snippet{}
		if c.content != "" {
			sn := cleanDocSnippet(c.name, c.content, q)
			if sn != "" {
				snips = []Snippet{{Text: sn, Modality: "text"}}
			}
		}
		displayTitle := extractDisplayTitle(c.name, c.rel, c.kind, c.content)
		if c.kind == "file" && isOpaqueMediaFilename(c.name) {
			var desc, tmpl, ocr, musicJSON string
			if s.DB.QueryRow(ctx, `SELECT description, template_name, ocr_text, music_json FROM node_enrichments WHERE mount = $1 AND rel_path = $2`, c.mount, c.rel).Scan(&desc, &tmpl, &ocr, &musicJSON) == nil {
				var mTitle string
				if musicJSON != "" {
					var mi MusicTrackInfo
					if json.Unmarshal([]byte(musicJSON), &mi) == nil {
						mTitle = mi.Title
					}
				}
				displayTitle = buildRichDisplayTitle(c.name, c.rel, c.kind, c.content, desc, tmpl, ocr, mTitle)
			}
		}
		var moment *MatchedMoment
		if c.kind == "file" && len(words) > 0 {
			moment = s.findMatchingMoment(ctx, c.mount, c.rel, words)
		}
		relScore := c.score / maxScore
		if c.sim > relScore {
			relScore = c.sim
		}
		if allowCollapse && c.kind == "file" && parentRel != "" && isGenericDocName(c.name) {
			folderHitIdx[c.mount+"|"+parentRel] = len(hits)
		}
		hits = append(hits, SearchHit{
			Node:          node,
			Score:         c.score / maxScore,
			Relevance:     relScore,
			Match:         c.match,
			DisplayTitle:  displayTitle,
			Snippets:      snips,
			MatchedMoment: moment,
			Location:      &PathSegment{ID: &locID, Name: loc},
		})
		regRels[m.Name] = append(regRels[m.Name], c.rel)
		if len(hits) >= limit {
			break
		}
	}
	for mname, rels := range regRels {
		s.registerHostEntries(ctx, mname, rels)
	}
	return hits, usedSemantic, true
}


// stripYAMLFrontmatter returns (frontmatter_title, frontmatter_summary, body_without_fm).
func splitFrontmatter(content string) (string, string, string) {
	s := strings.TrimPrefix(content, "\xef\xbb\xbf")
	if !strings.HasPrefix(s, "---\n") && !strings.HasPrefix(s, "---\r\n") {
		return "", "", content
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(s, "---\r\n"), "---\n")
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return "", "", content
	}
	fmBlock := rest[:endIdx]
	after := rest[endIdx+4:]
	after = strings.TrimLeft(after, "\r\n")

	title := ""
	var author, tags []string
	inTags := false
	for _, raw := range strings.Split(fmBlock, "\n") {
		ln := strings.TrimSpace(raw)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		if inTags && strings.HasPrefix(ln, "- ") {
			v := strings.Trim(strings.TrimSpace(ln[2:]), "\"'")
			if v != "" {
				tags = append(tags, v)
			}
			continue
		}
		inTags = false
		if k, v, ok := strings.Cut(ln, ":"); ok {
			k = strings.ToLower(strings.TrimSpace(k))
			v = strings.Trim(strings.TrimSpace(v), "\"'")
			switch k {
			case "title":
				if v != "" {
					title = v
				}
			case "author":
				if v != "" && !strings.EqualFold(v, "unknown") {
					author = append(author, v)
				}
			case "tags":
				if v == "" {
					inTags = true
				}
			}
		}
	}
	var sumParts []string
	if len(author) > 0 {
		sumParts = append(sumParts, strings.Join(author, ", "))
	}
	if len(tags) > 0 {
		if len(tags) > 5 {
			tags = tags[:5]
		}
		sumParts = append(sumParts, strings.Join(tags, " · "))
	}
	return title, strings.Join(sumParts, " — "), after
}

func isGenericDocName(name string) bool {
	base := strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
	switch base {
	case "readme", "index", "notes", "note", "lyrics", "metadata", "meta", "info", "summary", "about", "spec", "doc", "docs", "overview", "main", "content":
		return true
	}
	return false
}

func stripMarkdownInline(s string) string {
	// Convert [label](url) -> label, and also clean truncated/multiline [label](http... fragments
	for {
		a := strings.IndexByte(s, '[')
		if a < 0 {
			break
		}
		b := strings.Index(s[a:], "](")
		if b < 0 {
			break
		}
		b += a
		c := strings.IndexByte(s[b+2:], ')')
		if c < 0 {
			// Truncated URL at end of line: drop ](url...
			s = s[:a] + s[a+1:b]
			break
		}
		c += b + 2
		s = s[:a] + s[a+1:b] + s[c+1:]
	}
	// Clean any stray ](https://...) fragment left from multiline markdown links
	for {
		idx := strings.Index(s, "](http")
		if idx < 0 {
			break
		}
		end := strings.IndexByte(s[idx+2:], ')')
		if end < 0 {
			s = s[:idx]
			break
		}
		s = s[:idx] + s[idx+2+end+1:]
	}
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = strings.ReplaceAll(s, "~~", "")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "*", "")
	return s
}

func extractDisplayTitle(name, rel, kind, content string) string {
	if kind == "folder" {
		return name
	}
	parent := path.Base(path.Dir(rel))
	if parent == "." || parent == "/" {
		parent = ""
	}
	if content != "" && isHostTextExt(name) {
		fmTitle, _, body := splitFrontmatter(content)
		if fmTitle != "" {
			return fmTitle
		}
		for _, raw := range strings.Split(body, "\n") {
			ln := strings.TrimSpace(raw)
			if ln == "" {
				continue
			}
			if strings.HasPrefix(ln, "# ") {
				h := strings.TrimSpace(stripMarkdownInline(strings.TrimPrefix(ln, "# ")))
				if h != "" {
					return h
				}
			}
			break
		}
	}
	if isGenericDocName(name) && parent != "" {
		return parent
	}
	return name
}

func cleanDocSnippet(name, content, q string) string {
	if content == "" {
		return ""
	}
	_, fmSummary, body := splitFrontmatter(content)
	body = stripMarkdownInline(body)
	var cleanLines []string
	skippedHeading := false
	for _, raw := range strings.Split(body, "\n") {
		ln := strings.TrimSpace(raw)
		if ln == "" || ln == "---" || ln == "***" {
			continue
		}
		// Skip the top H1 heading since it is already shown as the DisplayTitle
		if !skippedHeading && strings.HasPrefix(ln, "# ") {
			skippedHeading = true
			continue
		}
		// Skip boilerplate metadata bullet lines that repeat title/source URLs
		if strings.HasPrefix(ln, "- **Title:**") || strings.HasPrefix(ln, "- **Source:**") || strings.HasPrefix(ln, "- **Last Modified:**") || strings.HasPrefix(ln, "- **Audio Recording:**") {
			continue
		}
		if strings.HasPrefix(ln, "## ") {
			ln = strings.TrimPrefix(ln, "## ")
			if strings.EqualFold(ln, "About & Notes") {
				continue
			}
		} else if strings.HasPrefix(ln, "### ") {
			ln = strings.TrimPrefix(ln, "### ")
		} else if strings.HasPrefix(ln, "- ") {
			ln = strings.TrimPrefix(ln, "- ")
		} else if strings.HasPrefix(ln, "> ") {
			ln = strings.TrimPrefix(ln, "> ")
		}
		ln = strings.TrimSpace(stripMarkdownInline(ln))
		if ln != "" {
			cleanLines = append(cleanLines, ln)
		}
	}
	prose := strings.Join(cleanLines, " · ")
	if prose == "" {
		prose = fmSummary
	} else if fmSummary != "" && strings.EqualFold(name, "metadata.md") && len(prose) < 90 {
		prose = fmSummary + " — " + prose
	}
	if prose == "" {
		return ""
	}
	return excerpt(prose, q)
}

func hostFTSMime(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".md" || ext == ".markdown" || ext == ".mdx" {
		return "text/markdown"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		if i := strings.IndexByte(t, ';'); i > 0 {
			return strings.TrimSpace(t[:i])
		}
		return t
	}
	return "application/octet-stream"
}
