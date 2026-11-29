package dav

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// The mount's view of the drive as paths (docs/mount.md, "What the
// manifest contains"):
//   - a readable drive root is "/", with the items shared with the caller
//     from elsewhere in a "Shared with me" folder that isn't a node;
//   - without one (guests) the shared items are the top level;
//   - a token scoped to a folder sees that folder as "/".
//
// Shortcuts appear as what they point at, like a followed symlink, while
// the caller can read the target; broken ones are left out. Outside frozen
// publications nothing follows a folder shortcut recursively: inside a
// folder reached through one, folder shortcuts are left out, so k folders
// linking each other don't give crawlers k! paths. Inside a frozen
// publication nested folder shortcuts are followed (a publication is
// usually shortcuts to shortcuts), checking ancestors for cycles and
// limiting shortcut hops.
//
// "/_id/<folder id>/…" is an id-rooted path, unless the top level has a real
// item named "_id": a real child always wins.

const sharedFolder = "Shared with me"

// res is what a path names.
type res struct {
	node        *core.Node       // the item (a followed shortcut's target); nil when unmapped or virtual
	link        *core.Node       // the shortcut, when node was reached through one
	virtual     bool             // the guests' top level, or "Shared with me": folders that aren't nodes
	gen         *core.Generated  // a generated folder or file (made from the item's sources, not a node): read-only
	shared      []core.NamedNode // a virtual folder's items
	up          *res             // the folder holding it; nil at the top
	top         bool             // the drive root itself, which holds "Shared with me"
	publication *core.Node       // the frozen folder this path went through, if any
	inLink      bool             // inside a folder reached through a shortcut
	orphan      bool             // unmapped, and so is its folder
	name        string           // the last segment, when unmapped or held
	// held is something only its writer sees inside a generated folder that
	// takes write-backs (writeback.go): a temporary file, a name just saved
	// (over a generated file too), a new folder, or a generated name they
	// moved away ("gone": missing). wbBase is the generated folder it is in
	// (the generated entry itself when held over one), wbRel its path below
	// that.
	held   *core.WriteBackHeld
	wbBase *core.Node
	wbRel  string
}

func (t *res) publicationContext(ctx context.Context) context.Context {
	if t.publication != nil {
		return t.publication.PublicationContext(ctx)
	}
	if t.node != nil {
		return t.node.PublicationContext(ctx)
	}
	return ctx
}

func (t *res) exists() bool {
	return t.node != nil || t.virtual || (t.held != nil && t.held.Kind != "gone")
}
func (t *res) dir() bool {
	return t.virtual || (t.node != nil && t.node.Kind == "folder") || (t.held != nil && t.held.Kind == "dir")
}

// item is what a rename, move or delete acts on: a shortcut itself, not
// its target, as with a symlink.
func (t *res) item() *core.Node {
	if t.link != nil {
		return t.link
	}
	return t.node
}

// folder is the real folder holding the path (where a new item would be
// created), or nil when that is virtual, generated or missing.
func (t *res) folder() *core.Node {
	if t.up == nil || t.up.virtual || t.up.gen != nil {
		return nil
	}
	return t.up.node
}

func sameName(a, b string) bool {
	return strings.EqualFold(norm.NFC.String(a), norm.NFC.String(b))
}

func (h *Handler) top(ctx context.Context, a core.Actor) (*res, error) {
	if a.Scope != nil && a.Scope.Root != nil {
		n, err := h.S.LoadOwn(ctx, a, *a.Scope.Root)
		if err != nil {
			return nil, err
		}
		return &res{node: n, gen: n.Generated}, nil
	}
	root, err := h.S.RootID(ctx)
	if err != nil {
		return nil, err
	}
	n, err := h.S.LoadOwn(ctx, a, root)
	if errors.Is(err, core.ErrNotFound) {
		items, err := h.S.SharedView(ctx, a)
		return &res{virtual: true, shared: items}, err
	}
	if err != nil {
		return nil, err
	}
	return &res{node: n, top: true}, nil
}

