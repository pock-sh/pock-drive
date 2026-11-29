// Package scriptdecl validates a script's declaration: the table its Lua
// file returns from drive.script{…}, read in a sandboxed worker with no
// host calls (internal/scriptexec) and handed here as JSON. Everything the
// drive enforces about a script (the rights an admin approves, its
// actions, who may see and run each, its forms) comes from the stored,
// validated declaration, never from what the script computes when it runs.
//
// The shape is overview §4.6 (api = 1). Unknown fields, unknown api
// versions, rights this drive can't grant yet and declarations past their
// size limits are refused with a message naming the field.
package scriptdecl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// API is the only declaration api version this drive reads.
const API = 1

// Declaration is a validated declaration.
type Declaration struct {
	API         int               `json:"api"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Owner       string            `json:"owner,omitempty"`
	Levels      []string          `json:"levels,omitempty"`
	Rights      []Right           `json:"rights"`
	Actions     map[string]Action `json:"actions"`
	// On are the hooks, by event type; Every the schedules, by name;
	// Events the script's own events (parsed by decl_triggers.go).
	On     map[string]Hook     `json:"on,omitempty"`
	Every  map[string]Schedule `json:"every,omitempty"`
	Events *Events             `json:"events,omitempty"`
	// Shape is the drive's, never the script's: the declaration with its
	// functions named, hashed, when the version was read (scriptexec's
	// decl_shape.go). Every run's worker must read the same, or it runs
	// nothing (review of #139, item 1).
	Shape string `json:"shape,omitempty"`
}

// Right is one right a script asks for, with its scope and, for the
// rights that take one, the only-list narrowing it (spec S-03).
type Right struct {
	Name  string   `json:"right"`
	Scope string   `json:"scope"`
	Only  []string `json:"only,omitempty"`
}

func (r Right) String() string {
	if len(r.Only) > 0 {
		return r.Name + " " + r.Scope + " {" + strings.Join(r.Only, ", ") + "}"
	}
	return r.Name + " " + r.Scope
}

// Key is the right and scope: two rights with the same key are one right.
func (r Right) Key() string { return r.Name + " " + r.Scope }

// Equal: the same right, scope and only-list (in any order).
func (r Right) Equal(o Right) bool {
	if r.Key() != o.Key() || len(r.Only) != len(o.Only) {
		return false
	}
	for _, v := range r.Only {
		if !slices.Contains(o.Only, v) {
			return false
		}
	}
	return true
}

// UnmarshalJSON reads a right as stored ({right, scope, only}) or as
// written in a declaration or an approval ([right, scope, [only…]]).
func (r *Right) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '[' {
		var parts []json.RawMessage
		if err := json.Unmarshal(b, &parts); err != nil || len(parts) < 2 || len(parts) > 3 {
			return fmt.Errorf(`a right is [right, scope] or [right, scope, [only…]]`)
		}
		var x Right
		if json.Unmarshal(parts[0], &x.Name) != nil || json.Unmarshal(parts[1], &x.Scope) != nil {
			return fmt.Errorf(`a right is [right, scope] or [right, scope, [only…]]`)
		}
		if len(parts) == 3 && string(parts[2]) != "{}" {
			if err := json.Unmarshal(parts[2], &x.Only); err != nil {
				return fmt.Errorf(`a right's third element is a list of names`)
			}
		}
		*r = x
		return nil
	}
	type plain Right
	var x plain
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	*r = Right(x)
	return nil
}

// Action is an entry point a person triggers.
type Action struct {
	Label     string   `json:"label"`
	Icon      string   `json:"icon,omitempty"`
	Placement []string `json:"placement"`
	Where     string   `json:"where"`
	Who       Who      `json:"who"`
	Confirm   string   `json:"confirm,omitempty"`
	Form      []Field  `json:"form,omitempty"`
	// Steps: a wizard's steps (decl_steps.go); an action has a form or
	// steps, never both.
	Steps []Step `json:"steps,omitempty"`
	// Refusals: the declared refusals the action may end a run with
	// (run.refuse(name), coordinator S1). Their words are fixed here and
	// shown at approval, so the person who ran it is told the one a run
	// chose even when the run's result is withheld, unless the script
	// reads beyond them (then which one it chose could carry what it
	// read).
	Refusals map[string]Refusal `json:"refusals,omitempty"`
}

