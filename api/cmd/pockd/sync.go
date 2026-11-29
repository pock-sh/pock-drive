package main

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type syncEntry struct {
	RelPath string
	AbsPath string // local full path OR remote node ID
	Size    int64
	ModTime time.Time
	Node    Node
}

// isRemoteSpec detects "remote:/path", ":/path", or "@profile:/path".
func parseRemoteSpec(s string) (profile, remotePath string, isRemote bool) {
	if strings.HasPrefix(s, ":") {
		return "", strings.TrimPrefix(s, ":"), true
	}
	// Avoid matching Windows drive letters like C:\foo
	if idx := strings.Index(s, ":"); idx > 1 && !strings.Contains(s[:idx], "/") && !strings.Contains(s[:idx], "\\") {
		lhs := strings.TrimPrefix(s[:idx], "@")
		rhs := s[idx+1:]
		if lhs == "remote" || lhs == "drive" || lhs == "pock" {
			return "", rhs, true
		}
		return lhs, rhs, true
	}
	return "", "", false
}

func matchAnyGlob(rel string, patterns []string) bool {
	base := filepath.Base(rel)
	for _, pat := range patterns {
		if ok, _ := filepath.Match(pat, base); ok {
			return true
		}
		if ok, _ := filepath.Match(pat, rel); ok {
			return true
		}
		if strings.Contains(rel, "/"+strings.Trim(pat, "/")+"/") {
			return true
		}
	}
	return false
}

func walkLocalSync(root string, excludes []string) (map[string]syncEntry, error) {
	out := make(map[string]syncEntry)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		name := d.Name()
		if name == ".DS_Store" || strings.HasSuffix(name, ".pockpart") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if matchAnyGlob(relSlash, excludes) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[relSlash] = syncEntry{
			RelPath: relSlash,
			AbsPath: p,
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
		}
		return nil
	})
	return out, err
}

func walkRemoteSync(ctx context.Context, c *Client, folderID, prefix string, excludes []string, out map[string]syncEntry, folders map[string]string) error {
	items, err := c.ListChildren(ctx, folderID)
	if err != nil {
		return err
	}
	for _, it := range items {
		rel := it.Name
		if prefix != "" {
			rel = prefix + "/" + it.Name
		}
		if matchAnyGlob(rel, excludes) {
			continue
		}
		if it.Kind == "folder" {
			folders[rel] = it.ID
			if err := walkRemoteSync(ctx, c, it.ID, rel, excludes, out, folders); err != nil {
				return err
			}
			continue
		}
		t, _ := time.Parse(time.RFC3339Nano, it.UpdatedAt)
		if t.IsZero() {
			t, _ = time.Parse(time.RFC3339, it.UpdatedAt)
		}
		out[rel] = syncEntry{
			RelPath: rel,
			AbsPath: it.ID,
			Size:    it.Size,
			ModTime: t.UTC(),
			Node:    it,
		}
	}
	return nil
}

func ensureRemoteDirPath(ctx context.Context, c *Client, rootID, relDir string, cache map[string]string, mu *sync.Mutex) (string, error) {
	relDir = strings.Trim(path.Clean(relDir), "/.")
	if relDir == "" {
		return rootID, nil
	}
	mu.Lock()
	if id, ok := cache[relDir]; ok {
		mu.Unlock()
		return id, nil
	}
	mu.Unlock()

	parts := strings.Split(relDir, "/")
	curID := rootID
	var built string
	for _, seg := range parts {
		if built == "" {
			built = seg
		} else {
			built = built + "/" + seg
		}
		mu.Lock()
		if id, ok := cache[built]; ok {
			curID = id
			mu.Unlock()
			continue
		}
		mu.Unlock()

		// Check if folder exists or create it
		children, err := c.ListChildren(ctx, curID)
		if err != nil {
			return "", err
		}
		var foundID string
		for _, ch := range children {
			if ch.Kind == "folder" && ch.Name == seg {
				foundID = ch.ID
				break
			}
		}
		if foundID == "" {
			var created Node
			if err := c.doJSON(ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(curID)+"/folders", map[string]any{
				"name":     seg,
				"conflict": "fail",
			}, &created); err != nil {
				// Race with another worker creating same dir: re-list once
				children2, err2 := c.ListChildren(ctx, curID)
				if err2 == nil {
					for _, ch := range children2 {
						if ch.Kind == "folder" && ch.Name == seg {
							foundID = ch.ID
							break
						}
					}
				}
				if foundID == "" {
					return "", err
				}
			} else {
				foundID = created.ID
			}
		}
		mu.Lock()
		cache[built] = foundID
		mu.Unlock()
		curID = foundID
	}
	return curID, nil
}