// resolve finds what segs names. An unmapped last segment gives a res
// with no node whose up is its folder; a missing folder on the way gives
// an orphan.
func (h *Handler) resolve(ctx context.Context, a core.Actor, segs []string) (*res, error) {
	t, err := h.top(ctx, a)
	if err != nil {
		return nil, err
	}
	idRoot := false
	if len(segs) > 0 && sameName(segs[0], "_id") {
		named, err := h.child(ctx, a, t, segs[0])
		if err != nil {
			return nil, err
		}
		idRoot = named == nil
	}
	if idRoot {
		if len(segs) < 3 {
			return &res{orphan: true}, nil
		}
		id, err := uuid.Parse(segs[1])
		if err != nil {
			return &res{orphan: true}, nil
		}
		n, err := h.S.LoadOwn(ctx, a, id)
		if err != nil {
			return nil, err
		}
		if n.Kind != "folder" {
			return &res{orphan: true}, nil
		}
		t = &res{node: n, gen: n.Generated}
		segs = segs[2:]
	}
	for i, seg := range segs {
		if !t.dir() {
			return &res{orphan: true}, nil
		}
		c, err := h.child(ctx, a, t, seg)
		if err != nil {
			return nil, err
		}
		if c == nil {
			if i == len(segs)-1 {
				return &res{up: t, inLink: t.inLink, name: seg}, nil
			}
			return &res{orphan: true}, nil
		}
		t = c
	}
	return t, nil
}

// child finds one name inside a folder, or nil.
func (h *Handler) child(ctx context.Context, a core.Actor, t *res, name string) (*res, error) {
	if t.held != nil {
		if t.held.Kind != "dir" {
			return nil, nil
		}
		return h.heldChild(ctx, a, t, t.wbBase, t.wbRel+"/"+name)
	}
	if t.virtual {
		for _, it := range t.shared {
			if sameName(it.Name, name) {
				return h.wrap(a, it.Node, t), nil
			}
		}
		return nil, nil
	}
	n, err := h.S.ChildNamed(t.publicationContext(ctx), a, t.node.ID, name)
	if err == nil {
		if t.gen != nil && t.link == nil {
			if held := h.S.HeldAt(ctx, a, t.node, n); held != nil {
				return heldOver(t, n, held), nil
			}
		}
		return h.wrap(a, n, t), nil
	}
	if !errors.Is(err, core.ErrNotFound) {
		return nil, err
	}
	if t.gen != nil && t.gen.WriteBack != "" && t.link == nil && t.node.Kind == "folder" {
		// Only where the rule takes this reader's write-backs: a refusing
		// rule never pays for a lookup.
		return h.heldChild(ctx, a, t, t.node, name)
	}
	if t.top {
		sname, items, err := h.sharedFolder(ctx, a, t)
		if err != nil {
			return nil, err
		}
		if len(items) > 0 && sameName(sname, name) {
			return &res{virtual: true, shared: items, up: t}, nil
		}
	}
	return nil, nil
}

// heldOver is the generated entry n in t as its writer sees it for now:
// what they saved over it, or missing.
func heldOver(t *res, n *core.Node, held *core.WriteBackHeld) *res {
	return &res{up: t, held: held, wbBase: n, name: n.Name, inLink: t.inLink}
}

// wrap makes a res for a node found in t, following a shortcut. nil means
// the item isn't shown: a broken shortcut (no target), a loop back to a
// folder above, or one link too many.
func (h *Handler) wrap(a core.Actor, n *core.Node, t *res) *res {
	c := &res{node: n, gen: n.Generated, up: t, publication: t.publication, inLink: t.inLink}
	if c.publication == nil && t.node != nil && t.node.FrozenAt != nil {
		c.publication = t.node
	}
	if n.Kind == "shortcut" {
		if n.Target == nil || (n.Target.Kind == "folder" && t.inLink && c.publication == nil) {
			return nil
		}
		if n.Target.Kind == "folder" {
			c.inLink = true
			hops := 0
			for p := t; p != nil; p = p.up {
				if p.node != nil && p.node.ID == n.Target.ID {
					return nil
				}
				if p.link != nil {
					hops++
				}
			}
			if hops >= core.MaxShortcutHops {
				return nil
			}
		}
		c.link, c.node = n, n.Target
	}
	return c
}

// sharedFolder is the drive root's "Shared with me": its name ("Shared
// with me (1)" when a real item already has that name, as in the
// manifest) and items.
func (h *Handler) sharedFolder(ctx context.Context, a core.Actor, root *res) (string, []core.NamedNode, error) {
	items, err := h.S.SharedView(ctx, a)
	if err != nil || len(items) == 0 {
		return "", nil, err
	}
	name := sharedFolder
	for i := 1; ; i++ {
		_, err := h.S.ChildNamed(ctx, a, root.node.ID, name)
		if errors.Is(err, core.ErrNotFound) {
			return name, items, nil
		}
		if err != nil {
			return "", nil, err
		}
		name = fmt.Sprintf("%s (%d)", sharedFolder, i)
	}
}