// Refusal is one declared refusal: its message for the person who ran
// the action and, optionally, the form field it is about.
type Refusal struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// MaxRefusals: declared refusals per action; MaxRefusalMessage: the
// characters of one's message.
const (
	MaxRefusals       = 20
	MaxRefusalMessage = 200
)

// Step is one screen of a wizard (spec S-20).
type Step struct {
	Title       string  `json:"title"`
	Description string  `json:"description,omitempty"`
	Fields      []Field `json:"fields"`
	When        *When   `json:"when,omitempty"`
}

// When shows a step only when an earlier field's value matches.
type When struct {
	Field   string   `json:"field"`
	Is      *string  `json:"is,omitempty"`
	IsNot   *string  `json:"is_not,omitempty"`
	AnyOf   []string `json:"any_of,omitempty"`
	Checked *bool    `json:"checked,omitempty"`
}

// Hook is one on[event type] entry (spec S-09 to S-12).
type Hook struct {
	Where     *Where `json:"where,omitempty"`
	Reentrant bool   `json:"reentrant,omitempty"`
	// MaxRepeats: how often a reentrant hook may come back in one chain's
	// ancestry (1 when unset, at most 3; external review 2026-11, lineage).
	MaxRepeats int `json:"max_repeats,omitempty"`
}

