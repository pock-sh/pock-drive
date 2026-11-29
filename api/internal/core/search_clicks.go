package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SearchOpenedIn is one search result a person opened: what they had typed,
// the result, where it sat and on which surface. It is how ranking changes
// get judged on real use (docs/search.md, "Click log").
type SearchOpenedIn struct {
	Q       string    `json:"q"`
	NodeID  uuid.UUID `json:"node_id"`
	Rank    int       `json:"rank"`    // 1 = the first row of its surface
	Section string    `json:"section"` // see searchSections
	Surface string    `json:"surface"` // box | page
}

// searchSections are where an opened result sat.
var searchSections = map[string]bool{
	"recent": true, "pinned": true, "folders": true, "files": true, "content": true, "results": true,
}

// searchOpenedRate bounds the click log: 60 recorded a minute per person.
var searchOpenedRate = newPersonRate(60, time.Minute)

// SearchOpened records a routine search.result_opened event, at most 60 a
// minute per person (more are accepted and not recorded). The node goes
// in the event's data, not its node: the event is the searcher's own
// record (the admin audit log), never shown in the item's activity, sent to
// webhooks or streamed. Nothing is recorded (and no error says why) for an
// item the caller can't read without an admin override, so it is no oracle.
func (s *Service) SearchOpened(ctx context.Context, a Actor, in SearchOpenedIn) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	q := strings.TrimSpace(in.Q)
	switch {
	case q == "" || len(q) > 500:
		return errf(ErrInvalid, "q must be 1-500 characters")
	case in.Rank < 1 || in.Rank > 1000:
		return errf(ErrInvalid, "rank must be 1-1000")
	case !searchSections[in.Section]:
		return errf(ErrInvalid, "section must be recent, pinned, folders, files, content or results")
	case in.Surface != "box" && in.Surface != "page":
		return errf(ErrInvalid, "surface must be box or page")
	}
	n, err := s.loadNode(ctx, s.DB, a, in.NodeID, false)
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
			return nil
		}
		return err
	}
	if n.overrideFor(RankViewer) || !searchOpenedRate.allow(a.User.ID.String()) {
		return nil
	}
	s.emitNow(ctx, a, EventIn{Type: "search.result_opened", Routine: true, Data: map[string]any{
		"q": q, "node": n.ID, "kind": n.Kind, "rank": in.Rank, "section": in.Section, "surface": in.Surface}})
	return nil
}