// listing walks a folder's children a page at a time, calling each with
// the name shown and what it is. Noise and anything readable only through
// an admin's override are left out.
type listing struct {
	h      *Handler
	a      core.Actor
	t      *res
	page   *core.Page[*core.Node]
	cursor string
	// held: inside a generated folder, what the lister holds there by
	// lower-case name (writeback.go): shown over, instead of, or after the
	// generated entries.
	held map[string]*core.WriteBackHeld
}

// list starts a listing, reading the first page so that errors surface
// before any response is written.
func (h *Handler) list(ctx context.Context, a core.Actor, t *res) (*listing, error) {
	l := &listing{h: h, a: a, t: t}
	if t.virtual {
		return l, nil
	}
	var held []*core.WriteBackHeld
	switch {
	case t.held != nil:
		held = h.S.HeldUnder(ctx, a, t.wbBase, t.wbRel)
	case t.gen != nil && t.link == nil:
		held = h.S.HeldUnder(ctx, a, t.node, "")
	}
	for _, hd := range held {
		if l.held == nil {
			l.held = map[string]*core.WriteBackHeld{}
		}
		if k := heldKey(pathBase(hd.Path)); l.held[k] == nil {
			l.held[k] = hd
		}
	}
	if t.held != nil {
		return l, nil // a held folder holds only held entries
	}
	if t.node != nil && t.gen == nil && t.link == nil && h.S.IsHostNode(ctx, t.node.ID) {
		return l, nil
	}
	return l, l.next(ctx)
}

func heldKey(name string) string { return strings.ToLower(norm.NFC.String(name)) }

func (l *listing) next(ctx context.Context) error {
	p, err := l.h.S.Children(l.t.publicationContext(ctx), l.a, l.t.node.ID, core.ListOpts{Sort: "name", Limit: listPage, Cursor: l.cursor})
	if err != nil {
		return err
	}
	l.page = p
	return nil
}

func (l *listing) each(ctx context.Context, fn func(name string, c *res) error) error {
	if l.t.virtual {
		for _, it := range l.t.shared {
			if c := l.h.wrap(l.a, it.Node, l.t); c != nil {
				if err := fn(it.Name, c); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if l.page == nil && l.t.node != nil && l.t.gen == nil && l.t.link == nil {
		handled, err := l.h.S.HostDAVList(ctx, l.a, l.t.node.ID, func(n *core.Node) error {
			if noise([]string{n.Name}) || !n.OwnCan(l.a).Read {
				return nil
			}
			c := l.h.wrap(l.a, n, l.t)
			if c != nil {
				return fn(n.Name, c)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if handled {
			return nil
		}
	}
	for l.page != nil {
		for _, n := range l.page.Items {
			if noise([]string{n.Name}) || !n.OwnCan(l.a).Read {
				continue
			}
			c := l.h.wrap(l.a, n, l.t)
			if hd := l.held[heldKey(n.Name)]; hd != nil && c != nil && c.gen != nil {
				delete(l.held, heldKey(n.Name))
				switch {
				case hd.Kind == "gone":
					continue
				case hd.Kind == "ghost" && n.Kind == "file":
					c = heldOver(l.t, n, hd)
				}
			}
			if c != nil {
				if err := fn(n.Name, c); err != nil {
					return err
				}
			}
		}
		if l.page.NextCursor == nil {
			break
		}
		l.cursor = *l.page.NextCursor
		if err := l.next(ctx); err != nil {
			return err
		}
	}
	// New names held for the lister, after the folder's own.
	var extra []*core.WriteBackHeld
	for _, hd := range l.held {
		if hd.Kind != "gone" {
			extra = append(extra, hd)
		}
	}
	slices.SortFunc(extra, func(x, y *core.WriteBackHeld) int { return strings.Compare(x.Path, y.Path) })
	for _, hd := range extra {
		base, rel := l.t.node, pathBase(hd.Path)
		if l.t.held != nil {
			base, rel = l.t.wbBase, l.t.wbRel+"/"+rel
		}
		c := &res{up: l.t, held: hd, wbBase: base, wbRel: rel, name: pathBase(hd.Path), inLink: l.t.inLink}
		if err := fn(c.name, c); err != nil {
			return err
		}
	}
	if l.t.top {
		name, items, err := l.h.sharedFolder(ctx, l.a, l.t)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			return fn(name, &res{virtual: true, shared: items, up: l.t})
		}
	}
	return nil
}