// Where filters the events a hook receives (spec S-12): all set keys must
// match.
type Where struct {
	Under      string   `json:"under,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	Extension  []string `json:"extension,omitempty"`
	Tag        string   `json:"tag,omitempty"`
	ViaLink    *bool    `json:"via_link,omitempty"`
	Operations []string `json:"operations,omitempty"`
}

// Schedule is one every[name] entry (spec S-13).
type Schedule struct {
	Cron string `json:"cron"`
	TZ   string `json:"tz,omitempty"`
}

// Events are the script's own events (spec S-14): script.<namespace>.<name>.
type Events struct {
	Namespace string          `json:"namespace"`
	Emits     map[string]Emit `json:"emits"`
}

// Emit is one event the script may announce.
type Emit struct {
	Webhook bool   `json:"webhook,omitempty"`
	About   string `json:"about,omitempty"`
}

// Who is the action's gate (overview R18): who sees its button and who may
// run it. The declaration owns it (D5); with no run rule, admins only.
type Who struct {
	See Rule `json:"see"`
	Run Rule `json:"run"`
}

// Rule admits a person if any of its parts does. An empty rule admits
// nobody.
type Rule struct {
	MinRole string `json:"min_role,omitempty"` // their role on the folder where they click
	Can     string `json:"can,omitempty"`      // read | upload | write | manage on that folder
	// Groups: each a group's id or its name (any case; names are unique
	// on a drive), resolved when someone clicks: a name no group has
	// admits nobody (coordinator, G1). Stored lower-case.
	Groups     []string `json:"groups,omitempty"`
	Principals []string `json:"principals,omitempty"`
	Admins     bool     `json:"admins,omitempty"`
	// Automations: a run with no person (a hook, a schedule, or another
	// script's action calling it from one) may run this action (spec
	// S-16). Meaningful in who.run; both sides consent.
	Automations bool `json:"automations,omitempty"`
	// At: where min_role and can are judged (RuleReadings). "" (both):
	// on the folder where they use it and on the folder it is attached
	// to; "folder": on the folder where they use it only, so a project's
	// manager who holds nothing on the folder above passes. The action is
	// still only ever offered inside the folder it is attached to.
	At string `json:"at,omitempty"`
}

// RuleReadings is each value of who's at, and how the approval screen says
// it (WhoSentence): the one table both the gate and the words come from.
var RuleReadings = map[string]struct{ Role, Can string }{
	"": {Role: "both on the folder where they use it and on the folder it is attached to",
		Can: "both the folder where they use it and the folder it is attached to"},
	"folder": {Role: "on the folder where they use it (inside the folder it is attached to; their role on that folder itself does not count)",
		Can: "the folder where they use it (inside the folder it is attached to; their rights on that folder itself do not count)"},
}

// Rights this drive can grant (the operation table's, internal/scriptapi),
// and the rights of overview §4.6 it knows but can't grant yet.
var (
	Grantable = func() []string {
		var out []string
		for _, r := range scriptapi.Rights {
			out = append(out, r.Name)
		}
		return out
	}()
	later = []string{"drive.shortcuts.create", "drive.files.write", "structure.read", "structure.write", "structure.instantiate",
		"notify.send", "caller.email"}
	// renamed: the groundwork's right names (nothing shipped: no aliases).
	renamed = map[string]string{"drive.folders.create": "drive.create"}
	// WriteRights may change the drive or the store.
	WriteRights = func() []string {
		var out []string
		for _, r := range scriptapi.Rights {
			if r.Write {
				out = append(out, r.Name)
			}
		}
		return out
	}()
)

// ReadBeyondCaller lifts the default read rule of a click run: without
// it, what the script reads is only what both its identity and the person
// who clicked may read; with it, the script reads as its identity alone,
// and the run's result is then never shown to the person who clicked
// (only admins see it).
const ReadBeyondCaller = scriptapi.ReadBeyondCaller

// WriteBeyondCaller lifts the default write rule of a click run (spec
// S-08): without it, every write acts only where the person who clicked
// could do the same themselves; with it, that check is lifted for every
// write whose right is granted there (nothing else is), and the run's
// result is never shown to them (only admins see it).
const WriteBeyondCaller = scriptapi.WriteBeyondCaller

// BeyondCaller: the rights that withhold a run's result from the person
// who clicked.
var BeyondCaller = scriptapi.BeyondCaller

// Limits.
const (
	maxActions    = 50
	maxFields     = 40
	maxRights     = 30
	maxNames      = 50
	maxRuleIDs    = 50
	maxGlobLength = 300
)

var (
	nameRE = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	opRE   = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	iconRE = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
)

// Problem is one reason a declaration is refused.
type Problem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Error lists every problem found.
type Error struct{ Problems []Problem }

func (e *Error) Error() string {
	parts := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		parts = append(parts, p.Field+": "+p.Message)
	}
	return "invalid declaration: " + strings.Join(parts, "; ")
}

type checker struct{ problems []Problem }

func (c *checker) bad(field, format string, args ...any) {
	if len(c.problems) < 50 {
		c.problems = append(c.problems, Problem{Field: field, Message: fmt.Sprintf(format, args...)})
	}
}

// obj decodes a JSON object into its members, refusing members not in
// allowed (with a word for the ones this drive will support later).
func (c *checker) obj(field string, raw json.RawMessage, allowed []string, notYet map[string]string) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		c.bad(field, "must be a table with named fields")
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if why, ok := notYet[k]; ok {
			c.bad(join(field, k), "%s", why)
			delete(m, k)
		} else if !slices.Contains(allowed, k) {
			c.bad(join(field, k), "unknown field")
			delete(m, k)
		}
	}
	return m
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + "." + b
}

func (c *checker) str(field string, raw json.RawMessage, required bool, max int) string {
	if raw == nil {
		if required {
			c.bad(field, "is required")
		}
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		c.bad(field, "must be text")
		return ""
	}
	s = strings.TrimSpace(s)
	switch {
	case required && s == "":
		c.bad(field, "is required")
	case utf8.RuneCountInString(s) > max:
		c.bad(field, "is longer than %d characters", max)
	case strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) >= 0:
		c.bad(field, "must not contain control characters")
	}
	return s
}

func (c *checker) boolean(field string, raw json.RawMessage) bool {
	if raw == nil {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		c.bad(field, "must be true or false")
	}
	return b
}

// list decodes a JSON array (an empty Lua table arrives as {}, which is an
// empty list too).
func (c *checker) list(field string, raw json.RawMessage, max int) []json.RawMessage {
	if raw == nil || string(raw) == "{}" {
		return nil
	}
	var l []json.RawMessage
	if err := json.Unmarshal(raw, &l); err != nil {
		c.bad(field, "must be a list")
		return nil
	}
	if len(l) > max {
		c.bad(field, "has more than %d entries", max)
		return nil
	}
	return l
}

func (c *checker) names(field string, raw json.RawMessage, re *regexp.Regexp) []string {
	var out []string
	for i, r := range c.list(field, raw, maxNames) {
		s := c.str(fmt.Sprintf("%s[%d]", field, i+1), r, true, 64)
		if s != "" && !re.MatchString(s) {
			c.bad(fmt.Sprintf("%s[%d]", field, i+1), "%q is not a valid name", s)
			continue
		}
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// Parse validates a declaration read from a script (JSON, functions as
// {"$fn": true}) and returns it normalised.
func Parse(raw []byte) (*Declaration, error) {
	c := &checker{}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return nil, &Error{[]Problem{{"", "the script must return drive.script { … } with a table"}}}
	}
	// The api version first: a declaration for another api is read no
	// further (its fields may mean something else).
	var api json.Number
	if err := decodeNumber(top["api"], &api); err != nil {
		return nil, &Error{[]Problem{{"api", "is required and must be a number (this drive reads api = 1)"}}}
	}
	if api.String() != "1" {
		return nil, &Error{[]Problem{{"api", fmt.Sprintf("api %s is not supported: this drive reads api = 1", api.String())}}}
	}
	notYet := map[string]string{
		"wizards":    "a wizard is an action with steps = { … }",
		"hooks":      "hooks are declared as on = { [event type] = { run = … } }",
		"schedules":  "schedules are declared as every = { name = { cron = …, run = … } }",
		"operations": `the operations a script runs are named by its db.run right: { "db.run", scope, { "operation", "statement:name" } }`,
		"statements": `the statements a script runs are named by its db.run right: { "db.run", scope, { "statement:name" } }`,
	}
	m := c.obj("", raw, []string{"api", "title", "description", "owner", "levels", "rights", "actions", "on", "every", "events", "shape"}, notYet)
	d := &Declaration{API: API, Actions: map[string]Action{}, Rights: []Right{}}
	d.Shape = c.str("shape", m["shape"], false, 64)
	d.Title = c.str("title", m["title"], true, 80)
	d.Description = c.str("description", m["description"], false, 1000)
	d.Owner = c.str("owner", m["owner"], false, 200)
	for i, l := range c.list("levels", m["levels"], 20) {
		if s := c.str(fmt.Sprintf("levels[%d]", i+1), l, true, 20); s != "" {
			d.Levels = append(d.Levels, s)
		}
	}
	d.Rights = c.rights(m["rights"])
	if m["actions"] == nil {
		c.bad("actions", "is required: a script on this drive does something only through its actions")
	} else {
		acts := map[string]json.RawMessage{}
		if err := json.Unmarshal(m["actions"], &acts); err != nil {
			c.bad("actions", "must be a table of actions by name")
		}
		if len(acts) == 0 && string(m["actions"]) != "{}" {
			c.bad("actions", "must be a table of actions by name")
		}
		if len(acts) > maxActions {
			c.bad("actions", "has more than %d actions", maxActions)
		}
		for name, a := range acts {
			f := "actions." + name
			if !nameRE.MatchString(name) {
				c.bad(f, "an action's name is 1 to 40 of a-z, 0-9 and _")
				continue
			}
			if act, ok := c.action(f, a); ok {
				d.Actions[name] = act
			}
		}
	}
	// The seams other files fill: hooks and schedules, the script's own
	// events (decl_triggers.go).
	parseTriggers(c, m, d)
	parseEvents(c, m["events"], d)
	// Every event an events.emit right names must be one the script
	// declares.
	for i, r := range d.Rights {
		if r.Name != "events.emit" {
			continue
		}
		for _, name := range r.Only {
			if !hasEmit(d.Events, name) {
				c.bad(fmt.Sprintf("rights[%d]", i+1), "the event %s is not declared under events.emits", name)
			}
		}
	}
	if len(c.problems) > 0 {
		return nil, &Error{c.problems}
	}
	return d, nil
}

func decodeNumber(raw json.RawMessage, n *json.Number) error {
	if raw == nil || len(raw) == 0 || raw[0] < '-' || raw[0] > '9' {
		return fmt.Errorf("not a number")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(n)
}

func hasEmit(e *Events, name string) bool {
	if e == nil {
		return false
	}
	_, ok := e.Emits[name]
	return ok
}

// Patterns of only-list values, by right (spec S-03).
var (
	tagPrefixRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:-]{0,199}$`)
	eventNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	targetRE    = regexp.MustCompile(`^([A-Za-z0-9_./-]{1,200}:)?[A-Za-z0-9_./-]{1,300}#[a-z0-9_]{1,40}$`)
)

