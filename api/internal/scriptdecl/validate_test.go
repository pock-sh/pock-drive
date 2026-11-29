package scriptdecl

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestWhenVectors runs every case of the vectors the web app's when.ts
// runs (testdata/when_vectors.json, a copy of web/src/scripts/
// when_vectors.json): the server and the browser must agree on which steps
// of a wizard apply.
func TestWhenVectors(t *testing.T) {
	b, err := os.ReadFile("testdata/when_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name  string `json:"name"`
			Steps []struct {
				Fields []string        `json:"fields"`
				When   json.RawMessage `json:"when"`
			} `json:"steps"`
			Values map[string]any `json:"values"`
			Active []int          `json:"active"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) < 10 {
		t.Fatalf("only %d vectors", len(file.Cases))
	}
	for _, c := range file.Cases {
		var steps []Step
		for _, s := range c.Steps {
			st := Step{}
			for _, n := range s.Fields {
				st.Fields = append(st.Fields, Field{Name: n, Type: "text"})
			}
			if len(s.When) > 0 && string(s.When) != "null" {
				var w map[string]any
				if err := json.Unmarshal(s.When, &w); err != nil {
					t.Fatalf("%s: %v", c.Name, err)
				}
				st.When = &When{Field: w["field"].(string)}
				text := func(v any) string {
					s, ok := whenText(v)
					if !ok {
						t.Fatalf("%s: a when value %v", c.Name, v)
					}
					return s
				}
				if v, ok := w["is"]; ok {
					s := text(v)
					st.When.Is = &s
				}
				if v, ok := w["is_not"]; ok {
					s := text(v)
					st.When.IsNot = &s
				}
				if v, ok := w["any_of"].([]any); ok {
					for _, x := range v {
						st.When.AnyOf = append(st.When.AnyOf, text(x))
					}
				}
				if v, ok := w["checked"].(bool); ok {
					st.When.Checked = &v
				}
			}
			steps = append(steps, st)
		}
		if got := ActiveSteps(steps, c.Values); !slices.Equal(got, c.Active) {
			t.Errorf("%s: active %v, want %v", c.Name, got, c.Active)
		}
	}
}

const wizardDecl = `{"api":1,"title":"T","actions":{"go":{"label":"Go","run":{"$fn":true},"steps":[
 {"title":"The project","fields":[
   {"name":"name","type":"text","label":"Name","required":true,"max_length":20,"pattern":"[A-Za-z ]+"},
   {"name":"kind","type":"select","label":"Kind","options":[{"value":"tower","label":"A tower"},"house"],"default":"house"},
   {"name":"seed","type":"checkbox","label":"Seed"}]},
 {"title":"Tower","when":{"field":"kind","is":"tower"},"fields":[
   {"name":"floors","type":"number","label":"Floors","required":true,"integer":true,"min":1,"max":200}]},
 {"title":"Lift","when":{"field":"floors","any_of":[40,"80"]},"fields":[
   {"name":"lift","type":"text","label":"Lift"}]},
 {"title":"Seed","when":{"field":"seed","checked":true},"fields":[
   {"name":"template","type":"textarea","label":"Template","max_length":50}]},
 {"title":"Details","fields":[
   {"name":"team","type":"people","label":"Team","max":2},
   {"name":"where","type":"folder","label":"Where","under":"*/Models"},
   {"name":"site","type":"address","label":"Site","countries":["AU","NZ"],"required_parts":["region","postcode"]},
   {"name":"due","type":"date","label":"Due","min":"today","max":"today+30"},
   {"name":"labels","type":"tags","label":"Labels","prefix":"doc.kind","max":3},
   {"name":"code","type":"text","label":"Code","secret":true}]}]}}}`

func wizard(t *testing.T) Action {
	t.Helper()
	d, err := Parse([]byte(wizardDecl))
	if err != nil {
		t.Fatal(err)
	}
	return d.Actions["go"]
}

func TestWizardDeclaration(t *testing.T) {
	a := wizard(t)
	if len(a.Steps) != 5 || len(a.Fields()) != 12 || a.Steps[1].When == nil || *a.Steps[1].When.Is != "tower" {
		t.Fatalf("%+v", a.Steps)
	}
	if got := a.Steps[2].When.AnyOf; !slices.Equal(got, []string{"40", "80"}) {
		t.Fatalf("any_of %v", got)
	}
	if o := a.Steps[0].Fields[1].Options; len(o) != 2 || o[0] != (Option{"tower", "A tower"}) || o[1] != (Option{"house", "house"}) {
		t.Fatalf("options %+v", o)
	}
	// The wire shape the web app reads (spec §7.2).
	b, _ := json.Marshal(a)
	for _, want := range []string{`"options":[{"value":"tower","label":"A tower"}`, `"min":"today","max":"today+30"`, `"type":"people","label":"Team","max":2`,
		`"when":{"field":"kind","is":"tower"}`, `"under":"*/Models"`, `"countries":["AU","NZ"]`, `"min":1,"max":200`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("wire shape lacks %s: %s", want, b)
		}
	}
	step := func(fields, when string) string {
		w := ""
		if when != "" {
			w = `,"when":` + when
		}
		return `{"title":"S","fields":[` + fields + `]` + w + `}`
	}
	sel := `{"name":"kind","type":"select","label":"K","options":["a","b"]}`
	box := `{"name":"box","type":"checkbox","label":"B"}`
	txt := `{"name":"t","type":"text","label":"T"}`
	bad := map[string]string{
		`"form":[` + txt + `],"steps":[` + step(sel, "") + `]`: "a form or steps, not both",
		`"steps":[]`:                     "lists 1 to 10 steps",
		`"steps":[` + step("", "") + `]`: "lists 1 to 20 fields",
		`"steps":[` + step(sel, `{"field":"kind","is":"a"}`) + `]`:                                             "not a field of an earlier step",
		`"steps":[` + step(sel, "") + `,` + step(txt, `{"field":"kind","is":"c"}`) + `]`:                       `"c" is not one of kind's options`,
		`"steps":[` + step(txt, "") + `,` + step(sel, `{"field":"t","is":"x"}`) + `]`:                          "only on a select, number or checkbox",
		`"steps":[` + step(box, "") + `,` + step(sel, `{"field":"box","is":"x"}`) + `]`:                        "checked = true or checked = false",
		`"steps":[` + step(sel, "") + `,` + step(txt, `{"field":"kind","is":"a","is_not":"b"}`) + `]`:          "one of is, is_not, any_of or checked",
		`"steps":[` + step(sel, "") + `,` + step(txt, `{"field":"kind","checked":true}`) + `]`:                 "checked is for a checkbox",
		`"steps":[` + step(sel, "") + `,` + step(sel, "") + `]`:                                                "a second field named kind",
		`"steps":[` + step(`{"name":"n","type":"number","label":"N","pattern":"x"}`, "") + `]`:                 "not an option of a number field",
		`"steps":[` + step(`{"name":"n","type":"select","label":"N","options":["a"],"default":"z"}`, "") + `]`: `"z" is not one of the options`,
		`"steps":[` + step(`{"name":"n","type":"date","label":"N","min":"tomorrow"}`, "") + `]`:                "a date bound is",
		`"steps":[` + step(`{"name":"n","type":"people","label":"N","max":51}`, "") + `]`:                      "must be 1 to 50",
		`"steps":[` + step(`{"name":"n","type":"tags","label":"N","max":21}`, "") + `]`:                        "must be 1 to 20",
		`"steps":[` + step(`{"name":"n","type":"address","label":"N","countries":["au"]}`, "") + `]`:           "two-letter ISO",
		`"steps":[` + step(`{"name":"n","type":"address","label":"N","required_parts":["lat"]}`, "") + `]`:     "line2, region or postcode",
		`"steps":[` + step(`{"name":"n","type":"folder","label":"N","under":"../x"}`, "") + `]`:                "a path below the bound folder",
		`"steps":[` + step(`{"name":"n","type":"textarea","label":"N","max_length":10001}`, "") + `]`:          "must be 1 to 10000",
		`"steps":[` + step(`{"name":"n","type":"boolean","label":"N"}`, "") + `]`:                              "use checkbox",
	}
	for body, want := range bad {
		_, err := Parse([]byte(`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},` + body + `}}}`))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", body, err, want)
		}
	}
	// 11 steps; 41 fields in all.
	var many []string
	for i := 0; i < 11; i++ {
		many = append(many, step(`{"name":"f`+string(rune('a'+i))+`","type":"text","label":"F"}`, ""))
	}
	if _, err := Parse([]byte(`{"api":1,"title":"T","actions":{"go":{"label":"x","run":{"$fn":true},"steps":[` + strings.Join(many, ",") + `]}}}`)); err == nil {
		t.Error("eleven steps accepted")
	}
}

