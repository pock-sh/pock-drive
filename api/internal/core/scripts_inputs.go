package core

// An action's input, checked as the person running it (docs/scripts-v2-spec.md
// S-20; workstream F3). scriptdecl.ValidateSteps checks the input against
// the declaration; checkInputRefs then checks what it refers to, as the
// person: a folder must be one they can open, inside the folder the script
// is bound to (and its field's `under`), every folder on the way to it
// theirs to open too; people must be people anyone who shares may pick;
// tags must be tags. Whatever is wrong, the answer names the field in the
// same words, so an id the person can't see is indistinguishable from one
// that does not exist. The browser's checks are hints only.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// The uniform refusals of references.
const (
	pickFolder = "pick a folder you can use"
	pickPeople = "pick people from the list"
)

// actionInput is raw checked for act of b up to the step upTo (-1: all of
// it) for person (nil: a run with no person). problems: what to show; err:
// the drive could not check.
func (s *Service) actionInput(ctx context.Context, person *Actor, b *boundScript, act scriptdecl.Action, raw json.RawMessage, upTo int) (*scriptdecl.Input, []scriptdecl.Problem, error) {
	in, probs := scriptdecl.ValidateSteps(act, raw, upTo)
	if len(probs) > 0 {
		return in, probs, nil
	}
	probs, err := s.checkInputRefs(ctx, person, b, act, in)
	return in, probs, err
}

// errInput is the refusal of a run whose input has problems: 422 invalid
// with {problems: [{field, message}]}.
func errInput(probs []scriptdecl.Problem) error {
	return &Error{Code: ErrInvalid, Msg: "the input is not valid: " + probs[0].Field + " " + probs[0].Message,
		Extra: map[string]any{"problems": probs}}
}

// checkInputRefs checks the references of a validated input as person
// (nil: no person; then folders must be inside the binding and readable by
// the script's identity). Tags are rewritten to their canonical form.
func (s *Service) checkInputRefs(ctx context.Context, person *Actor, b *boundScript, act scriptdecl.Action, in *scriptdecl.Input) ([]scriptdecl.Problem, error) {
	var probs []scriptdecl.Problem
	fields := map[string]scriptdecl.Field{}
	for _, f := range act.Fields() {
		fields[f.Name] = f
	}
	for _, name := range sortedNames(in.Folders) {
		msg, err := s.checkFolderField(ctx, person, b, fields[name], in.Folders[name])
		if err != nil {
			return nil, err
		}
		if msg != "" {
			probs = append(probs, scriptdecl.Problem{Field: name, Message: msg})
		}
	}
	for _, name := range sortedNames(in.People) {
		ok, err := s.peopleExist(ctx, person, in.People[name])
		if err != nil {
			return nil, err
		}
		if !ok {
			probs = append(probs, scriptdecl.Problem{Field: name, Message: pickPeople})
		}
	}
	for _, name := range sortedNames(in.Tags) {
		f := fields[name]
		var canon []string
		bad := ""
		for _, t := range in.Tags[name] {
			ref, err := ParseTag(t)
			if err != nil {
				bad = "holds a tag that isn't valid: " + cutText(t, 60)
				break
			}
			c := ref.String()
			if f.Prefix != "" && !scriptdecl.TagHasPrefix(c, f.Prefix) {
				bad = "every tag must start with " + f.Prefix
				break
			}
			canon = append(canon, c)
		}
		if bad != "" {
			probs = append(probs, scriptdecl.Problem{Field: name, Message: bad})
			continue
		}
		in.Tags[name] = canon
		in.Values[name] = canon
		if !f.Secret {
			in.Stored[name] = canon
		}
	}
	return probs, nil
}

// checkFolderField: id is a folder f may hold. Every refusal about what the
// person can't open reads the same (pickFolder); a folder they can open but
// outside the script's binding or the field's `under` says so.
func (s *Service) checkFolderField(ctx context.Context, person *Actor, b *boundScript, f scriptdecl.Field, id uuid.UUID) (string, error) {
	reader := Actor{}
	if person != nil {
		reader = *person
	} else {
		principal, err := s.UserByID(ctx, b.principal)
		if err != nil {
			return "", err
		}
		reader = Actor{User: principal, Channel: "script"}
	}
	n, err := s.loadNode(ctx, s.DB, reader, id, false)
	if errors.Is(err, ErrNotFound) {
		return pickFolder, nil
	}
	if err != nil {
		return "", err
	}
	if n.Kind != "folder" || person != nil && n.rank < scriptdecl.RankOf(f.CallerRole) {
		return pickFolder, nil
	}
	// The folders from the binding down to it, top first (empty: outside).
	rows, err := s.DB.Query(ctx, `SELECT np.ancestor_id, n.name FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
		JOIN node_paths a ON a.descendant_id = np.ancestor_id AND a.ancestor_id = $2 AND a.depth > 0
		WHERE np.descendant_id = $1 ORDER BY np.depth DESC`, id, b.anchor)
	if err != nil {
		return "", err
	}
	type step struct {
		id   uuid.UUID
		name string
	}
	path, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (step, error) {
		var p step
		return p, r.Scan(&p.id, &p.name)
	})
	if err != nil {
		return "", err
	}
	if len(path) == 0 && id != b.anchor {
		return "pick a folder inside the folder the script is attached to", nil
	}
	// Every folder on the way must be one the reader can open: a glob on
	// the names of folders they can't see would tell them about those names.
	ids := make([]uuid.UUID, 0, len(path))
	rel := make([]string, 0, len(path))
	for _, p := range path {
		ids = append(ids, p.id)
		rel = append(rel, p.name)
	}
	seen, err := s.readableIDs(ctx, s.DB, reader, ids)
	if err != nil {
		return "", err
	}
	if len(seen) != len(ids) {
		return pickFolder, nil
	}
	if f.Under != "" && !scriptdecl.MatchGlob(f.Under, rel) {
		return "pick a folder in " + f.Under, nil
	}
	return "", nil
}

// peopleExist: every id is a person who may be picked (an active person,
// not a service or a script's identity), for a caller who may pick people
// at all (guests can't browse the directory, SearchPrincipals). No person
// (a run with no one): any active person.
func (s *Service) peopleExist(ctx context.Context, person *Actor, ids []uuid.UUID) (bool, error) {
	if len(ids) == 0 {
		return true, nil
	}
	if person != nil && (person.User == nil || person.User.IsGuest()) {
		return false, nil
	}
	var n int
	err := s.DB.QueryRow(ctx, `SELECT count(*) FROM users u WHERE u.id = ANY($1) AND u.disabled_at IS NULL AND u.kind = 'person'
		AND NOT EXISTS (SELECT 1 FROM scripts sc WHERE sc.principal_id = u.id)`, ids).Scan(&n)
	return n == len(ids), err
}
