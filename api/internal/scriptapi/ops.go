// Package scriptapi is the one table of what a script may call
// (docs/scripts-v2-spec.md, S-02): every operation, every right, the
// limits, and the renderers built from them. Dispatch (core), the worker's
// Lua surface (scriptexec), the approval screen's sentences (scriptdecl),
// the public reference (docs/guide-scripts.md), previews and the
// non-interference harness's coverage check all derive from it, so a new
// operation is one row here and one handler in core.
//
// The package has no dependency on core, scriptexec or scriptdecl: all
// three import it.
package scriptapi

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Class is what an operation does to the drive.
type Class int

const (
	// Local runs inside the worker (log, time, std); the host never sees it.
	Local Class = iota
	// Read reads; R1: it leaves no trace.
	Read
	// Write changes the drive or the store; recorded on the run (intent
	// and outcome), counted against the run's and the chain's writes.
	Write
	// Call runs another action (drive.actions.call).
	Call
)

func (c Class) String() string {
	return [...]string{"local", "read", "write", "call"}[c]
}

// Scope is how an operation's item arguments meet the right's scope.
type Scope int

const (
	NoScope       Scope = iota // no item argument (store, time, log)
	Target                     // args[0] is an item; it must be inside the right's scope
	TargetAndDest              // args[0] and args[1] (a folder): both inside (move)
	Parent                     // args[0] is the parent folder; what is made must land in scope
	Results                    // results are cut to the right's scope (search)
)

func (s Scope) String() string {
	return [...]string{"none", "target", "target and destination", "parent", "results"}[s]
}

// Caller is the click-run rule toward the person running it.
type Caller int

const (
	// NoCaller: nothing about the person (store reads, time, log).
	NoCaller Caller = iota
	// Intersect: reads answer only what the person can read too (lifted by
	// drive.read_beyond_caller).
	Intersect
	// Could: writes act only where the person could do the same themselves
	// (lifted by drive.write_beyond_caller).
	Could
	// PersonOnly: about the person (run.caller_can, run.reveal): invalid in
	// runs without one.
	PersonOnly
)

func (c Caller) String() string {
	return [...]string{"none", "intersect", "could", "person only"}[c]
}

// Preview is what an operation does in a preview run.
type Preview int

const (
	// RunsForReal: reads are answered from the drive (and from the plan
	// for placeholders).
	RunsForReal Preview = iota
	// Planned: writes are recorded as an intention and answered with a
	// placeholder.
	Planned
	// NotInPreview: refused as invalid, "not available in a preview".
	NotInPreview
)

func (p Preview) String() string {
	return [...]string{"runs", "planned", "refused"}[p]
}

// PlanWords make the preview's sentence: "create" "folder" "folders";
// Tail follows the count ("move" "item" "items" " to the trash").
type PlanWords struct{ Verb, One, Many, Tail string }

// Op is one operation a script may call.
type Op struct {
	Name    string // "drive.nodes.move"
	Right   string // the right it needs; "" for Local ops and run.reveal
	Scope   Scope
	Class   Class
	Caller  Caller
	Preview Preview
	// Cost is the operation's units of the run's host-call budget
	// (RunBudget a run).
	Cost int
	// Qualifier, when set, gives the values of args that must be allowed
	// by the grant's only-list (tag names, link mode, operation, event
	// name, target).
	Qualifier func(args []json.RawMessage) ([]string, error)
	Plan      PlanWords // the preview's words, for Write ops
	Sig       string    // "drive.nodes.move(id, folder) -> node"
	Returns   string    // one line
	Doc       string    // one line, for the reference
	Errors    []string  // codes it may raise beyond the common ones (CommonErrors)
	Team      string    // "F0".."F3": who builds the handler
}

// Host reports whether the drive answers the operation (every class but
// Local).
func (o Op) Host() bool { return o.Class != Local }

// CommonErrors may be raised by every host operation.
var CommonErrors = []string{"forbidden", "invalid", "quota", "unavailable", "stopped"}

// ---- qualifiers ----

func argString(args []json.RawMessage, i int, what string) (string, error) {
	var s string
	if i >= len(args) || json.Unmarshal(args[i], &s) != nil || s == "" {
		return "", fmt.Errorf("%s must be text", what)
	}
	return s, nil
}

