package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// Admin side of scripts: upload a release bundle, review each script's
// versions, approve exactly the rights to grant, reject, revoke, bind to a
// folder. Every change is an admin's and is an event.

// ScriptVersionSummary is one version in a list.
type ScriptVersionSummary struct {
	ID           uuid.UUID  `json:"id"`
	ScriptID     uuid.UUID  `json:"script_id"`
	Path         string     `json:"path"`
	SHA256       string     `json:"sha256"`
	BundleID     uuid.UUID  `json:"bundle_id"`
	BundleSHA256 string     `json:"bundle_sha256"`
	Tag          *string    `json:"tag"`
	Commit       *string    `json:"commit"`
	Version      *string    `json:"version"`
	State        string     `json:"state"`
	Title        string     `json:"title,omitempty"`
	FetchedAt    time.Time  `json:"fetched_at"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
}

// ScriptOut is a script with its approval and bindings.
type ScriptOut struct {
	ID              uuid.UUID              `json:"id"`
	Source          string                 `json:"source"`
	Path            string                 `json:"path"`
	Principal       UserRef                `json:"principal"`
	ApprovedVersion *ScriptVersionSummary  `json:"approved_version"`
	Versions        []ScriptVersionSummary `json:"versions"`
	Pending         int                    `json:"pending"`
	RevokedAt       *time.Time             `json:"revoked_at,omitempty"`
	RevokeReason    *string                `json:"revoke_reason,omitempty"`
	Bindings        []ScriptBinding        `json:"bindings"`
	CreatedAt       time.Time              `json:"created_at"`
}

// ScriptBinding is a script attached to a folder.
type ScriptBinding struct {
	ID         uuid.UUID  `json:"id"`
	ScriptID   uuid.UUID  `json:"script_id"`
	AnchorID   uuid.UUID  `json:"anchor_id"`
	AnchorName string     `json:"anchor_name"`
	VersionID  *uuid.UUID `json:"version_id"`
	State      string     `json:"state"`
	// StateReason: why it is paused (needs_rebind: <rights>, or the
	// admin's reason).
	StateReason       *string `json:"state_reason,omitempty"`
	BoundWithOverride bool    `json:"bound_with_override"`
	// Role is what the script's identity holds on the folder ("" when the
	// script has no approved version: then it holds nothing).
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	// CycleWarnings: loops this binding makes possible with the bindings
	// it overlaps (scripts_cycles.go); only in the answer to binding it.
	CycleWarnings []CycleWarning `json:"cycle_warnings,omitempty"`
	// Crosses: the restricted folders below the folder that its runs may
	// reach into (recordReach; review 2, High 2 part 1).
	Crosses []uuid.UUID `json:"crosses"`
	// Databases and DatabasesNote: what its db.run rights change now, and
	// the sentence for them (review 2, Medium 5).
	Databases     []MatchedDatabase `json:"databases,omitempty"`
	DatabasesNote string            `json:"databases_note,omitempty"`
}

// ScriptRight is a right with its sentence.
type ScriptRight struct {
	Right    string   `json:"right"`
	Scope    string   `json:"scope"`
	Only     []string `json:"only,omitempty"`
	Sentence string   `json:"sentence"`
	Risk     string   `json:"risk"`
	// Databases: for db.run, the databases its path pattern matches now
	// through the script's bindings (review 2, Medium 5); the sentence ends
	// "and any database later placed at that path".
	Databases []MatchedDatabase `json:"databases,omitempty"`
}

func scriptRight(r scriptdecl.Right) ScriptRight {
	rt, _ := scriptapi.RightByName(r.Name)
	return ScriptRight{Right: r.Name, Scope: r.Scope, Only: r.Only, Sentence: scriptdecl.Sentence(r), Risk: rt.Risk}
}

// PausedBinding is a binding an approval paused (spec S-06): the approver
// couldn't have bound the script there with the rights it gained.
type PausedBinding struct {
	ID       uuid.UUID       `json:"id"`
	AnchorID uuid.UUID       `json:"anchor_id"`
	Problems []BinderProblem `json:"problems"`
}

// BinderProblem is one right the binder couldn't grant on a folder
// (spec S-05).
type BinderProblem struct {
	Right  string `json:"right"`
	Scope  string `json:"scope"`
	Reason string `json:"reason"`
	// targetMissing: an actions.call target isn't bound here or has no
	// such action. A bind is refused for it; a run's recheck of the binder
	// is not (binderStillHolds): that is about the target, not about what
	// the binder may do, and the call itself is refused while it lasts.
	targetMissing bool
}

// BindingProblems is one binding's binder problems in a review.
type BindingProblems struct {
	BindingID uuid.UUID       `json:"binding_id"`
	Problems  []BinderProblem `json:"problems"`
}

// ScriptVersionDetail is what an admin reviews before approving.
type ScriptVersionDetail struct {
	ScriptVersionSummary
	Source      string                  `json:"source"`
	Declaration *scriptdecl.Declaration `json:"declaration"`
	Problems    []scriptdecl.Problem    `json:"problems"`
	Rights      []ScriptRight           `json:"rights"`
	Risk        *scriptdecl.Risk        `json:"risk"`
	// Trust: for a version with any write right, the one sentence on what
	// the caller rule does not promise (it holds within a run, not across).
	Trust string `json:"trust,omitempty"`
	// Change is against the approved version (first_version when none):
	// for rights, what that version was granted against what approving
	// this one grants (Proposed by default, or the selection reviewed with
	// ?rights=), never declaration against declaration (external review
	// 2026-11, finding D).
	Change *scriptdecl.Change `json:"change"`
	// Proposed: what approving it without choosing rights grants: the
	// declared rights less what the approved version's approver withheld
	// (scriptdecl.CarryForward). Withheld: what is left out for that
	// reason; granting it is an explicit selection, shown as a change.
	Proposed []ScriptRight `json:"proposed"`
	Withheld []ScriptRight `json:"withheld"`
	// Baseline identifies the approval this review compares against (the
	// approved version, when it was approved, its grants); an approval
	// must send it back, and is refused (409, with a fresh review) when
	// another approval came in between.
	Baseline string `json:"baseline"`
	// PendingDeliveries: hook deliveries still queued that were admitted
	// under another version (finding G): at run time each is checked
	// against the version then approved, and skipped if its hook or filter
	// no longer admits it.
	PendingDeliveries int `json:"pending_deliveries"`
	// CycleWarnings: loops approving this version (with the rights it
	// would be granted) makes possible with the scripts approved now,
	// wherever they are bound (scripts_cycles.go). A warning, not a refusal.
	CycleWarnings []CycleWarning `json:"cycle_warnings"`
	proposed      []scriptdecl.Right
	CodeUnchanged bool `json:"code_unchanged"`
	// Granted: the rights approved for this version (approved versions).
	Granted []ScriptRight `json:"granted"`
	Note    *string       `json:"note,omitempty"`
	// PausedBindings: in an approve answer, the bindings it paused.
	PausedBindings []PausedBinding `json:"paused_bindings,omitempty"`
	// BinderProblems: per binding of the script, what the admin looking
	// could not grant there of the rights this version adds or widens
	// (spec S-05, S-06): approving it would pause those (needs_rebind).
	BinderProblems []BindingProblems `json:"binder_problems"`
	// StoreNote: what approving it does to remembered values written by
	// tainted runs (scripts_taint.go), when there are any.
	StoreNote string `json:"store_note,omitempty"`
	// Actions: who will be able to see and run each action, in words
	// (including when admins cannot run it: a rule that names groups or
	// people only does not admit admins; they still stop, revoke and
	// inspect the script).
	Actions []ScriptActionReview `json:"actions"`
}

// ScriptActionReview is one action's gate in words.
type ScriptActionReview struct {
	Action string `json:"action"`
	Label  string `json:"label"`
	Run    string `json:"run"`
	See    string `json:"see"`
	// Groups: each group its rules name, and the group it means: pinned at
	// approval, or as it resolves now (G1; item 5): one that resolves to
	// no group admits nobody.
	Groups []ScriptGroupRef `json:"groups,omitempty"`
}

// ScriptGroupRef is a group a rule names, as it resolves today.
type ScriptGroupRef struct {
	Ref      string     `json:"ref"`
	Resolved bool       `json:"resolved"`
	ID       *uuid.UUID `json:"id,omitempty"`
	Name     string     `json:"name,omitempty"`
	// Pinned: resolved when the version was approved and kept (the gate
	// uses that group whatever it is called now); otherwise as of now,
	// and approving it pins this.
	Pinned bool `json:"pinned,omitempty"`
}

// groupRefsWith: as groupRefs, but a version approved since item 5 shows
// the groups its names were pinned to at approval (Pinned), by their
// names now.
func (s *Service) groupRefsWith(ctx context.Context, refs []string, pinned map[string]*uuid.UUID) ([]ScriptGroupRef, error) {
	if pinned == nil {
		return s.groupRefs(ctx, refs)
	}
	var out []ScriptGroupRef
	for _, ref := range refs {
		g := ScriptGroupRef{Ref: ref, Pinned: true}
		if id := pinned[ref]; id != nil {
			if err := s.DB.QueryRow(ctx, `SELECT name FROM groups WHERE id = $1`, *id).Scan(&g.Name); err == nil {
				g.Resolved, g.ID = true, id
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}
		out = append(out, g)
	}
	return out, nil
}

// groupRefs resolves the groups refs name (names, lower-case; never ids).
func (s *Service) groupRefs(ctx context.Context, refs []string) ([]ScriptGroupRef, error) {
	var out []ScriptGroupRef
	for _, ref := range refs {
		g := ScriptGroupRef{Ref: ref}
		var id uuid.UUID
		err := s.DB.QueryRow(ctx, `SELECT id, name FROM groups WHERE lower(name) = $1 ORDER BY id LIMIT 1`, ref).Scan(&id, &g.Name)
		if err == nil {
			g.Resolved, g.ID = true, &id
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

// ScriptUpload is what an upload stored.
type ScriptUpload struct {
	BundleID uuid.UUID              `json:"bundle_id"`
	SHA256   string                 `json:"sha256"`
	Repo     string                 `json:"repo"`
	Existed  bool                   `json:"existed"`
	Versions []ScriptVersionSummary `json:"versions"`
	// Unchanged: scripts whose newest version already has this source
	// (same sha256); no version is made for them and nothing is asked to
	// be reviewed again. Their existing version is in Versions.
	Unchanged []uuid.UUID `json:"unchanged"`
}

const scriptVersionSelect = `SELECT v.id, v.script_id, sc.path, v.sha256, v.bundle_id, b.sha256, b.tag, b.commit_sha, b.version, v.state,
	coalesce(v.declaration->>'title', ''), v.fetched_at, v.decided_at
	FROM script_versions v JOIN scripts sc ON sc.id = v.script_id JOIN script_bundles b ON b.id = v.bundle_id `

func scanScriptVersion(r pgx.Row) (ScriptVersionSummary, error) {
	var v ScriptVersionSummary
	err := r.Scan(&v.ID, &v.ScriptID, &v.Path, &v.SHA256, &v.BundleID, &v.BundleSHA256, &v.Tag, &v.Commit, &v.Version, &v.State, &v.Title, &v.FetchedAt, &v.DecidedAt)
	return v, err
}

// scriptAdminPower: what scripts give an admin beyond any person (the full
// run record, an action whose who rule admits admins) is the drive app's,
// as everything scriptAdmin guards: never a token's, whatever it may do
// otherwise (review of #139, item 2). With a token an admin is a person.
func scriptAdminPower(a Actor) bool {
	return a.User != nil && a.User.IsAdmin() && a.Scope == nil && a.LinkID == nil
}

func (s *Service) scriptAdmin(a Actor) error {
	if err := s.scriptsOn(); err != nil {
		return err
	}
	if err := requireAdmin(a); err != nil {
		return err
	}
	if a.Scope != nil {
		// Approving code is done in the drive app, never with a token.
		return errf(ErrForbidden, "scripts are managed in the drive app, not with a token")
	}
	return nil
}

// UploadScriptBundle stores a release bundle by its sha256 and reads each
// of its scripts' declarations in a worker. Every script in a new bundle
// becomes a new version to approve; a bundle already stored is answered
// as it was.
func (s *Service) UploadScriptBundle(ctx context.Context, a Actor, content []byte, source string) (*ScriptUpload, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	bd, err := scriptdecl.ReadBundle(content, strings.TrimSpace(source))
	if err != nil {
		return nil, errf(ErrInvalid, err.Error())
	}
	var existing uuid.UUID
	err = s.DB.QueryRow(ctx, `SELECT id FROM script_bundles WHERE sha256 = $1`, bd.SHA256).Scan(&existing)
	if err == nil {
		vs, err := s.scriptVersions(ctx, `WHERE v.bundle_id = $1 ORDER BY sc.path`, existing)
		return &ScriptUpload{BundleID: existing, SHA256: bd.SHA256, Repo: bd.Repo, Existed: true, Versions: vs, Unchanged: []uuid.UUID{}}, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	// Read every declaration first, outside the transaction: each is a
	// worker run with no host calls.
	type read struct {
		decl     json.RawMessage
		problems []scriptdecl.Problem
	}
	reads := make([]read, len(bd.Scripts))
	for i, sc := range bd.Scripts {
		d, probs, err := s.declareScript(ctx, sc.Source, sc.Path, sc.SHA256)
		if err != nil {
			return nil, err
		}
		reads[i] = read{d, probs}
	}
	bundleID := newID()
	files, _ := json.Marshal(bd.Files)
	unchanged := []uuid.UUID{}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO script_bundles (id, sha256, repo, tag, commit_sha, version, release, files, size, content, uploaded_by)
			VALUES ($1,$2,$3,nullif($4,''),nullif($5,''),nullif($6,''),$7,$8,$9,$10,$11)`,
			bundleID, bd.SHA256, bd.Repo, bd.Tag, bd.Commit, bd.Version, nullJSON(bd.Release), files, bd.Size, content, a.userID()); err != nil {
			if isUnique(err) {
				return errf(ErrConflict, "this bundle is being uploaded already")
			}
			return err
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: "script.source_added", Data: map[string]any{
			"bundle_id": bundleID, "sha256": bd.SHA256, "repo": bd.Repo, "tag": bd.Tag, "commit": bd.Commit, "scripts": len(bd.Scripts)}}); err != nil {
			return err
		}
		for i, sc := range bd.Scripts {
			scriptID, err := s.ensureScript(ctx, tx, a, bd.Repo, sc.Path)
			if err != nil {
				return err
			}
			// An unchanged script (its newest version has this source) gets
			// no new version and asks for no review (coordinator, S9).
			// A version read before declarations had a shape (review of
			// #139, item 1) runs nothing: the same source makes a new
			// version, read with its shape, to approve.
			var last uuid.UUID
			var lastSHA string
			var unshaped bool
			err = tx.QueryRow(ctx, `SELECT id, sha256, declaration IS NOT NULL AND declaration->>'shape' IS NULL
				FROM script_versions WHERE script_id = $1 ORDER BY fetched_at DESC, id DESC LIMIT 1`, scriptID).Scan(&last, &lastSHA, &unshaped)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err == nil && lastSHA == sc.SHA256 && !unshaped {
				unchanged = append(unchanged, last)
				continue
			}
			state, decl := "fetched", reads[i].decl
			var probs []byte
			if len(reads[i].problems) > 0 {
				state, decl = "invalid", nil
				probs, _ = json.Marshal(reads[i].problems)
			}
			vid := newID()
			if _, err := tx.Exec(ctx, `INSERT INTO script_versions (id, script_id, bundle_id, sha256, source, declaration, problems, state, fetched_by)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, vid, scriptID, bundleID, sc.SHA256, sc.Source, nullJSON(decl), nullJSON(probs), state, a.userID()); err != nil {
				return err
			}
			if err := s.emit(ctx, tx, a, EventIn{Type: "script.version_fetched", Data: map[string]any{
				"script_id": scriptID, "version_id": vid, "path": sc.Path, "sha256": sc.SHA256, "bundle_sha256": bd.SHA256, "commit": bd.Commit, "valid": state == "fetched"}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	vs, err := s.scriptVersions(ctx, `WHERE v.bundle_id = $1 OR v.id = ANY($2) ORDER BY sc.path`, bundleID, unchanged)
	return &ScriptUpload{BundleID: bundleID, SHA256: bd.SHA256, Repo: bd.Repo, Versions: vs, Unchanged: unchanged}, err
}

func nullJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

// declareScript reads a script's declaration in a worker and validates
// it: the declaration (normalised JSON) or the problems found.
func (s *Service) declareScript(ctx context.Context, source, path, sha string) (json.RawMessage, []scriptdecl.Problem, error) {
	select {
	case s.Scripts.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-s.Scripts.slots }()
	lim := s.Scripts.Limits
	lim.Timeout = 10 * time.Second
	res, err := s.Scripts.Runner.Declare(ctx, source, "@"+path+"@"+sha[:12], lim)
	if err != nil {
		s.Log.Error("script declaration worker", "path", path, "err", err)
		return nil, nil, errf(ErrNotConfigured, "scripts could not be read right now (the worker did not start)")
	}
	if res.Err != nil {
		msg := res.Err.Message
		if res.Err.Line > 0 {
			msg = fmt.Sprintf("line %d: %s", res.Err.Line, msg)
		}
		return nil, []scriptdecl.Problem{{Field: "", Message: msg}}, nil
	}
	d, err := scriptdecl.Parse(res.Value)
	if err != nil {
		var de *scriptdecl.Error
		if errors.As(err, &de) {
			return nil, de.Problems, nil
		}
		return nil, []scriptdecl.Problem{{Message: err.Error()}}, nil
	}
	if d.Shape != "" || res.Shape == "" {
		return nil, []scriptdecl.Problem{{Field: "shape", Message: "is the drive's, not the script's"}}, nil
	}
	d.Shape = res.Shape // what every run must read again (review of #139, item 1)
	b, _ := json.Marshal(d)
	return b, nil, nil
}

// ensureScript finds or makes the script at source/path, with its own
// service account (overview R2): no capabilities, no tokens, never staff.
func (s *Service) ensureScript(ctx context.Context, tx pgx.Tx, a Actor, source, path string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM scripts WHERE source = $1 AND path = $2`, source, path).Scan(&id)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	id, pid := newID(), newID()
	name := cutText("Script "+source+"/"+path, 200)
	if _, err := tx.Exec(ctx, `INSERT INTO users (id, subject, email, name, is_staff, base_role, capabilities, kind, description, created_by)
		VALUES ($1,$2,$3,$4,false,'member','{}','service',$5,$6)`, pid, "service:"+pid.String(), "service-"+pid.String()+"@service.invalid", name,
		"The identity of a script; it acts only inside the folders the script is bound to.", a.userID()); err != nil {
		return id, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO scripts (id, source, path, principal_id, created_by) VALUES ($1,$2,$3,$4,$5)`, id, source, path, pid, a.userID()); err != nil {
		return id, err
	}
	return id, s.emit(ctx, tx, a, EventIn{Type: "service.created", Data: map[string]any{"user_id": pid, "name": name, "script_id": id}})
}

// isScriptPrincipal reports whether a service account is a script's
// identity (no tokens may be made for it).
func (s *Service) isScriptPrincipal(ctx context.Context, q querier, id uuid.UUID) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scripts WHERE principal_id = $1)`, id).Scan(&ok)
	if err != nil && strings.Contains(err.Error(), "does not exist") {
		return false, nil // before the migration
	}
	return ok, err
}

