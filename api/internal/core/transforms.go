package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/pock-sh/pock-drive/api/internal/transform"
)

// Transforms: providers, stored graphs and the bindings that apply them to
// folders. Only
// admins and accounts with the manage_transforms capability reach any of it.

type Transform struct {
	BindingCount int             `json:"binding_count"`
	ID           uuid.UUID       `json:"id"`
	Name         string          `json:"name"`
	Graph        transform.Graph `json:"graph"`
	Class        string          `json:"class"` // slowest run class among its steps, by today's providers
	CreatedBy    *uuid.UUID      `json:"created_by"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// TransformIn creates (ID nil) or replaces a transform.
type TransformIn struct {
	ID    *uuid.UUID      `json:"-"`
	Name  string          `json:"name"`
	Graph transform.Graph `json:"graph"`
}

type Binding struct {
	AnchorPath    string                 `json:"anchor_path,omitempty"`
	ID            uuid.UUID              `json:"id"`
	AnchorID      uuid.UUID              `json:"anchor_id"`
	Pattern       string                 `json:"pattern"`
	TransformID   uuid.UUID              `json:"transform_id"`
	FolderName    string                 `json:"folder_name"`
	Params        transform.FolderParams `json:"params"`
	Build         []string               `json:"build"`
	Settings      json.RawMessage        `json:"settings"`
	OnMiss        string                 `json:"on_miss"`
	WaitSeconds   int                    `json:"wait_seconds"`
	KeepDays      *int                   `json:"keep_days"`
	OutputsPublic bool                   `json:"outputs_public"`
	NeverArchive  bool                   `json:"never_archive"`
	Labels        map[string]string      `json:"labels"`
	State         string                 `json:"state"`
	WriteBack     WriteBackPolicy        `json:"write_back"`
	CreatedBy     *uuid.UUID             `json:"created_by"`
	CreatedAt     time.Time              `json:"created_at"`
	UpdatedAt     time.Time              `json:"updated_at"`
}

// BindingIn creates (ID nil) or replaces a binding. Omitted fields take their
// defaults: on_miss wait, wait_seconds 30, state on.
type BindingIn struct {
	ID            *uuid.UUID             `json:"-"`
	AnchorID      uuid.UUID              `json:"anchor_id"`
	Pattern       string                 `json:"pattern"`
	TransformID   uuid.UUID              `json:"transform_id"`
	FolderName    string                 `json:"folder_name"`
	Params        transform.FolderParams `json:"params"`
	Build         []string               `json:"build"`
	Settings      json.RawMessage        `json:"settings"`
	OnMiss        string                 `json:"on_miss"`
	WaitSeconds   *int                   `json:"wait_seconds"`
	KeepDays      *int                   `json:"keep_days"`
	OutputsPublic bool                   `json:"outputs_public"`
	NeverArchive  bool                   `json:"never_archive"`
	Labels        map[string]string      `json:"labels"`
	State         string                 `json:"state"`
	// WriteBack is what writes into the folders do (docs/transforms.md,
	// "Write-backs"). Omitted, a new rule refuses them as before and an
	// update keeps the rule's policy.
	WriteBack *WriteBackPolicy `json:"write_back"`
}

type PreviewItem struct {
	Folders  []string            `json:"folders,omitempty"`
	ItemID   uuid.UUID           `json:"item_id"`
	Path     string              `json:"path"` // relative to the anchor
	Problems []transform.Problem `json:"problems,omitempty"`
	// Reached through a folder shortcut: ItemID is the folder it leads to,
	// whose generated folders show at Path too.
	ViaShortcut bool `json:"via_shortcut,omitempty"`
}

// BindingPreview is what a binding would cover: item folders whose files meet
// the transform's input contract, and those that don't with the reason.
type BindingPreview struct {
	Matches   []PreviewItem `json:"matches"`
	Failures  []PreviewItem `json:"failures"`
	Truncated bool          `json:"truncated"`
}

const defaultWaitSeconds = 30

// Preview bounds (variables so tests can lower them).
var (
	PreviewScanLimit = 20000 // folders looked at below the anchor
	PreviewFileLimit = 5000  // files looked at below one item
)

// Pattern bounds: they keep matching and the tie check cheap.
const (
	maxPatternLen   = 512
	maxBraceGroups  = 8
	maxAlternatives = 64 // per segment, once braces are expanded
)

// requireTransforms: admins, or anyone an admin gave manage_transforms.
// Read-only and folder-scoped tokens never may: transforms reach across the
// drive.
func (s *Service) requireTransforms(a Actor) error {
	if a.User == nil || a.Scope != nil && a.Scope.ReadOnly {
		return ErrForbidden
	}
	if !a.User.IsAdmin() && !a.User.Capabilities.ManageTransforms {
		return ErrForbidden
	}
	if scopeRoot(a) != nil {
		return errf(ErrForbidden, "a token limited to a folder can't manage transforms")
	}
	return nil
}

// requireTransformWrites adds, for changes, that the actor's writes aren't
// paused.
func (s *Service) requireTransformWrites(a Actor) error {
	if err := s.requireTransforms(a); err != nil {
		return err
	}
	if a.User.WritesPausedAt != nil {
		return Forbidden(a)
	}
	return nil
}

func isForeignKey(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23503"
}

func problemsError(msg string, problems []transform.Problem) error {
	if len(problems) > 0 {
		msg += ": " + problems[0].Path + ": " + problems[0].Message
	}
	return &Error{Code: ErrInvalid, Msg: msg, Extra: map[string]any{"problems": problems}}
}

// ---- Providers ----

func (s *Service) Providers(ctx context.Context, a Actor) (transform.Registry, error) {
	if err := s.requireTransforms(a); err != nil {
		return nil, err
	}
	return s.registry(ctx, s.DB)
}

// WorkerStatus is what the transform workers are doing now: the queue kinds a
// live worker serves (heartbeat within two minutes, the rule dispatch uses),
// each live worker, and the live runs per queue kind, counted drive-wide.
type WorkerStatus struct {
	Served  []string          `json:"served"`
	Workers []TransformWorker `json:"workers"`
	Kinds   []KindLoad        `json:"kinds"`
}

type TransformWorker struct {
	ID        string           `json:"id"`
	Kinds     []string         `json:"kinds"`
	Providers []WorkerProvider `json:"providers"`
	StartedAt time.Time        `json:"started_at"`
	SeenAt    time.Time        `json:"seen_at"`
}

type WorkerProvider struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

// KindLoad is one queue kind that is served or has live runs.
type KindLoad struct {
	Kind    string `json:"kind"`
	Served  bool   `json:"served"`
	Queued  int    `json:"queued"`
	Running int    `json:"running"`
}

func (s *Service) TransformWorkers(ctx context.Context, a Actor) (WorkerStatus, error) {
	if err := s.requireTransforms(a); err != nil {
		return WorkerStatus{}, err
	}
	out := WorkerStatus{Served: []string{}, Workers: []TransformWorker{}, Kinds: []KindLoad{}}
	err := pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id,kinds,providers,started_at,seen_at FROM transform_workers
            WHERE seen_at>=now()-interval '2 minutes' ORDER BY id`)
		if err != nil {
			return err
		}
		served := map[string]bool{}
		for rows.Next() {
			var w TransformWorker
			var providers map[string]string
			if err := rows.Scan(&w.ID, &w.Kinds, &providers, &w.StartedAt, &w.SeenAt); err != nil {
				rows.Close()
				return err
			}
			if w.Kinds == nil {
				w.Kinds = []string{}
			}
			w.Providers = []WorkerProvider{}
			for _, id := range slices.Sorted(maps.Keys(providers)) {
				w.Providers = append(w.Providers, WorkerProvider{ID: id, Digest: providers[id]})
			}
			for _, k := range w.Kinds {
				served[k] = true
			}
			out.Workers = append(out.Workers, w)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		loads := map[string]*KindLoad{}
		for k := range served {
			loads[k] = &KindLoad{Kind: k, Served: true}
		}
		rows, err = tx.Query(ctx, `SELECT j.kind,count(*) FILTER (WHERE r.state='queued'),count(*) FILTER (WHERE r.state='running')
            FROM transform_runs r JOIN jobs j ON j.payload->>'run_id'=r.id::text AND j.status IN ('queued','running')
            WHERE r.state IN ('queued','running') GROUP BY j.kind`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k KindLoad
			if err := rows.Scan(&k.Kind, &k.Queued, &k.Running); err != nil {
				return err
			}
			k.Served = served[k.Kind]
			loads[k.Kind] = &k
		}
		if err := rows.Err(); err != nil {
			return err
		}
		out.Served = slices.Sorted(maps.Keys(served))
		for _, k := range slices.Sorted(maps.Keys(loads)) {
			out.Kinds = append(out.Kinds, *loads[k])
		}
		return nil
	})
	return out, err
}