// qualifyArg: the i-th argument, a string, is the qualified value.
func qualifyArg(i int, what string) func([]json.RawMessage) ([]string, error) {
	return func(args []json.RawMessage) ([]string, error) {
		s, err := argString(args, i, what)
		if err != nil {
			return nil, err
		}
		return []string{s}, nil
	}
}

// qualifyTags: the tags of args[1], a list of tag strings.
func qualifyTags(args []json.RawMessage) ([]string, error) {
	var tags []string
	if len(args) < 2 || json.Unmarshal(args[1], &tags) != nil || len(tags) == 0 {
		return nil, fmt.Errorf("tags must be a list of tag names")
	}
	if len(tags) > 20 {
		return nil, fmt.Errorf("at most 20 tags at once")
	}
	return tags, nil
}

// qualifyLinkMode: args[1].mode.
func qualifyLinkMode(args []json.RawMessage) ([]string, error) {
	var o struct {
		Mode string `json:"mode"`
	}
	if len(args) < 2 || json.Unmarshal(args[1], &o) != nil || o.Mode == "" {
		return nil, fmt.Errorf("options must say the link's mode: view, download or upload")
	}
	return []string{o.Mode}, nil
}

// qualifyTarget: "<script>#<action>" from args[0] and args[1]. The host
// adds the caller's own source when the script names none.
func qualifyTarget(args []json.RawMessage) ([]string, error) {
	script, err := argString(args, 0, "script")
	if err != nil {
		return nil, err
	}
	action, err := argString(args, 1, "action")
	if err != nil {
		return nil, err
	}
	return []string{script + "#" + action}, nil
}

// ---- the table ----