// refuseScriptPrincipal refuses to change a script identity's access by
// hand: grants, group membership, capabilities, the guard exemption. Its
// access is its bindings' (syncScriptGrants), which admins change by
// binding, unbinding or revoking the script.
func (s *Service) refuseScriptPrincipal(ctx context.Context, id uuid.UUID) error {
	ok, err := s.isScriptPrincipal(ctx, s.DB, id)
	if err != nil {
		return err
	}
	if ok {
		return errf(ErrForbidden, "a script's identity gets access only from its bindings: bind, unbind or revoke the script instead")
	}
	return nil
}

func (s *Service) refuseScriptPrincipalToken(ctx context.Context, id uuid.UUID) error {
	ok, err := s.isScriptPrincipal(ctx, s.DB, id)
	if err != nil {
		return err
	}
	if ok {
		return errf(ErrForbidden, "a script's identity has no tokens: it acts only when its script runs")
	}
	return nil
}

func (s *Service) scriptVersions(ctx context.Context, where string, args ...any) ([]ScriptVersionSummary, error) {
	rows, err := s.DB.Query(ctx, scriptVersionSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScriptVersionSummary{}
	for rows.Next() {
		v, err := scanScriptVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ListScripts lists every script with its approval, versions and bindings.
func (s *Service) ListScripts(ctx context.Context, a Actor) ([]ScriptOut, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT id FROM scripts ORDER BY source, path LIMIT 500`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := make([]ScriptOut, 0, len(ids))
	for _, id := range ids {
		sc, err := s.script(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *sc)
	}
	return out, nil
}

// GetScript is one script.
func (s *Service) GetScript(ctx context.Context, a Actor, id uuid.UUID) (*ScriptOut, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	return s.script(ctx, id)
}

func (s *Service) script(ctx context.Context, id uuid.UUID) (*ScriptOut, error) {
	sc := ScriptOut{ID: id}
	var approved *uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT sc.source, sc.path, u.id, u.name, sc.approved_version_id, sc.revoked_at, sc.revoke_reason, sc.created_at
		FROM scripts sc JOIN users u ON u.id = sc.principal_id WHERE sc.id = $1`, id).
		Scan(&sc.Source, &sc.Path, &sc.Principal.ID, &sc.Principal.Name, &approved, &sc.RevokedAt, &sc.RevokeReason, &sc.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if sc.Versions, err = s.scriptVersions(ctx, `WHERE v.script_id = $1 ORDER BY v.fetched_at DESC LIMIT 50`, id); err != nil {
		return nil, err
	}
	for i, v := range sc.Versions {
		if approved != nil && v.ID == *approved {
			sc.ApprovedVersion = &sc.Versions[i]
		}
		if v.State == "fetched" {
			sc.Pending++
		}
	}
	sc.Bindings, err = s.scriptBindings(ctx, `WHERE sb.script_id = $1 ORDER BY sb.created_at`, id)
	return &sc, err
}

func (s *Service) scriptBindings(ctx context.Context, where string, args ...any) ([]ScriptBinding, error) {
	rows, err := s.DB.Query(ctx, `SELECT sb.id, sb.script_id, sb.anchor_id, n.name, sb.version_id, sb.state, sb.state_reason, sb.bound_with_override,
		coalesce(g.role, ''), sb.created_at,
		coalesce((SELECT array_agg(r.node_id ORDER BY r.node_id) FROM script_binding_reach r WHERE r.binding_id = sb.id), '{}'),
		coalesce(sb.version_id, (SELECT approved_version_id FROM scripts WHERE id = sb.script_id))
		FROM script_bindings sb JOIN nodes n ON n.id = sb.anchor_id LEFT JOIN grants g ON g.id = sb.grant_id `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScriptBinding{}
	var versions []*uuid.UUID
	for rows.Next() {
		var b ScriptBinding
		var v *uuid.UUID
		if err := rows.Scan(&b.ID, &b.ScriptID, &b.AnchorID, &b.AnchorName, &b.VersionID, &b.State, &b.StateReason, &b.BoundWithOverride,
			&b.Role, &b.CreatedAt, &b.Crosses, &v); err != nil {
			return nil, err
		}
		out = append(out, b)
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	grants := map[uuid.UUID][]scriptdecl.Right{}
	for i := range out {
		b := &out[i]
		if versions[i] == nil {
			continue
		}
		g, ok := grants[*versions[i]]
		if !ok {
			if g, err = s.scriptGrants(ctx, s.DB, *versions[i]); err != nil {
				return nil, err
			}
			grants[*versions[i]] = g
		}
		var more int
		if b.Databases, more, err = s.dbRunMatches(ctx, b.ID, b.AnchorID, b.AnchorName, g); err != nil {
			return nil, err
		}
		b.DatabasesNote = dbRunNote(g, len(b.Databases), more)
	}
	return out, nil
}

// dbRunRightMatches fills a db.run right's Databases on a version's
// review: what its path pattern matches now through each of the script's
// bindings (review 2, Medium 5).
func (s *Service) dbRunRightMatches(ctx context.Context, scriptID uuid.UUID, rs []ScriptRight) error {
	if !slices.ContainsFunc(rs, func(r ScriptRight) bool { return r.Right == "db.run" }) {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT sb.id, sb.anchor_id, n.name FROM script_bindings sb JOIN nodes n ON n.id = sb.anchor_id
		WHERE sb.script_id = $1 ORDER BY sb.created_at`, scriptID)
	if err != nil {
		return err
	}
	type bnd struct {
		id, anchor uuid.UUID
		name       string
	}
	var bs []bnd
	for rows.Next() {
		var b bnd
		if err := rows.Scan(&b.id, &b.anchor, &b.name); err != nil {
			rows.Close()
			return err
		}
		bs = append(bs, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range rs {
		if rs[i].Right != "db.run" {
			continue
		}
		right := []scriptdecl.Right{{Name: rs[i].Right, Scope: rs[i].Scope, Only: rs[i].Only}}
		for _, b := range bs {
			m, _, err := s.dbRunMatches(ctx, b.id, b.anchor, b.name, right)
			if err != nil {
				return err
			}
			rs[i].Databases = append(rs[i].Databases, m...)
		}
	}
	return nil
}

// ScriptVersion is a version for review: its source, declaration, rights
// in words, risk, and what it changes against the approved version.
func (s *Service) ScriptVersion(ctx context.Context, a Actor, id uuid.UUID) (*ScriptVersionDetail, error) {
	return s.ScriptVersionFor(ctx, a, id, nil)
}

// ScriptVersionFor is ScriptVersion with the change computed for a chosen
// grant (selection, as an approval's rights would be sent), not the
// default one: the review of restoring a right the previous approver
// withheld shows it widened (external review 2026-11, finding D).
func (s *Service) ScriptVersionFor(ctx context.Context, a Actor, id uuid.UUID, selection *[]scriptdecl.Right) (*ScriptVersionDetail, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	v, err := s.scriptVersionWith(ctx, s.DB, id, selection)
	if err != nil {
		return nil, err
	}
	v.BinderProblems = []BindingProblems{}
	if v.Change != nil && v.Declaration != nil {
		if v.BinderProblems, err = s.reviewBinderProblems(ctx, a, v.ScriptID, v.Change.Grows()); err != nil {
			return nil, err
		}
		var n int
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM script_store WHERE beyond AND binding_id IN (SELECT id FROM script_bindings WHERE script_id = $1)`,
			v.ScriptID).Scan(&n); err != nil {
			return nil, err
		}
		// A version that runs on its own keeps them whatever is granted:
		// its hooks and schedules read them (scripts_taint.go).
		if !keepsBeyond(v.Declaration, nil) {
			v.StoreNote = storeNote(runTainted(v.Declaration.Rights, false), n)
		}
		// Approving a version that adds hooks or schedules pauses every
		// binding still on (review B): the screen says so.
		if !v.Change.FirstVersion && len(v.Change.AddedHooks)+len(v.Change.AddedSchedules) > 0 {
			bs, err := s.scriptBindings(ctx, `WHERE sb.script_id = $1 AND sb.state = 'on' ORDER BY sb.created_at`, v.ScriptID)
			if err != nil {
				return nil, err
			}
			for _, b := range bs {
				v.BinderProblems = append(v.BinderProblems, BindingProblems{BindingID: b.ID, Problems: []BinderProblem{triggersAdded}})
			}
		}
	}
	return v, nil
}

// storeNote: the approval screen's words on values tainted runs
// remembered (n of them), for a version that keeps the beyond-read right
// (keeps) or drops it.
func storeNote(keeps bool, n int) string {
	if n == 0 {
		return ""
	}
	values := fmt.Sprintf("%d remembered values", n)
	if n == 1 {
		values = "1 remembered value"
	}
	if keeps {
		return "Approving it without " + scriptdecl.ReadBeyondCaller + " clears " + values + " written under that right."
	}
	return "This version drops " + scriptdecl.ReadBeyondCaller + ": " + values + " written under it will be cleared."
}

// reviewBinderProblems is what the reviewing admin could not grant of the
// rights that grow, binding by binding (no override: an approval never
// uses one).
func (s *Service) reviewBinderProblems(ctx context.Context, a Actor, scriptID uuid.UUID, grows []scriptdecl.Right) ([]BindingProblems, error) {
	out := []BindingProblems{}
	if len(grows) == 0 {
		return out, nil
	}
	bs, err := s.scriptBindings(ctx, `WHERE sb.script_id = $1 ORDER BY sb.created_at`, scriptID)
	if err != nil {
		return nil, err
	}
	for _, b := range bs {
		var problems []BinderProblem
		n, err := s.loadNode(ctx, s.DB, a, b.AnchorID, false)
		switch {
		case errors.Is(err, ErrNotFound):
			problems = []BinderProblem{{Right: grows[0].Name, Scope: grows[0].Scope, Reason: "you can't see this folder"}}
		case err != nil:
			return nil, err
		default:
			if problems, _, err = s.binderProblems(ctx, s.DB, a, n, grows, false); err != nil {
				return nil, err
			}
		}
		if len(problems) > 0 {
			out = append(out, BindingProblems{BindingID: b.ID, Problems: problems})
		}
	}
	return out, nil
}

func (s *Service) scriptVersion(ctx context.Context, id uuid.UUID) (*ScriptVersionDetail, error) {
	return s.scriptVersionWith(ctx, s.DB, id, nil)
}

// approvalBaseline identifies a script's current approval (finding D):
// "none" when no version is approved, else a digest of the approved
// version, when it was approved, whether it is revoked, and its grants.
func (s *Service) approvalBaseline(ctx context.Context, q querier, scriptID uuid.UUID) (string, error) {
	var approved *uuid.UUID
	var decided, revoked *time.Time
	if err := q.QueryRow(ctx, `SELECT sc.approved_version_id, v.decided_at, sc.revoked_at FROM scripts sc
		LEFT JOIN script_versions v ON v.id = sc.approved_version_id WHERE sc.id = $1`, scriptID).Scan(&approved, &decided, &revoked); err != nil {
		return "", err
	}
	if approved == nil {
		return "none", nil
	}
	grants, err := s.scriptGrants(ctx, q, *approved)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s|%v|%v|", approved, decided, revoked)
	for _, g := range grants {
		fmt.Fprintf(h, "%s;", g)
	}
	return hex.EncodeToString(h.Sum(nil))[:32], nil
}

// selectedGrant is the grant an approval with rights asked (nil: the
// default, CarryForward's) makes of the declared rights: a subset, never
// more.
func selectedGrant(declared, proposed []scriptdecl.Right, asked *[]scriptdecl.Right) ([]scriptdecl.Right, error) {
	if asked == nil {
		return proposed, nil
	}
	grant := []scriptdecl.Right{}
	for _, r := range *asked {
		k := slices.IndexFunc(declared, func(d scriptdecl.Right) bool { return d.Key() == r.Key() })
		if k < 0 {
			return nil, errf(ErrInvalid, "the script does not ask for "+r.Key()+"; only declared rights can be granted")
		}
		g, err := scriptdecl.Grant(declared[k], r)
		if err != nil {
			return nil, errf(ErrInvalid, err.Error())
		}
		if !slices.ContainsFunc(grant, func(x scriptdecl.Right) bool { return x.Key() == g.Key() }) {
			grant = append(grant, g)
		}
	}
	return grant, nil
}

func (s *Service) scriptVersionWith(ctx context.Context, q querier, id uuid.UUID, selection *[]scriptdecl.Right) (*ScriptVersionDetail, error) {
	vs, err := s.scriptVersions(ctx, `WHERE v.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(vs) == 0 {
		return nil, ErrNotFound
	}
	d := ScriptVersionDetail{ScriptVersionSummary: vs[0], Problems: []scriptdecl.Problem{}, Rights: []ScriptRight{}, Granted: []ScriptRight{},
		Actions: []ScriptActionReview{}}
	var decl, probs []byte
	var approved *uuid.UUID
	if err := s.DB.QueryRow(ctx, `SELECT v.source, v.declaration, v.problems, v.note, sc.approved_version_id
		FROM script_versions v JOIN scripts sc ON sc.id = v.script_id WHERE v.id = $1`, id).Scan(&d.Source, &decl, &probs, &d.Note, &approved); err != nil {
		return nil, err
	}
	if len(probs) > 0 {
		_ = json.Unmarshal(probs, &d.Problems)
	}
	if len(decl) == 0 {
		return &d, nil
	}
	if d.Declaration, err = scriptdecl.Parse(declJSON(decl)); err != nil {
		return nil, err
	}
	for _, r := range d.Declaration.Rights {
		d.Rights = append(d.Rights, scriptRight(r))
	}
	pinned, err := s.pinnedGroupRefs(ctx, q, id)
	if err != nil {
		return nil, err
	}
	for _, name := range sortedNames(d.Declaration.Actions) {
		act := d.Declaration.Actions[name]
		refs := slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(act.Who.Run.Groups), act.Who.See.Groups...))))
		groups, err := s.groupRefsWith(ctx, refs, pinned)
		if err != nil {
			return nil, err
		}
		d.Actions = append(d.Actions, ScriptActionReview{Action: name, Label: act.Label,
			Run: scriptdecl.WhoSentence(act.Who.Run, "run"), See: scriptdecl.WhoSentence(act.Who.See, "see"), Groups: groups})
	}
	risk := scriptdecl.RiskOf(d.Declaration)
	d.Risk = &risk
	d.Trust = scriptdecl.Trust(d.Declaration)
	var source string
	if err := s.DB.QueryRow(ctx, `SELECT source FROM scripts WHERE id = $1`, d.ScriptID).Scan(&source); err != nil {
		return nil, err
	}
	if err := s.rateCallsBeyond(ctx, &d, source); err != nil {
		return nil, err
	}
	var prev *scriptdecl.Declaration
	var prevGrant []scriptdecl.Right
	if approved != nil && *approved != id {
		var pdecl []byte
		var psha string
		if err := q.QueryRow(ctx, `SELECT declaration, sha256 FROM script_versions WHERE id = $1`, *approved).Scan(&pdecl, &psha); err != nil {
			return nil, err
		}
		if prev, err = scriptdecl.Parse(declJSON(pdecl)); err != nil {
			return nil, err
		}
		if prevGrant, err = s.scriptGrants(ctx, q, *approved); err != nil {
			return nil, err
		}
		d.CodeUnchanged = psha == d.SHA256
	}
	if d.Baseline, err = s.approvalBaseline(ctx, q, d.ScriptID); err != nil {
		return nil, err
	}
	// What approving it grants (by default, or as selected), compared with
	// what the approved version was granted (finding D).
	proposed, withheld := scriptdecl.CarryForward(prev, prevGrant, d.Declaration.Rights)
	d.Proposed, d.Withheld = []ScriptRight{}, []ScriptRight{}
	for _, r := range proposed {
		d.Proposed = append(d.Proposed, scriptRight(r))
	}
	for _, r := range withheld {
		d.Withheld = append(d.Withheld, scriptRight(r))
	}
	d.proposed = proposed
	grant, err := selectedGrant(d.Declaration.Rights, proposed, selection)
	if err != nil {
		return nil, err
	}
	ch := scriptdecl.CompareGrants(prev, prevGrant, d.Declaration, grant)
	d.Change = &ch
	if err := q.QueryRow(ctx, `SELECT count(*) FROM script_deliveries d JOIN script_bindings sb ON sb.id = d.binding_id
		WHERE sb.script_id = $1 AND d.state IN ('queued', 'running') AND d.version_id IS DISTINCT FROM $2`, d.ScriptID, id).Scan(&d.PendingDeliveries); err != nil {
		return nil, err
	}
	granted := *d.Declaration
	granted.Rights = grant
	if d.CycleWarnings, err = s.versionCycles(ctx, q, d.ScriptID, d.Declaration.Title, &granted); err != nil {
		return nil, err
	}
	if d.CycleWarnings == nil {
		d.CycleWarnings = []CycleWarning{}
	}
	grants, err := s.scriptGrants(ctx, s.DB, id)
	if err != nil {
		return nil, err
	}
	for _, r := range grants {
		d.Granted = append(d.Granted, scriptRight(r))
	}
	if err := s.dbRunRightMatches(ctx, d.ScriptID, d.Rights); err != nil {
		return nil, err
	}
	if err := s.dbRunRightMatches(ctx, d.ScriptID, d.Granted); err != nil {
		return nil, err
	}
	return &d, nil
}

// declJSON turns a stored (normalised) declaration back into the form
// Parse reads: rights as pairs, run functions marked.
func declJSON(stored []byte) []byte {
	var d scriptdecl.Declaration
	if json.Unmarshal(stored, &d) != nil {
		return stored
	}
	m := map[string]any{"api": d.API, "title": d.Title}
	if d.Description != "" {
		m["description"] = d.Description
	}
	if d.Owner != "" {
		m["owner"] = d.Owner
	}
	if len(d.Levels) > 0 {
		m["levels"] = d.Levels
	}
	rights := [][]any{}
	for _, r := range d.Rights {
		if len(r.Only) > 0 {
			rights = append(rights, []any{r.Name, r.Scope, r.Only})
		} else {
			rights = append(rights, []any{r.Name, r.Scope})
		}
	}
	m["rights"] = rights
	// Entries with a run function: actions, hooks and schedules.
	withRun := func(entries any) map[string]any {
		b, _ := json.Marshal(entries)
		var em map[string]map[string]any
		_ = json.Unmarshal(b, &em)
		out := map[string]any{}
		for name, e := range em {
			if e == nil {
				e = map[string]any{}
			}
			e["run"] = map[string]bool{"$fn": true}
			out[name] = e
		}
		return out
	}
	m["actions"] = withRun(d.Actions)
	if len(d.On) > 0 {
		m["on"] = withRun(d.On)
	}
	if len(d.Every) > 0 {
		m["every"] = withRun(d.Every)
	}
	if d.Events != nil {
		m["events"] = d.Events
	}
	if d.Shape != "" {
		m["shape"] = d.Shape
	}
	b, _ := json.Marshal(m)
	return b
}

func (s *Service) scriptGrants(ctx context.Context, q querier, versionID uuid.UUID) ([]scriptdecl.Right, error) {
	rows, err := q.Query(ctx, `SELECT right_name, scope, only_values FROM script_grants WHERE version_id = $1 ORDER BY right_name, scope`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []scriptdecl.Right{}
	for rows.Next() {
		var r scriptdecl.Right
		if err := rows.Scan(&r.Name, &r.Scope, &r.Only); err != nil {
			return nil, err
		}
		if len(r.Only) == 0 {
			r.Only = nil
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ScriptApproveIn approves a version. VersionSHA256 must be the content
// the admin reviewed; Rights, when sent, are the declared rights to grant
// (a subset; never more): none sent grants all declared.
type ScriptApproveIn struct {
	VersionSHA256 string              `json:"version_sha256"`
	Baseline      string              `json:"baseline"` // the review's baseline (finding D)
	Rights        *[]scriptdecl.Right `json:"rights"`
	Note          string              `json:"note"`
}

// ApproveScriptVersion approves a version with exactly the rights granted.
// The previous approved version is superseded; the script's identity gets
// its role on each bound folder (editor when a granted right may change
// the drive, viewer otherwise).
func (s *Service) ApproveScriptVersion(ctx context.Context, a Actor, id uuid.UUID, in ScriptApproveIn) (*ScriptVersionDetail, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	v, err := s.scriptVersion(ctx, id)
	if err != nil {
		return nil, err
	}
	switch {
	case v.Declaration == nil:
		return nil, errf(ErrInvalid, "this version's declaration has problems; it can't be approved")
	case v.State != "fetched" && v.State != "superseded":
		return nil, errf(ErrConflict, "this version is "+v.State+"; only a new or superseded version can be approved")
	case in.VersionSHA256 != v.SHA256:
		return nil, errf(ErrStale, "version_sha256 must be the sha256 of the version you reviewed")
	}
	// Without rights chosen, the default grant: the declared rights less
	// what the previous approver withheld (finding D), never simply all.
	grant, err := selectedGrant(v.Declaration.Rights, v.proposed, in.Rights)
	if err != nil {
		return nil, err
	}
	if err := s.partsApproval(v.Declaration, grant); err != nil {
		return nil, err
	}
	for _, r := range grant {
		if strings.HasPrefix(r.Scope, "node:") {
			return nil, errf(ErrInvalid, "rights on a fixed item (node: scopes) can't be granted yet; grant the binding's rights only")
		}
	}
	var prev []scriptdecl.Right
	var paused []PausedBinding
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var approved *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT approved_version_id FROM scripts WHERE id = $1 FOR UPDATE`, v.ScriptID).Scan(&approved); err != nil {
			return err
		}
		// The approval the reviewer compared against is still the one in
		// place (finding D): what they read is what this commits. With
		// nothing approved yet, an approval that sends no baseline is taken
		// as compared against nothing.
		base, err := s.approvalBaseline(ctx, tx, v.ScriptID)
		if err != nil {
			return err
		}
		if in.Baseline != base && !(in.Baseline == "" && base == "none") || base != v.Baseline {
			return errStaleBaseline
		}
		var state string
		if err := tx.QueryRow(ctx, `SELECT state FROM script_versions WHERE id = $1`, id).Scan(&state); err != nil {
			return err
		}
		if state != "fetched" && state != "superseded" {
			return errf(ErrConflict, "this version was decided meanwhile ("+state+")")
		}
		if approved != nil {
			if prev, err = s.scriptGrants(ctx, tx, *approved); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE script_versions SET state = 'superseded' WHERE id = $1`, *approved); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE script_versions SET state = 'approved', decided_by = $2, decided_at = now(), note = nullif($3,'') WHERE id = $1`,
			id, a.userID(), cutText(in.Note, 1000)); err != nil {
			return err
		}
		if err := s.pinGroupRefs(ctx, tx, id); err != nil { // item 5: names → ids, now
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM script_grants WHERE version_id = $1`, id); err != nil {
			return err
		}
		for _, r := range grant {
			if _, err := tx.Exec(ctx, `INSERT INTO script_grants (version_id, right_name, scope, granted_by, only_values) VALUES ($1,$2,$3,$4,$5)`,
				id, r.Name, r.Scope, a.userID(), onlyValues(r.Only)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE scripts SET approved_version_id = $2, revoked_at = NULL, revoked_by = NULL, revoke_reason = NULL WHERE id = $1`, v.ScriptID, id); err != nil {
			return err
		}
		if err := s.syncScriptGrants(ctx, tx, a, v.ScriptID); err != nil {
			return err
		}
		// Without the beyond-read right or a run on its own, what tainted
		// runs remembered goes (scripts_taint.go): no run of this version
		// that a person starts could read it.
		if !keepsBeyond(v.Declaration, grant) {
			if _, err := tx.Exec(ctx, `DELETE FROM script_store WHERE beyond AND binding_id IN (SELECT id FROM script_bindings WHERE script_id = $1)`, v.ScriptID); err != nil {
				return err
			}
		}
		added, removed := []scriptdecl.Right{}, []scriptdecl.Right{}
		for _, r := range grant {
			if !slices.ContainsFunc(prev, r.Equal) {
				added = append(added, r)
			}
		}
		for _, r := range prev {
			if !slices.ContainsFunc(grant, r.Equal) {
				removed = append(removed, r)
			}
		}
		// What grows against the grants before (spec S-06): bindings whose
		// folder the approver couldn't bind with these rights are paused.
		ch := scriptdecl.Compare(&scriptdecl.Declaration{Rights: prev}, &scriptdecl.Declaration{Rights: grant})
		if paused, err = s.pauseForRebind(ctx, tx, a, v.ScriptID, ch.Grows()); err != nil {
			return err
		}
		// A target that now reads beyond the person (review 2, High 1):
		// its callers' bindings wait for their folders' managers.
		if runTainted(grant, false) && !runTainted(prev, false) {
			callers, err := s.callersOf(ctx, tx, v.ScriptID)
			if err != nil {
				return err
			}
			for _, c := range callers {
				more, err := s.pauseAllForRebind(ctx, tx, a, c, callsBeyondAdded(v.Path))
				if err != nil {
					return err
				}
				paused = append(paused, more...)
			}
		}
		// A version that adds hooks or schedules runs where it is bound
		// without anyone clicking (review B): material, whatever its
		// rights. Every binding still on waits for its folder's manager to
		// bind it again.
		if v.Change != nil && !v.Change.FirstVersion && len(v.Change.AddedHooks)+len(v.Change.AddedSchedules) > 0 {
			more, err := s.pauseAllForRebind(ctx, tx, a, v.ScriptID, triggersAdded)
			if err != nil {
				return err
			}
			paused = append(paused, more...)
		}
		for _, hook := range approveHooks {
			if err := hook(ctx, s, tx, v); err != nil {
				return err
			}
		}
		return s.emit(ctx, tx, a, EventIn{Type: "script.approved", Data: map[string]any{
			"script_id": v.ScriptID, "version": id, "sha256": v.SHA256, "commit": v.Commit,
			"grants": grant, "added_rights": added, "removed_rights": removed}})
	})
	if errors.Is(err, errStaleBaseline) {
		fresh, ferr := s.ScriptVersion(ctx, a, id)
		if ferr != nil {
			return nil, ferr
		}
		return nil, &Error{Code: ErrStale, Msg: "another approval of this script came in since you reviewed it; review the change again",
			Extra: map[string]any{"review": fresh}}
	}
	if err != nil {
		return nil, err
	}
	out, err := s.scriptVersion(ctx, id)
	if out != nil {
		out.PausedBindings = paused
	}
	return out, err
}

// errStaleBaseline: an approval compared against an approval no longer in
// place (finding D).
var errStaleBaseline = errors.New("stale approval baseline")

// approveHooks run inside an approval's transaction, after the grants are
// written (F2 subscribes the version's hooks here: syncSubscriptions).
var approveHooks []func(ctx context.Context, s *Service, tx pgx.Tx, v *ScriptVersionDetail) error

// onlyValues is an only-list as stored (never NULL).
func onlyValues(only []string) []string {
	if only == nil {
		return []string{}
	}
	return only
}

// RejectScriptVersion refuses a new version; it can't run or be approved.
func (s *Service) RejectScriptVersion(ctx context.Context, a Actor, id uuid.UUID, note string) (*ScriptVersionDetail, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var scriptID uuid.UUID
		var state, sha string
		err := tx.QueryRow(ctx, `SELECT script_id, state, sha256 FROM script_versions WHERE id = $1 FOR UPDATE`, id).Scan(&scriptID, &state, &sha)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if state != "fetched" && state != "invalid" {
			return errf(ErrConflict, "only a version waiting for review can be rejected (this one is "+state+"); revoke an approved script instead")
		}
		if _, err := tx.Exec(ctx, `UPDATE script_versions SET state = 'rejected', decided_by = $2, decided_at = now(), note = nullif($3,'')
			WHERE id = $1`, id, a.userID(), cutText(note, 1000)); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "script.rejected", Data: map[string]any{"script_id": scriptID, "version": id, "sha256": sha, "note": cutText(note, 1000)}})
	})
	if err != nil {
		return nil, err
	}
	return s.scriptVersion(ctx, id)
}