func cmdSync(ctx context.Context, c *Client, cfg *CLIConfig, args []string) error {
	dryRun := false
	delExtra := false
	watch := false
	concurrency := 4
	var bwLimit int64
	var excludes []string
	var pos []string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-n", "--dry-run":
			dryRun = true
		case "--delete":
			delExtra = true
		case "--watch", "-w":
			watch = true
		case "-c", "--concurrency":
			if i+1 < len(args) {
				i++
				fmt.Sscanf(args[i], "%d", &concurrency)
			}
		case "--bwlimit":
			if i+1 < len(args) {
				i++
				bwLimit = parseByteRate(args[i])
			}
		case "--exclude", "-x":
			if i+1 < len(args) {
				i++
				excludes = append(excludes, args[i])
			}
		default:
			if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}
	if len(pos) < 2 {
		return fmt.Errorf("usage: pockd sync [--dry-run] [--delete] [--watch] [--concurrency N] [--bwlimit 10MB] [--exclude glob] <src> <dst>\n  Push: pockd sync ./local remote:/Backups\n  Pull: pockd sync remote:/Backups ./local")
	}

	srcProf, srcRemote, srcIsRem := parseRemoteSpec(pos[0])
	dstProf, dstRemote, dstIsRem := parseRemoteSpec(pos[1])

	// Convenience: if neither uses ":", infer push when pos[0] exists locally
	if !srcIsRem && !dstIsRem {
		if _, err := os.Stat(pos[0]); err == nil {
			dstIsRem = true
			dstRemote = pos[1]
		} else {
			srcIsRem = true
			srcRemote = pos[0]
		}
	}
	if srcIsRem && dstIsRem {
		return fmt.Errorf("sync requires one local path and one remote path (use remote:/path)")
	}

	// Switch client if a specific profile prefix like work:/path was given
	profName := srcProf
	if dstProf != "" {
		profName = dstProf
	}
	if profName != "" && cfg != nil {
		if prof, err := resolveProfile(cfg, profName, ""); err == nil {
			c = newClient(prof)
		}
	}

	push := dstIsRem
	localDir := pos[0]
	remotePath := dstRemote
	if !push {
		localDir = pos[1]
		remotePath = srcRemote
	}
	if remotePath == "" {
		remotePath = "/"
	}

	runOnce := func() error {
		return executeSyncOnce(ctx, c, push, localDir, remotePath, dryRun, delExtra, concurrency, bwLimit, excludes)
	}

	if err := runOnce(); err != nil {
		return err
	}
	if !watch {
		return nil
	}
	fmt.Printf("  %s Watching %s ↔ %s (Ctrl+C to stop)...\n", cCyan("◉"), localDir, remotePath)
	tk := time.NewTicker(3 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tk.C:
			if err := runOnce(); err != nil {
				fmt.Fprintf(os.Stderr, "  %s sync watch error: %v\n", cYellow("!"), err)
			}
		}
	}
}