func valid(t *testing.T, a Action, input string) *Input {
	t.Helper()
	in, probs := ValidateAction(a, json.RawMessage(input))
	if len(probs) > 0 {
		t.Fatalf("%s: %v", input, probs)
	}
	return in
}

func TestValidateWizard(t *testing.T) {
	defer func(f func() time.Time) { now = f }(now)
	now = func() time.Time { return time.Date(2026, 11, 24, 23, 0, 0, 0, time.UTC) }
	a := wizard(t)
	site := `{"label":"Avengers Tower","line1":"200 Park Avenue","locality":"New York","region":"NY","postcode":"10166","country":"AU","lat":40.75,"lon":-73.97,"pin_source":"geocoder:nominatim"}`

	// A house: the tower and lift steps don't apply, and what was typed
	// there is dropped, not refused (the person went back and changed kind).
	in := valid(t, a, `{"name":"Stark","kind":"house","floors":"not a number","lift":"x","code":"s3cret","site":`+site+`,
		"team":["7d3f2a10-0000-4000-8000-000000000001"],"due":"2026-12-01","labels":["doc.kind:drawing"],"where":"7d3f2a10-0000-4000-8000-0000000000aa"}`)
	if !slices.Equal(in.Active, []int{0, 4}) {
		t.Fatalf("active %v", in.Active)
	}
	if _, ok := in.Values["floors"]; ok {
		t.Fatal("a value of a step that does not apply reached the script")
	}
	if _, ok := in.Values["lift"]; ok {
		t.Fatal("lift kept")
	}
	if in.Values["code"] != "s3cret" || in.Stored["code"] != nil {
		t.Fatalf("secret: %v %v", in.Values["code"], in.Stored["code"])
	}
	if in.Values["seed"] != nil {
		t.Fatalf("an unset checkbox with no default: %v", in.Values["seed"])
	}
	if len(in.People["team"]) != 1 || len(in.Folders) != 1 || len(in.Tags["labels"]) != 1 {
		t.Fatalf("refs %+v %+v %+v", in.People, in.Folders, in.Tags)
	}
	addr := in.Values["site"].(map[string]any)
	if addr["lat"] != 40.75 || addr["country"] != "AU" {
		t.Fatalf("%v", addr)
	}
	// The default applies to a left-out select.
	if in := valid(t, a, `{"name":"Stark"}`); in.Values["kind"] != "house" || !slices.Equal(in.Active, []int{0, 4}) {
		t.Fatalf("default: %v %v", in.Values, in.Active)
	}
	// A tower of 40 floors: the lift step applies; seed ticked: template.
	in = valid(t, a, `{"name":"Stark","kind":"tower","floors":40.0,"lift":"two","seed":true,"template":"a\nb"}`)
	if !slices.Equal(in.Active, []int{0, 1, 2, 3, 4}) || in.Values["floors"] != json.Number("40") {
		t.Fatalf("%v %v", in.Active, in.Values["floors"])
	}

	bad := map[string]string{
		`{"kind":"house"}`:                                                          "name is required",
		`{"name":"St4rk"}`:                                                          "expected form",
		`{"name":"Stark Tower Of Doom And More"}`:                                   "longer than 20",
		`{"name":"Stark","kind":"tower"}`:                                           "floors is required",
		`{"name":"Stark","kind":"tower","floors":2.5}`:                              "whole number",
		`{"name":"Stark","kind":"tower","floors":201}`:                              "at most 200",
		`{"name":"Stark","kind":"Tower"}`:                                           "one of the options",
		`{"name":"Stark","kind":" house"}`:                                          "one of the options",
		`{"name":"Stark","seed":"yes"}`:                                             "true or false",
		`{"name":"Stark","seed":true,"template":"` + strings.Repeat("x", 51) + `"}`: "longer than 50",
		`{"name":"Stark","nope":1}`:                                                 "nope is not a field",
		`{"name":"Stark","team":["7d3f2a10-0000-4000-8000-000000000001","7d3f2a10-0000-4000-8000-000000000002","7d3f2a10-0000-4000-8000-000000000003"]}`: "more than 2 people",
		`{"name":"Stark","team":["x"]}`: "pick people from the list",
		`{"name":"Stark","team":["7d3f2a10-0000-4000-8000-000000000001","7D3F2A10-0000-4000-8000-000000000001"]}`: "someone twice",
		`{"name":"Stark","where":"Projects"}`:                                                                             "folder id",
		`{"name":"Stark","due":"2026-11-23"}`:                                                                             "on or after 2026-11-24",
		`{"name":"Stark","due":"2026-12-25"}`:                                                                             "on or before 2026-12-24",
		`{"name":"Stark","due":"24/12/2026"}`:                                                                             "YYYY-MM-DD",
		`{"name":"Stark","labels":["doc.kinds"]}`:                                                                         "start with doc.kind",
		`{"name":"Stark","labels":["doc.kind:a","doc.kind:b","doc.kind:c","doc.kind:d"]}`:                                 "more than 3 tags",
		`{"name":"Stark","site":"200 Park Avenue"}`:                                                                       "must be an address",
		`{"name":"Stark","site":` + strings.Replace(site, `"AU"`, `"US"`, 1) + `}`:                                        "must be in AU, NZ",
		`{"name":"Stark","site":` + strings.Replace(site, `"AU"`, `"aus"`, 1) + `}`:                                       "two-letter code",
		`{"name":"Stark","site":` + strings.Replace(site, `40.75`, `91`, 1) + `}`:                                         "lat must be a number from -90 to 90",
		`{"name":"Stark","site":` + strings.Replace(site, `-73.97`, `-181`, 1) + `}`:                                      "lon must be a number from -180 to 180",
		`{"name":"Stark","site":` + strings.Replace(site, `"geocoder:nominatim"`, `"google"`, 1) + `}`:                    "pin_source",
		`{"name":"Stark","site":` + strings.Replace(site, `"200 Park Avenue"`, `"`+strings.Repeat("x", 201)+`"`, 1) + `}`: "at most 200 characters",
		`{"name":"Stark","site":` + strings.Replace(site, `"line1":"200 Park Avenue",`, ``, 1) + `}`:                      "needs its street",
		`{"name":"Stark","site":` + strings.Replace(site, `"postcode":"10166",`, ``, 1) + `}`:                             "needs its postcode",
		`{"name":"Stark","site":` + strings.Replace(site, `"region":"NY"`, `"region":" "`, 1) + `}`:                       "needs its state or region",
		`{"name":"Stark","site":` + strings.Replace(site, `"label"`, `"extra"`, 1) + `}`:                                  "a part an address doesn't have",
		`{"name":"Stark","site":` + strings.Replace(site, `"New York"`, `"New\u0000York"`, 1) + `}`:                       "at most 200 characters",
		`[1]`: "object of field values",
	}
	for input, want := range bad {
		_, probs := ValidateAction(a, json.RawMessage(input))
		if len(probs) == 0 || !strings.Contains(probs[0].Field+" "+probs[0].Message, want) {
			t.Errorf("%s: %v, want %q", input, probs, want)
		}
	}
	// The per-step check stops at its step: the tower's floors are not
	// asked for at step 0.
	if _, probs := ValidateSteps(a, json.RawMessage(`{"name":"Stark","kind":"tower"}`), 0); len(probs) != 0 {
		t.Fatalf("step 0: %v", probs)
	}
	if in, probs := ValidateSteps(a, json.RawMessage(`{"name":"Stark","kind":"tower"}`), 1); len(probs) != 1 || !slices.Equal(in.Active, []int{0, 1, 4}) {
		t.Fatalf("step 1: %v %v", probs, in.Active)
	}
	// Unknown names are refused at any step.
	if _, probs := ValidateSteps(a, json.RawMessage(`{"zzz":1}`), 0); len(probs) == 0 {
		t.Fatal("an unknown name passed the step check")
	}
	if _, probs := ValidateAction(a, json.RawMessage(`{"name":"`+strings.Repeat("x", MaxInputBytes)+`"}`)); len(probs) == 0 {
		t.Fatal("oversize input")
	}
}

