package scriptapi

import (
	"fmt"
	"strings"
)

// Reference is the public guide's reference (docs/guide-scripts.md,
// between <!-- ops:begin --> and <!-- ops:end -->): every call a script
// can make and every right it can ask for, from the table.
// TestScriptReferenceIsCurrent keeps the guide in step with it.
func Reference() string {
	var b strings.Builder
	b.WriteString("### Calls\n\n")
	b.WriteString("Every call below is checked by the drive when it is made. Calls that act on the drive need a right ")
	b.WriteString("(see Rights below); in a run someone started, reads answer only what that person can see too, and ")
	b.WriteString("writes are made only where they could make them, unless the script holds a right to go beyond them. ")
	b.WriteString("A refused call raises `{ code = …, message = … }`; besides the codes listed, any call can raise ")
	b.WriteString(codes(CommonErrors) + ". In a preview, a call that changes the drive is only planned, and answers with ")
	b.WriteString("a placeholder id (`plan:3`) that later calls in the same preview accept.\n\n")
	b.WriteString("| Call | Right | In a preview | Cost | What it does | Also raises |\n")
	b.WriteString("|---|---|---|---|---|---|\n")
	for _, o := range Ops {
		right := "—"
		if o.Right != "" {
			right = "`" + o.Right + "`"
			if r, ok := RightByName(o.Right); ok && r.Only != OnlyRefused && o.Qualifier != nil {
				right += " (" + r.OnlyWhat + ")"
			}
		}
		preview := "runs"
		switch {
		case o.Class == Local:
			preview = "runs"
		case o.Preview == Planned:
			preview = "planned"
		case o.Preview == NotInPreview:
			preview = "refused"
		}
		cost := "—"
		if o.Host() {
			cost = fmt.Sprint(o.Cost)
		}
		doc := o.Doc
		if o.Returns != "" {
			doc += " Returns " + o.Returns + "."
		}
		if o.Caller == PersonOnly {
			doc += " Only in a run someone started."
		}
		errs := "—"
		if len(o.Errors) > 0 {
			errs = codes(o.Errors)
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s |\n", esc(o.Sig), right, preview, cost, esc(doc), errs)
	}
	fmt.Fprintf(&b, "\nA run may spend %d units of calls (the Cost column) and make %d changes.\n", RunBudget, MaxWritesPerRun)
	// External review 2026-11, finding L: the list calls answer in
	// different shapes; say which, and that a page must be followed.
	b.WriteString("\n### Shapes of answers\n\n")
	b.WriteString("The calls that answer with many things do not all answer the same way:\n\n")
	b.WriteString("- `drive.nodes.list` answers one page, `{items, next}`: up to `limit` items (100 at most, and by default). ")
	b.WriteString("When `next` is not nil there are more: call again with `{ cursor = next }` until it is nil. ")
	b.WriteString("A folder of 101 items needs two calls; a loop that reads one page sees only the first 100.\n")
	b.WriteString("- `drive.tags.list` answers `{tags}`: every tag on the item, in one answer.\n")
	b.WriteString("- `drive.links.list` answers `{links}`: every link this script made to the item.\n")
	b.WriteString("- `drive.files.versions` answers a list, newest first, with nothing around it (`versions[1]` is the newest).\n")
	b.WriteString("- `drive.store.list` answers a list of `{key, size, updated_at}`, with nothing around it.\n")
	b.WriteString("- `drive.search` answers `{items}`: at most `limit` (50 at most), the best first; there is no next page.\n")
	b.WriteString("- `drive.files.text` and `drive.db.query` cut long answers: `truncated` is true when the text or the rows ")
	b.WriteString("were cut, and what came back is only the start.\n\n")
	b.WriteString("Reading every item of a folder, a page at a time:\n\n")
	b.WriteString("```lua\nlocal function list_all(folder)\n  local out, cursor = {}, nil\n  repeat\n")
	b.WriteString("    local page = drive.nodes.list(folder, { cursor = cursor })\n")
	b.WriteString("    for _, item in ipairs(page.items) do out[#out + 1] = item end\n")
	b.WriteString("    cursor = page.next\n  until cursor == nil or cursor == \"\"\n  return out\nend\n```\n")
	b.WriteString("\n### Rights\n\n")
	b.WriteString("A right is `{ right, scope }` or `{ right, scope, { only… } }`. The scope is `binding` (the folder the ")
	b.WriteString("script is attached to and everything in it) or `binding:<path>` (`*` is one name, `**` any depth). ")
	b.WriteString("The third element narrows the right to the values it lists.\n\n")
	b.WriteString("| Right | Third element | Risk | What the approval screen says |\n")
	b.WriteString("|---|---|---|---|\n")
	for _, r := range Rights {
		only := "not allowed"
		switch r.Only {
		case OnlyOptional:
			only = "optional: " + r.OnlyWhat
		case OnlyRequired:
			only = "required: " + r.OnlyWhat
		}
		if r.BindingOnly {
			only += "; scope must be `binding`"
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", r.Name, only, r.Risk, esc(r.Say("{scope}", placeholderOnly(r))))
	}
	return b.String()
}

func placeholderOnly(r Right) []string {
	if r.SentenceOnly == "" {
		return nil
	}
	return []string{"{only}"}
}

func codes(cs []string) string {
	q := make([]string, len(cs))
	for i, c := range cs {
		q[i] = "`" + c + "`"
	}
	return strings.Join(q, ", ")
}

// esc keeps a cell inside its table column.
func esc(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
