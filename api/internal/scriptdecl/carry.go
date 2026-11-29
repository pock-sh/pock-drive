package scriptdecl

import (
	"slices"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// CarryForward is what approving next grants by default (external review
// 2026-11, finding D): what it declares, less what the previous approval
// withheld of what the previous version declared. An approver who granted
// links.create for upload only, of view and upload, keeps view withheld in
// the next version that asks for both again; restoring it is an explicit
// selection, which the review shows as a widening. A right the previous
// approval left out entirely stays out. A right the previous version did
// not declare is new, and proposed as declared (the review shows it
// added).
//
// prevDecl is the approved version's declaration and prevGrant its grants
// (nil prevDecl: no approved version, everything declared is proposed).
// withheld lists what is left out for that reason: a right with the values
// withheld, or with no only-list when the whole right (or, for a right whose
// list is optional, everything beyond its granted values) is withheld.
func CarryForward(prevDecl *Declaration, prevGrant, next []Right) (proposed, withheld []Right) {
	proposed, withheld = []Right{}, []Right{}
	for _, r := range next {
		if prevDecl == nil {
			proposed = append(proposed, r)
			continue
		}
		di := slices.IndexFunc(prevDecl.Rights, func(p Right) bool { return p.Key() == r.Key() })
		if di < 0 {
			proposed = append(proposed, r) // new: shown as added
			continue
		}
		pd := prevDecl.Rights[di]
		gi := slices.IndexFunc(prevGrant, func(p Right) bool { return p.Key() == r.Key() })
		if gi < 0 {
			withheld = append(withheld, Right{Name: r.Name, Scope: r.Scope, Only: r.Only})
			continue
		}
		pg := prevGrant[gi]
		rt, _ := scriptapi.RightByName(r.Name)
		if rt.Only == scriptapi.OnlyRefused || len(pg.Only) == 0 {
			proposed = append(proposed, r) // granted whole before
			continue
		}
		// What the previous approver removed of the previous declaration.
		var removed []string
		for _, v := range pd.Only {
			if !slices.Contains(pg.Only, v) {
				removed = append(removed, v)
			}
		}
		narrowedWhole := len(pd.Only) == 0 // declared unrestricted, granted with a list
		switch {
		case len(r.Only) == 0 && (narrowedWhole || len(removed) > 0):
			// Asked unrestricted now: keep the earlier grant's list.
			proposed = append(proposed, Right{Name: r.Name, Scope: r.Scope, Only: slices.Clone(pg.Only)})
			withheld = append(withheld, Right{Name: r.Name, Scope: r.Scope})
		case len(r.Only) == 0:
			proposed = append(proposed, r)
		default:
			keep, gone := []string{}, []string{}
			for _, v := range r.Only {
				if slices.Contains(removed, v) || narrowedWhole && !slices.Contains(pg.Only, v) {
					gone = append(gone, v)
				} else {
					keep = append(keep, v)
				}
			}
			if len(keep) > 0 {
				proposed = append(proposed, Right{Name: r.Name, Scope: r.Scope, Only: keep})
			}
			if len(gone) > 0 {
				withheld = append(withheld, Right{Name: r.Name, Scope: r.Scope, Only: gone})
			}
		}
	}
	return proposed, withheld
}

// CompareGrants is the review's account of an approval (finding D): Compare
// of the declarations for everything but rights, and for rights what the
// approved version was granted against what this approval would grant.
func CompareGrants(prevDecl *Declaration, prevGrant []Right, next *Declaration, grant []Right) Change {
	ch := Compare(prevDecl, next)
	if prevDecl == nil {
		return ch
	}
	rights := Compare(&Declaration{Rights: prevGrant}, &Declaration{Rights: grant})
	ch.AddedRights, ch.WidenedRights, ch.NarrowedRights = rights.AddedRights, rights.WidenedRights, rights.NarrowedRights
	ch.RemovedRights, ch.UnchangedRights = rights.RemovedRights, rights.UnchangedRights
	return ch
}
