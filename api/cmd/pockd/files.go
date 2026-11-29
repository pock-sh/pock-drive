package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

func cmdLS(ctx context.Context, c *Client, args []string) error {
	var target, sortBy string
	showIDs := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-a", "--ids":
			showIDs = true
		case "-l":
			// default output is already rich table
		case "--sort":
			if i+1 < len(args) {
				i++
				sortBy = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") && target == "" {
				target = args[i]
			}
		}
	}
	node, err := c.ResolveNode(ctx, target)
	if err != nil {
		return err
	}
	if node.Kind != "folder" {
		if globalJSON {
			return printJSON(node)
		}
		fmt.Printf("  %s  %s  %s\n", nodeIcon(*node), cBold(node.Name), humanSize(node.Size))
		return nil
	}
	items, err := c.ListChildren(ctx, node.ID)
	if err != nil {
		return err
	}
	sort.Slice(items, func(i, j int) bool {
		if (items[i].Kind == "folder") != (items[j].Kind == "folder") {
			return items[i].Kind == "folder"
		}
		switch sortBy {
		case "size":
			return items[i].Size > items[j].Size
		case "date", "time":
			return items[i].UpdatedAt > items[j].UpdatedAt
		default:
			return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
		}
	})
	if globalJSON {
		return printJSON(items)
	}
	if len(items) == 0 {
		fmt.Println(cDim("  (empty folder)"))
		return nil
	}
	for _, it := range items {
		sizeStr := cDim("   dir")
		if it.Kind != "folder" {
			sizeStr = fmt.Sprintf("%9s", humanSize(it.Size))
		}
		ts := shortDate(it.UpdatedAt)
		name := it.Name
		if it.Kind == "folder" {
			name = cBold(cCyan(name + "/"))
		}
		name = osc8Link(c.BaseURL+"/f/"+url.PathEscape(it.ID), name)
		if showIDs {
			fmt.Printf("  %s  %s  %s  %-38s  %s\n", nodeIcon(it), sizeStr, cDim(ts), cDim(it.ID), name)
		} else {
			fmt.Printf("  %s  %s  %s  %s\n", nodeIcon(it), sizeStr, cDim(ts), name)
		}
	}
	return nil
}

func cmdTree(ctx context.Context, c *Client, args []string) error {
	target := "/"
	maxDepth := 3
	for i := 0; i < len(args); i++ {
		if args[i] == "--depth" || args[i] == "-d" {
			if i+1 < len(args) {
				i++
				fmt.Sscanf(args[i], "%d", &maxDepth)
			}
		} else if !strings.HasPrefix(args[i], "-") {
			target = args[i]
		}
	}
	root, err := c.ResolveNode(ctx, target)
	if err != nil {
		return err
	}
	fmt.Printf("  %s\n", cBold(cCyan(root.Name)))
	return walkTree(ctx, c, root.ID, "  ", 1, maxDepth)
}

