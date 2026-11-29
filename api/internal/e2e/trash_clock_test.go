package e2e

import (
	"testing"
	"time"
)

// A restore compares when the item was trashed with when its folders' tags
// were added (tags_inherit.go): a protected tag added since is a new write.
// The tag rows are stamped by the database clock, so the trash must be too.
// Stamped by the API host's clock, a host running ahead of the database let
// an item trashed just before its folder was tagged come back into the
// protected folder (TestTagInheritanceRules failed intermittently).
func TestTrashStampsDatabaseTime(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	folder := ch.mkdir(ch.root(), "Clock")
	id := ch.upload(folder, "a.txt", "text/plain", []byte("a"))["id"].(string)
	ch.expect(204, "DELETE", "/api/v1/nodes/"+id, nil)

	// The node.trashed event is written in the trash's own transaction and
	// takes the database's transaction time.
	var trashed, at time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT n.trashed_at, e.at FROM nodes n
		JOIN events e ON e.node_id = n.id AND e.type = 'node.trashed' WHERE n.id = $1`, id).Scan(&trashed, &at); err != nil {
		t.Fatal(err)
	}
	if !trashed.Equal(at) {
		t.Fatalf("trashed_at %s is not the trash transaction's database time %s", trashed.Format(time.RFC3339Nano), at.Format(time.RFC3339Nano))
	}
}
