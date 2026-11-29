package core

// Workstream F1: drive.files.text, drive.files.versions and drive.search
// (spec §7.3). Reads: the item check first (the read rule: hidden reads
// as missing), then the drive's own read as the identity. R1: the drive
// records no read of a script's (emitNow skips a script's actor), and a
// search that runs as the person running it is asked to leave none
// (NoEvent).

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.files.text", opFilesText, nil)
	registerOp("drive.files.versions", opFilesVersions, nil)
	registerOp("drive.search", opSearch, nil)
}

const scriptTextMax = 256 << 10

func opFilesText(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	if _, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		return nil, errPlannedNoContent
	}
	id, herr := argID(e.Args, 0, "id")
	if herr != nil {
		return nil, herr
	}
	var o struct {
		Version  *int `json:"version"`
		MaxBytes int  `json:"max_bytes"`
	}
	if len(e.Args) > 1 && string(e.Args[1]) != "null" {
		dec := json.NewDecoder(bytes.NewReader(e.Args[1]))
		dec.DisallowUnknownFields()
		if dec.Decode(&o) != nil || (o.Version != nil && *o.Version < 1) || o.MaxBytes < 0 {
			return nil, hostErr(scriptexec.CodeInvalid, "options are { version (a number from 1), max_bytes }")
		}
	}
	limit := scriptTextMax
	if o.MaxBytes > 0 && o.MaxBytes < limit {
		limit = o.MaxBytes
	}
	n, _, herr := h.target(ctx, id, "drive.read")
	if herr != nil {
		return nil, herr
	}
	if n.Kind != "file" {
		return nil, hostErr(scriptexec.CodeInvalid, "only a file has text")
	}
	version := ""
	if o.Version != nil {
		version = itoa(*o.Version)
	}
	chunks, err := h.s.Text(ctx, h.as, id, version)
	if err != nil {
		return nil, h.fail(err)
	}
	var b strings.Builder
	truncated := false
	pages := map[any]bool{}
	for _, c := range chunks {
		if p, ok := c.Locator["page"]; ok {
			pages[p] = true
		}
		if truncated {
			continue
		}
		add := c.Content
		if b.Len() > 0 {
			add = "\n\n" + add
		}
		if b.Len()+len(add) > limit {
			add = add[:limit-b.Len()]
			for len(add) > 0 && !utf8.ValidString(add) {
				add = add[:len(add)-1]
			}
			truncated = true
		}
		b.WriteString(add)
	}
	out := map[string]any{"text": b.String(), "truncated": truncated, "pages": nil}
	if len(pages) > 0 {
		out["pages"] = len(pages)
	}
	return []any{out}, nil
}

func opFilesVersions(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	if _, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		return []any{[]any{}}, nil
	}
	id, herr := argID(e.Args, 0, "id")
	if herr != nil {
		return nil, herr
	}
	if _, _, herr := h.target(ctx, id, "drive.read"); herr != nil {
		return nil, herr
	}
	vs, err := h.s.Versions(ctx, h.as, id)
	if err != nil {
		return nil, h.fail(err)
	}
	out := []any{}
	for _, v := range vs {
		out = append(out, map[string]any{"id": v.ID, "number": v.Number, "size": v.Size, "sha256": v.SHA256, "created_at": v.CreatedAt})
	}
	return []any{out}, nil
}

const scriptSearchMax = 50

// opSearch: the drive's search, run as the person running it (in a run
// with a person, unless the script reads beyond them in the folder) under
// the bound folder or a folder in it, so its ranking, snippets and
// candidates are at most theirs; then each hit is kept only if the
// identity reads it too, within the right's scope, by the read rule
// (target). Nothing is counted: no total, no "hidden", no "capped".
func opSearch(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	var q string
	if len(e.Args) > 0 && string(e.Args[0]) != "null" {
		if json.Unmarshal(e.Args[0], &q) != nil || len(q) > 500 {
			return nil, hostErr(scriptexec.CodeInvalid, "q must be text of at most 500 bytes")
		}
	}
	var o struct {
		Folder string   `json:"folder"`
		Types  []string `json:"types"`
		Tags   []string `json:"tags"`
		Limit  int      `json:"limit"`
	}
	if len(e.Args) > 1 && string(e.Args[1]) != "null" {
		dec := json.NewDecoder(bytes.NewReader(e.Args[1]))
		dec.DisallowUnknownFields()
		if dec.Decode(&o) != nil || o.Limit < 0 || len(o.Tags) > 20 || len(o.Types) > 20 {
			return nil, hostErr(scriptexec.CodeInvalid, "options are { folder, types, tags, limit }")
		}
	}
	limit := scriptSearchMax
	if o.Limit > 0 && o.Limit < limit {
		limit = o.Limit
	}
	folder, frel := h.anchor, []string{}
	if o.Folder != "" {
		if _, ok, herr := h.placeholderArg([]json.RawMessage{mustJSON(o.Folder)}, 0); ok {
			if herr != nil {
				return nil, herr
			}
			return []any{map[string]any{"items": []any{}}}, nil // a planned folder holds nothing yet
		}
		id, err := uuid.Parse(o.Folder)
		if err != nil {
			return nil, hostErr(scriptexec.CodeInvalid, "folder must be an item id")
		}
		rel, herr := h.ensureParent(ctx, id)
		if herr != nil {
			return nil, herr
		}
		folder, frel = id, rel
	}
	in := SearchIn{Q: q, Folder: &folder, Types: o.Types, Limit: min(100, 2*limit), NoEvent: true}
	for _, t := range o.Tags {
		f, err := ParseTagFilter(t)
		if err != nil {
			return nil, h.fail(err)
		}
		in.Tags = append(in.Tags, f)
	}
	res, err := h.s.Search(ctx, h.asReader(frel), in)
	if err != nil {
		return nil, h.fail(err)
	}
	// Scores are relative to the best hit kept, not to one left out.
	items, best := []any{}, 0.0
	for _, hit := range res.Items {
		if len(items) >= limit {
			break
		}
		if hit.Node == nil {
			continue
		}
		if _, rel, herr := h.target(ctx, hit.Node.ID, "search"); herr == nil {
			if best == 0 {
				best = hit.Score
			}
			score := 1.0
			if best > 0 {
				score = hit.Score / best
			}
			snips := []string{}
			for _, s := range hit.Snippets {
				snips = append(snips, s.Text)
			}
			items = append(items, map[string]any{"id": hit.Node.ID, "name": hit.Node.Name, "kind": hit.Node.Kind,
				"path": strings.Join(rel, "/"), "score": score, "snippets": snips})
		} else if herr.Code != scriptexec.CodeNotFound {
			return nil, herr
		}
	}
	return []any{map[string]any{"items": items}}, nil
}