// RevokeScript withdraws a script's approval: its approved version is
// revoked, its identity loses every grant, its runs in flight stop. It
// runs again only once an admin approves a version.
func (s *Service) RevokeScript(ctx context.Context, a Actor, id uuid.UUID, reason string) (*ScriptOut, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	reason = cutText(reason, 500)
	if reason == "" {
		return nil, errf(ErrInvalid, "say why the script is being revoked")
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var approved *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT approved_version_id FROM scripts WHERE id = $1 FOR UPDATE`, id).Scan(&approved)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if approved == nil {
			return errf(ErrConflict, "this script has no approved version")
		}
		if _, err := tx.Exec(ctx, `UPDATE script_versions SET state = 'revoked', decided_by = $2, decided_at = now() WHERE id = $1`, *approved, a.userID()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE scripts SET approved_version_id = NULL, revoked_at = now(), revoked_by = $2, revoke_reason = $3 WHERE id = $1`,
			id, a.userID(), reason); err != nil {
			return err
		}
		if err := s.syncScriptGrants(ctx, tx, a, id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "script.revoked", Data: map[string]any{"script_id": id, "version": *approved, "reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	s.Scripts.cancelRuns(id)
	return s.script(ctx, id)
}

// syncScriptGrants gives the script's identity its role on each bound
// folder from its approved rights, or takes every grant away when it has
// none approved.
func (s *Service) syncScriptGrants(ctx context.Context, tx pgx.Tx, a Actor, scriptID uuid.UUID) error {
	var principal uuid.UUID
	var approved *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT principal_id, approved_version_id FROM scripts WHERE id = $1`, scriptID).Scan(&principal, &approved); err != nil {
		return err
	}
	role := ""
	var grants []scriptdecl.Right
	if approved != nil {
		var err error
		if grants, err = s.scriptGrants(ctx, tx, *approved); err != nil {
			return err
		}
		// The lowest role that holds every granted right (the rights
		// table's roles: viewer or editor; links.create's share right is
		// Actor.LinkShare, for the link calls only).
		var names []string
		for _, g := range grants {
			names = append(names, g.Name)
		}
		role = scriptapi.RoleFor(names)
	}
	if err := scriptIdentityCaps(ctx, tx, principal, grants); err != nil {
		return err
	}
	// Only a binding that is on holds a grant (review 2, High 2): paused
	// (by an admin, needs_rebind, a target's change) it holds none, so its
	// identity reaches nothing there until it is on again.
	rows, err := tx.Query(ctx, `SELECT id, anchor_id, grant_id, state = 'on' FROM script_bindings WHERE script_id = $1 FOR UPDATE`, scriptID)
	if err != nil {
		return err
	}
	type bnd struct {
		id, anchor uuid.UUID
		grant      *uuid.UUID
		on         bool
	}
	var bs []bnd
	for rows.Next() {
		var b bnd
		if err := rows.Scan(&b.id, &b.anchor, &b.grant, &b.on); err != nil {
			rows.Close()
			return err
		}
		bs = append(bs, b)
	}
	rows.Close()
	// Bindings that are off first, so removing their grants never takes one
	// an on binding holds on the same folder.
	slices.SortStableFunc(bs, func(x, y bnd) int {
		switch {
		case x.on == y.on:
			return 0
		case !x.on:
			return -1
		}
		return 1
	})
	keep := []uuid.UUID{}
	for _, b := range bs {
		r := role
		if !b.on {
			r = ""
		}
		if err := s.setBindingGrant(ctx, tx, a, b.id, b.anchor, principal, b.grant, r); err != nil {
			return err
		}
		if r == "" {
			continue
		}
		keep = append(keep, b.anchor)
		// The restricted folders it crosses (recordReach): the same role,
		// while it is on.
		rows, err := tx.Query(ctx, `SELECT node_id FROM script_binding_reach WHERE binding_id = $1`, b.id)
		if err != nil {
			return err
		}
		reach, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, n := range reach {
			if _, err := tx.Exec(ctx, `INSERT INTO grants (id, node_id, principal_type, principal_id, role, created_by)
				VALUES ($1,$2,'user',$3,$4,$5)
				ON CONFLICT (node_id, principal_type, coalesce(principal_id, '00000000-0000-0000-0000-000000000000'::uuid))
				DO UPDATE SET role = EXCLUDED.role, expires_at = NULL`, newID(), n, principal, r, a.userID()); err != nil {
				return err
			}
			keep = append(keep, n)
		}
	}
	// The identity holds grants exactly on its on bindings' folders and the
	// restricted folders they cross.
	_, err = tx.Exec(ctx, `DELETE FROM grants WHERE principal_type = 'user' AND principal_id = $1 AND NOT (node_id = ANY($2))`, principal, keep)
	return err
}

// setBindingGrant makes the binding's grant hold role ("" removes it).
func (s *Service) setBindingGrant(ctx context.Context, tx pgx.Tx, a Actor, bindingID, anchor, principal uuid.UUID, grant *uuid.UUID, role string) error {
	if role == "" {
		if grant != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM grants WHERE id = $1`, *grant); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE script_bindings SET grant_id = NULL WHERE id = $1`, bindingID)
		return err
	}
	var gid uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO grants (id, node_id, principal_type, principal_id, role, created_by)
		VALUES ($1,$2,'user',$3,$4,$5)
		ON CONFLICT (node_id, principal_type, coalesce(principal_id, '00000000-0000-0000-0000-000000000000'::uuid))
		DO UPDATE SET role = EXCLUDED.role, expires_at = NULL RETURNING id`, newID(), anchor, principal, role, a.userID()).Scan(&gid); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE script_bindings SET grant_id = $2 WHERE id = $1`, bindingID, gid)
	return err
}

// BindScript attaches an approved script to a folder: its actions appear
// there and in its subtree (as each action's "where" says), and its
// identity gets its role on the folder.
func (s *Service) BindScript(ctx context.Context, a Actor, scriptID, anchorID uuid.UUID) (*ScriptBinding, error) {
	return s.BindScriptWith(ctx, a, scriptID, anchorID, ScriptBindIn{})
}

// ScriptBindIn: UseOverride lets an admin grant rights they hold on the
// folder only through their admin override (spec S-05); the binding
// records it.
type ScriptBindIn struct {
	UseOverride bool `json:"use_override"`
}

// BindScriptWith binds after the binder check (spec S-05): the binder must
// be able to do on the folder what each approved right lets the script do.
func (s *Service) BindScriptWith(ctx context.Context, a Actor, scriptID, anchorID uuid.UUID, in ScriptBindIn) (*ScriptBinding, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	n, err := s.loadNode(ctx, s.DB, a, anchorID, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "a script is bound to a folder")
	}
	id := newID()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var approved *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT approved_version_id FROM scripts WHERE id = $1 FOR UPDATE`, scriptID).Scan(&approved)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if approved == nil {
			return errf(ErrConflict, "approve a version of this script before binding it")
		}
		override, err := s.checkBinder(ctx, tx, a, anchorID, *approved, in.UseOverride)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO script_bindings (id, script_id, anchor_id, created_by, bound_with_override, confirmed_by) VALUES ($1,$2,$3,$4,$5,$4)`,
			id, scriptID, anchorID, a.userID(), override); err != nil {
			if isUnique(err) {
				return errf(ErrConflict, "this script is already bound to this folder")
			}
			return err
		}
		// The restricted folders below it that its runs may cross (review 2,
		// High 2 part 1).
		crossOverride, err := s.recordReach(ctx, tx, a, id, anchorID, *approved, in.UseOverride)
		if err != nil {
			return err
		}
		if crossOverride && !override {
			override = true
			if _, err := tx.Exec(ctx, `UPDATE script_bindings SET bound_with_override = true WHERE id = $1`, id); err != nil {
				return err
			}
		}
		if err := s.syncScriptGrants(ctx, tx, a, scriptID); err != nil {
			return err
		}
		if err := syncSubscriptions(ctx, s, tx, scriptID); err != nil { // F2: the new binding's hooks and schedules
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "script.binding_created", NodeID: &anchorID, Override: override,
			Data: map[string]any{"script_id": scriptID, "binding_id": id, "bound_with_override": override}})
	})
	if err != nil {
		return nil, err
	}
	bs, err := s.scriptBindings(ctx, `WHERE sb.id = $1`, id)
	if err != nil || len(bs) == 0 {
		return nil, err
	}
	if bs[0].CycleWarnings, err = s.bindingCycles(ctx, s.DB, id); err != nil {
		return nil, err
	}
	return &bs[0], nil
}

// UnbindScript detaches a script from a folder and removes its identity's
// grant there. Its past runs stay.
func (s *Service) UnbindScript(ctx context.Context, a Actor, bindingID uuid.UUID) error {
	if err := s.scriptAdmin(a); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var scriptID, anchor, principal uuid.UUID
		var grant *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT sb.script_id, sb.anchor_id, sb.grant_id, sc.principal_id FROM script_bindings sb JOIN scripts sc ON sc.id = sb.script_id
			WHERE sb.id = $1 FOR UPDATE OF sb`, bindingID).Scan(&scriptID, &anchor, &grant, &principal)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM script_bindings WHERE id = $1`, bindingID); err != nil {
			return err
		}
		// Its grants go (the folder's and those where it crossed), unless
		// another binding of the script that is on holds the same folder.
		if err := s.syncScriptGrants(ctx, tx, a, scriptID); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "script.binding_deleted", NodeID: &anchor, Data: map[string]any{"script_id": scriptID, "binding_id": bindingID}})
	})
}
