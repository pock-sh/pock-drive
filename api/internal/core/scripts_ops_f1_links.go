package core

// Workstream F1: drive.links.create, list and revoke (spec S-26). A link
// hands access to anyone holding its address, so in a run started by a
// person a script makes one only where that person could make the same
// link themselves (Share on the item and the capability for the mode),
// unless it holds drive.write_beyond_caller there. The link is the
// script identity's own (share_links.created_by); its link.created event
// names the identity as actor and carries the run's cause, whose
// on_behalf_of is the person (the audit has both). A script lists and
// revokes only the links its identity made; another link is not_found.
// No passwords: a password would sit in a script, a log or a form.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.links.create", opLinksCreate, planLinksCreate)
	registerOp("drive.links.list", opLinksList, nil)
	registerOp("drive.links.revoke", opLinksRevoke, planLinksRevoke)
}

type scriptLinkOpts struct {
	Mode      string     `json:"mode"`
	ExpiresAt *time.Time `json:"expires_at"`
	MaxUses   *int       `json:"max_uses"`
	Message   string     `json:"message"`
}

func linkOpts(a []json.RawMessage) (scriptLinkOpts, *scriptexec.HostError) {
	var o scriptLinkOpts
	if len(a) < 2 {
		return o, hostErr(scriptexec.CodeInvalid, "options must say the link's mode")
	}
	dec := json.NewDecoder(bytes.NewReader(a[1]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return o, hostErr(scriptexec.CodeInvalid, "options are { mode, expires_at, max_uses, message } (expires_at an RFC 3339 time); a script's link has no password")
	}
	switch o.Mode {
	case "view", "download", "upload":
	default:
		return o, hostErr(scriptexec.CodeInvalid, "mode must be view, download or upload")
	}
	if o.ExpiresAt != nil && !o.ExpiresAt.After(time.Now()) {
		return o, hostErr(scriptexec.CodeInvalid, "expires_at is in the past")
	}
	if o.MaxUses != nil && *o.MaxUses < 1 {
		return o, hostErr(scriptexec.CodeInvalid, "max_uses must be at least 1")
	}
	return o, nil
}

// personCouldLink: the person could make this link themselves: Share on
// the item (loaded as them) and their own capability for the mode
// (checkLinkMode, the drive's rule). True with no person, or beyond.
func (h *scriptHost) personCouldLink(ctx context.Context, id uuid.UUID, mode string, rel []string) (bool, error) {
	if !h.person() || h.inScope(scriptdecl.WriteBeyondCaller, rel) {
		return true, nil
	}
	n, err := h.s.loadNode(ctx, h.s.DB, h.caller, id, false)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return n.Can.Share && checkLinkMode(h.caller, n, mode) == nil, nil
}

type linkCheck struct {
	n    *Node
	it   *PlanItem
	rel  []string
	opts scriptLinkOpts
}

func (h *scriptHost) checkLinkCreate(ctx context.Context, e *OpEnv) (*linkCheck, *scriptexec.HostError) {
	const right = "links.create"
	opts, herr := linkOpts(e.Args)
	if herr != nil {
		return nil, herr
	}
	c := &linkCheck{opts: opts}
	var base uuid.UUID
	if it, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		if !h.inScope(right, it.path) {
			return nil, errOutside
		}
		c.it, c.rel, base = it, it.path, it.realBase
	} else {
		id, herr := argID(e.Args, 0, "id")
		if herr != nil {
			return nil, herr
		}
		n, rel, herr := h.writeItem(ctx, id, right)
		if herr != nil {
			return nil, herr
		}
		c.n, c.rel, base = n, rel, id
	}
	ok, err := h.personCouldLink(ctx, base, opts.Mode, c.rel)
	if err != nil {
		return nil, h.fail(err)
	}
	if !ok {
		return nil, errNotHere("make that link")
	}
	kind := ""
	if c.n != nil {
		kind = c.n.Kind
	} else {
		kind = c.it.kind
	}
	if opts.Mode == "upload" && kind != "folder" {
		return nil, hostErr(scriptexec.CodeInvalid, "upload links must point at a folder")
	}
	if c.n != nil {
		in := c.linkIn()
		if herr := h.personMay(ctx, "make that link", "", func(a Actor) error { return h.s.rehearseCreateLink(ctx, a, c.n.ID, in) }, c.rel); herr != nil {
			return nil, herr
		}
	}
	return c, nil
}

func (c *linkCheck) linkIn() LinkIn {
	// NotifyMe false: with notifications on, an upload link subscribes its
	// creator, and here that is the script's identity, which has no bell;
	// nor did the person who clicked ask to be told (they can subscribe).
	no := false
	return LinkIn{Mode: c.opts.Mode, ExpiresAt: c.opts.ExpiresAt, MaxUses: c.opts.MaxUses, Message: c.opts.Message, NotifyMe: &no}
}

// linkActor is the identity making or revoking a link: it shares where it
// can edit, for this call only (Actor.LinkShare; review A, High).
func (h *scriptHost) linkActor() Actor {
	a := h.as
	a.LinkShare = true
	return a
}

func opLinksCreate(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	c, herr := h.checkLinkCreate(ctx, e)
	if herr != nil {
		return nil, herr
	}
	l, err := h.s.CreateLink(ctx, h.linkActor(), c.n.ID, c.linkIn())
	if err != nil {
		return nil, h.writeRefusal(err, "")
	}
	h.created[l.ID] = "link"
	h.callCreated = append(h.callCreated, l.ID)
	// Its id, never its address (external review 2026-11, finding A): the
	// address is a bearer credential, and what a script returns is stored
	// on the run. run.reveal(id) shows it to the person who ran the action,
	// when they read the run, while they could make that link themselves.
	return []any{map[string]any{"id": l.ID, "mode": l.Mode, "expires_at": l.ExpiresAt}}, nil
}

