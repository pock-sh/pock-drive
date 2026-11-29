package scriptapi

import (
	"strings"
)

// Only says whether a right takes a third element, its only-list.
type Only int

const (
	OnlyRefused  Only = iota // the right takes no only-list
	OnlyOptional             // without one, the right is unrestricted
	OnlyRequired             // the right must name what it allows
)

// Right is one right a script may ask for (spec §7.1).
type Right struct {
	Name string
	Only Only
	// OnlyWhat names what the only-list holds, for messages and the
	// reference ("tag prefixes").
	OnlyWhat string
	// OnlyValues, when set, are the only values an only-list may hold
	// (links.create: view, download, upload).
	OnlyValues []string
	// Prefix: a value is allowed by an only-list entry it starts with, on
	// a dot or colon boundary (tags.write: doc.kind allows doc.kind:drawing
	// and doc.kind.sub, not doc.kinds). Otherwise values match exactly.
	Prefix bool
	// BindingOnly: the right's scope must be "binding" (store).
	BindingOnly bool
	// Role is the role on the bound folder the script's identity needs for
	// it (S-07): viewer, editor or manager.
	Role string
	// Risk is the right's own level (S-30): low, medium or high.
	Risk string
	// Write: the right may change the drive or the store.
	Write bool
	// Sentence is the approval screen's words, with {scope}; SentenceOnly
	// the same with {only}, used when the grant has an only-list.
	Sentence, SentenceOnly string
	// OnlyJoin joins the only-list's values in a sentence: "and" or "or".
	OnlyJoin string
	// Binder is what the person binding the script must be able to do on
	// the bound folder themselves (S-05): read, upload, write, delete,
	// share. Rights with further needs (tags.write, links.create, db.create,
	// actions.call) are completed by scriptdecl.BinderNeeds.
	Binder []string
}

// Rights names every right a script may be granted.
const (
	ReadBeyondCaller  = "drive.read_beyond_caller"
	WriteBeyondCaller = "drive.write_beyond_caller"
)

