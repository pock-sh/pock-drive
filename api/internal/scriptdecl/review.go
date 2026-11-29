package scriptdecl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// ---- what an admin reads: rights as sentences, risk, what changed ----

// The approval screen's sentences on what approving a version trusts its
// author with (third review M-2; spec §7.1): each one true of the
// declaration it is shown for.
//
// WriteGuarantee: a write right and no beyond-caller right, said of runs
// someone starts (actions). The caller rule holds within one run, not
// across runs.
const WriteGuarantee = "When someone runs it, the script changes only what that person could change themselves. " +
	"What a run by someone with wider access writes stays for later runs and other people to see: " +
	"approving write rights means trusting this script's author with them."

// AutomationWriteTrust: a write right and a hook or schedule (review B):
// no person limits those runs.
const AutomationWriteTrust = "When it runs on its own, no person limits what it changes: its rights alone decide, in the folders it is attached to."

// WriteBeyondTrust: drive.write_beyond_caller. The person running it can
// steer its writes, and learn whether a name is taken, where they cannot
// look.
const WriteBeyondTrust = "People running it can have it make the changes its other rights allow in places where they could not themselves; " +
	"it still only changes folders they can see. They choose names through its form, " +
	"and can learn whether a name is already taken in a folder they can open, even by something hidden from them there."

// ReadBeyondTrust: drive.read_beyond_caller; ReadBeyondWriteTrust with a
// write right as well (rated high).
const (
	ReadBeyondTrust = "Each run can read items the person running it cannot see; its results are shown to admins only; " +
		"the person running it is told only whether it finished."
	ReadBeyondWriteTrust = "Each run can read items the person running it cannot see, and can write what it read where other people will see it: " +
		"approving it means trusting this script's author with everything it can read."
)

// AutomationTrust: any on or every entry (spec §4.2). Each run reads
// through its own binding only (review B): attached to several folders, it
// still sees in each what a member of that folder sees there. Whoever sets
// a hook off steers it (what it sees, when and how often it runs) and
// lends it nothing: it acts with its own approved rights, not theirs
// (workstream F2). An upload or a visit through a share link sets hooks
// off too, by someone who need not be signed in.
const AutomationTrust = "Runs on its own, without anyone clicking: each run acts only as itself through one folder it is attached to, " +
	"sees what a member of that folder sees there, and anything it writes there is visible to that folder's members. " +
	"Whoever's change sets it off steers it (the items and names it is given, when and how often it runs), " +
	"and that includes people using a share link, who need not be signed in; it acts with its own rights, not theirs."

// GlobScopeTrust: a right scoped to paths inside the folder (review A,
// scope stability).
const GlobScopeTrust = "Paths in its rights are matched when each call is made, by the names items have then; " +
	"it can't rename or move an item into a path that gives it more rights there."

// RefusalsTrust and RefusalsWithheldTrust: for a script whose actions
// declare refusals (coordinator S1), whether the person who ran it is told
// the one a run chose.
const (
	RefusalsTrust         = "When it stops with one of its declared refusals, the person who ran it is told that refusal's words, even when the rest of the run is withheld:"
	RefusalsWithheldTrust = "It reads beyond the person who runs it, so its declared refusals are not shown to them " +
		"(which one it chose could tell them what it read): they are told only that it failed."
)

// WebhookTrust: for each of the script's events announced to webhooks.
const WebhookTrust = "Announces %s to webhooks outside the drive."

// StoreTrust: the store right.
var StoreTrust = func() string { r, _ := scriptapi.RightByName("store"); return r.Sentence + "." }()

// RunsSeen: true of every script (fourth review M), derived from R3
// (docs/scripts.md): a run leaves one event on the folder it was run in,
// naming the action, the person and the time, with no outcome; its reads
// leave nothing (R1) and its record is not theirs to read (R2).
const RunsSeen = "People who can see a folder can see which action was run there, by whom and when, never its result."