// registry reads every registered provider. A manifest is
// {"operations": [...]}; the row's id and digest win over anything in it.
func (s *Service) registry(ctx context.Context, q querier) (transform.Registry, error) {
	rows, err := q.Query(ctx, `SELECT id, digest, manifest, seen_at >= now() - interval '5 minutes' FROM transform_providers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reg := transform.Registry{}
	for rows.Next() {
		var id, digest string
		var available bool
		var manifest []byte
		if err := rows.Scan(&id, &digest, &manifest, &available); err != nil {
			return nil, err
		}
		var p transform.Provider
		if err := json.Unmarshal(manifest, &p); err != nil {
			return nil, fmt.Errorf("provider %s manifest: %w", id, err)
		}
		p.ID, p.Digest, p.Available = id, digest, available
		if p.Operations == nil {
			p.Operations = []transform.Operation{}
		}
		reg[id] = p
	}
	return reg, rows.Err()
}

// ---- Transforms ----

func graphProblems(g transform.Graph, reg transform.Registry) []transform.Problem {
	ps := transform.Validate(g, reg)
	var dedicated string
	for _, n := range g.Nodes {
		p, _, ok := reg.Operation(n.Op)
		if ok && slices.ContainsFunc(p.Operations, func(op transform.Operation) bool { return op.Class == "dedicated" }) {
			if dedicated != "" && dedicated != p.ID {
				return append(ps, transform.Problem{Path: "nodes", Message: "a graph can use only one dedicated provider"})
			}
			dedicated = p.ID
		}
	}
	return ps
}

func (s *Service) ValidateTransform(ctx context.Context, a Actor, g transform.Graph) ([]transform.Problem, error) {
	reg, err := s.Providers(ctx, a)
	if err != nil {
		return nil, err
	}
	problems := graphProblems(g, reg)
	if problems == nil {
		problems = []transform.Problem{}
	}
	return problems, nil
}

func (s *Service) SaveTransform(ctx context.Context, a Actor, in TransformIn) (Transform, error) {
	if err := s.requireTransformWrites(a); err != nil {
		return Transform{}, err
	}
	reg, err := s.Providers(ctx, a)
	if err != nil {
		return Transform{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 200 {
		return Transform{}, errf(ErrInvalid, "name is required (at most 200 bytes)")
	}
	if problems := graphProblems(in.Graph, reg); len(problems) > 0 {
		return Transform{}, problemsError("the transform has problems", problems)
	}
	patterns := make([]string, 0, len(in.Graph.Inputs))
	for _, input := range in.Graph.Inputs {
		pattern, err := transform.PathRegex(input.Match, true)
		if err != nil {
			return Transform{}, err
		}
		patterns = append(patterns, pattern)
	}
	sort.Strings(patterns)
	graph, _ := json.Marshal(in.Graph)
	id := newID()
	if in.ID != nil {
		id = *in.ID
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		if in.ID == nil {
			_, err = tx.Exec(ctx, `INSERT INTO transforms (id, name, graph, created_by,input_regexes) VALUES ($1, $2, $3, $4,$5)`, id, name, graph, a.User.ID, patterns)
		} else {
			// Locked, so no binding can be saved against the old graph meanwhile.
			if err := tx.QueryRow(ctx, `SELECT id FROM transforms WHERE id = $1 FOR UPDATE`, id).Scan(&id); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrNotFound
				}
				return err
			}
			// A public rule shows this transform's outputs to people who can't
			// read the sources, so only an admin may change what it builds.
			// Binding saves hold KEY SHARE on the row, so none is in flight.
			if !a.User.IsAdmin() {
				var public bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transform_bindings WHERE transform_id = $1 AND outputs_public)`, id).Scan(&public); err != nil {
					return err
				}
				if public {
					return errf(ErrForbidden, "only an admin can change a transform a rule with public outputs uses: it shows generated files to people who can't read their sources")
				}
			}
			if err := checkBoundSettings(ctx, tx, id, in.Graph, reg); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE transforms SET name = $2, graph = $3,input_regexes=$4, updated_at = now() WHERE id = $1`, id, name, graph, patterns)
		}
		if isUnique(err) {
			return errf(ErrConflict, "Another transform already has this name. Choose a different name.")
		}
		if err != nil {
			return err
		}
		typ := "transform.created"
		if in.ID != nil {
			typ = "transform.updated"
		}
		return s.emit(ctx, tx, a, EventIn{Type: typ, Data: map[string]any{"transform_id": id, "name": name}})
	})
	if err != nil {
		return Transform{}, err
	}
	return s.GetTransform(ctx, a, id)
}

// checkBoundSettings names bindings whose overrides are incompatible with the new graph.
func checkBoundSettings(ctx context.Context, q querier, id uuid.UUID, g transform.Graph, reg transform.Registry) error {
	rows, err := q.Query(ctx, `SELECT id, settings, params FROM transform_bindings WHERE transform_id = $1 ORDER BY id`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale []uuid.UUID
	for rows.Next() {
		var bid uuid.UUID
		var settings []byte
		var params transform.FolderParams
		if err := rows.Scan(&bid, &settings, &params); err != nil {
			return err
		}
		if checkOverrides(g, reg, settings) != nil || len(params.Validate(g, reg, settings)) != 0 {
			stale = append(stale, bid)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(stale) > 0 {
		return &Error{Code: ErrInvalid, Msg: fmt.Sprintf("%d binding(s) have incompatible settings for this graph; change them first", len(stale)),
			Extra: map[string]any{"bindings": stale}}
	}
	return nil
}

const transformSelect = `SELECT t.id,t.name,t.graph,t.created_by,t.created_at,t.updated_at,
    (SELECT count(*) FROM transform_bindings b WHERE b.transform_id=t.id AND ($3 OR b.anchor_id IN
        (SELECT drive_readable($1::uuid,$2,false,ARRAY(SELECT DISTINCT anchor_id FROM transform_bindings)))) )
    FROM transforms t `

func scanTransform(r scanner, reg transform.Registry) (Transform, error) {
	var t Transform
	var graph []byte
	if err := r.Scan(&t.ID, &t.Name, &graph, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt, &t.BindingCount); err != nil {
		return t, err
	}
	if err := json.Unmarshal(graph, &t.Graph); err != nil {
		return t, fmt.Errorf("transform %s graph: %w", t.ID, err)
	}
	t.Class = transform.Class(t.Graph, reg)
	return t, nil
}

func (s *Service) Transforms(ctx context.Context, a Actor) ([]Transform, error) {
	reg, err := s.Providers(ctx, a)
	if err != nil {
		return nil, err
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, transformSelect+`ORDER BY name`, uid, staff, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Transform{}
	for rows.Next() {
		t, err := scanTransform(rows, reg)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Service) GetTransform(ctx context.Context, a Actor, id uuid.UUID) (Transform, error) {
	reg, err := s.Providers(ctx, a)
	if err != nil {
		return Transform{}, err
	}
	uid, staff := userArgs(a)
	t, err := scanTransform(s.DB.QueryRow(ctx, transformSelect+`WHERE t.id=$4`, uid, staff, a.User.IsAdmin(), id), reg)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transform{}, ErrNotFound
	}
	return t, err
}

var ErrTransformInUse = errors.New("transform_in_use")

// Management routes exclude folder-scoped tokens. Resolve all paths in one
// query with the same hidden-ancestor placeholder used by node breadcrumbs.
func transformPaths(ctx context.Context, q querier, a Actor, ids []uuid.UUID, includeTrashed bool) (map[uuid.UUID]string, error) {
	out := make(map[uuid.UUID]string)
	if len(ids) == 0 {
		return out, nil
	}
	uid, staff := userArgs(a)
	rows, err := q.Query(ctx, `WITH parts AS MATERIALIZED (
      SELECT p.descendant_id,p.depth,n.id,n.name,n.parent_id,n.trashed_at
      FROM node_paths p JOIN nodes n ON n.id=p.ancestor_id WHERE p.descendant_id=ANY($4::uuid[])
    ), visible AS MATERIALIZED (
      SELECT drive_readable($1::uuid,$2,false,ARRAY(SELECT DISTINCT id FROM parts)) id
    ) SELECT descendant_id,'/'||coalesce(string_agg(CASE WHEN $3 OR v.id IS NOT NULL THEN name ELSE '…' END,
      '/' ORDER BY depth DESC) FILTER(WHERE parent_id IS NOT NULL),'') FROM parts LEFT JOIN visible v USING(id)
    GROUP BY descendant_id HAVING bool_or(depth=0 AND ($5 OR trashed_at IS NULL) AND ($3 OR v.id IS NOT NULL))`, uid, staff, a.User.IsAdmin(), ids, includeTrashed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		out[id] = path
	}
	return out, rows.Err()
}

// DeleteTransform refuses (409) while any binding uses it.
func (s *Service) DeleteTransform(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := s.requireTransformWrites(a); err != nil {
		return err
	}

	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `SELECT name FROM transforms WHERE id = $1 FOR UPDATE`, id).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var bound int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM transform_bindings WHERE transform_id = $1`, id).Scan(&bound); err != nil {
			return err
		}
		if bound > 0 {
			rows, err := tx.Query(ctx, "SELECT id,anchor_id,folder_name FROM transform_bindings WHERE transform_id=$1 ORDER BY folder_name,id", id)
			if err != nil {
				return err
			}
			type usage struct {
				ID         uuid.UUID `json:"id"`
				Anchor     uuid.UUID `json:"-"`
				AnchorPath string    `json:"anchor_path"`
				FolderName string    `json:"folder_name"`
			}
			uses, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (usage, error) {
				var b usage
				err := row.Scan(&b.ID, &b.Anchor, &b.FolderName)
				return b, err
			})
			if err != nil {
				return err
			}
			var ids []uuid.UUID
			for _, b := range uses {
				ids = append(ids, b.Anchor)
			}
			paths, err := transformPaths(ctx, tx, a, ids, true)
			if err != nil {
				return err
			}
			visible := []usage{}
			for _, b := range uses {
				if path, ok := paths[b.Anchor]; ok {
					b.AnchorPath = path
					visible = append(visible, b)
				}
			}
			return &Error{Code: ErrTransformInUse, Msg: "Change or remove the rules that use this transform before deleting it.", Extra: map[string]any{"bindings": visible}}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM transforms WHERE id = $1`, id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "transform.deleted", Data: map[string]any{"transform_id": id, "name": name}})
	})

	return err
}

// ---- Bindings ----

// cleanBinding checks a binding on its own: the anchor is a folder the actor
// can read, the pattern parses, the transform exists and the settings name
// its nodes. It returns the transform and the parsed selector.
func (s *Service) cleanBinding(ctx context.Context, q querier, a Actor, in *BindingIn, reg transform.Registry) (Transform, transform.Selector, error) {
	anchor, err := s.loadNode(ctx, q, a, in.AnchorID, false)
	if err != nil {
		return Transform{}, transform.Selector{}, err
	}
	if anchor.Kind != "folder" {
		return Transform{}, transform.Selector{}, errf(ErrInvalid, "the anchor must be a folder")
	}
	if err := checkPatternBounds(in.Pattern); err != nil {
		return Transform{}, transform.Selector{}, problemsError("Check the folder pattern", []transform.Problem{{Path: "pattern", Message: err.Error()}})
	}
	sel, err := transform.ParseSelector(in.Pattern)
	if err != nil {
		return Transform{}, transform.Selector{}, problemsError("Check the folder pattern", []transform.Problem{{Path: "pattern", Message: err.Error()}})
	}
	name, err := ValidateName(in.FolderName)
	if err != nil {
		return Transform{}, transform.Selector{}, errf(ErrInvalid, "folder_name: "+err.Error())
	}
	in.FolderName = name
	uid, staff := userArgs(a)
	t, err := scanTransform(q.QueryRow(ctx, transformSelect+`WHERE t.id=$4`, uid, staff, a.User.IsAdmin(), in.TransformID), reg)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transform{}, transform.Selector{}, errf(ErrInvalid, "transform_id: no such transform")
	}
	if err != nil {
		return Transform{}, transform.Selector{}, err
	}
	if len(in.Settings) == 0 || string(in.Settings) == "null" {
		in.Settings = json.RawMessage(`{}`)
	}
	if in.Params == nil {
		in.Params = transform.FolderParams{}
	}
	if err := bindingProblems(t.Graph, reg, name, in.Params, in.Settings); err != nil {
		return Transform{}, transform.Selector{}, err
	}
	policies := []string{"on_read"}
	for _, policy := range in.Build {
		switch policy {
		case "on_read", "on_source_change", "on_binding_change":
			if !slices.Contains(policies, policy) {
				policies = append(policies, policy)
			}
		default:
			return Transform{}, transform.Selector{}, errf(ErrInvalid, "unknown build policy")
		}
	}
	in.Build = policies
	switch in.OnMiss {
	case "":
		in.OnMiss = "wait"
	case "wait", "fail":
	default:
		return Transform{}, transform.Selector{}, errf(ErrInvalid, "on_miss must be wait or fail")
	}
	if in.WaitSeconds == nil {
		w := defaultWaitSeconds
		in.WaitSeconds = &w
	}
	*in.WaitSeconds = min(*in.WaitSeconds, 120)
	if *in.WaitSeconds < 0 {
		return Transform{}, transform.Selector{}, errf(ErrInvalid, "wait_seconds must be 0 to 120")
	}
	if in.KeepDays != nil && *in.KeepDays < 1 {
		return Transform{}, transform.Selector{}, errf(ErrInvalid, "keep_days must be at least 1, or null to keep")
	}
	switch in.State {
	case "":
		in.State = "on"
	case "on", "off":
	default:
		return Transform{}, transform.Selector{}, errf(ErrInvalid, "state must be on or off")
	}
	if in.Labels == nil {
		in.Labels = map[string]string{}
	}
	wb, problems := cleanWriteBack(in.WriteBack)
	if len(problems) > 0 {
		return Transform{}, transform.Selector{}, problemsError("Check the write-back policy", problems)
	}
	in.WriteBack = &wb
	return t, sel, nil
}

func checkPatternBounds(p string) error {
	if len(p) > maxPatternLen {
		return errf(ErrInvalid, fmt.Sprintf("pattern is longer than %d bytes", maxPatternLen))
	}
	if strings.Count(p, "{") > maxBraceGroups {
		return errf(ErrInvalid, fmt.Sprintf("pattern has more than %d {…} groups", maxBraceGroups))
	}
	for _, seg := range strings.Split(p, "/") {
		n := 1
		for rest := seg; ; {
			open := strings.IndexByte(rest, '{')
			if open < 0 {
				break
			}
			end := strings.IndexByte(rest[open:], '}')
			if end < 0 {
				break // ParseSelector reports it
			}
			n *= strings.Count(rest[open:open+end], ",") + 1
			rest = rest[open+end+1:]
		}
		if n > maxAlternatives {
			return errf(ErrInvalid, fmt.Sprintf("a pattern segment expands to more than %d alternatives", maxAlternatives))
		}
	}
	return nil
}

// bindingProblems reports every problem with a binding's settings and folder
// name together: each bad override key at settings.<node id>.<key>, the
// template at folder_name and each parameter under params.<name>.
func bindingProblems(g transform.Graph, reg transform.Registry, folder string, params transform.FolderParams, settings json.RawMessage) error {
	var problems []transform.Problem
	if _, ps := transform.WithOverrides(g, reg, settings); len(ps) > 0 {
		problems = append(problems, ps...)
	}
	overrides := len(problems)
	for _, p := range append(transform.FolderNameProblems(folder, params), params.Validate(g, reg, settings)...) {
		if !slices.Contains(problems, p) {
			problems = append(problems, p)
		}
	}
	switch {
	case len(problems) == 0:
		return nil
	case overrides == len(problems):
		return problemsError("invalid overrides", problems)
	default:
		return problemsError("invalid folder parameters", problems)
	}
}

// checkOverrides: settings are {"node-id": {...}} for nodes of the graph,
// merged one level deep into each node's settings when planning.
func checkOverrides(g transform.Graph, reg transform.Registry, raw json.RawMessage) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if _, problems := transform.WithOverrides(g, reg, raw); len(problems) > 0 {
		return problemsError("invalid overrides", problems)
	}
	return nil
}

func (s *Service) SaveBinding(ctx context.Context, a Actor, in BindingIn) (Binding, error) {
	if err := s.requireTransformWrites(a); err != nil {
		return Binding{}, err
	}
	if in.OutputsPublic && !a.User.IsAdmin() {
		return Binding{}, errf(ErrForbidden, "only an admin can make a binding's outputs public: it shows generated files to people who can't read their sources")
	}
	id := newID()
	if in.ID != nil {
		id = *in.ID
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Taken first, as every writer a managed-folder guard admits does.
		if err := lockTrees(ctx, tx, false); err != nil {
			return err
		}
		var service, oldAnchor *uuid.UUID
		var oldFolder string
		if in.ID != nil {
			// The binding as it stands must be on a folder the actor can read.
			old, err := s.lockBinding(ctx, tx, a, id)
			if err != nil {
				return err
			}
			oldAnchor, oldFolder = &old.AnchorID, old.FolderName
			service = old.WriteBack.ServiceID
			if in.WriteBack == nil {
				// A client that doesn't know write-backs keeps the policy.
				wb := old.WriteBack
				in.WriteBack = &wb
			}
		}
		reg, err := s.registry(ctx, tx)
		if err != nil {
			return err
		}
		_, sel, err := s.cleanBinding(ctx, tx, a, &in, reg)
		if err != nil {
			return err
		}
		if err := s.guardBinding(ctx, tx, a, in.AnchorID, in.FolderName, oldAnchor, oldFolder); err != nil {
			return err
		}
		if err := checkWriteBackService(ctx, tx, a, service, in.WriteBack.ServiceID); err != nil {
			return err
		}
		writeBack, _ := json.Marshal(in.WriteBack)
		// Serialize binding saves: parameter collisions can span nested anchors.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('transform-bindings', 0))`); err != nil {
			return err
		}
		if err := tiedBinding(ctx, tx, id, in.AnchorID, in.FolderName, in.Params, sel); err != nil {
			return err
		}
		selectorRegex, err := transform.PathRegex(sel.Pattern, false)
		if err != nil {
			return err
		}
		labels, _ := json.Marshal(in.Labels)
		if in.ID == nil {
			_, err = tx.Exec(ctx, `INSERT INTO transform_bindings (id, anchor_id, pattern, transform_id, folder_name, settings, on_miss,
				wait_seconds, keep_days, outputs_public, never_archive, labels, state, created_by,selector_regex,params,build,write_back)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
				id, in.AnchorID, in.Pattern, in.TransformID, in.FolderName, []byte(in.Settings), in.OnMiss,
				*in.WaitSeconds, in.KeepDays, in.OutputsPublic, in.NeverArchive, labels, in.State, a.User.ID, selectorRegex, in.Params, in.Build, writeBack)
		} else {
			_, err = tx.Exec(ctx, `UPDATE transform_bindings SET anchor_id = $2, pattern = $3, transform_id = $4, folder_name = $5,
				settings = $6, on_miss = $7, wait_seconds = $8, keep_days = $9, outputs_public = $10, never_archive = $11,
				labels = $12, state = $13, selector_regex=$14, params=$15, build=$16, write_back=$17, updated_at = now() WHERE id = $1`,
				id, in.AnchorID, in.Pattern, in.TransformID, in.FolderName, []byte(in.Settings), in.OnMiss,
				*in.WaitSeconds, in.KeepDays, in.OutputsPublic, in.NeverArchive, labels, in.State, selectorRegex, in.Params, in.Build, writeBack)
		}
		if isUnique(err) {
			return errf(ErrConflict, "A rule already creates this folder under the same pattern. Edit that rule or choose a different folder name.")
		}
		if err != nil {
			return err
		}
		// Now that the transform can't change or go until we commit, check
		// the settings against the graph as it is (a PUT may have won).
		var graph []byte
		err = tx.QueryRow(ctx, `SELECT graph FROM transforms WHERE id = $1 FOR KEY SHARE`, in.TransformID).Scan(&graph)
		if errors.Is(err, pgx.ErrNoRows) {
			return errTransformGone
		}
		if err != nil {
			return err
		}
		var g transform.Graph
		if err := json.Unmarshal(graph, &g); err != nil {
			return err
		}
		if err := bindingProblems(g, reg, in.FolderName, in.Params, in.Settings); err != nil {
			return err
		}
		typ := "transform_binding.created"
		if in.ID != nil {
			typ = "transform_binding.updated"
		}
		return s.emit(ctx, tx, a, EventIn{Type: typ, Data: map[string]any{"binding_id": id, "anchor_id": in.AnchorID,
			"pattern": in.Pattern, "transform_id": in.TransformID, "folder_name": in.FolderName, "state": in.State,
			"write_back": in.WriteBack.Mode}})
	})
	if isForeignKey(err) {
		err = errTransformGone
	}
	if err != nil {
		return Binding{}, err
	}
	b, err := s.getBinding(ctx, id)
	if err != nil {
		return Binding{}, err
	}
	paths, err := transformPaths(ctx, s.DB, a, []uuid.UUID{b.AnchorID}, true)
	b.AnchorPath = paths[b.AnchorID]
	return b, err
}

var errTransformGone = errf(ErrConflict, "the transform was deleted while the binding was being saved")

// lockBinding locks a binding row for a change and returns it, as long as
// the actor can read its anchor; otherwise it's not found.
// guardBinding: a binding adds a generated folder (folder_name) to every
// item below its anchor, so saving one on or inside a managed folder is a
// structural write there (managed_tree.go): only the managing service, or
// someone who can manage the folder and forces it (recorded). Moving a
// binding out of a managed folder changes that folder too. Bindings saved
// before a claim keep running; only saving or deleting them is guarded.
func (s *Service) guardBinding(ctx context.Context, tx pgx.Tx, a Actor, anchor uuid.UUID, folder string, old *uuid.UUID, oldFolder string) error {
	action := "added by a transform binding"
	if old != nil {
		action = "changed by a transform binding"
	}
	r, err := treeRootOf(ctx, tx, anchor)
	if err != nil {
		return err
	}
	if r != nil {
		if err := s.passTree(ctx, tx, a, r, anchor, folder, action, true); err != nil {
			return err
		}
	}
	if old == nil || *old == anchor {
		return nil
	}
	was, err := treeRootOf(ctx, tx, *old)
	if err != nil || was == nil || (r != nil && was.id == r.id) {
		return err
	}
	return s.passTree(ctx, tx, a, was, *old, oldFolder, "moved away by its transform binding", true)
}

func (s *Service) lockBinding(ctx context.Context, tx pgx.Tx, a Actor, id uuid.UUID) (Binding, error) {
	b, err := scanBinding(tx.QueryRow(ctx, bindingSelect+`WHERE id = $1 FOR NO KEY UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, ErrNotFound
	}
	if err != nil {
		return Binding{}, err
	}
	if _, err := s.loadNode(ctx, tx, a, b.AnchorID, true); err != nil {
		return Binding{}, err
	}
	return b, nil
}

