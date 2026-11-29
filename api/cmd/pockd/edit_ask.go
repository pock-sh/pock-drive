package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// cmdEdit downloads a remote file to a secure temp file, opens $EDITOR, and auto-uploads a new version on save.
func cmdEdit(ctx context.Context, c *Client, args []string) error {
	editor := ""
	var target string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--editor", "-e":
			if i+1 < len(args) {
				i++
				editor = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") && target == "" {
				target = args[i]
			}
		}
	}
	if target == "" {
		return fmt.Errorf("usage: pockd edit [--editor nvim] <remote-path|id>")
	}
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		if runtime.GOOS == "windows" {
			editor = "notepad"
		} else if _, err := exec.LookPath("nvim"); err == nil {
			editor = "nvim"
		} else if _, err := exec.LookPath("vim"); err == nil {
			editor = "vim"
		} else if _, err := exec.LookPath("nano"); err == nil {
			editor = "nano"
		} else {
			editor = "vi"
		}
	}

	n, err := c.ResolveNode(ctx, target)
	if err != nil {
		return err
	}
	if n.Kind == "folder" {
		return fmt.Errorf("%s is a folder — pass a file path to edit", n.Name)
	}

	// Resolve parent ID so we can upload a new version back to the same folder
	parentID := n.ParentID
	if parentID == "" {
		if strings.Contains(target, "/") {
			parentPath := path.Dir(strings.TrimSuffix(target, "/"))
			if pNode, err := c.ResolveNode(ctx, parentPath); err == nil {
				parentID = pNode.ID
			}
		}
		if parentID == "" {
			parentID, _ = c.RootID(ctx)
		}
	}

	tmpDir, err := os.MkdirTemp("", "pockd-edit-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	localTmp := filepath.Join(tmpDir, filepath.Base(n.Name))
	dlURL := c.BaseURL + "/api/v1/nodes/" + url.PathEscape(n.ID) + "/content"
	if _, _, err := downloadURLResumable(ctx, &http.Client{Timeout: 0}, dlURL, c.Token, localTmp, n.Size, false, nil, nil, nil); err != nil {
		return fmt.Errorf("download %s: %w", n.Name, err)
	}
	_ = os.Chmod(localTmp, 0o600)

	beforeSHA, err := fileSHA256(localTmp)
	if err != nil {
		return err
	}

	// Launch editor (supports flags like "code --wait")
	parts := strings.Fields(editor)
	cmdArgs := append(parts[1:], localTmp)
	cmd := exec.CommandContext(ctx, parts[0], cmdArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("editor exited with error: %w", err)
	}

	afterSHA, err := fileSHA256(localTmp)
	if err != nil {
		return err
	}
	if beforeSHA == afterSHA {
		if globalJSON {
			return printJSON(map[string]any{"ok": true, "changed": false, "name": n.Name})
		}
		fmt.Printf("  %s No changes made to %s\n", cDim("·"), cBold(n.Name))
		return nil
	}

	st, _ := os.Stat(localTmp)
	var sz int64
	if st != nil {
		sz = st.Size()
	}
	board := NewTransferBoard("Save → "+n.Name, "☁ New Version", 1, sz)
	stream := board.AddStream(n.Name, sz)
	updated, err := uploadFileCore(ctx, c, localTmp, parentID, "new_version", nil, "", 2, nil, board, stream)
	board.FinishStream(stream, err)
	board.Close()
	if err != nil {
		return err
	}
	if globalJSON {
		return printJSON(map[string]any{"ok": true, "changed": true, "node": updated})
	}
	fmt.Printf("  %s Saved new version of %s (%s)\n", cGreen("✓"), cBold(updated.Name), humanSize(updated.Size))
	return nil
}