// Rights is every right a script may be granted.
var Rights = []Right{
	{Name: "drive.read", Role: "viewer", Risk: "low", Binder: []string{"read"},
		Sentence: "Read folders and files in {scope}, only where the person running it can"},
	{Name: "drive.create", Role: "editor", Risk: "low", Write: true, Binder: []string{"upload"},
		Sentence: "Create folders in {scope}"},
	{Name: "drive.rename", Role: "editor", Risk: "low", Write: true, Binder: []string{"write"},
		Sentence: "Rename items in {scope}"},
	{Name: "drive.move", Role: "editor", Risk: "high", Write: true, Binder: []string{"write", "upload"},
		Sentence: "Move items within {scope}"},
	{Name: "drive.trash", Role: "editor", Risk: "high", Write: true, Binder: []string{"delete"},
		Sentence: "Trash items in {scope}: they go to the trash, where they can be restored, and are never deleted for good; trashing a folder takes everything in it, even items the person running it cannot see"},
	{Name: "tags.write", Only: OnlyOptional, OnlyWhat: "tag prefixes", Prefix: true, OnlyJoin: "or", Role: "editor", Risk: "low", Write: true,
		Binder:       []string{"write"},
		Sentence:     "Add and remove tags on items in {scope}",
		SentenceOnly: "Add and remove tags starting with {only} on items in {scope}"},
	{Name: "links.create", Only: OnlyOptional, OnlyWhat: "link modes", OnlyValues: []string{"view", "download", "upload"}, OnlyJoin: "or",
		// Editor, not manager (review A, High): a manager may also have
		// protected databases renamed, moved or trashed, and pass every other
		// guard that asks for the manage right. The identity's share right
		// for the link call alone is Actor.LinkShare.
		Role: "editor", Risk: "medium", Write: true, Binder: []string{"share"},
		Sentence:     "Make share links to items in {scope}, and list or revoke the links it made",
		SentenceOnly: "Make share links ({only}) to items in {scope}, and list or revoke the links it made"},
	{Name: "db.read", Role: "viewer", Risk: "medium", Binder: []string{"read"},
		Sentence: "Read databases in {scope}"},
	{Name: "db.run", Only: OnlyRequired, OnlyWhat: "operations, or statement:<name>", OnlyJoin: "and", Role: "editor", Risk: "medium", Write: true,
		Binder:   []string{"write"},
		Sentence: "Change databases in {scope}, and any database later placed at that path",
		// The operations it names run even where a database keeps them for
		// its managers or for named people (Actor.DBOps; coordinator, bug
		// 2): the approval names them, not the folder role.
		SentenceOnly: "Change databases in {scope}, and any database later placed at that path, only with {only}; it may run these operations even where a database keeps them for its managers or for people it names"},
	{Name: "db.create", Role: "editor", Risk: "medium", Write: true, Binder: []string{"upload"},
		Sentence: "Create databases in {scope}"},
	{Name: "events.emit", Only: OnlyRequired, OnlyWhat: "event names", OnlyJoin: "and", Role: "editor", Risk: "low", Write: true,
		Binder:       []string{"write"},
		Sentence:     "Announce its events on items in {scope}: people who can see an item see them there, and other scripts' hooks can react to them",
		SentenceOnly: "Announce {only} on items in {scope}: people who can see an item see it there, and other scripts' hooks can react to it"},
	{Name: "actions.call", Only: OnlyRequired, OnlyWhat: "[source:]path#action", OnlyJoin: "and", Role: "viewer", Risk: "medium",
		// The input it passes is kept on the called run (review B).
		Sentence:     "Run other scripts' actions, only where the person running it may run them (or, when it runs on its own, only actions that allow that); what it passes them is kept on their runs, for whoever may read those",
		SentenceOnly: "Run these actions of other scripts, only where the person running it may run them (or, when it runs on its own, only actions that allow that); what it passes them is kept on their runs, for whoever may read those: {only}"},
	{Name: "store", BindingOnly: true, Role: "viewer", Risk: "low", Write: true,
		Sentence: "Remember things between runs in the folder it is attached to (up to 256 KiB); what a run for one person remembers, a later run for someone else can show them; what it remembers when it runs on its own, only its runs on its own read back"},
	{Name: "search", Role: "viewer", Risk: "low", Binder: []string{"read"},
		Sentence: "Search in {scope}, only for what the person running it could find"},
	{Name: ReadBeyondCaller, Role: "viewer", Risk: "medium", Binder: []string{"read"},
		Sentence: "Read what the person running it cannot see in {scope}; its results are then shown only to admins"},
	{Name: WriteBeyondCaller, Role: "editor", Risk: "medium", Write: true, Binder: []string{"write", "upload"},
		Sentence: "Make the changes its other rights allow in {scope} where the person running it could not; it still only changes folders that person can see, and its results are then shown only to admins, though the person still sees whether it succeeded"},
}

// RightByName finds a right.
func RightByName(name string) (Right, bool) {
	for _, r := range Rights {
		if r.Name == name {
			return r, true
		}
	}
	return Right{}, false
}

// BeyondCaller: the rights that withhold a run's result from the person
// who ran it.
var BeyondCaller = []string{ReadBeyondCaller, WriteBeyondCaller}

// roleRank orders the identity's roles.
var roleRank = map[string]int{"viewer": 1, "editor": 3, "manager": 4}

// RoleFor is the role the script's identity needs on a bound folder for
// these rights (S-07): the highest any of them needs, "" for none.
func RoleFor(names []string) string {
	best := ""
	for _, n := range names {
		r, ok := RightByName(n)
		if ok && roleRank[r.Role] > roleRank[best] {
			best = r.Role
		}
	}
	return best
}

// Allows reports whether an only-list allows value. An empty list allows
// everything for a right whose only-list is optional, nothing otherwise.
func (r Right) Allows(only []string, value string) bool {
	if len(only) == 0 {
		return r.Only == OnlyOptional
	}
	for _, o := range only {
		if o == value {
			return true
		}
		if r.Prefix && strings.HasPrefix(value, o) && len(value) > len(o) && (value[len(o)] == '.' || value[len(o)] == ':') {
			return true
		}
	}
	return false
}

// Say is the right's sentence for a scope already in words and an
// only-list.
func (r Right) Say(scope string, only []string) string {
	s := r.Sentence
	if len(only) > 0 && r.SentenceOnly != "" {
		s = strings.ReplaceAll(r.SentenceOnly, "{only}", joinWords(only, r.OnlyJoin))
	}
	return strings.ReplaceAll(s, "{scope}", scope)
}

func joinWords(parts []string, word string) string {
	if word == "" {
		word = "and"
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " " + word + " " + parts[len(parts)-1]
}
