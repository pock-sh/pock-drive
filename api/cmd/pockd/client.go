package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
	rootID  string
}

func newClient(prof ServerProfile) *Client {
	return &Client{
		BaseURL: strings.TrimRight(prof.URL, "/"),
		Token:   prof.Token,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
	}
}

type APIError struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
	Err     string `json:"error"`
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Err
	}
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Status, msg)
}

func (c *Client) doJSON(ctx context.Context, method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	u := c.BaseURL + path
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		u = path
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Drive-Request", "1")
	req.Header.Set("User-Agent", "pockd/"+Version)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		ae := &APIError{Status: resp.StatusCode}
		_ = json.Unmarshal(raw, ae)
		if ae.Message == "" && ae.Err == "" {
			ae.Message = strings.TrimSpace(string(raw))
		}
		return ae
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return nil
}

type Node struct {
	ID          string   `json:"id"`
	ParentID    string   `json:"parent_id,omitempty"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	Mime        string   `json:"mime,omitempty"`
	Size        int64    `json:"size"`
	CreatedAt   string   `json:"created_at,omitempty"`
	UpdatedAt   string   `json:"updated_at,omitempty"`
	Path        string   `json:"path,omitempty"`
	Tags        []TagItem `json:"tags,omitempty"`
	HasThumb    bool      `json:"has_thumb,omitempty"`
}

type TagItem struct {
	Tag   string `json:"tag"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

func (t *TagItem) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		t.Tag = str
		t.Name = str
		return nil
	}
	type alias TagItem
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*t = TagItem(a)
	if t.Tag == "" {
		if t.Value != "" {
			t.Tag = t.Name + ":" + t.Value
		} else {
			t.Tag = t.Name
		}
	}
	return nil
}

func (t TagItem) String() string {
	if t.Tag != "" {
		return t.Tag
	}
	return t.Name
}

func (n Node) TagStrings() []string {
	out := make([]string, 0, len(n.Tags))
	for _, t := range n.Tags {
		if s := t.String(); s != "" {
			out = append(out, s)
		}
	}
	return out
}

type MeResp struct {
	RootID string `json:"root_id"`
	User   struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Email    string `json:"email"`
		Name     string `json:"name"`
		BaseRole string `json:"base_role"`
	} `json:"user"`
}

func (c *Client) Me(ctx context.Context) (*MeResp, error) {
	var out MeResp
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/me", nil, &out); err != nil {
		return nil, err
	}
	if out.RootID != "" {
		c.rootID = out.RootID
	}
	return &out, nil
}

func (c *Client) RootID(ctx context.Context) (string, error) {
	if c.rootID != "" {
		return c.rootID, nil
	}
	me, err := c.Me(ctx)
	if err != nil {
		return "", err
	}
	if me.RootID == "" {
		return "", fmt.Errorf("server did not return root_id")
	}
	return me.RootID, nil
}

func (c *Client) ListChildren(ctx context.Context, folderID string) ([]Node, error) {
	var out struct {
		Items []Node `json:"items"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/nodes/"+url.PathEscape(folderID)+"/children?limit=1000", nil, &out)
	return out.Items, err
}

func isUUIDLike(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, ch := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if ch != '-' {
				return false
			}
		} else if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

// ResolveNode resolves "/", "/public/memes/video.mp4", "public/memes", or a raw UUID to a Node.
func (c *Client) ResolveNode(ctx context.Context, target string) (*Node, error) {
	t := strings.TrimSpace(target)
	if t == "" || t == "/" || t == "." {
		rid, err := c.RootID(ctx)
		if err != nil {
			return nil, err
		}
		return &Node{ID: rid, Kind: "folder", Name: "Drive", Path: "/"}, nil
	}
	if isUUIDLike(t) {
		var n Node
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/nodes/"+url.PathEscape(t), nil, &n); err != nil {
			return nil, err
		}
		return &n, nil
	}

	// Fast path: try /api/v1/resolve first
	clean := strings.Trim(t, "/")
	var resolved Node
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/resolve?path="+url.QueryEscape(clean), nil, &resolved); err == nil && resolved.ID != "" {
		if resolved.Path == "" {
			resolved.Path = "/" + clean
		}
		return &resolved, nil
	}

	// Fallback: walk segment by segment from root (works seamlessly for host mounts too!)
	curID, err := c.RootID(ctx)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(clean, "/")
	var cur *Node
	var built []string
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		items, err := c.ListChildren(ctx, curID)
		if err != nil {
			return nil, err
		}
		var found *Node
		for i := range items {
			if items[i].Name == seg {
				found = &items[i]
				break
			}
		}
		if found == nil {
			for i := range items {
				if strings.EqualFold(items[i].Name, seg) {
					found = &items[i]
					break
				}
			}
		}
		if found == nil {
			return nil, fmt.Errorf("not found: /%s (missing segment %q)", clean, seg)
		}
		cur = found
		curID = found.ID
		built = append(built, found.Name)
	}
	if cur == nil {
		return &Node{ID: curID, Kind: "folder", Name: "Drive", Path: "/"}, nil
	}
	cur.Path = "/" + strings.Join(built, "/")
	return cur, nil
}

// ProgressWriter renders a crisp single-line terminal progress bar to stderr.
type ProgressWriter struct {
	Label   string
	Total   int64
	Current int64
	Start   time.Time
	LastOut time.Time
	Quiet   bool
}

func (p *ProgressWriter) Write(b []byte) (int, error) {
	n := len(b)
	p.Current += int64(n)
	if !p.Quiet && (time.Since(p.LastOut) >= 80*time.Millisecond || (p.Total > 0 && p.Current >= p.Total)) {
		p.render()
		p.LastOut = time.Now()
	}
	return n, nil
}

func (p *ProgressWriter) render() {
	elapsed := time.Since(p.Start).Seconds()
	if elapsed < 0.01 {
		elapsed = 0.01
	}
	rate := float64(p.Current) / elapsed
	if p.Total > 0 {
		pct := float64(p.Current) * 100 / float64(p.Total)
		if pct > 100 {
			pct = 100
		}
		filled := int(pct / 5)
		if filled > 20 {
			filled = 20
		}
		bar := strings.Repeat("█", filled) + strings.Repeat("░", 20-filled)
		fmt.Fprintf(os.Stderr, "\r  %s [%s] %5.1f%%  %s / %s  (%s/s)   ",
			p.Label, bar, pct, humanSize(p.Current), humanSize(p.Total), humanSize(int64(rate)))
	} else {
		fmt.Fprintf(os.Stderr, "\r  %s  %s  (%s/s)   ", p.Label, humanSize(p.Current), humanSize(int64(rate)))
	}
}

func (p *ProgressWriter) Done() {
	if !p.Quiet {
		p.render()
		fmt.Fprintln(os.Stderr)
	}
}

func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	val := float64(n) / 1024
	for _, u := range units {
		if val < 1024 {
			return fmt.Sprintf("%.1f %s", val, u)
		}
		val /= 1024
	}
	return fmt.Sprintf("%.1f PB", val)
}
