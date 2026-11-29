package core

// A share link's address is a bearer credential: whoever holds it opens the
// item. A script never gets one in an answer (drive.links.create and
// drive.links.list return the link's id; the address reaches the person
// who ran the action only through run.reveal, resolved when they read the
// run, and only while they could make that link themselves:
// revealedLinkURLs). As defence in depth, an address that reaches a run's
// stored result, log or error anyway (a script that pieced one together)
// is redacted when the run is written (external review 2026-11, finding A;
// docs/scripts.md, "Links a run makes").

import (
	"bytes"
	"context"
	"regexp"

	"github.com/google/uuid"
)

// shareAddress is a share link's address, with or without its scheme and
// host: /s/ and a token or slug of at least 8 URL-safe characters.
var shareAddress = regexp.MustCompile(`(?:[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>\\/]+)?/s/[A-Za-z0-9_-]{8,}`)

// redactedAddress replaces an address; it keeps "/s/" so a reader sees that
// a link was there.
const redactedAddress = "/s/[redacted]"

// linkSecrets: the tokens and slugs of the links a run made, each of
// which is replaced wherever it appears, with or without its address.
func (s *Service) linkSecrets(ctx context.Context, created map[uuid.UUID]string) [][]byte {
	var ids []uuid.UUID
	for id, kind := range created {
		if kind == "link" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT token_enc, slug FROM share_links WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var enc []byte
		var slug *string
		if rows.Scan(&enc, &slug) != nil {
			continue
		}
		if tok := s.openToken(enc); len(tok) >= 8 {
			out = append(out, []byte(tok))
		}
		if slug != nil && len(*slug) >= 4 {
			out = append(out, []byte(*slug))
		}
	}
	return out
}

// redactAddresses returns b with every share address, and every one of
// secrets, replaced. b is JSON; the replacements keep it JSON (no quote or
// backslash is added or removed).
func redactAddresses(b []byte, secrets [][]byte) []byte {
	if len(b) == 0 {
		return b
	}
	out := shareAddress.ReplaceAll(b, []byte(redactedAddress))
	for _, sec := range secrets {
		out = bytes.ReplaceAll(out, sec, []byte("[redacted]"))
	}
	return out
}