// Compare selectors from their common, outer anchor. Folder names in the
// path between anchors are literal segments, even if they contain glob syntax.
func tiedBinding(ctx context.Context, q querier, self, anchor uuid.UUID, folder string, params transform.FolderParams, sel transform.Selector) error {
	rows, err := q.Query(ctx, `SELECT b.pattern,b.folder_name,b.params,c.ancestor_id=$1,
		ARRAY(SELECT n.name FROM node_paths px JOIN nodes n ON n.id=px.ancestor_id
			WHERE px.descendant_id=c.descendant_id AND px.depth<c.depth ORDER BY px.depth DESC)
		FROM transform_bindings b JOIN node_paths c ON
		(c.ancestor_id=$1 AND c.descendant_id=b.anchor_id OR c.descendant_id=$1 AND c.ancestor_id=b.anchor_id)
		WHERE b.id<>$2 AND (c.depth=0 OR $3 OR b.params<>'{}'::jsonb)`, anchor, self, len(params) > 0)
	if err != nil {
		return err
	}
	defer rows.Close()
	mine, _ := transform.ParseFolderName(folder, params)
	for rows.Next() {
		var p, name string
		var otherParams transform.FolderParams
		var outer bool
		var prefix []string
		if err := rows.Scan(&p, &name, &otherParams, &outer, &prefix); err != nil {
			return err
		}
		if len(params) == 0 && len(otherParams) == 0 && (len(prefix) > 0 || (transform.Selector{Pattern: p}).Literals() != sel.Literals()) {
			continue
		}
		other, err := transform.ParseFolderName(name, otherParams)
		if err != nil {
			return err
		}
		if !folderNamesOverlap(mine, other) && !strings.EqualFold(folder, name) {
			continue
		}
		left, right := compileGlobs(sel.Pattern), compileGlobs(p)
		inner := &left
		if outer {
			inner = &right
		}
		var segments [][]segmentGlob
		for _, part := range prefix {
			segments = append(segments, []segmentGlob{{text: part}})
		}
		inner.segments = append(segments, inner.segments...)
		if globsOverlap(left, right) {
			return errf(ErrConflict, fmt.Sprintf("Another rule with pattern %q creates the same folder on matching items. Change the pattern or folder name.", p))
		}
	}
	return rows.Err()
}