func walkTree(ctx context.Context, c *Client, folderID, prefix string, depth, maxDepth int) error {
	if depth > maxDepth {
		return nil
	}
	items, err := c.ListChildren(ctx, folderID)
	if err != nil {
		return err
	}
	sort.Slice(items, func(i, j int) bool {
		if (items[i].Kind == "folder") != (items[j].Kind == "folder") {
			return items[i].Kind == "folder"
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	for idx, it := range items {
		last := idx == len(items)-1
		branch := "├── "
		nextPrefix := prefix + "│   "
		if last {
			branch = "└── "
			nextPrefix = prefix + "    "
		}
		label := it.Name
		if it.Kind == "folder" {
			label = cBold(cCyan(label + "/"))
		} else {
			label = fmt.Sprintf("%s %s", label, cDim("("+humanSize(it.Size)+")"))
		}
		fmt.Printf("%s%s%s\n", prefix, branch, label)
		if it.Kind == "folder" && depth < maxDepth {
			_ = walkTree(ctx, c, it.ID, nextPrefix, depth+1, maxDepth)
		}
	}
	return nil
}

func cmdStat(ctx context.Context, c *Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pockd stat <path|id>")
	}
	n, err := c.ResolveNode(ctx, args[0])
	if err != nil {
		return err
	}
	if globalJSON {
		return printJSON(n)
	}
	fmt.Printf("  Name:    %s\n", cBold(n.Name))
	fmt.Printf("  ID:      %s\n", cDim(n.ID))
	fmt.Printf("  Kind:    %s\n", n.Kind)
	if n.Mime != "" {
		fmt.Printf("  MIME:    %s\n", n.Mime)
	}
	if n.Kind != "folder" {
		fmt.Printf("  Size:    %s (%d bytes)\n", humanSize(n.Size), n.Size)
	}
	if n.UpdatedAt != "" {
		fmt.Printf("  Updated: %s\n", n.UpdatedAt)
	}
	if len(n.Tags) > 0 {
		fmt.Printf("  Tags:    %s\n", strings.Join(n.TagStrings(), ", "))
	}
	return nil
}

func cmdMkdir(ctx context.Context, c *Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pockd mkdir <path>")
	}
	target := strings.Trim(args[0], "/")
	if target == "" {
		return fmt.Errorf("invalid folder path")
	}
	parts := strings.Split(target, "/")
	curID, err := c.RootID(ctx)
	if err != nil {
		return err
	}
	var last *Node
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		items, err := c.ListChildren(ctx, curID)
		if err != nil {
			return err
		}
		var existing *Node
		for i := range items {
			if items[i].Name == seg && items[i].Kind == "folder" {
				existing = &items[i]
				break
			}
		}
		if existing != nil {
			curID = existing.ID
			last = existing
			continue
		}
		var created Node
		err = c.doJSON(ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(curID)+"/folders", map[string]any{
			"name":     seg,
			"conflict": "fail",
		}, &created)
		if err != nil {
			return err
		}
		curID = created.ID
		last = &created
	}
	if globalJSON {
		return printJSON(last)
	}
	fmt.Printf("  %s Created /%s %s\n", cGreen("✓"), target, cDim("("+last.ID+")"))
	return nil
}

func cmdMV(ctx context.Context, c *Client, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: pockd mv <src-path|id> <new-name-or-dest-path>")
	}
	src, err := c.ResolveNode(ctx, args[0])
	if err != nil {
		return err
	}
	dstRaw := args[1]
	patch := map[string]any{}
	// If dst resolves to an existing folder, move into it; otherwise rename (or move+rename)
	if dstNode, err := c.ResolveNode(ctx, dstRaw); err == nil && dstNode.Kind == "folder" {
		patch["parent_id"] = dstNode.ID
	} else if strings.Contains(dstRaw, "/") {
		parentPath := path.Dir(strings.Trim(dstRaw, "/"))
		newName := path.Base(strings.Trim(dstRaw, "/"))
		if parentPath != "." && parentPath != "" {
			pNode, err := c.ResolveNode(ctx, parentPath)
			if err != nil {
				return err
			}
			patch["parent_id"] = pNode.ID
		}
		patch["name"] = newName
	} else {
		patch["name"] = dstRaw
	}
	var updated Node
	if err := c.doJSON(ctx, http.MethodPatch, "/api/v1/nodes/"+url.PathEscape(src.ID), patch, &updated); err != nil {
		return err
	}
	if globalJSON {
		return printJSON(updated)
	}
	fmt.Printf("  %s Moved %s -> %s\n", cGreen("✓"), src.Name, cBold(updated.Name))
	return nil
}

func cmdRM(ctx context.Context, c *Client, args []string) error {
	purge := false
	var targets []string
	for _, a := range args {
		if a == "--purge" || a == "-f" {
			purge = true
		} else if !strings.HasPrefix(a, "-") {
			targets = append(targets, a)
		}
	}
	if len(targets) == 0 {
		return fmt.Errorf("usage: pockd rm [--purge] <path|id> [...]")
	}
	for _, t := range targets {
		n, err := c.ResolveNode(ctx, t)
		if err != nil {
			return err
		}
		if err := c.doJSON(ctx, http.MethodDelete, "/api/v1/nodes/"+url.PathEscape(n.ID), nil, nil); err != nil {
			return err
		}
		if purge {
			_ = c.doJSON(ctx, http.MethodDelete, "/api/v1/trash/"+url.PathEscape(n.ID), nil, nil)
		}
		if !globalJSON {
			act := "Trashed"
			if purge {
				act = "Deleted permanently"
			}
			fmt.Printf("  %s %s %s\n", cGreen("✓"), act, n.Name)
		}
	}
	if globalJSON {
		return printJSON(map[string]any{"ok": true, "count": len(targets), "purged": purge})
	}
	return nil
}

