package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestAccessEventResets: every access event resets only the people it names,
// and one logged without its fields (old history) resets everyone.
func TestAccessEventResets(t *testing.T) {
	me, other, myGroup := uuid.New(), uuid.New(), uuid.New()
	w := &changeIdentity{user: me, groups: map[uuid.UUID]bool{myGroup: true}}
	for typ, fields := range accessEvents {
		if !slices.Contains(changeTypes, typ) {
			t.Errorf("%s: an access event the feed does not read", typ)
		}
		naming := func(who uuid.UUID) map[string]any {
			d := map[string]any{}
			for _, f := range fields {
				switch f {
				case "principal_type":
					d[f] = "user"
				case "members":
					d[f] = []any{who.String()}
				case "group_id":
					d[f] = uuid.New().String()
				default:
					d[f] = who.String()
				}
			}
			if typ == "group.updated" {
				d["member"], d["added"] = who.String(), false
			}
			return d
		}
		if miss := missingAccessFields(typ, naming(other)); miss != nil {
			t.Errorf("%s: test data lacks %v", typ, miss)
		}
		if w.resets(changeEvent{typ: typ, data: naming(other)}) {
			t.Errorf("%s naming someone else reset the caller", typ)
		}
		if !w.resets(changeEvent{typ: typ, data: naming(me)}) {
			t.Errorf("%s naming the caller did not reset them", typ)
		}
		if typ != "group.updated" && !w.resets(changeEvent{typ: typ, data: map[string]any{}}) {
			t.Errorf("%s without its fields (old history) must reset everyone", typ)
		}
		if missingAccessFields(typ, map[string]any{}) == nil {
			t.Errorf("%s: emit would accept it without its fields", typ)
		}
	}
	// A group grant revoked from the caller's group; all staff for staff only.
	if !w.resets(changeEvent{typ: "access.revoked", data: map[string]any{"principal_type": "group", "principal_id": myGroup.String()}}) {
		t.Error("a revocation from the caller's group did not reset them")
	}
	if w.resets(changeEvent{typ: "access.revoked", data: map[string]any{"principal_type": "all_staff", "principal_id": nil}}) {
		t.Error("an all-staff revocation reset a non-staff caller")
	}
	if missingAccessFields("group.updated", map[string]any{"group_id": "x", "added": true}) == nil {
		t.Error("a membership change without its member was accepted")
	}
}

// TestAccessEventEmitters is a lint over this package: every function that
// emits an access event (accessEvents) names each field resets() relies on.
// A new emitter without them fails here, not by resetting every sync client.
func TestAccessEventEmitters(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "changes.go" {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			lits, emits := map[string]bool{}, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BasicLit:
					if x.Kind == token.STRING {
						if v, err := strconv.Unquote(x.Value); err == nil {
							lits[v] = true
						}
					}
				case *ast.SelectorExpr:
					if x.Sel.Name == "emit" || x.Sel.Name == "emitNow" {
						emits = true
					}
				}
				return true
			})
			if !emits {
				continue
			}
			for typ, fields := range accessEvents {
				if !lits[typ] {
					continue
				}
				checked[typ]++
				for _, field := range fields {
					if !lits[field] {
						t.Errorf("%s: %s emits %s without %q: the changes feed would reset every sync client",
							fset.Position(fn.Pos()), fn.Name.Name, typ, field)
					}
				}
			}
		}
	}
	for typ := range accessEvents {
		if checked[typ] == 0 {
			t.Errorf("%s: no emitter found (renamed? drop it from accessEvents)", typ)
		}
	}
}