func planLinksCreate(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	c, herr := h.checkLinkCreate(ctx, e)
	if herr != nil {
		return nil, herr
	}
	id, name := "", ""
	if c.n != nil {
		id, name = c.n.ID.String(), c.n.Name
		in := c.linkIn()
		if herr := h.identityMay(func(Actor) error { return h.s.rehearseCreateLink(ctx, h.linkActor(), c.n.ID, in) }, ""); herr != nil {
			return nil, herr
		}
	} else {
		id, name = *c.it.Result, c.it.name
	}
	pi := e.Plan(PlanItem{Summary: "Create " + scriptapi.Article(c.opts.Mode) + " " + c.opts.Mode + " link for “" + name + "”",
		Target: PlanTarget{ID: id, Name: name, Path: strings.Join(c.rel, "/")}, name: c.opts.Mode + " link"}, "link")
	return []any{map[string]any{"id": *pi.Result, "mode": c.opts.Mode, "expires_at": c.opts.ExpiresAt, "planned": true}}, nil
}

// opLinksList: the links this script's identity made to an item. The
// person must see the item and be able to see its links themselves (Share
// or Manage, ListLinks' own rule), unless the script reads beyond them:
// a link's address and its uses are not every reader's to learn.
func opLinksList(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	if _, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		return []any{map[string]any{"links": []any{}}}, nil
	}
	id, herr := argID(e.Args, 0, "id")
	if herr != nil {
		return nil, herr
	}
	_, rel, herr := h.target(ctx, id, "links.create")
	if herr != nil {
		return nil, herr
	}
	if h.person() && !h.inScope(scriptdecl.ReadBeyondCaller, rel) {
		n, err := h.s.loadNode(ctx, h.s.DB, h.caller, id, false)
		if err != nil {
			return nil, h.fail(err)
		}
		if !n.Can.Share && !n.Can.Manage {
			return nil, errNotHere("see this item's links")
		}
	}
	links, err := h.s.ListLinks(ctx, h.linkActor(), id)
	if err != nil {
		return nil, h.fail(err)
	}
	out := []any{}
	for _, l := range links {
		if l.CreatedBy == nil || l.CreatedBy.ID != h.as.User.ID {
			continue
		}
		// No address (finding A): the id, for run.reveal or revoke.
		out = append(out, map[string]any{"id": l.ID, "mode": l.Mode, "expires_at": l.ExpiresAt, "max_uses": l.MaxUses, "uses": l.Uses,
			"created_at": l.CreatedAt, "revoked": l.RevokedAt != nil})
	}
	return []any{map[string]any{"links": out}}, nil
}

// checkRevoke: the link is a live one this script's identity made, to an
// item in scope the person sees and could share. Any other link, revoked,
// someone else's, or to a hidden item, is the same not_found as a missing
// one.
func (h *scriptHost) checkRevoke(ctx context.Context, e *OpEnv) (uuid.UUID, *Node, []string, *scriptexec.HostError) {
	if _, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return uuid.Nil, nil, nil, herr
		}
		return uuid.Nil, nil, nil, hostErr(scriptexec.CodeInvalid, "a planned link can't be revoked; it doesn't exist yet")
	}
	linkID, herr := argID(e.Args, 0, "link_id")
	if herr != nil {
		return uuid.Nil, nil, nil, herr
	}
	var nodeID, by uuid.UUID
	var mode string
	err := h.s.DB.QueryRow(ctx, `SELECT node_id, created_by, mode FROM share_links WHERE id = $1 AND revoked_at IS NULL`, linkID).Scan(&nodeID, &by, &mode)
	mine := err == nil && by == h.as.User.ID
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil, nil, h.fail(err)
	}
	if !mine {
		return uuid.Nil, nil, nil, errOutside
	}
	n, rel, herr := h.writeItem(ctx, nodeID, "links.create")
	if herr != nil {
		return uuid.Nil, nil, nil, herr
	}
	ok, err := h.personCouldLink(ctx, nodeID, mode, rel)
	if err != nil {
		return uuid.Nil, nil, nil, h.fail(err)
	}
	if !ok {
		return uuid.Nil, nil, nil, errNotHere("revoke that link")
	}
	if herr := h.personMay(ctx, "revoke that link", "", func(a Actor) error { return h.s.rehearseRevokeLink(ctx, a, linkID) }, rel); herr != nil {
		return uuid.Nil, nil, nil, herr
	}
	return linkID, n, rel, nil
}

func opLinksRevoke(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	linkID, _, _, herr := h.checkRevoke(ctx, e)
	if herr != nil {
		return nil, herr
	}
	if err := h.s.RevokeLink(ctx, h.linkActor(), linkID); err != nil {
		return nil, h.writeRefusal(err, "")
	}
	return []any{map[string]any{"revoked": true}}, nil
}

func planLinksRevoke(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	linkID, n, rel, herr := h.checkRevoke(ctx, e)
	if herr != nil {
		return nil, herr
	}
	if herr := h.identityMay(func(Actor) error { return h.s.rehearseRevokeLink(ctx, h.linkActor(), linkID) }, ""); herr != nil {
		return nil, herr
	}
	e.Plan(PlanItem{Summary: "Revoke a share link to “" + n.Name + "”", Target: PlanTarget{ID: n.ID.String(), Name: n.Name, Path: strings.Join(rel, "/")}}, "")
	return []any{map[string]any{"revoked": true, "planned": true}}, nil
}