// onlyValue checks one value of a right's only-list.
func onlyValue(rt scriptapi.Right, v string) error {
	switch rt.Name {
	case "tags.write":
		if !tagPrefixRE.MatchString(v) {
			return fmt.Errorf("%q is not a tag name or prefix", v)
		}
	case "links.create":
		if !slices.Contains(rt.OnlyValues, v) {
			return fmt.Errorf("%q is not a link mode (%s)", v, strings.Join(rt.OnlyValues, ", "))
		}
	case "db.run":
		if name, ok := strings.CutPrefix(v, "statement:"); ok {
			v = name
		}
		if !opRE.MatchString(v) {
			return fmt.Errorf("%q is not an operation, or statement:<name>", v)
		}
	case "events.emit":
		if !eventNameRE.MatchString(v) {
			return fmt.Errorf("%q is not an event name (a-z, 0-9 and _, starting with a letter)", v)
		}
	case "actions.call":
		if !targetRE.MatchString(v) {
			return fmt.Errorf("%q is not an action, like scripts/request_files.lua#request_files", v)
		}
	}
	return nil
}

// Grant narrows a declared right to what an approval asks for (spec S-04):
// asked is the same right and scope; its only-list, when given, is a subset
// of the declared one (any valid values when the declared right is
// unrestricted); without one, the declared list is granted. Never wider.
func Grant(declared, asked Right) (Right, error) {
	rt, ok := scriptapi.RightByName(asked.Name)
	if !ok || declared.Key() != asked.Key() {
		return Right{}, fmt.Errorf("the script does not ask for %s; only declared rights can be granted", asked.Key())
	}
	if len(asked.Only) == 0 {
		return declared, nil
	}
	if rt.Only == scriptapi.OnlyRefused {
		return Right{}, fmt.Errorf("the right %s takes no only-list", asked.Name)
	}
	if len(asked.Only) > scriptapi.MaxOnly {
		return Right{}, fmt.Errorf("an only-list has at most %d values", scriptapi.MaxOnly)
	}
	out := Right{Name: asked.Name, Scope: asked.Scope}
	for _, v := range asked.Only {
		if err := onlyValue(rt, v); err != nil {
			return Right{}, fmt.Errorf("%s: %v", asked.Name, err)
		}
		if len(declared.Only) > 0 && !slices.Contains(declared.Only, v) {
			return Right{}, fmt.Errorf("the script does not ask for %s with %s; an approval can narrow a right, never widen it", asked.Key(), v)
		}
		if !slices.Contains(out.Only, v) {
			out.Only = append(out.Only, v)
		}
	}
	return out, nil
}