// Trust is the approval screen's sentences for a declaration: RunsSeen for
// every script, then what its rights, hooks, schedules and events trust
// its author with.
func Trust(d *Declaration) string {
	rights := d.Rights
	has := func(name string) bool {
		return slices.ContainsFunc(rights, func(r Right) bool { return r.Name == name })
	}
	var out []string
	if has(ReadBeyondCaller) {
		if CarriesOut(rights) {
			out = append(out, ReadBeyondWriteTrust)
		} else {
			out = append(out, ReadBeyondTrust)
		}
	}
	if has(WriteBeyondCaller) {
		out = append(out, WriteBeyondTrust)
	}
	automation := len(d.On)+len(d.Every) > 0
	if len(out) == 0 && HasWriteRight(rights) && (len(d.Actions) > 0 || !automation) {
		out = append(out, WriteGuarantee)
	}
	if automation && HasWriteRight(rights) {
		out = append(out, AutomationWriteTrust)
	}
	if automation {
		out = append(out, AutomationTrust)
	}
	if slices.ContainsFunc(rights, func(r Right) bool { return strings.HasPrefix(r.Scope, "binding:") }) {
		out = append(out, GlobScopeTrust)
	}
	if d.Events != nil {
		for _, name := range sortedKeys(d.Events.Emits) {
			if d.Events.Emits[name].Webhook {
				out = append(out, fmt.Sprintf(WebhookTrust, "script."+d.Events.Namespace+"."+name))
			}
		}
	}
	if has("store") {
		out = append(out, StoreTrust)
	}
	var words []string
	for _, n := range sortedKeys(d.Actions) {
		for _, r := range sortedKeys(d.Actions[n].Refusals) {
			words = append(words, d.Actions[n].Refusals[r].Message)
		}
	}
	if len(words) > 0 {
		if has(ReadBeyondCaller) {
			out = append(out, RefusalsWithheldTrust)
		} else {
			out = append(out, RefusalsTrust+" "+scriptapi.Quoted(words)+".")
		}
	}
	return strings.Join(append([]string{RunsSeen}, out...), " ")
}

// GlobWords is a binding:<glob> path pattern in words (coordinator S5:
// approvers read "anything under “Deliverables”", not
// "binding:Deliverables/**"). Patterns with wildcards in the middle keep
// the pattern, quoted, with what its wildcards mean.
func GlobWords(glob string) string {
	const root = "the folder it is attached to"
	segs := strings.Split(glob, "/")
	wild := func(x string) bool { return strings.ContainsAny(x, "*?[") }
	// where: the folder the last segment is in, in words.
	base, last := segs[:len(segs)-1], segs[len(segs)-1]
	where := root
	switch {
	case len(base) == 0:
	case !slices.ContainsFunc(base, wild):
		where = "“" + strings.Join(base, "/") + "” in " + root
	case base[0] == "*" && len(base) == 1:
		where = "each folder directly inside " + root
	case base[0] == "*" && !slices.ContainsFunc(base[1:], wild):
		where = "“" + strings.Join(base[1:], "/") + "” in each folder directly inside " + root
	default:
		return "paths like “" + glob + "” in " + root + " (a * stands for any one name, ** for any number of folders)"
	}
	switch {
	case last == "**" && len(base) == 0:
		return "everything in " + root
	case last == "**":
		return where + ", and everything under it"
	case last == "*":
		return "what is directly inside " + where
	case wild(last):
		return "items named like “" + last + "” directly inside " + where
	}
	return "“" + last + "” in " + where
}

// ScopeWords is a scope in plain words.
func ScopeWords(scope string) string {
	switch {
	case scope == "binding":
		return "the folder it is attached to"
	case strings.HasPrefix(scope, "binding:"):
		return GlobWords(strings.TrimPrefix(scope, "binding:"))
	case strings.HasPrefix(scope, "node:"):
		return "one fixed item (" + strings.TrimPrefix(scope, "node:") + ") and everything under it"
	}
	return scope
}

// Sentence is a right with its scope and only-list in plain words, from
// the rights table (internal/scriptapi).
func Sentence(r Right) string {
	rt, ok := scriptapi.RightByName(r.Name)
	if !ok {
		return r.Name + " (" + r.Scope + ")"
	}
	return rt.Say(ScopeWords(r.Scope), r.Only)
}

// Risk is a level with its reason, never a score (04 §12.2).
type Risk struct {
	Level  string `json:"level"` // low | medium | high
	Reason string `json:"reason"`
}