func folderNamesOverlap(a, b transform.FolderName) bool {
	if literal, ok := a.Literal(); ok {
		return b.Matches(literal)
	}
	if literal, ok := b.Literal(); ok {
		return a.Matches(literal)
	}
	for _, c := range a.Presets() {
		if b.Matches(c.Name) {
			return true
		}
	}
	for _, c := range b.Presets() {
		if a.Matches(c.Name) {
			return true
		}
	}
	return false
}

// segmentGlob is one brace-free alternative of a pattern segment; re is nil
// for a literal.
type segmentGlob struct {
	text string
	re   *regexp.Regexp
}

// compiledGlobs is a pattern split into segments, each expanded and compiled
// once; any is set when it holds **.
type compiledGlobs struct {
	segments [][]segmentGlob
	any      bool
}

func compileGlobs(pattern string) compiledGlobs {
	var c compiledGlobs
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "**" {
			c.any = true
		}
		var alts []segmentGlob
		for _, alt := range expandAlternatives(seg) {
			g := segmentGlob{text: alt}
			if strings.Contains(alt, "*") {
				parts := strings.Split(alt, "*")
				for i, p := range parts {
					parts[i] = regexp.QuoteMeta(p)
				}
				g.re = regexp.MustCompile("^" + strings.Join(parts, ".*") + "$")
			}
			alts = append(alts, g)
		}
		c.segments = append(c.segments, alts)
	}
	return c
}