// rights reads the rights (spec S-03): { right, scope } or { right, scope,
// { only… } }. Entries with the same right and scope are merged, their
// only-lists united; one without an only-list, for a right whose list is
// optional, makes the merged right unrestricted.
func (c *checker) rights(raw json.RawMessage) []Right {
	out := []Right{}
	unrestricted := map[string]bool{}
	for i, r := range c.list("rights", raw, maxRights) {
		f := fmt.Sprintf("rights[%d]", i+1)
		var parts []json.RawMessage
		if err := json.Unmarshal(r, &parts); err != nil || len(parts) < 2 || len(parts) > 3 {
			c.bad(f, `must be { "right", "scope" } or { "right", "scope", { only… } }`)
			continue
		}
		name := c.str(f, parts[0], true, 64)
		scope := c.str(f, parts[1], true, maxGlobLength+10)
		rt, known := scriptapi.RightByName(name)
		switch {
		case renamed[name] != "":
			c.bad(f, "the right %s is now called %s", name, renamed[name])
			continue
		case slices.Contains(later, name):
			c.bad(f, "the right %s is not available on this drive yet", name)
			continue
		case !known:
			c.bad(f, "unknown right %q", name)
			continue
		}
		if err := ValidScope(scope); err != nil {
			c.bad(f, "%v", err)
			continue
		}
		if rt.BindingOnly && scope != "binding" {
			c.bad(f, "the right %s's scope must be binding", name)
			continue
		}
		var only []string
		if len(parts) == 3 {
			if rt.Only == scriptapi.OnlyRefused {
				c.bad(f, "the right %s takes no third element", name)
				continue
			}
			vals := c.list(f+"[3]", parts[2], scriptapi.MaxOnly)
			if len(vals) == 0 {
				c.bad(f+"[3]", "lists 1 to %d %s", scriptapi.MaxOnly, rt.OnlyWhat)
				continue
			}
			ok := true
			for j, v := range vals {
				s := c.str(fmt.Sprintf("%s[3][%d]", f, j+1), v, true, 600)
				if err := onlyValue(rt, s); s == "" || err != nil {
					if err != nil {
						c.bad(fmt.Sprintf("%s[3][%d]", f, j+1), "%v", err)
					}
					ok = false
					continue
				}
				if !slices.Contains(only, s) {
					only = append(only, s)
				}
			}
			if !ok {
				continue
			}
		}
		if rt.Only == scriptapi.OnlyRequired && len(only) == 0 {
			c.bad(f, "the right %s must name the %s it allows: { %q, %q, { … } }", name, rt.OnlyWhat, name, scope)
			continue
		}
		if name == "db.run" && !DBRunScope(scope) {
			c.bad(f, `the right db.run must name the databases it changes by a path pattern under the bound folder, like { "db.run", "binding:*/project.sqlite", { … } }, not %q`, scope)
			continue
		}
		key := name + " " + scope
		if len(only) == 0 {
			unrestricted[key] = true
		}
		k := slices.IndexFunc(out, func(x Right) bool { return x.Key() == key })
		if k < 0 {
			out = append(out, Right{Name: name, Scope: scope, Only: only})
			k = len(out) - 1
		} else {
			for _, v := range only {
				if !slices.Contains(out[k].Only, v) {
					out[k].Only = append(out[k].Only, v)
				}
			}
		}
		if unrestricted[key] {
			out[k].Only = nil
		}
	}
	return out
}