func cmdCat(ctx context.Context, c *Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pockd cat <path|id>")
	}
	n, err := c.ResolveNode(ctx, args[0])
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/v1/nodes/"+url.PathEscape(n.ID)+"/content", nil)
	if err != nil {
		return err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, n.Name)
	}
	_, err = io.Copy(os.Stdout, resp.Body)
	return err
}

func cmdGet(ctx context.Context, c *Client, args []string) error {
	asZip := false
	recursive := false
	resume := true
	concurrency := 4
	var bwLimit int64
	var password string
	var pos []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--zip":
			asZip = true
		case "-r", "--recursive":
			recursive = true
		case "--no-resume":
			resume = false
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
		case "-p", "--password":
			if i+1 < len(args) {
				i++
				password = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}
	if len(pos) == 0 {
		return fmt.Errorf("usage: pockd get [-r] [--zip] [--no-resume] [--concurrency N] [--bwlimit 10MB] [--password pw] <remote|share-url> [local]")
	}
	if _, _, ok := parsePublicShareURL(pos[0]); ok {
		destArg := ""
		if len(pos) > 1 {
			destArg = pos[1]
		}
		return downloadPublicShareURL(ctx, pos[0], destArg, password, asZip, resume, bwLimit)
	}
	if c == nil {
		return fmt.Errorf("not logged in — run: pockd login <server-url>")
	}

	n, err := c.ResolveNode(ctx, pos[0])
	if err != nil {
		return err
	}
	if n.Kind == "folder" && recursive && !asZip {
		destDir := n.Name
		if len(pos) > 1 {
			destDir = pos[1]
		}
		return executeSyncOnce(ctx, c, false, destDir, pos[0], false, false, concurrency, bwLimit, nil)
	}
	if n.Kind == "folder" {
		asZip = true
	}
	endpoint := c.BaseURL + "/api/v1/nodes/" + url.PathEscape(n.ID) + "/download"
	defaultName := n.Name
	if asZip {
		endpoint = c.BaseURL + "/api/v1/nodes/" + url.PathEscape(n.ID) + "/zip"
		if !strings.HasSuffix(defaultName, ".zip") {
			defaultName += ".zip"
		}
	}
	dest := defaultName
	if len(pos) > 1 {
		dest = pos[1]
		if st, err := os.Stat(dest); err == nil && st.IsDir() {
			dest = filepath.Join(dest, defaultName)
		}
	}

	board := NewTransferBoard("Download ← "+n.Name, "☁ HTTPS · Resumable", 1, n.Size)
	st := board.AddStream(filepath.Base(dest), n.Size)
	rl := newRateLimiter(bwLimit)
	nBytes, resumed, err := downloadURLResumable(ctx, &http.Client{Timeout: 0}, endpoint, c.Token, dest, n.Size, resume, rl, board, st)
	board.FinishStream(st, err)
	board.Close()
	if err != nil {
		return err
	}
	if globalJSON {
		return printJSON(map[string]any{"ok": true, "file": dest, "bytes": nBytes, "resumed": resumed})
	}
	fmt.Printf("  %s Saved -> %s (%s)\n", cGreen("✓"), cBold(dest), humanSize(nBytes))
	return nil
}