// RiskOf rates a declaration (spec S-30): high for a node: scope,
// drive.move, drive.trash, reading beyond the person running it while
// holding any write right (second review M-c: what it reads it can write
// where others see it), or more than 20 actions; medium for databases,
// share links, calling other scripts' actions, either beyond right, or
// running on its own; low otherwise. The reason names the first rule that
// applies.
func RiskOf(d *Declaration) Risk {
	has := func(name string) bool {
		return slices.ContainsFunc(d.Rights, func(r Right) bool { return r.Name == name })
	}
	// Every reason that applies is named (coordinator S5: a script that
	// moves and trashes said only "can move items"); the level is the
	// highest of them.
	var high, medium []string
	if slices.ContainsFunc(d.Rights, func(r Right) bool { return strings.HasPrefix(r.Scope, "node:") }) {
		high = append(high, "reaches a fixed item outside the folder it is attached to")
	}
	switch {
	case has("drive.move") && has("drive.trash"):
		high = append(high, "can move items, and move items to the trash")
	case has("drive.move"):
		high = append(high, "can move items")
	case has("drive.trash"):
		high = append(high, "can move items to the trash")
	}
	if has(ReadBeyondCaller) && CarriesOut(d.Rights) {
		high = append(high, "this script can copy what it reads to places other people can see")
	}
	if len(d.Actions) > 20 {
		high = append(high, "declares more than 20 actions")
	}
	auto := len(d.On)+len(d.Every) > 0
	if auto && (has(ReadBeyondCaller) || has(WriteBeyondCaller)) {
		// Workstream F2: a run on its own has no person to stay within.
		high = append(high, "runs on its own, without anyone clicking, and holds a right to go beyond the person running it")
	}
	if slices.ContainsFunc(d.Rights, func(r Right) bool { return strings.HasPrefix(r.Name, "db.") }) {
		medium = append(medium, "uses databases")
	}
	if has("links.create") {
		medium = append(medium, "makes share links")
	}
	if has("actions.call") {
		medium = append(medium, "runs other scripts' actions")
	}
	if has(ReadBeyondCaller) && !CarriesOut(d.Rights) {
		medium = append(medium, "reads items the person running it cannot see (its results are then shown to admins only)")
	}
	if has(WriteBeyondCaller) {
		medium = append(medium, "can make changes where the person running it could not (its results are then shown to admins only)")
	}
	if auto && !has(ReadBeyondCaller) && !has(WriteBeyondCaller) {
		medium = append(medium, "runs on its own, without anyone clicking")
	}
	switch {
	case len(high) > 0:
		return Risk{"high", strings.Join(append(high, medium...), "; ")}
	case len(medium) > 0:
		return Risk{"medium", strings.Join(medium, "; ")}
	}
	return Risk{"low", "reads and makes changes the person running it could make, inside the folder it is attached to"}
}

// Widened is a right held before with values added to its only-list (or
// its only-list removed: Added is then empty and Unrestricted true).
type Widened struct {
	Right        string   `json:"right"`
	Scope        string   `json:"scope"`
	Added        []string `json:"added"`
	Unrestricted bool     `json:"unrestricted,omitempty"`
}

// Change is what a version changes against the approved one (spec S-04).
type Change struct {
	AddedRights     []Right   `json:"added_rights"`
	WidenedRights   []Widened `json:"widened_rights"`
	NarrowedRights  []Right   `json:"narrowed_rights"`
	RemovedRights   []Right   `json:"removed_rights"`
	UnchangedRights []Right   `json:"unchanged_rights"`
	AddedActions    []string  `json:"added_actions"`
	RemovedActions  []string  `json:"removed_actions"`
	// WhoChanged: actions whose gate (who may see or run, automations
	// included) changed.
	WhoChanged   []string `json:"who_changed"`
	StepsChanged []string `json:"steps_changed"`
	AddedHooks   []string `json:"added_hooks"`
	RemovedHooks []string `json:"removed_hooks"`
	// ChangedHooks: hooks kept whose filter (where) or reentrant changed
	// (external review 2026-11, finding G).
	ChangedHooks     []string `json:"changed_hooks"`
	AddedSchedules   []string `json:"added_schedules"`
	ChangedSchedules []string `json:"changed_schedules"`
	AddedEvents      []string `json:"added_events"`
	WebhookChanged   []string `json:"webhook_changed"`
	FirstVersion     bool     `json:"first_version"`
}