// DBRunScope: a db.run right's scope names its databases by a path
// pattern (review 2, Medium 5), so an approval can list the databases it
// covers: binding:<glob>, and not a glob that matches at any depth with no
// name in it (**, **/*, */**). "binding" and node:<id> are refused.
func DBRunScope(scope string) bool {
	g, ok := strings.CutPrefix(scope, "binding:")
	if !ok || g == "" {
		return false
	}
	anyDepth := false
	for _, seg := range strings.Split(g, "/") {
		if strings.Trim(seg, "*") != "" {
			return true
		}
		anyDepth = anyDepth || seg == "**"
	}
	return !anyDepth
}

// ValidScope checks a drive scope: "binding" (the bound folder and
// everything under it), "binding:<glob>" (paths under it: "*" is one name,
// "**" any depth, and a name may hold "*" wildcards) or "node:<uuid>" (that
// item and everything under it).
func ValidScope(s string) error {
	switch {
	case s == "binding":
		return nil
	case strings.HasPrefix(s, "node:"):
		if _, err := uuid.Parse(strings.TrimPrefix(s, "node:")); err != nil {
			return fmt.Errorf("scope %q: node: must be followed by an item id", s)
		}
		return nil
	case strings.HasPrefix(s, "binding:"):
		g := strings.TrimPrefix(s, "binding:")
		if g == "" || len(g) > maxGlobLength || strings.HasPrefix(g, "/") || strings.HasSuffix(g, "/") || strings.Contains(g, "//") {
			return fmt.Errorf("scope %q: a path under the bound folder, like binding:*/Models", s)
		}
		for _, seg := range strings.Split(g, "/") {
			switch {
			case seg == "." || seg == ".." || strings.HasPrefix(seg, ".system"):
				return fmt.Errorf("scope %q: %q is not allowed in a path", s, seg)
			case seg != "**" && strings.Contains(seg, "**"):
				return fmt.Errorf("scope %q: ** must be a whole path segment", s)
			case strings.ContainsAny(seg, `\[]?`):
				return fmt.Errorf("scope %q: only * wildcards are allowed", s)
			}
			if _, err := path.Match(seg, ""); err != nil {
				return fmt.Errorf("scope %q: %v", s, err)
			}
		}
		return nil
	}
	return fmt.Errorf("unknown scope %q (binding, binding:<path>, node:<id>)", s)
}