// selectorsOverlap reports whether two selectors may match one path. It
// errs towards yes: ** anywhere, or two wildcard segments whose fixed ends
// agree, count as overlapping.
func selectorsOverlap(a, b string) bool { return globsOverlap(compileGlobs(a), compileGlobs(b)) }

func globsOverlap(a, b compiledGlobs) bool {
	if a.any || b.any {
		return true
	}
	if len(a.segments) != len(b.segments) {
		return false
	}
	for i := range a.segments {
		if !segmentsOverlap(a.segments[i], b.segments[i]) {
			return false
		}
	}
	return true
}

func segmentsOverlap(as, bs []segmentGlob) bool {
	for _, x := range as {
		for _, y := range bs {
			if globPairOverlaps(x, y) {
				return true
			}
		}
	}
	return false
}

// expandAlternatives turns "a{b,c}d" into ["abd", "acd"] (non-nested braces,
// as ParseSelector allows; checkPatternBounds caps the count).
func expandAlternatives(s string) []string {
	open := strings.IndexByte(s, '{')
	if open < 0 {
		return []string{s}
	}
	end := strings.IndexByte(s[open:], '}')
	if end < 0 {
		return []string{s}
	}
	end += open
	var out []string
	for _, alt := range strings.Split(s[open+1:end], ",") {
		out = append(out, expandAlternatives(s[:open]+alt+s[end+1:])...)
	}
	return out
}