// Ops is every operation (spec §7.3), in reference order.
var Ops = []Op{
	{Name: "drive.nodes.get", Right: "drive.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 1,
		Sig: "drive.nodes.get(id) -> node", Returns: "{id, name, kind, parent_id, path}",
		Doc: "An item inside the script's reach; a planned item's planned shape in a preview.", Errors: []string{"not_found"}, Team: "F0"},
	{Name: "drive.nodes.list", Right: "drive.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 2,
		Sig: "drive.nodes.list(id, {limit, cursor}) -> {items, next}", Returns: "a page of a folder's items (limit up to 100)",
		Doc: "A folder's items, a page at a time.", Errors: []string{"not_found"}, Team: "F0"},
	{Name: "drive.nodes.find", Right: "drive.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 1,
		Sig: `drive.nodes.find(id, "a/b/c") -> node or nil`, Returns: "the item at a relative path, or nil",
		Doc: "The item at a relative path under a folder, or nil.", Team: "F0"},
	{Name: "drive.nodes.move", Right: "drive.move", Scope: TargetAndDest, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"move", "item", "items", ""},
		Sig:  "drive.nodes.move(id, folder) -> node", Returns: "the moved item",
		Doc: "Moves an item into another folder; both must be inside the right's scope.", Errors: []string{"not_found", "conflict"}, Team: "F1"},
	{Name: "drive.nodes.rename", Right: "drive.rename", Scope: Target, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"rename", "item", "items", ""},
		Sig:  "drive.nodes.rename(id, name) -> node", Returns: "the renamed item",
		Doc: "Renames an item.", Errors: []string{"not_found", "conflict"}, Team: "F1"},
	{Name: "drive.nodes.trash", Right: "drive.trash", Scope: Target, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"move", "item", "items", " to the trash"},
		Sig:  "drive.nodes.trash(id, {if_empty}) -> {id, trashed}", Returns: "{id, trashed = true}",
		Doc: "Moves an item to the trash, from where it can be restored; nothing is ever deleted for good. A folder goes with everything in it, including what neither the person nor the script can see. With if_empty = true it goes only if it holds nothing at all (every item in it counts, whoever can see it; checked in the trash's own transaction, so nothing arrives in between), else the call fails with conflict, in the same words whatever it held.", Errors: []string{"not_found", "conflict"}, Team: "F1"},
	{Name: "drive.folders.create", Right: "drive.create", Scope: Parent, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"create", "folder", "folders", ""},
		Sig:  "drive.folders.create(parent, name) -> node", Returns: "the new folder",
		Doc: "Makes a folder; the name must be free.", Errors: []string{"not_found", "conflict"}, Team: "F0"},
	{Name: "drive.folders.ensure", Right: "drive.create", Scope: Parent, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"create", "folder", "folders", ""},
		Sig:  "drive.folders.ensure(parent, name) -> node, created", Returns: "the folder, and whether it was made",
		Doc: "The folder with this name in a parent, made if missing.", Errors: []string{"not_found", "conflict"}, Team: "F0"},
	{Name: "drive.folders.ensure_path", Right: "drive.create", Scope: Parent, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"create", "folder", "folders", ""},
		Sig:  `drive.folders.ensure_path(parent, {"a", "b"}) -> node, created`, Returns: "the last folder, and whether any was made",
		Doc: "The folders of a path given as a list of names, made where missing.", Errors: []string{"not_found", "conflict"}, Team: "F0"},
	{Name: "drive.files.text", Right: "drive.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 2,
		Sig: "drive.files.text(id, {version, max_bytes}) -> {text, truncated, pages}", Returns: "a file's extracted text (up to 256 KiB)",
		Doc: "A file's extracted text.", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.files.versions", Right: "drive.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 1,
		Sig: "drive.files.versions(id) -> {{id, number, size, sha256, created_at}…}", Returns: "a file's versions, newest first",
		Doc: "A file's versions.", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.tags.list", Right: "drive.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 1,
		Sig: "drive.tags.list(id) -> {tags}", Returns: "an item's tags",
		Doc: "An item's tags.", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.tags.add", Right: "tags.write", Scope: Target, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Qualifier: qualifyTags, Plan: PlanWords{"tag", "item", "items", ""},
		Sig: "drive.tags.add(ids, tags) -> {changed}", Returns: "how many items changed",
		Doc: "Adds tags to up to 100 items; a new tag that looks like one in use is refused.", Errors: []string{"not_found", "conflict"}, Team: "F1"},
	{Name: "drive.tags.remove", Right: "tags.write", Scope: Target, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Qualifier: qualifyTags, Plan: PlanWords{"remove tags from", "item", "items", ""},
		Sig: "drive.tags.remove(ids, tags) -> {changed}", Returns: "how many items changed",
		Doc: "Removes tags from up to 100 items.", Errors: []string{"not_found", "conflict"}, Team: "F1"},
	{Name: "drive.tags.suggest", Right: "drive.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 3,
		Sig: "drive.tags.suggest(id) -> {{tag, support, of}…}", Returns: "tags the drive suggests for an item",
		Doc: "Tag suggestions for an item, as the person running it would get them.", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.links.create", Right: "links.create", Scope: Target, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Qualifier: qualifyLinkMode, Plan: PlanWords{"create", "share link", "share links", ""},
		Sig: "drive.links.create(id, {mode, expires_at, max_uses, message}) -> {id, mode, expires_at}", Returns: "the new link, by id: never its address (run.reveal(id) shows that to the person who ran the action)",
		Doc: "Makes a share link (view, download or upload; never with a password) to an item.", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.links.list", Right: "links.create", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 1,
		Sig: "drive.links.list(id) -> {links = {{id, mode, expires_at, max_uses, uses, created_at, revoked}…}}", Returns: "the links this script made to an item (ids, never addresses)",
		Doc: "The share links this script made to an item.", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.links.revoke", Right: "links.create", Scope: Target, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"revoke", "share link", "share links", ""},
		Sig:  "drive.links.revoke(link_id) -> {revoked}", Returns: "{revoked = true}",
		Doc: "Revokes a share link this script made.", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.db.describe", Right: "db.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 1,
		Sig: "drive.db.describe(id) -> {tables, operations, statements, version}", Returns: "a database's tables, operations and head version",
		Doc: "A database's tables, registered statements and operations, and head version.", Errors: []string{"not_found"}, Team: "F0"},
	{Name: "drive.db.query", Right: "db.read", Scope: Target, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 5,
		Sig: "drive.db.query(id, sql, params) -> {columns, rows, truncated}", Returns: "the rows of one read-only query",
		Doc: "Runs one read-only query on a database (up to 1000 rows; blobs come back as their size).", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.db.run", Right: "db.run", Scope: Target, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Qualifier: qualifyArg(1, "the operation"), Plan: PlanWords{"change", "database", "databases", ""},
		Sig: `drive.db.run(id, "operation" or "statement:name", params) -> {version_id, seq, replayed}`, Returns: "the commit",
		Doc: "Runs one registered operation or statement the right names, as one commit.", Errors: []string{"not_found", "conflict"}, Team: "F0"},
	{Name: "drive.db.create", Right: "db.create", Scope: Parent, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"create", "database", "databases", ""},
		Sig:  "drive.db.create(parent, name, {schema_sql, operations, statements}) -> node", Returns: "the new database",
		Doc: "Makes a database, with its operations, in one step.", Errors: []string{"not_found", "conflict"}, Team: "F1"},
	{Name: "drive.search", Right: "search", Scope: Results, Class: Read, Caller: Intersect, Preview: RunsForReal, Cost: 5,
		Sig: "drive.search(q, {folder, types, tags, limit}) -> {items}", Returns: "up to 50 matching items",
		Doc: "Searches, finding only what the person running it could find.", Errors: []string{"not_found"}, Team: "F1"},
	{Name: "drive.events.emit", Right: "events.emit", Scope: Target, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Qualifier: qualifyArg(0, "the event name"), Plan: PlanWords{"announce", "event", "events", ""},
		Sig: "drive.events.emit(name, node, data) -> {id}", Returns: "the event's id",
		Doc: "Announces one of the script's declared events on an item.", Errors: []string{"not_found"}, Team: "F2"},
	{Name: "drive.actions.call", Right: "actions.call", Scope: Target, Class: Call, Caller: NoCaller, Preview: RunsForReal, Cost: 10,
		Qualifier: qualifyTarget,
		Sig:       "drive.actions.call(script, action, input, {folder}) -> {result, run, withheld}", Returns: "the other action's result",
		Doc: "Runs another bound script's action, which acts under its own rights.", Errors: []string{"not_found", "chain_limit", "script_failed"}, Team: "F3"},
	{Name: "drive.store.get", Right: "store", Scope: NoScope, Class: Read, Caller: NoCaller, Preview: RunsForReal, Cost: 1,
		Sig: "drive.store.get(key) -> value or nil", Returns: "a value remembered by an earlier run",
		Doc: "A value remembered between runs of this binding.", Team: "F1"},
	{Name: "drive.store.set", Right: "store", Scope: NoScope, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"remember", "value", "values", ""},
		Sig:  "drive.store.set(key, value) -> true", Returns: "true",
		Doc: "Remembers a value for later runs (256 KiB per binding).", Team: "F1"},
	{Name: "drive.store.delete", Right: "store", Scope: NoScope, Class: Write, Caller: Could, Preview: Planned, Cost: 1,
		Plan: PlanWords{"forget", "value", "values", ""},
		Sig:  "drive.store.delete(key) -> existed", Returns: "whether the key existed",
		Doc: "Forgets a remembered value.", Team: "F1"},
	{Name: "drive.store.list", Right: "store", Scope: NoScope, Class: Read, Caller: NoCaller, Preview: RunsForReal, Cost: 1,
		Sig: "drive.store.list({prefix}) -> {{key, size, updated_at}…}", Returns: "the remembered keys",
		Doc: "The keys remembered for this binding.", Team: "F1"},
	{Name: "run.reveal", Scope: Target, Class: Read, Caller: PersonOnly, Preview: RunsForReal, Cost: 1,
		Sig: "run.reveal(id) -> true", Returns: "true",
		Doc: "Shows the person running it something this run made, when the run ends, if they can open it.", Team: "F0"},
	{Name: "run.caller_can", Right: "drive.read", Scope: Target, Class: Read, Caller: PersonOnly, Preview: RunsForReal, Cost: 1,
		Sig: `run.caller_can(id, "read" | "upload" | "write" | "manage") -> bool`, Returns: "true or false",
		Doc: "Whether the person running it may do that to an item.", Team: "F0"},
	{Name: "log.info", Class: Local, Sig: "log.info(message, fields)", Doc: "Adds a line to the run's log (admins read it).", Team: "F0"},
	{Name: "log.warn", Class: Local, Sig: "log.warn(message, fields)", Doc: "A warning line in the run's log.", Team: "F0"},
	{Name: "log.error", Class: Local, Sig: "log.error(message, fields)", Doc: "An error line in the run's log.", Team: "F0"},
	{Name: "print", Class: Local, Sig: "print(…)", Doc: "log.info of its arguments.", Team: "F0"},
	{Name: "run.refuse", Class: Local, Sig: "run.refuse(name)",
		Doc: "Ends the run with one of the action's declared refusals (refusals = { name = { field, message } }): " +
			"the person who ran it is told its words, as approved, even when the run's result is withheld, unless the script reads beyond them.",
		Errors: []string{"script_failed"}, Team: "F0"},
	{Name: "std.fail", Class: Local, Sig: "std.fail(code, message, fields)", Doc: "Ends the run on purpose, with a message for the person running it.", Team: "F0"},
	{Name: "time.now", Class: Local, Sig: "time.now() -> time", Returns: "the run's start, RFC 3339 in UTC",
		Doc: "The time the run started: the same value for the whole run.", Team: "F0"},
	{Name: "time.add", Class: Local, Sig: "time.add(t, {days, hours, minutes, seconds}) -> time", Returns: "a time",
		Doc: "A time moved by an amount.", Errors: []string{"invalid"}, Team: "F0"},
	{Name: "time.format", Class: Local, Sig: "time.format(t, layout, tz) -> text", Returns: "text",
		Doc: "A time as text (%Y %m %d %H %M %S %a %b %j %%), in a time zone.", Errors: []string{"invalid"}, Team: "F0"},
	{Name: "time.parse", Class: Local, Sig: "time.parse(text) -> time", Returns: "a time",
		Doc: "Reads an RFC 3339 time.", Errors: []string{"invalid"}, Team: "F0"},
}