var placements = []string{"toolbar", "new_menu", "folder_menu", "item_menu"}

func (c *checker) action(f string, raw json.RawMessage) (Action, bool) {
	m := c.obj(f, raw, []string{"label", "icon", "placement", "where", "who", "confirm", "form", "steps", "refusals", "run"},
		map[string]string{"wizard": "a wizard is an action with steps = { … }"})
	if m == nil {
		return Action{}, false
	}
	a := Action{Where: "anchor"}
	a.Label = c.str(f+".label", m["label"], true, 40)
	if a.Icon = c.str(f+".icon", m["icon"], false, 40); a.Icon != "" && !iconRE.MatchString(a.Icon) {
		c.bad(f+".icon", "an icon's name is a-z, 0-9 and -")
	}
	a.Confirm = c.str(f+".confirm", m["confirm"], false, 300)
	switch p := m["placement"]; {
	case p == nil:
		a.Placement = []string{"toolbar"}
	case len(p) > 0 && p[0] == '"':
		a.Placement = []string{c.str(f+".placement", p, true, 20)}
	default:
		for i, e := range c.list(f+".placement", p, len(placements)) {
			a.Placement = append(a.Placement, c.str(fmt.Sprintf("%s.placement[%d]", f, i+1), e, true, 20))
		}
	}
	for _, p := range a.Placement {
		if !slices.Contains(placements, p) {
			c.bad(f+".placement", "unknown placement %q (%s)", p, strings.Join(placements, ", "))
		}
	}
	if m["where"] != nil {
		a.Where = c.str(f+".where", m["where"], true, maxGlobLength+len("binding:"))
		switch {
		case slices.Contains([]string{"anchor", "children", "subtree"}, a.Where):
		case strings.HasPrefix(a.Where, "binding:"):
			// Folders at a path under the bound folder (coordinator E2),
			// written as a right's scope is.
			if err := ValidScope(a.Where); err != nil {
				c.bad(f+".where", "%v", err)
			}
		default:
			c.bad(f+".where", "must be anchor, children, subtree or a path under the bound folder, like binding:*/Deliverables/*")
		}
	}
	a.Who = c.who(f+".who", m["who"])
	if string(m["run"]) != `{"$fn":true}` {
		c.bad(f+".run", "must be the function the action runs")
	}
	fields := c.list(f+".form", m["form"], maxFields)
	seen := map[string]bool{}
	for i, fr := range fields {
		fld, ok := c.field(fmt.Sprintf("%s.form[%d]", f, i+1), fr)
		if !ok {
			continue
		}
		if seen[fld.Name] {
			c.bad(fmt.Sprintf("%s.form[%d]", f, i+1), "a second field named %s", fld.Name)
		}
		seen[fld.Name] = true
		a.Form = append(a.Form, fld)
	}
	if m["steps"] != nil {
		parseSteps(c, f, m["steps"], &a) // decl_steps.go
	}
	if m["refusals"] != nil {
		a.Refusals = c.refusals(f+".refusals", m["refusals"], a.Fields())
	}
	return a, true
}