func globPairOverlaps(x, y segmentGlob) bool {
	switch {
	case x.re == nil && y.re == nil:
		return x.text == y.text
	case x.re == nil:
		return y.re.MatchString(x.text)
	case y.re == nil:
		return x.re.MatchString(y.text)
	}
	a, b := x.text, y.text
	ap, bp := a[:strings.IndexByte(a, '*')], b[:strings.IndexByte(b, '*')]
	as, bs := a[strings.LastIndexByte(a, '*')+1:], b[strings.LastIndexByte(b, '*')+1:]
	return (strings.HasPrefix(ap, bp) || strings.HasPrefix(bp, ap)) && (strings.HasSuffix(as, bs) || strings.HasSuffix(bs, as))
}

const bindingSelect = `SELECT id, anchor_id, pattern, transform_id, folder_name, settings, params, build, on_miss, wait_seconds, keep_days,
	outputs_public, never_archive, labels, state, write_back, created_by, created_at, updated_at FROM transform_bindings `

func scanBinding(r scanner) (Binding, error) {
	var b Binding
	var settings, labels, writeBack []byte
	if err := r.Scan(&b.ID, &b.AnchorID, &b.Pattern, &b.TransformID, &b.FolderName, &settings, &b.Params, &b.Build, &b.OnMiss, &b.WaitSeconds,
		&b.KeepDays, &b.OutputsPublic, &b.NeverArchive, &labels, &b.State, &writeBack, &b.CreatedBy, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return b, err
	}
	b.Settings = json.RawMessage(settings)
	b.Labels = map[string]string{}
	_ = json.Unmarshal(labels, &b.Labels)
	if len(writeBack) > 0 {
		_ = json.Unmarshal(writeBack, &b.WriteBack)
	}
	b.WriteBack = b.WriteBack.normalized()
	return b, nil
}

