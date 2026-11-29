package scriptdecl

// Hooks, schedules and the script's own events (docs/scripts-v2-spec.md
// S-09 to S-14, §7.4; workstream F2).
//
//	on = { ["file.created"] = { where = { under = "*/Inbox/*", via_link = true }, reentrant = false, run = … } }
//	every = { weekly = { cron = "0 8 * * mon", tz = "Australia/Sydney", run = … } }
//	events = { namespace = "project", emits = { files_requested = { webhook = false, about = "…" } } }
//
// A declaration is read here both as written (from the worker) and as
// stored (the normalised JSON, declJSON): both have the same shape.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Limits of the automation parts of a declaration (spec §7.4, §7.5).
const (
	MaxHooks         = 20
	MaxSchedules     = 10
	MaxEmits         = 20
	maxExtensions    = 20
	maxWhereOps      = 20
	maxAboutLength   = 200
	maxCronLength    = 100
	maxTagFilterSize = 100
)

// HookEventTypes are the built-in event types a hook may subscribe to
// (spec S-09): the types the drive really writes. Custom ones are
// script.<namespace>.<name>.
var HookEventTypes = []string{"file.created", "file.updated", "node.moved", "node.trashed", "node.renamed",
	"node.tagged", "node.untagged", "database.committed", "link.used", "folder.created"}

var (
	// NamespaceRE and EventNameRE: a script's own event type is
	// script.<namespace>.<name> (spec S-14).
	NamespaceRE    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,29}$`)
	EventNameRE    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	customTypeRE   = regexp.MustCompile(`^script\.([a-z][a-z0-9_]{0,29})\.([a-z][a-z0-9_]{0,39})$`)
	scheduleNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	extensionRE    = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	tagFilterRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*(:(\*|[^\s:][^\s]*))?$`)
)

// CustomEventType splits script.<namespace>.<name>; ok is false for any
// other type.
func CustomEventType(t string) (namespace, name string, ok bool) {
	m := customTypeRE.FindStringSubmatch(t)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// IsHookEventType: a type an on entry may name.
func IsHookEventType(t string) bool {
	_, _, custom := CustomEventType(t)
	return custom || slices.Contains(HookEventTypes, t)
}

// parseTriggers reads the declaration's on and every tables (m is the
// declaration's top level) into d.On and d.Every.
func parseTriggers(c *checker, m map[string]json.RawMessage, d *Declaration) {
	if raw := m["on"]; raw != nil && string(raw) != "{}" {
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
			c.bad("on", "must be a table of hooks by event type, like on = { [\"file.created\"] = { run = function(ctx) … end } }")
		} else {
			if len(entries) > MaxHooks {
				c.bad("on", "has more than %d hooks", MaxHooks)
			}
			d.On = map[string]Hook{}
			for _, typ := range sortedRawKeys(entries) {
				f := "on." + typ
				if !IsHookEventType(typ) {
					c.bad(f, "unknown event type (a hook takes one of %s, or script.<namespace>.<name>)", strings.Join(HookEventTypes, ", "))
					continue
				}
				if h, ok := c.hook(f, typ, entries[typ]); ok {
					d.On[typ] = h
				}
			}
		}
	}
	if raw := m["every"]; raw != nil && string(raw) != "{}" {
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
			c.bad("every", "must be a table of schedules by name, like every = { daily = { cron = \"0 8 * * *\", run = function(ctx) … end } }")
			return
		}
		if len(entries) > MaxSchedules {
			c.bad("every", "has more than %d schedules", MaxSchedules)
		}
		d.Every = map[string]Schedule{}
		for _, name := range sortedRawKeys(entries) {
			f := "every." + name
			if !scheduleNameRE.MatchString(name) {
				c.bad(f, "a schedule's name is a letter, then up to 39 of a-z, 0-9 and _")
				continue
			}
			if s, ok := c.schedule(f, entries[name]); ok {
				d.Every[name] = s
			}
		}
	}
}

func sortedRawKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c *checker) hook(f, typ string, raw json.RawMessage) (Hook, bool) {
	m := c.obj(f, raw, []string{"where", "reentrant", "max_repeats", "run"}, nil)
	if m == nil {
		return Hook{}, false
	}
	var h Hook
	if string(m["run"]) != `{"$fn":true}` {
		c.bad(f+".run", "must be the function the hook runs")
	}
	h.Reentrant = c.boolean(f+".reentrant", m["reentrant"])
	if raw := m["max_repeats"]; raw != nil {
		var n float64
		switch {
		case !h.Reentrant:
			c.bad(f+".max_repeats", "needs reentrant = true (a hook that is not reentrant never comes back in its own chain)")
		case json.Unmarshal(raw, &n) != nil || n != float64(int(n)) || n < 1 || n > 3:
			c.bad(f+".max_repeats", "must be a whole number from 1 to 3")
		default:
			h.MaxRepeats = int(n)
		}
	}
	if w := m["where"]; w != nil && string(w) != "{}" {
		h.Where = c.where(f+".where", typ, w)
	}
	return h, true
}