func TestInputSchema(t *testing.T) {
	s := InputSchema(wizard(t))
	b, _ := json.Marshal(s)
	for _, want := range []string{`"required":["name"]`, `"additionalProperties":false`, `"enum":["tower","house"]`,
		`only when kind is tower`, `"type":"integer"`, `"format":"date"`, `"maxItems":2`, `"pin_source":{"enum":["geocoder:nominatim","manual"]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("schema lacks %s: %s", want, b)
		}
	}
}

func TestJSNumber(t *testing.T) {
	for x, want := range map[float64]string{3: "3", 3.5: "3.5", -0.25: "-0.25", 1e21: "1e+21", 1e-7: "1e-7", 123456789: "123456789", 0.000001: "0.000001"} {
		if got := jsNumber(x); got != want {
			t.Errorf("%v: %s, want %s", x, got, want)
		}
	}
}

// A stored declaration is read back (core declJSON: unmarshal, mark the run
// functions, Parse again); a wizard must come back the same.
func TestWizardRoundTrip(t *testing.T) {
	d, err := Parse([]byte(wizardDecl))
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := json.Marshal(d)
	var back Declaration
	if err := json.Unmarshal(stored, &back); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(back.Actions)
	var acts map[string]map[string]any
	_ = json.Unmarshal(b, &acts)
	for _, a := range acts {
		a["run"] = map[string]bool{"$fn": true}
	}
	raw, _ := json.Marshal(map[string]any{"api": 1, "title": d.Title, "actions": acts})
	again, err := Parse(raw)
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	x, _ := json.Marshal(d.Actions)
	y, _ := json.Marshal(again.Actions)
	if string(x) != string(y) {
		t.Fatalf("round trip differs:\n%s\n%s", x, y)
	}
}