func (s *Service) getBinding(ctx context.Context, id uuid.UUID) (Binding, error) {
	b, err := scanBinding(s.DB.QueryRow(ctx, bindingSelect+`WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, ErrNotFound
	}
	return b, err
}

// Bindings lists every binding whose anchor the actor can read (admins: all),
// or those on one anchor.
func (s *Service) Bindings(ctx context.Context, a Actor, anchorID *uuid.UUID) ([]Binding, error) {
	if err := s.requireTransforms(a); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, bindingSelect+`WHERE $1::uuid IS NULL OR anchor_id = $1 ORDER BY anchor_id, folder_name, pattern`, anchorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Binding{}
	var anchors []uuid.UUID
	for rows.Next() {
		b, err := scanBinding(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, b)
		anchors = append(anchors, b.AnchorID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	paths, err := transformPaths(ctx, s.DB, a, anchors, true)
	if err != nil {
		return nil, err
	}
	out := []Binding{}
	for _, b := range all {
		if path, ok := paths[b.AnchorID]; ok {
			b.AnchorPath = path
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *Service) DeleteBinding(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := s.requireTransformWrites(a); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockTrees(ctx, tx, false); err != nil {
			return err
		}
		b, err := s.lockBinding(ctx, tx, a, id)
		if err != nil {
			return err
		}
		if err := s.guardTree(ctx, tx, a, b.AnchorID, b.FolderName, "removed with its transform binding", true); err != nil {
			return err
		}
		// Fence publishers while our no-key-update lock still permits their
		// final foreign-key checks. Then take the exclusive delete lock.
		if _, err := tx.Exec(ctx, "SELECT transform_cancel_binding_runs($1)", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM transform_bindings WHERE id = $1`, id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "transform_binding.deleted", Data: map[string]any{"binding_id": id, "anchor_id": b.AnchorID,
			"pattern": b.Pattern, "folder_name": b.FolderName}})
	})
}

// relUnder is the path of node_paths row c's descendant relative to the
// ancestor $1, built from the names between them.
const relUnder = `(SELECT string_agg(x.name, '/' ORDER BY px.depth DESC)
	FROM node_paths px
	JOIN node_paths pa ON pa.descendant_id = px.ancestor_id AND pa.ancestor_id = $1 AND pa.depth >= 1
	JOIN nodes x ON x.id = px.ancestor_id
	WHERE px.descendant_id = c.descendant_id)`