// cmdAsk queries Drive's semantic & reranked passages engine on a folder or file (GET /api/v1/nodes/{id}/passages).
func cmdAsk(ctx context.Context, c *Client, args []string) error {
	k := 6
	var pos []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-k", "--limit", "-n":
			if i+1 < len(args) {
				i++
				fmt.Sscanf(args[i], "%d", &k)
			}
		default:
			if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}
	if len(pos) == 0 {
		return fmt.Errorf("usage: pockd ask [-k N] [folder-or-file] <question>")
	}

	target := "/"
	question := ""
	if len(pos) >= 2 && (strings.HasPrefix(pos[0], "/") || isUUIDLike(pos[0])) {
		target = pos[0]
		question = strings.Join(pos[1:], " ")
	} else {
		question = strings.Join(pos, " ")
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return fmt.Errorf("usage: pockd ask [-k N] [folder-or-file] <question>")
	}

	scopeNode, err := c.ResolveNode(ctx, target)
	if err != nil {
		return err
	}
	qs := url.Values{}
	qs.Set("q", question)
	qs.Set("k", fmt.Sprintf("%d", k))

	var out struct {
		Semantic bool `json:"semantic"`
		Reranked bool `json:"reranked"`
		Scope    struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"scope"`
		Passages []struct {
			NodeID    string  `json:"node_id"`
			Name      string  `json:"name"`
			Path      string  `json:"path"`
			Page      int     `json:"page"`
			Text      string  `json:"text"`
			Score     float64 `json:"score"`
			Relevance float64 `json:"relevance"`
			Match     string  `json:"match"`
			Link      string  `json:"link"`
		} `json:"passages"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/nodes/"+url.PathEscape(scopeNode.ID)+"/passages?"+qs.Encode(), nil, &out); err != nil {
		// Graceful fallback for host mounts or servers without passages route: query hybrid search!
		sq := url.Values{}
		sq.Set("q", question)
		sq.Set("limit", fmt.Sprintf("%d", k))
		if scopeNode.ID != "" && target != "/" {
			sq.Set("folder_id", scopeNode.ID)
		}
		var sr struct {
			Semantic bool `json:"semantic"`
			Reranked bool `json:"reranked"`
			Items    []struct {
				Node      Node    `json:"node"`
				Score     float64 `json:"score"`
				Relevance float64 `json:"relevance"`
				Match     string  `json:"match"`
				Path      []struct {
					Name string `json:"name"`
				} `json:"path"`
				Snippets []struct {
					Text string `json:"text"`
				} `json:"snippets"`
			} `json:"items"`
		}
		if serr := c.doJSON(ctx, http.MethodGet, "/api/v1/search?"+sq.Encode(), nil, &sr); serr != nil {
			return err
		}
		out.Semantic = sr.Semantic
		out.Reranked = sr.Reranked
		out.Scope.ID = scopeNode.ID
		out.Scope.Name = scopeNode.Name
		for _, it := range sr.Items {
			var segs []string
			for _, sg := range it.Path {
				if sg.Name != "" {
					segs = append(segs, sg.Name)
				}
			}
			fullPath := strings.Join(segs, "/")
			if fullPath != "" {
				fullPath = "/" + fullPath + "/" + it.Node.Name
			} else {
				fullPath = it.Node.Name
			}
			txt := ""
			if len(it.Snippets) > 0 {
				txt = it.Snippets[0].Text
			}
			out.Passages = append(out.Passages, struct {
				NodeID    string  `json:"node_id"`
				Name      string  `json:"name"`
				Path      string  `json:"path"`
				Page      int     `json:"page"`
				Text      string  `json:"text"`
				Score     float64 `json:"score"`
				Relevance float64 `json:"relevance"`
				Match     string  `json:"match"`
				Link      string  `json:"link"`
			}{
				NodeID:    it.Node.ID,
				Name:      it.Node.Name,
				Path:      fullPath,
				Text:      txt,
				Score:     it.Score,
				Relevance: it.Relevance,
				Match:     it.Match,
				Link:      c.BaseURL + "/f/" + url.PathEscape(it.Node.ID),
			})
		}
	}
	if globalJSON {
		return printJSON(out)
	}
	if len(out.Passages) == 0 {
		fmt.Printf("  No indexed passages in %s matched %q\n", cBold(scopeNode.Name), question)
		return nil
	}

	modeBadge := "keyword"
	if out.Semantic && out.Reranked {
		modeBadge = "semantic + reranked"
	} else if out.Semantic {
		modeBadge = "semantic"
	}
	fmt.Printf("  %s %s  %s\n\n", cBold(cCyan("◆ "+scopeNode.Name)), cDim(fmt.Sprintf("%d passages · %s", len(out.Passages), modeBadge)), cDim(question))
	for i, p := range out.Passages {
		linkURL := p.Link
		if linkURL == "" {
			linkURL = c.BaseURL + "/f/" + url.PathEscape(p.NodeID)
		}
		loc := p.Path
		if loc == "" {
			loc = p.Name
		}
		pageTag := ""
		if p.Page > 0 {
			pageTag = fmt.Sprintf(" p.%d", p.Page)
		}
		relPct := int(p.Relevance * 100)
		if relPct == 0 && p.Score > 0 {
			relPct = int(p.Score * 100)
		}
		fmt.Printf("  %s %s%s  %s\n",
			cGreen(fmt.Sprintf("[%d]", i+1)),
			osc8Link(linkURL, cBold(loc)),
			cCyan(pageTag),
			cDim(fmt.Sprintf("%d%% · %s", relPct, p.Match)),
		)
		snippet := strings.Join(strings.Fields(strings.TrimSpace(p.Text)), " ")
		if len(snippet) > 260 {
			snippet = snippet[:260] + "…"
		}
		fmt.Printf("      %s\n\n", snippet)
	}
	return nil
}