func executeSyncOnce(
	ctx context.Context,
	c *Client,
	push bool,
	localDir, remotePath string,
	dryRun, delExtra bool,
	concurrency int,
	bwLimit int64,
	excludes []string,
) error {
	if push {
		if st, err := os.Stat(localDir); err != nil || !st.IsDir() {
			return fmt.Errorf("local source %q must be an existing directory", localDir)
		}
	} else {
		if !dryRun {
			if err := os.MkdirAll(localDir, 0o755); err != nil {
				return err
			}
		}
	}

	remoteNode, err := c.ResolveNode(ctx, remotePath)
	if err != nil {
		if push && dryRun && !isUUIDLike(remotePath) {
			// Destination does not exist yet: preview all local files as additions
			remoteNode = nil
		} else if push && !dryRun && !isUUIDLike(remotePath) {
			if mkErr := cmdMkdir(ctx, c, []string{remotePath}); mkErr != nil {
				return err
			}
			remoteNode, err = c.ResolveNode(ctx, remotePath)
			if err != nil {
				return err
			}
		} else {
			return err
		}
	}

	localMap := make(map[string]syncEntry)
	if _, err := os.Stat(localDir); err == nil {
		localMap, err = walkLocalSync(localDir, excludes)
		if err != nil {
			return err
		}
	}

	remoteMap := make(map[string]syncEntry)
	remoteFolders := make(map[string]string)
	if remoteNode != nil {
		if err := walkRemoteSync(ctx, c, remoteNode.ID, "", excludes, remoteMap, remoteFolders); err != nil {
			return err
		}
	}

	type syncAction struct {
		op    string // "add", "update", "delete"
		rel   string
		entry syncEntry
	}
	var actions []syncAction
	unchanged := 0
	var transferBytes int64

	if push {
		for rel, le := range localMap {
			re, exists := remoteMap[rel]
			if !exists {
				actions = append(actions, syncAction{op: "add", rel: rel, entry: le})
				transferBytes += le.Size
			} else if re.Size != le.Size || le.ModTime.After(re.ModTime.Add(2*time.Second)) {
				actions = append(actions, syncAction{op: "update", rel: rel, entry: le})
				transferBytes += le.Size
			} else {
				unchanged++
			}
		}
		if delExtra {
			for rel, re := range remoteMap {
				if _, exists := localMap[rel]; !exists {
					actions = append(actions, syncAction{op: "delete", rel: rel, entry: re})
				}
			}
		}
	} else {
		for rel, re := range remoteMap {
			le, exists := localMap[rel]
			if !exists {
				actions = append(actions, syncAction{op: "add", rel: rel, entry: re})
				transferBytes += re.Size
			} else if le.Size != re.Size || re.ModTime.After(le.ModTime.Add(2*time.Second)) {
				actions = append(actions, syncAction{op: "update", rel: rel, entry: re})
				transferBytes += re.Size
			} else {
				unchanged++
			}
		}
		if delExtra {
			for rel, le := range localMap {
				if _, exists := remoteMap[rel]; !exists {
					actions = append(actions, syncAction{op: "delete", rel: rel, entry: le})
				}
			}
		}
	}

	sort.Slice(actions, func(i, j int) bool { return actions[i].rel < actions[j].rel })

	adds, updates, dels := 0, 0, 0
	for _, a := range actions {
		switch a.op {
		case "add":
			adds++
		case "update":
			updates++
		case "delete":
			dels++
		}
	}

	if len(actions) == 0 {
		if globalJSON {
			return printJSON(map[string]any{"ok": true, "unchanged": unchanged, "added": 0, "updated": 0, "deleted": 0})
		}
		fmt.Printf("  %s Already in sync (%d files unchanged)\n", cGreen("✓"), unchanged)
		return nil
	}

	if dryRun {
		if globalJSON {
			return printJSON(map[string]any{
				"dry_run":   true,
				"added":     adds,
				"updated":   updates,
				"deleted":   dels,
				"unchanged": unchanged,
				"bytes":     transferBytes,
			})
		}
		dirLabel := "push →"
		if !push {
			dirLabel = "pull ←"
		}
		fmt.Printf("  %s %s (%d add, %d update, %d delete, %d unchanged, %s)\n",
			cYellow("DRY RUN"), dirLabel, adds, updates, dels, unchanged, humanSize(transferBytes))
		for _, a := range actions {
			switch a.op {
			case "add":
				fmt.Printf("  %s %s (%s)\n", cGreen("+"), a.rel, cDim(humanSize(a.entry.Size)))
			case "update":
				fmt.Printf("  %s %s (%s)\n", cCyan("~"), a.rel, cDim(humanSize(a.entry.Size)))
			case "delete":
				fmt.Printf("  %s %s\n", cRed("-"), a.rel)
			}
		}
		return nil
	}

	var transferOps, deleteOps []syncAction
	for _, a := range actions {
		if a.op == "delete" {
			deleteOps = append(deleteOps, a)
		} else {
			transferOps = append(transferOps, a)
		}
	}

	dirTitle := "Sync Push → " + remotePath
	if !push {
		dirTitle = "Sync Pull ← " + remotePath
	}
	board := NewTransferBoard(dirTitle, fmt.Sprintf("☁ HTTPS ×%d · Resumable", concurrency), len(transferOps), transferBytes)
	rl := newRateLimiter(bwLimit)
	hc := &http.Client{Timeout: 0}

	var dirMu sync.Mutex
	jobCh := make(chan syncAction, len(transferOps))
	for _, op := range transferOps {
		jobCh <- op
	}
	close(jobCh)

	workers := concurrency
	if workers < 1 {
		workers = 4
	}
	if workers > len(transferOps) && len(transferOps) > 0 {
		workers = len(transferOps)
	}
	var errMu sync.Mutex
	var errs []string
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for op := range jobCh {
				if ctx.Err() != nil {
					return
				}
				st := board.AddStream(op.rel, op.entry.Size)
				var err error
				if push {
					relDir := path.Dir(op.rel)
					parentID, derr := ensureRemoteDirPath(ctx, c, remoteNode.ID, relDir, remoteFolders, &dirMu)
					if derr != nil {
						err = derr
					} else {
						_, err = uploadFileCore(ctx, c, op.entry.AbsPath, parentID, "new_version", nil, "", 2, rl, board, st)
					}
				} else {
					dest := filepath.Join(localDir, filepath.FromSlash(op.rel))
					dlURL := c.BaseURL + "/api/v1/nodes/" + url.PathEscape(op.entry.Node.ID) + "/download"
					_, _, err = downloadURLResumable(ctx, hc, dlURL, c.Token, dest, op.entry.Size, true, rl, board, st)
				}
				board.FinishStream(st, err)
				if err != nil {
					errMu.Lock()
					errs = append(errs, fmt.Sprintf("%s: %v", op.rel, err))
					errMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	board.Close()

	// Process deletions after transfers succeed
	for _, op := range deleteOps {
		if push {
			_ = c.doJSON(ctx, http.MethodDelete, "/api/v1/nodes/"+url.PathEscape(op.entry.Node.ID), nil, nil)
		} else {
			_ = os.Remove(op.entry.AbsPath)
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("sync finished with %d error(s):\n  %s", len(errs), strings.Join(errs, "\n  "))
	}
	if globalJSON {
		return printJSON(map[string]any{
			"ok":        true,
			"added":     adds,
			"updated":   updates,
			"deleted":   dels,
			"unchanged": unchanged,
			"bytes":     transferBytes,
		})
	}
	fmt.Printf("  %s Synced %s (%d added, %d updated, %d deleted, %d unchanged)\n",
		cGreen("✓"), humanSize(transferBytes), adds, updates, dels, unchanged)
	return nil
}