// PreviewBinding lists the folders a binding would make items of, split by
// whether their files meet the input contract. It shows only what the actor
// could reach: an item behind a folder they can't read is left out, and the
// contract is checked against the files they can read. It looks at no more
// than PreviewScanLimit folders and PreviewFileLimit files per item.
func (s *Service) PreviewBinding(ctx context.Context, a Actor, in BindingIn, limit int) (BindingPreview, error) {
	if err := s.requireTransforms(a); err != nil {
		return BindingPreview{}, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	reg, err := s.registry(ctx, s.DB)
	if err != nil {
		return BindingPreview{}, err
	}
	t, sel, err := s.cleanBinding(ctx, s.DB, a, &in, reg)
	if err != nil {
		return BindingPreview{}, err
	}
	match, err := sel.Matcher()
	if err != nil {
		return BindingPreview{}, problemsError("Check the folder pattern", []transform.Problem{{Path: "pattern", Message: err.Error()}})
	}
	var maxDepth *int
	if d, exact := sel.Depth(); exact {
		maxDepth = &d
	}
	// Shallowest first, so each folder's parent is seen before it. Folder
	// shortcuts come too: an item reached through one shows its generated
	// folders there, so the preview lists it at that path as well.
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.parent_id, n.name, t.id
		FROM node_paths c JOIN nodes n ON n.id = c.descendant_id
		LEFT JOIN nodes t ON t.id = n.target_id AND n.kind = 'shortcut' AND t.kind = 'folder' AND t.trashed_at IS NULL
		WHERE c.ancestor_id = $1 AND c.depth >= 1 AND ($2::int IS NULL OR c.depth <= $2)
		  AND (n.kind = 'folder' OR t.id IS NOT NULL) AND n.trashed_at IS NULL
		ORDER BY c.depth, n.id
		LIMIT $3`, in.AnchorID, maxDepth, PreviewScanLimit+1)
	if err != nil {
		return BindingPreview{}, err
	}
	type folder struct {
		id, parent uuid.UUID
		name       string
		target     *uuid.UUID // a shortcut's folder
	}
	folders, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (folder, error) {
		var f folder
		err := r.Scan(&f.id, &f.parent, &f.name, &f.target)
		return f, err
	})
	if err != nil {
		return BindingPreview{}, err
	}
	out := BindingPreview{Matches: []PreviewItem{}, Failures: []PreviewItem{}}
	if len(folders) > PreviewScanLimit {
		folders, out.Truncated = folders[:PreviewScanLimit], true
	}
	ids := make([]uuid.UUID, 0, len(folders))
	for _, f := range folders {
		ids = append(ids, f.id)
		if f.target != nil {
			ids = append(ids, *f.target)
		}
	}
	readable, err := s.readableIDs(ctx, s.DB, a, ids)
	if err != nil {
		return BindingPreview{}, err
	}
	// A folder counts only if it and every folder up to the anchor are readable.
	paths := map[uuid.UUID]string{in.AnchorID: ""}
	children := map[uuid.UUID][]folder{}
	var items []PreviewItem
	for _, f := range folders {
		children[f.parent] = append(children[f.parent], f)
		parent, ok := paths[f.parent]
		if f.target != nil || !ok || !readable[f.id] {
			continue
		}
		rel := f.name
		if parent != "" {
			rel = parent + "/" + f.name
		}
		paths[f.id] = rel
		if match(rel) {
			items = append(items, PreviewItem{ItemID: f.id, Path: rel})
		}
	}
	// Paths through shortcuts, walked from the anchor over what was scanned: a
	// readable shortcut leads to a folder the caller reaches on its own path,
	// listed when that folder is itself an item of the rule. No more steps
	// than the scan cap, no deeper than the pattern, no shortcut twice on a path.
	type step struct {
		id    uuid.UUID
		rel   string
		depth int
		via   []uuid.UUID
	}
	var queue []step
	if slices.ContainsFunc(folders, func(f folder) bool { return f.target != nil }) {
		queue = []step{{id: in.AnchorID}}
	}
	for steps := 0; len(queue) > 0; {
		cur := queue[0]
		queue = queue[1:]
		for _, f := range children[cur.id] {
			if steps++; steps > PreviewScanLimit {
				out.Truncated = true
				queue = nil
				break
			}
			if !readable[f.id] || maxDepth != nil && cur.depth+1 > *maxDepth {
				continue
			}
			next := step{id: f.id, rel: f.name, depth: cur.depth + 1, via: cur.via}
			if cur.rel != "" {
				next.rel = cur.rel + "/" + f.name
			}
			own, ok := paths[f.id]
			if f.target != nil {
				own, ok = paths[*f.target]
				if !ok || !readable[*f.target] || slices.Contains(cur.via, f.id) {
					continue
				}
				next.id, next.via = *f.target, append(slices.Clone(cur.via), f.id)
			} else if !ok {
				continue
			}
			if len(next.via) > 0 && match(next.rel) && match(own) {
				items = append(items, PreviewItem{ItemID: next.id, Path: next.rel, ViaShortcut: true})
			}
			queue = append(queue, next)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	if len(items) > limit {
		items, out.Truncated = items[:limit], true
	}
	depth, exact := contractDepth(t.Graph)
	template, _ := transform.ParseFolderName(in.FolderName, in.Params)
	presets := template.Presets()
	// An item reached by its own path and through shortcuts is checked once.
	checked := map[uuid.UUID]PreviewItem{}
	for _, it := range items {
		if c, ok := checked[it.ItemID]; ok {
			it.Folders, it.Problems = c.Folders, c.Problems
			if len(it.Problems) > 0 {
				out.Failures = append(out.Failures, it)
			} else {
				out.Matches = append(out.Matches, it)
			}
			continue
		}
		files, tooMany, err := s.filesUnder(ctx, s.DB, a, it.ItemID, depth, exact)
		if err != nil {
			return BindingPreview{}, err
		}
		if tooMany {
			it.Problems = []transform.Problem{{Path: "inputs", Message: fmt.Sprintf("too many files below the item to check (more than %d)", PreviewFileLimit)}}
		} else {
			matched, problems := transform.MatchInputs(t.Graph, files)
			it.Problems = problems
			if len(problems) == 0 {
				for _, c := range presets {
					it.Folders = append(it.Folders, c.Name)
					settings, err := transform.MergeOverrides(in.Settings, c)
					if err != nil {
						return BindingPreview{}, err
					}
					if _, err := transform.BuildPlan(t.Graph, reg, matched, settings); err != nil {
						it.Problems = []transform.Problem{{Path: "plan", Message: err.Error()}}
						break
					}
				}
			}
		}
		checked[it.ItemID] = it
		if len(it.Problems) > 0 {
			out.Failures = append(out.Failures, it)
		} else {
			out.Matches = append(out.Matches, it)
		}
	}
	return out, nil
}

// contractDepth is how deep below an item the input contract looks; exact is
// false when some input pattern holds **.
func contractDepth(g transform.Graph) (depth int, exact bool) {
	for _, spec := range g.Inputs {
		d, ok := transform.Selector{Pattern: spec.Match}.Depth()
		if !ok {
			return 0, false
		}
		depth = max(depth, d)
	}
	return depth, true
}

// filesUnder lists the live files below an item, down to depth when exact,
// with paths relative to it, keeping those the actor can read. tooMany is
// set (and no files returned) past PreviewFileLimit.
func (s *Service) filesUnder(ctx context.Context, q querier, a Actor, item uuid.UUID, depth int, exact bool) ([]transform.File, bool, error) {
	if exact && depth == 0 {
		return nil, false, nil
	}
	var maxDepth *int
	if exact {
		maxDepth = &depth
	}
	rows, err := q.Query(ctx, `SELECT n.id,f.id, `+relUnder+` AS rel, f.current_version_id, f.size, f.mime
		FROM node_paths c JOIN nodes n ON n.id = c.descendant_id
 JOIN nodes f ON f.id=coalesce(n.target_id,n.id)
		WHERE c.ancestor_id = $1 AND c.depth >= 1 AND ($2::int IS NULL OR c.depth <= $2)
		  AND n.kind IN ('file','shortcut') AND n.trashed_at IS NULL AND f.trashed_at IS NULL
 AND f.kind='file' AND f.current_version_id IS NOT NULL
		LIMIT $3`, item, maxDepth, PreviewFileLimit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	var files []transform.File
	for rows.Next() {
		var id, target, v uuid.UUID
		var f transform.File
		if err := rows.Scan(&id, &target, &f.Rel, &v, &f.Size, &f.Mime); err != nil {
			return nil, false, err
		}
		f.VersionID = v.String()
		ids, files = append(ids, id, target), append(files, f)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(files) > PreviewFileLimit {
		return nil, true, nil
	}
	readable, err := s.readableIDs(ctx, q, a, ids)
	if err != nil {
		return nil, false, err
	}
	kept := files[:0]
	for i, f := range files {
		if readable[ids[2*i]] && readable[ids[2*i+1]] {
			kept = append(kept, f)
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Rel < kept[j].Rel })
	return kept, false, nil
}