// refusals reads refusals = { name = { field = "…", message = "…" }, … }:
// at most MaxRefusals, each named like an event, its message static text
// and its field, if any, one of the action's own.
func (c *checker) refusals(f string, raw json.RawMessage, fields []Field) map[string]Refusal {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil || len(all) == 0 {
		c.bad(f, "is a table of 1 to %d refusals by name, like refusals = { needs_postcode = { field = \"site\", message = \"Add the postcode.\" } }", MaxRefusals)
		return nil
	}
	if len(all) > MaxRefusals {
		c.bad(f, "has more than %d refusals", MaxRefusals)
		return nil
	}
	out := map[string]Refusal{}
	for _, name := range sortedRawKeys(all) {
		g := f + "." + name
		if !EventNameRE.MatchString(name) {
			c.bad(g, "a refusal's name is a letter, then up to 39 of a-z, 0-9 and _")
			continue
		}
		m := c.obj(g, all[name], []string{"field", "message"}, nil)
		if m == nil {
			continue
		}
		r := Refusal{Field: c.str(g+".field", m["field"], false, 40), Message: c.str(g+".message", m["message"], true, MaxRefusalMessage)}
		if r.Field != "" && !slices.ContainsFunc(fields, func(x Field) bool { return x.Name == r.Field }) {
			c.bad(g+".field", "names no field of this action")
		}
		out[name] = r
	}
	return out
}

// who reads {see = Rule, run = Rule}. With no run rule, only admins may
// run the action (D5); with no see rule, whoever may run it sees it.
func (c *checker) who(f string, raw json.RawMessage) Who {
	w := Who{Run: Rule{Admins: true}}
	if raw == nil {
		w.See = w.Run
		return w
	}
	m := c.obj(f, raw, []string{"see", "run"}, map[string]string{
		"min_role": "who has two parts: who = { see = { … }, run = { … } }", "groups": "who has two parts: who = { see = { … }, run = { … } }",
		"principals": "who has two parts: who = { see = { … }, run = { … } }", "admins": "who has two parts: who = { see = { … }, run = { … } }"})
	if m == nil {
		return w
	}
	if m["run"] != nil {
		w.Run = c.rule(f+".run", m["run"])
	}
	w.See = w.Run
	if m["see"] != nil {
		w.See = c.rule(f+".see", m["see"])
	}
	return w
}

func (c *checker) rule(f string, raw json.RawMessage) Rule {
	m := c.obj(f, raw, []string{"min_role", "can", "groups", "principals", "admins", "automations", "at"}, nil)
	var r Rule
	if m == nil {
		return r
	}
	if m["min_role"] != nil {
		r.MinRole = c.str(f+".min_role", m["min_role"], true, 20)
		if !slices.Contains([]string{"viewer", "contributor", "editor", "manager"}, r.MinRole) {
			c.bad(f+".min_role", "must be viewer, contributor, editor or manager")
		}
	}
	if m["can"] != nil {
		r.Can = c.str(f+".can", m["can"], true, 20)
		if !slices.Contains([]string{"read", "upload", "write", "manage"}, r.Can) {
			c.bad(f+".can", "must be read, upload, write or manage")
		}
	}
	ids := func(name string, names bool) []string {
		var out []string
		for i, e := range c.list(f+"."+name, m[name], maxRuleIDs) {
			at := fmt.Sprintf("%s.%s[%d]", f, name, i+1)
			s := c.str(at, e, true, 200)
			if _, err := uuid.Parse(s); err != nil && !names {
				c.bad(at, "must be an id")
				continue
			} else if err != nil && strings.Contains(s, "\n") {
				c.bad(at, "must be a group's id or its name")
				continue
			}
			out = append(out, strings.ToLower(s))
		}
		return out
	}
	r.Groups, r.Principals = ids("groups", true), ids("principals", false)
	r.Admins = c.boolean(f+".admins", m["admins"])
	r.Automations = c.boolean(f+".automations", m["automations"])
	if m["at"] != nil {
		r.At = c.str(f+".at", m["at"], true, 20)
		if r.At == "both" {
			r.At = ""
		}
		if _, ok := RuleReadings[r.At]; !ok {
			c.bad(f+".at", `must be "folder" or "both"`)
		} else if r.At != "" && r.MinRole == "" && r.Can == "" {
			c.bad(f+".at", "says where min_role or can is judged; this rule has neither")
		}
	}
	return r
}
