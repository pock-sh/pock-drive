package scriptdecl

import (
	"encoding/json"
	"strings"
	"testing"
)

func triggerDecl(extra string) []byte {
	return []byte(`{"api":1,"title":"T","actions":{},` + extra + `}`)
}

func TestParseHooks(t *testing.T) {
	d, err := Parse(triggerDecl(`"on":{
		"file.created":{"where":{"under":"*/Inbox/*","via_link":true,"extension":["pdf","dwg","pdf"],"kind":"file","tag":"doc.kind:*"},"run":{"$fn":true}},
		"database.committed":{"where":{"operations":["seed_project"]},"run":{"$fn":true}},
		"script.other.done":{"run":{"$fn":true}},
		"node.moved":{"where":{},"reentrant":true,"run":{"$fn":true}}},
		"events":{"namespace":"project","emits":{"files_requested":{"about":"Someone asked for files"},"loud":{"webhook":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	w := d.On["file.created"].Where
	if w == nil || w.Under != "*/Inbox/*" || *w.ViaLink != true || len(w.Extension) != 2 || w.Kind != "file" || w.Tag != "doc.kind:*" {
		t.Fatalf("where: %+v", w)
	}
	if d.On["node.moved"].Where != nil || !d.On["node.moved"].Reentrant || d.On["script.other.done"].Reentrant {
		t.Fatalf("on: %+v", d.On)
	}
	if d.Events.Namespace != "project" || !d.Events.Emits["loud"].Webhook || d.Events.Emits["files_requested"].Webhook {
		t.Fatalf("events: %+v", d.Events)
	}
	// The stored form (normalised JSON, with run functions marked) parses to
	// the same declaration.
	b, _ := json.Marshal(d)
	var top map[string]any
	_ = json.Unmarshal(b, &top)
	for _, k := range []string{"on", "every"} {
		if m, ok := top[k].(map[string]any); ok {
			for _, e := range m {
				e.(map[string]any)["run"] = map[string]bool{"$fn": true}
			}
		}
	}
	top["rights"] = []any{}
	b, _ = json.Marshal(top)
	again, err := Parse(b)
	if err != nil {
		t.Fatalf("stored form: %v", err)
	}
	b1, _ := json.Marshal(d.On)
	b2, _ := json.Marshal(again.On)
	if string(b1) != string(b2) {
		t.Fatalf("round trip:\n%s\n%s", b1, b2)
	}

	for _, c := range []struct{ extra, want string }{
		{`"on":{"tags.changed":{"run":{"$fn":true}}}`, "unknown event type"},
		{`"on":{"link.upload_session.finished":{"run":{"$fn":true}}}`, "unknown event type"},
		{`"on":{"script.run_started":{"run":{"$fn":true}}}`, "unknown event type"},
		{`"on":{"file.created":{}}`, "must be the function the hook runs"},
		{`"on":{"file.created":{"run":{"$fn":true},"when":1}}`, "unknown field"},
		{`"on":{"file.created":{"run":{"$fn":true},"where":{"names":["x"]}}}`, "already names the event"},
		{`"on":{"file.created":{"run":{"$fn":true},"where":{"under":"/abs"}}}`, "a path under the bound folder"},
		{`"on":{"file.created":{"run":{"$fn":true},"where":{"kind":"shortcut"}}}`, "folder, file or database"},
		{`"on":{"file.created":{"run":{"$fn":true},"where":{"extension":[".PDF"]}}}`, "without the dot"},
		{`"on":{"file.created":{"run":{"$fn":true},"where":{"extension":{}}}}`, "lists 1 to"},
		{`"on":{"file.created":{"run":{"$fn":true},"where":{"tag":"Doc Kind"}}}`, "name, name:value or name:*"},
		{`"on":{"file.updated":{"run":{"$fn":true},"where":{"via_link":true}}}`, "upload link"},
		{`"on":{"file.created":{"run":{"$fn":true},"where":{"operations":["a"]}}}`, "filter by operation"},
		{`"on":{"database.committed":{"run":{"$fn":true},"where":{"operations":["drop table"]}}}`, "not an operation name"},
		{`"on":{"file.created":{"run":{"$fn":true},"reentrant":"yes"}}`, "true or false"},
		// A hook on the script's own namespace must say it means to.
		{`"on":{"script.project.files_requested":{"run":{"$fn":true}}},"events":{"namespace":"project","emits":{"files_requested":{}}}`, "reentrant = true"},
		{`"on":3`, "a table of hooks"},
	} {
		if _, err := Parse(triggerDecl(c.extra)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.extra, err, c.want)
		}
	}
	many := map[string]any{}
	for _, typ := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q", "r", "s", "t", "u"} {
		many["script.ns."+typ] = map[string]any{"run": map[string]bool{"$fn": true}}
	}
	b, _ = json.Marshal(many)
	if _, err := Parse(triggerDecl(`"on":` + string(b))); err == nil || !strings.Contains(err.Error(), "more than 20 hooks") {
		t.Errorf("21 hooks: %v", err)
	}
	// Own namespace with reentrant is fine.
	if _, err := Parse(triggerDecl(`"on":{"script.project.files_requested":{"reentrant":true,"run":{"$fn":true}}},"events":{"namespace":"project","emits":{"files_requested":{}}}`)); err != nil {
		t.Error(err)
	}
}

func TestParseSchedulesAndEvents(t *testing.T) {
	d, err := Parse(triggerDecl(`"every":{"weekly_count":{"cron":"0 8 * * mon","tz":"Australia/Sydney","run":{"$fn":true}},"hourly":{"cron":"@hourly","run":{"$fn":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if d.Every["weekly_count"].TZ != "Australia/Sydney" || d.Every["hourly"].TZ != "UTC" || d.Every["hourly"].Cron != "@hourly" {
		t.Fatalf("%+v", d.Every)
	}
	for _, c := range []struct{ extra, want string }{
		{`"every":{"x":{"cron":"*/4 * * * *","run":{"$fn":true}}}`, "more often than every 5 minutes"},
		{`"every":{"x":{"cron":"0 8 * * mon","tz":"Local","run":{"$fn":true}}}`, "IANA zone"},
		{`"every":{"x":{"cron":"0 8 * * mon","tz":"Nowhere/Town","run":{"$fn":true}}}`, "IANA zone"},
		{`"every":{"x":{"cron":"0 25 * * *","run":{"$fn":true}}}`, "outside 0-23"},
		{`"every":{"x":{"run":{"$fn":true}}}`, "cron: is required"},
		{`"every":{"Bad":{"cron":"@daily","run":{"$fn":true}}}`, "a schedule's name"},
		{`"every":{"x":{"cron":"@daily"}}`, "must be the function the schedule runs"},
		{`"events":{"namespace":"Project","emits":{"a":{}}}`, "a namespace is"},
		{`"events":{"namespace":"p","emits":{}}`, "1 to 20 events"},
		{`"events":{"namespace":"p","emits":{"Bad":{}}}`, "an event's name"},
		{`"events":{"namespace":"p","emits":{"a":{"webhook":"yes"}}}`, "true or false"},
		{`"events":{"namespace":"p","emits":{"a":{"secret":1}}}`, "unknown field"},
	} {
		if _, err := Parse(triggerDecl(c.extra)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.extra, err, c.want)
		}
	}
	// An events.emit right names only declared events.
	if _, err := Parse([]byte(`{"api":1,"title":"T","actions":{},"rights":[["events.emit","binding",["done"]]],"events":{"namespace":"p","emits":{"done":{}}}}`)); err != nil {
		t.Error(err)
	}
	// The approval screen: automation is said plainly and rated at least
	// medium; with move, trash or a beyond right, high.
	d, _ = Parse(triggerDecl(`"every":{"x":{"cron":"@daily","run":{"$fn":true}}}`))
	if r := RiskOf(d); r.Level != "medium" || !strings.Contains(Trust(d), "without anyone clicking") || !strings.Contains(Trust(d), "its own") {
		t.Errorf("automation: %+v %s", r, Trust(d))
	}
	for _, right := range []string{"drive.move", "drive.trash", "drive.read_beyond_caller", "drive.write_beyond_caller"} {
		d, err := Parse([]byte(`{"api":1,"title":"T","actions":{},"rights":[["` + right + `","binding"]],"on":{"file.created":{"run":{"$fn":true}}}}`))
		if err != nil {
			t.Fatal(err)
		}
		if r := RiskOf(d); r.Level != "high" {
			t.Errorf("%s with a hook: %+v", right, r)
		}
	}
}