// Grows reports whether the change adds or widens a right: what an
// approval over existing bindings checks again (spec S-06).
func (c Change) Grows() []Right {
	out := append([]Right{}, c.AddedRights...)
	for _, w := range c.WidenedRights {
		out = append(out, Right{Name: w.Right, Scope: w.Scope, Only: w.Added})
	}
	return out
}

// Compare lists what next changes against prev (nil: no approved version).
func Compare(prev, next *Declaration) Change {
	ch := Change{AddedRights: []Right{}, WidenedRights: []Widened{}, NarrowedRights: []Right{}, RemovedRights: []Right{},
		UnchangedRights: []Right{}, AddedActions: []string{}, RemovedActions: []string{}, WhoChanged: []string{},
		StepsChanged: []string{}, AddedHooks: []string{}, RemovedHooks: []string{}, ChangedHooks: []string{}, AddedSchedules: []string{},
		ChangedSchedules: []string{}, AddedEvents: []string{}, WebhookChanged: []string{}}
	if prev == nil {
		ch.FirstVersion = true
		prev = &Declaration{Actions: map[string]Action{}}
	}
	for _, r := range next.Rights {
		k := slices.IndexFunc(prev.Rights, func(p Right) bool { return p.Key() == r.Key() })
		if k < 0 {
			ch.AddedRights = append(ch.AddedRights, r)
			continue
		}
		p := prev.Rights[k]
		var added []string
		for _, v := range r.Only {
			if !slices.Contains(p.Only, v) {
				added = append(added, v)
			}
		}
		switch {
		case r.Equal(p):
			ch.UnchangedRights = append(ch.UnchangedRights, r)
		case len(p.Only) > 0 && len(r.Only) == 0:
			ch.WidenedRights = append(ch.WidenedRights, Widened{Right: r.Name, Scope: r.Scope, Added: []string{}, Unrestricted: true})
		case len(added) > 0:
			ch.WidenedRights = append(ch.WidenedRights, Widened{Right: r.Name, Scope: r.Scope, Added: added})
		default:
			ch.NarrowedRights = append(ch.NarrowedRights, r)
		}
	}
	for _, r := range prev.Rights {
		if !slices.ContainsFunc(next.Rights, func(n Right) bool { return n.Key() == r.Key() }) {
			ch.RemovedRights = append(ch.RemovedRights, r)
		}
	}
	for _, name := range sortedKeys(next.Actions) {
		pa, ok := prev.Actions[name]
		if !ok {
			ch.AddedActions = append(ch.AddedActions, name)
			continue
		}
		if !sameJSON(pa.Who, next.Actions[name].Who) {
			ch.WhoChanged = append(ch.WhoChanged, name)
		}
		if !sameJSON(pa.Steps, next.Actions[name].Steps) {
			ch.StepsChanged = append(ch.StepsChanged, name)
		}
	}
	for _, name := range sortedKeys(prev.Actions) {
		if _, ok := next.Actions[name]; !ok {
			ch.RemovedActions = append(ch.RemovedActions, name)
		}
	}
	for _, t := range sortedKeys(next.On) {
		p, ok := prev.On[t]
		switch {
		case !ok:
			ch.AddedHooks = append(ch.AddedHooks, t)
		case p.Reentrant != next.On[t].Reentrant || p.MaxRepeats != next.On[t].MaxRepeats || !sameJSON(p.Where, next.On[t].Where):
			ch.ChangedHooks = append(ch.ChangedHooks, t)
		}
	}
	for _, t := range sortedKeys(prev.On) {
		if _, ok := next.On[t]; !ok {
			ch.RemovedHooks = append(ch.RemovedHooks, t)
		}
	}
	for _, name := range sortedKeys(next.Every) {
		p, ok := prev.Every[name]
		switch {
		case !ok:
			ch.AddedSchedules = append(ch.AddedSchedules, name)
		case p != next.Every[name]:
			ch.ChangedSchedules = append(ch.ChangedSchedules, name)
		}
	}
	if next.Events != nil {
		for _, name := range sortedKeys(next.Events.Emits) {
			full := "script." + next.Events.Namespace + "." + name
			var p Emit
			ok := prev.Events != nil && prev.Events.Namespace == next.Events.Namespace
			if ok {
				p, ok = prev.Events.Emits[name]
			}
			if !ok {
				ch.AddedEvents = append(ch.AddedEvents, full)
			}
			if next.Events.Emits[name].Webhook && !p.Webhook {
				ch.WebhookChanged = append(ch.WebhookChanged, full)
			}
		}
	}
	return ch
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// HasWriteRight reports whether rights include one that may change the drive.
func HasWriteRight(rights []Right) bool {
	return slices.ContainsFunc(rights, func(r Right) bool { return slices.Contains(WriteRights, r.Name) })
}

// CarriesOut: the rights hold a channel that carries what a run knows to
// places other people can see (review B, High): any write right (the
// drive, events.emit, store) or actions.call (the input it passes stays on
// the called run). Read-beyond plus any of them rates high and gets
// ReadBeyondWriteTrust; core's taint (scripts_taint.go) withholds what
// flows through them at run time.
func CarriesOut(rights []Right) bool {
	return HasWriteRight(rights) || slices.ContainsFunc(rights, func(r Right) bool { return r.Name == "actions.call" })
}

// ---- the binder check (spec S-05) ----

// Need is one thing the person binding a script must be able to do on the
// bound folder for one of its rights:
//
//   - Kind "can": Value is read, upload, write, delete or share (access.Can);
//   - "tag": may write tags starting with Value (mayWriteTag); Value ""
//     means every tag rule's prefix (an unrestricted tags.write);
//   - "capability": Value public_links or upload_links;
//   - "databases": the drive's databases are on;
//   - "action": Value is an actions.call target, bound at or above the
//     folder with a run rule that admits the binder there.
type Need struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// BinderNeeds is what binding a script with this right (narrowed by only)
// asks of the binder. store asks nothing.
func BinderNeeds(right string, only []string) []Need {
	rt, ok := scriptapi.RightByName(right)
	if !ok {
		return []Need{{"unknown", right}}
	}
	var out []Need
	for _, c := range rt.Binder {
		out = append(out, Need{"can", c})
	}
	switch right {
	case "db.create":
		out = append(out, Need{"databases", "on"})
	case "tags.write":
		if len(only) == 0 {
			out = append(out, Need{"tag", ""})
		}
		for _, p := range only {
			out = append(out, Need{"tag", p})
		}
	case "links.create":
		modes := only
		if len(modes) == 0 {
			modes = rt.OnlyValues
		}
		if slices.Contains(modes, "view") || slices.Contains(modes, "download") {
			out = append(out, Need{"capability", "public_links"})
		}
		if slices.Contains(modes, "upload") {
			out = append(out, Need{"capability", "upload_links"})
		}
	case "actions.call":
		for _, t := range only {
			out = append(out, Need{"action", t})
		}
	}
	return out
}

// ---- scopes ----

// MatchGlob reports whether rel (path segments below the bound folder;
// empty for the folder itself) matches the glob of a binding:<glob> scope.
func MatchGlob(glob string, rel []string) bool {
	return matchSegs(strings.Split(glob, "/"), rel)
}

func matchSegs(g, rel []string) bool {
	for len(g) > 0 {
		if g[0] == "**" {
			for i := 0; i <= len(rel); i++ {
				if matchSegs(g[1:], rel[i:]) {
					return true
				}
			}
			return false
		}
		if len(rel) == 0 {
			return false
		}
		if ok, _ := path.Match(g[0], rel[0]); !ok {
			return false
		}
		g, rel = g[1:], rel[1:]
	}
	return len(rel) == 0
}

// CouldMatchUnder reports whether the glob matches prefix or some path
// below it (whatever the names below are): whether an item at prefix, or
// anything that is or will be in it, falls under the glob. A rename or a
// move is refused when it would make this true of a right's glob for an
// item it was false for (review A, scope stability).
func CouldMatchUnder(glob string, prefix []string) bool {
	return couldMatchUnder(strings.Split(glob, "/"), prefix)
}

func couldMatchUnder(g, prefix []string) bool {
	for len(prefix) > 0 {
		if len(g) == 0 {
			return false
		}
		if g[0] == "**" {
			for i := 0; i <= len(prefix); i++ {
				if couldMatchUnder(g[1:], prefix[i:]) {
					return true
				}
			}
			return false
		}
		if ok, _ := path.Match(g[0], prefix[0]); !ok {
			return false
		}
		g, prefix = g[1:], prefix[1:]
	}
	return true
}

// ---- who ----

// Person is what a gate is evaluated against, on the folder where they
// clicked.
type Person struct {
	ID     string
	Admin  bool
	Groups []string
	Rank   int // 1 viewer … 4 manager on that folder; 0 none
	Can    map[string]bool
}

var rankOf = map[string]int{"viewer": 1, "contributor": 2, "editor": 3, "manager": 4}

// AdmitsBoth is the gate on two folders, the one clicked (here) and the
// bound one (fourth review L). Any one part of the rule suffices; an empty
// rule admits nobody. A folder alternative (min_role, can) must hold on
// both folders; one that doesn't depend on a folder (admins, a group, a
// named person) holds once. So a person can't pass by role on one folder
// and by another alternative on the other, which is what WhoSentence says
// ("... both on the folder where they use it and on the folder it is
// attached to").
func (r Rule) AdmitsBoth(here, bound Person) bool {
	switch {
	case r.Admins && here.Admin:
		return true
	case r.MinRole != "" && here.Rank >= rankOf[r.MinRole] && (r.At == "folder" || bound.Rank >= rankOf[r.MinRole]):
		return true
	case r.Can != "" && here.Can[r.Can] && (r.At == "folder" || bound.Can[r.Can]):
		return true
	case slices.Contains(r.Principals, strings.ToLower(here.ID)):
		return true
	}
	for _, g := range r.Groups {
		if slices.Contains(here.Groups, g) {
			return true
		}
	}
	return false
}

// AdmitsAdmins reports whether a drive admin passes the rule without being
// named: by admins = true, or by a role or right on the folder (an admin
// acts as a manager everywhere). A rule of groups and people only does not
// admit admins; they still stop, revoke and inspect the script.
func (r Rule) AdmitsAdmins() bool { return r.Admins || r.MinRole != "" || r.Can != "" }

// WhoSentence says in plain words who a rule admits, for the approval
// screen: what (verb: "run" or "see") each kind of person may do.
func WhoSentence(r Rule, verb string) string {
	var parts []string
	if r.Admins {
		parts = append(parts, "drive admins")
	}
	if r.MinRole != "" {
		parts = append(parts, "people who are at least "+r.MinRole+" "+RuleReadings[r.At].Role)
	}
	if r.Can != "" {
		parts = append(parts, "people who may "+r.Can+" "+RuleReadings[r.At].Can)
	}
	if n := len(r.Groups); n == 1 {
		parts = append(parts, "members of 1 named group")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("members of %d named groups", n))
	}
	if n := len(r.Principals); n == 1 {
		parts = append(parts, "1 named person")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d named people", n))
	}
	if len(parts) == 0 {
		return "Nobody can " + verb + " this."
	}
	s := "Who can " + verb + " this: " + strings.Join(parts, ", or ") + "."
	if !r.AdmitsAdmins() {
		s += " Admins cannot " + verb + " this unless they are named."
	}
	return s
}

// RankOf is a role's rank (0 for an unknown role).
func RankOf(role string) int { return rankOf[role] }

// ---- inputs ----

// MaxInputBytes caps an action's input, as sent.
const MaxInputBytes = 64 << 10

// Input is a validated input: Values go to the script; Stored is the copy
// kept on the run (secret fields removed); Folders are the folder fields'
// ids, which the drive checks against the caller and the binding.
type Input struct {
	Values  map[string]any
	Stored  map[string]any
	Folders map[string]uuid.UUID
	// People and Tags: the people and tags fields' values, which the drive
	// checks as the caller (core, checkInputRefs); Active: the steps that
	// apply (validate.go).
	People map[string][]uuid.UUID
	Tags   map[string][]string
	Active []int
}

// ValidateInput checks an input against a form: ValidateAction of an
// action with that form (validate.go).
func ValidateInput(form []Field, raw json.RawMessage) (*Input, []Problem) {
	return ValidateAction(Action{Form: form}, raw)
}