func cmdPut(ctx context.Context, c *Client, args []string) error {
	conflict := "rename"
	recursive := false
	concurrency := 4
	var bwLimit int64
	var password string
	var tags []string
	var pos []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-r", "--recursive":
			recursive = true
		case "--conflict":
			if i+1 < len(args) {
				i++
				conflict = args[i]
			}
		case "--tag", "-t":
			if i+1 < len(args) {
				i++
				tags = append(tags, args[i])
			}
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
		case "-p", "--password":
			if i+1 < len(args) {
				i++
				password = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") || args[i] == "-" {
				pos = append(pos, args[i])
			}
		}
	}
	if len(pos) == 0 {
		return fmt.Errorf("usage: pockd put [-r] [--concurrency N] [--bwlimit 10MB] [--conflict rename|new_version|fail] [--tag name] <local> [remote|share-url]")
	}
	localPath := pos[0]
	remoteDir := "/"
	if len(pos) > 1 {
		remoteDir = pos[1]
	}

	if _, _, ok := parsePublicShareURL(remoteDir); ok {
		return uploadPublicShareURL(ctx, localPath, remoteDir, password, concurrency, bwLimit)
	}
	if c == nil {
		return fmt.Errorf("not logged in — run: pockd login <server-url>")
	}

	// Stdin pipe upload: `echo hi | pockd put - /notes/hi.txt`
	if localPath == "-" {
		if remoteDir == "/" || strings.HasSuffix(remoteDir, "/") {
			remoteDir = strings.TrimRight(remoteDir, "/") + "/stdin.txt"
		}
		fileName := path.Base(remoteDir)
		parentPath := path.Dir(remoteDir)
		parentNode, err := c.ResolveNode(ctx, parentPath)
		if err != nil {
			if !isUUIDLike(parentPath) {
				if mkErr := cmdMkdir(ctx, c, []string{parentPath}); mkErr != nil {
					return err
				}
				parentNode, err = c.ResolveNode(ctx, parentPath)
				if err != nil {
					return err
				}
			} else {
				return err
			}
		}
		tmpDir, err := os.MkdirTemp("", "pockd-stdin-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmpDir)
		tmpFile := filepath.Join(tmpDir, fileName)
		f, err := os.Create(tmpFile)
		if err != nil {
			return err
		}
		nBytes, err := io.Copy(f, os.Stdin)
		_ = f.Close()
		if err != nil {
			return err
		}
		board := NewTransferBoard("Upload stdin → "+fileName, "☁ HTTPS · Stdin Pipe", 1, nBytes)
		stream := board.AddStream(fileName, nBytes)
		rl := newRateLimiter(bwLimit)
		n, err := uploadFileCore(ctx, c, tmpFile, parentNode.ID, conflict, tags, "", concurrency, rl, board, stream)
		board.FinishStream(stream, err)
		board.Close()
		if err != nil {
			return err
		}
		if globalJSON {
			return printJSON(n)
		}
		fmt.Printf("  %s Uploaded %s (%s) from stdin %s\n", cGreen("✓"), cBold(n.Name), humanSize(n.Size), cDim("id="+n.ID))
		return nil
	}

	st, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	parentNode, err := c.ResolveNode(ctx, remoteDir)
	if err != nil {
		if !isUUIDLike(remoteDir) {
			if mkErr := cmdMkdir(ctx, c, []string{remoteDir}); mkErr != nil {
				return err
			}
			parentNode, err = c.ResolveNode(ctx, remoteDir)
			if err != nil {
				return err
			}
		} else {
			return err
		}
	}

	if st.IsDir() {
		if !recursive {
			return fmt.Errorf("%s is a directory — pass -r to upload recursively (or use pockd sync)", localPath)
		}
		targetRemote := strings.TrimRight(remoteDir, "/") + "/" + filepath.Base(localPath)
		return executeSyncOnce(ctx, c, true, localPath, targetRemote, false, false, concurrency, bwLimit, nil)
	}

	board := NewTransferBoard("Upload → "+parentNode.Name, fmt.Sprintf("☁ HTTPS ×%d · Resumable", concurrency), 1, st.Size())
	stream := board.AddStream(filepath.Base(localPath), st.Size())
	rl := newRateLimiter(bwLimit)
	n, err := uploadFileCore(ctx, c, localPath, parentNode.ID, conflict, tags, "", concurrency, rl, board, stream)
	board.FinishStream(stream, err)
	board.Close()
	if err != nil {
		return err
	}
	if globalJSON {
		return printJSON(n)
	}
	fmt.Printf("  %s Uploaded %s (%s) %s\n", cGreen("✓"), cBold(n.Name), humanSize(n.Size), cDim("id="+n.ID))
	return nil
}

func cmdOpen(ctx context.Context, c *Client, args []string) error {
	target := "/"
	if len(args) > 0 {
		target = args[0]
	}
	n, err := c.ResolveNode(ctx, target)
	if err != nil {
		return err
	}
	u := c.BaseURL + "/f/" + url.PathEscape(n.ID)
	openBrowser(u)
	fmt.Printf("  Opened %s\n", cCyan(u))
	return nil
}

func nodeIcon(n Node) string {
	if n.Kind == "folder" {
		return "📁"
	}
	m := strings.ToLower(n.Mime)
	switch {
	case strings.HasPrefix(m, "video/"):
		return "🎬"
	case strings.HasPrefix(m, "image/"):
		return "🖼 "
	case strings.HasPrefix(m, "audio/"):
		return "🎵"
	case strings.Contains(m, "pdf"):
		return "📕"
	default:
		return "📄"
	}
}

func shortDate(iso string) string {
	if len(iso) >= 16 {
		return strings.ReplaceAll(iso[:16], "T", " ")
	}
	return iso
}