var byName = func() map[string]int {
	m := map[string]int{}
	for i, o := range Ops {
		m[o.Name] = i
	}
	return m
}()

// Find is the operation with this name.
func Find(name string) (Op, bool) {
	i, ok := byName[name]
	if !ok {
		return Op{}, false
	}
	return Ops[i], true
}

// HostOps are the operations the drive answers (every class but Local).
func HostOps() []Op {
	var out []Op
	for _, o := range Ops {
		if o.Host() {
			out = append(out, o)
		}
	}
	return out
}

// PlanSentence is the preview's sentence for counts of planned items by
// operation: "This will create 6 folders and a database." Operations with
// the same verb (and tail) and noun are counted together, in table order;
// one of a thing takes its article (coordinator S4: "a folder", "an
// item").
func PlanSentence(counts map[string]int) string {
	type noun struct {
		one, many string
		n         int
	}
	type phrase struct {
		verb, tail string
		nouns      []*noun
	}
	var phrases []*phrase
	for _, o := range Ops {
		n := counts[o.Name]
		if n <= 0 || o.Plan.Verb == "" {
			continue
		}
		var ph *phrase
		for _, x := range phrases {
			if x.verb == o.Plan.Verb && x.tail == o.Plan.Tail {
				ph = x
			}
		}
		if ph == nil {
			ph = &phrase{verb: o.Plan.Verb, tail: o.Plan.Tail}
			phrases = append(phrases, ph)
		}
		var found *noun
		for _, x := range ph.nouns {
			if x.one == o.Plan.One {
				found = x
			}
		}
		if found == nil {
			found = &noun{one: o.Plan.One, many: o.Plan.Many}
			ph.nouns = append(ph.nouns, found)
		}
		found.n += n
	}
	if len(phrases) == 0 {
		return "This will change nothing."
	}
	var out []string
	for _, ph := range phrases {
		var parts []string
		for _, x := range ph.nouns {
			parts = append(parts, Count(x.n, x.one, x.many))
		}
		out = append(out, ph.verb+" "+andList(parts)+ph.tail)
	}
	return "This will " + andList(out) + "."
}

// Count is n of a thing in words: "a folder", "an item", "6 folders".
func Count(n int, one, many string) string {
	if n == 1 {
		return Article(one) + " " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Article is "a" or "an" for the word that follows it.
func Article(word string) string {
	if word != "" && strings.ContainsRune("aeiouAEIOU", rune(word[0])) {
		return "an"
	}
	return "a"
}

// AndList joins "a", "b" and "c" as "a, b and c".
func AndList(parts []string) string { return andList(parts) }

// Quoted is names quoted and listed: "“a”", "“a” and “b”".
func Quoted(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "“" + n + "”"
	}
	return andList(q)
}

// andList joins "a", "b" and "c" as "a, b and c".
func andList(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