// where compiles a hook's filter (spec S-12). No SQL is ever built from
// it: the dispatcher evaluates it in Go.
func (c *checker) where(f, typ string, raw json.RawMessage) *Where {
	m := c.obj(f, raw, []string{"under", "kind", "extension", "tag", "via_link", "operations"},
		map[string]string{"names": "the event type (the key of on) already names the event"})
	if m == nil {
		return nil
	}
	w := &Where{}
	if m["under"] != nil {
		w.Under = c.str(f+".under", m["under"], true, maxGlobLength)
		if w.Under != "" {
			if err := ValidScope("binding:" + w.Under); err != nil {
				c.bad(f+".under", "a path under the bound folder, like */Inbox/* (%v)", err)
			}
		}
	}
	if m["kind"] != nil {
		w.Kind = c.str(f+".kind", m["kind"], true, 20)
		if w.Kind != "" && !slices.Contains([]string{"folder", "file", "database"}, w.Kind) {
			c.bad(f+".kind", "must be folder, file or database")
		}
	}
	if m["extension"] != nil {
		exts := c.list(f+".extension", m["extension"], maxExtensions)
		if len(exts) == 0 {
			c.bad(f+".extension", "lists 1 to %d extensions, like { \"pdf\", \"dwg\" }", maxExtensions)
		}
		for i, e := range exts {
			s := c.str(fmt.Sprintf("%s.extension[%d]", f, i+1), e, true, 16)
			if s != "" && !extensionRE.MatchString(s) {
				c.bad(fmt.Sprintf("%s.extension[%d]", f, i+1), "an extension is lower case, without the dot (pdf, not .PDF)")
				continue
			}
			if s != "" && !slices.Contains(w.Extension, s) {
				w.Extension = append(w.Extension, s)
			}
		}
	}
	if m["tag"] != nil {
		w.Tag = c.str(f+".tag", m["tag"], true, maxTagFilterSize)
		if w.Tag != "" && !tagFilterRE.MatchString(w.Tag) {
			c.bad(f+".tag", "a tag filter is name, name:value or name:*")
		}
	}
	if m["via_link"] != nil {
		if typ != "file.created" {
			c.bad(f+".via_link", "only a file.created hook can ask whether the file came through an upload link")
		}
		v := c.boolean(f+".via_link", m["via_link"])
		w.ViaLink = &v
	}
	if m["operations"] != nil {
		if typ != "database.committed" {
			c.bad(f+".operations", "only a database.committed hook can filter by operation")
		}
		ops := c.list(f+".operations", m["operations"], maxWhereOps)
		if len(ops) == 0 {
			c.bad(f+".operations", "lists 1 to %d operation names", maxWhereOps)
		}
		for i, o := range ops {
			s := c.str(fmt.Sprintf("%s.operations[%d]", f, i+1), o, true, 64)
			if s != "" && !opRE.MatchString(s) {
				c.bad(fmt.Sprintf("%s.operations[%d]", f, i+1), "%q is not an operation name", s)
				continue
			}
			if s != "" && !slices.Contains(w.Operations, s) {
				w.Operations = append(w.Operations, s)
			}
		}
	}
	if w.Under == "" && w.Kind == "" && w.Tag == "" && w.ViaLink == nil && w.Extension == nil && w.Operations == nil {
		return nil
	}
	return w
}

func (c *checker) schedule(f string, raw json.RawMessage) (Schedule, bool) {
	m := c.obj(f, raw, []string{"cron", "tz", "run"}, nil)
	if m == nil {
		return Schedule{}, false
	}
	if string(m["run"]) != `{"$fn":true}` {
		c.bad(f+".run", "must be the function the schedule runs")
	}
	s := Schedule{Cron: c.str(f+".cron", m["cron"], true, maxCronLength), TZ: c.str(f+".tz", m["tz"], false, 64)}
	if s.TZ == "" {
		s.TZ = "UTC"
	}
	loc, err := LoadZone(s.TZ)
	if err != nil {
		c.bad(f+".tz", "%v", err)
		return s, false
	}
	if s.Cron == "" {
		return s, false
	}
	cr, err := ParseCron(s.Cron)
	if err != nil {
		c.bad(f+".cron", "%v", err)
		return s, false
	}
	if MinInterval(cr, loc) < MinScheduleInterval {
		c.bad(f+".cron", "fires more often than every %d minutes", int(MinScheduleInterval.Minutes()))
		return s, false
	}
	return s, true
}

// parseEvents reads the declaration's events table into d.Events.
func parseEvents(c *checker, raw json.RawMessage, d *Declaration) {
	if raw == nil {
		return
	}
	m := c.obj("events", raw, []string{"namespace", "emits"}, nil)
	if m == nil {
		return
	}
	e := &Events{Namespace: c.str("events.namespace", m["namespace"], true, 30), Emits: map[string]Emit{}}
	if e.Namespace != "" && !NamespaceRE.MatchString(e.Namespace) {
		c.bad("events.namespace", "a namespace is a letter, then up to 29 of a-z, 0-9 and _")
	}
	var emits map[string]json.RawMessage
	if err := json.Unmarshal(m["emits"], &emits); err != nil || len(emits) == 0 {
		c.bad("events.emits", "is a table of 1 to %d events by name, like emits = { files_requested = { about = \"…\" } }", MaxEmits)
	}
	if len(emits) > MaxEmits {
		c.bad("events.emits", "has more than %d events", MaxEmits)
	}
	for _, name := range sortedRawKeys(emits) {
		f := "events.emits." + name
		if !EventNameRE.MatchString(name) {
			c.bad(f, "an event's name is a letter, then up to 39 of a-z, 0-9 and _")
			continue
		}
		em := c.obj(f, emits[name], []string{"webhook", "about"}, nil)
		if em == nil {
			continue
		}
		e.Emits[name] = Emit{Webhook: c.boolean(f+".webhook", em["webhook"]), About: c.str(f+".about", em["about"], false, maxAboutLength)}
	}
	d.Events = e
	// A hook on the script's own namespace reacts to what scripts of its
	// repository announce, itself included: it must say it means to
	// (spec §7.4, S-15's self-reaction rule).
	for typ, h := range d.On {
		if ns, _, ok := CustomEventType(typ); ok && ns == e.Namespace && !h.Reentrant {
			c.bad("on."+typ, "a hook on this script's own namespace must say reentrant = true")
		}
	}
}
