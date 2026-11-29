package e2e

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/dav"
)

// A write-back body that stops arriving is cut off (408) and gives back its
// slot and its reservation, so stalled clients can't hold the slots every
// write-back streams through.
func TestWriteBackStalledBodyTimesOut(t *testing.T) {
	old := dav.WriteBackIdle
	dav.WriteBackIdle = time.Second
	t.Cleanup(func() { dav.WriteBackIdle = old })
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	toks := []string{f.writer.tokenFor("a", nil), f.h.tokenFor("b", nil)}
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	// More stalled bodies than there are slots, from two people.
	const stalls = 8
	codes := make(chan int, stalls)
	for i := 0; i < stalls; i++ {
		go func(i int) {
			code, _, _ := wbDo(f.env, true, toks[i%2], "PUT", fmt.Sprintf("%sstall%d.txt", wbFolder, i),
				&stalled{head: []byte("x"), tail: []byte("y"), release: release}, nil)
			codes <- code
		}(i)
	}
	timeout := time.After(20 * time.Second)
	for i := 0; i < stalls; i++ {
		select {
		case c := <-codes:
			if c != 408 {
				t.Fatalf("a stalled body: %d", c)
			}
		case <-timeout:
			t.Fatal("stalled bodies hold their requests open")
		}
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held`); n != 0 {
		t.Fatalf("reservations left: %d", n)
	}
	f.events(0)
	// Every slot is free again.
	d := f.dav(toks[0])
	for i := 0; i < 3; i++ {
		d.expect(201, "PUT", fmt.Sprintf("%sok%d.txt", wbFolder, i), strings.NewReader("ok"), nil)
	}
}

// Under refuse no held-entry lookup is ever made: not for a listing, a
// name, or a missing name.
func TestWriteBackRefuseNoLookups(t *testing.T) {
	f := writeBackFixture(t, nil)
	d := f.dav(f.writer.tokenFor("Finder", nil))
	before := core.HeldLookups()
	d.propfind(wbFolder, "1")
	d.propfind(wbFile, "0")
	d.expect(200, "GET", wbFile, nil, nil)
	d.expect(404, "PROPFIND", wbFolder+"missing.txt", nil, map[string]string{"Depth": "0"})
	if n := core.HeldLookups() - before; n != 0 {
		t.Fatalf("refuse made %d held lookups", n)
	}
	// A reader who can't write back costs none under capture either.
	f.rule["write_back"] = map[string]any{"mode": "capture"}
	f.setRule()
	lib := f.h.ok("GET", "/api/v1/resolve?path=/Library", nil)["id"].(string)
	f.h.ok("PATCH", "/api/v1/nodes/"+lib, map[string]any{"restricted": true})
	viewer := f.as(member2)
	f.h.ok("POST", "/api/v1/nodes/"+lib+"/grants", map[string]any{"principal_type": "user", "principal_id": viewer.user["id"], "role": "viewer"})
	vd := f.dav(viewer.tokenFor("Finder", nil))
	before = core.HeldLookups()
	vd.propfind(wbFolder, "1")
	vd.expect(200, "GET", wbFile, nil, nil)
	if n := core.HeldLookups() - before; n != 0 {
		t.Fatalf("a viewer made %d held lookups", n)
	}
	// Someone who may write back does look.
	f.h.ok("POST", "/api/v1/nodes/"+lib+"/grants", map[string]any{"principal_type": "user", "principal_id": f.writer.user["id"], "role": "contributor"})
	before = core.HeldLookups()
	d.propfind(wbFolder, "1")
	if core.HeldLookups() == before {
		t.Fatal("capture made no lookup for its writer")
	}
}

// Under signal nothing is accepted, so nothing ever looks changed: an
// Office save that ends refused leaves the original in place throughout.
func TestWriteBackSignalNeverHides(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "signal"})
	d := f.dav(f.writer.tokenFor("Word", nil))
	tmp, away := wbFolder+"~WRD0001.tmp", wbFolder+"~WRL0002.tmp"
	d.expect(201, "PUT", tmp, strings.NewReader("office bytes"), nil)
	d.expect(201, "MOVE", wbFile, nil, map[string]string{"Destination": away})
	if one := d.propfind(wbFile, "0")[""]; one.Length != "6" {
		t.Fatalf("original hidden under signal: %+v", one)
	}
	d.expect(403, "MOVE", tmp, nil, map[string]string{"Destination": wbFile, "Overwrite": "T"})
	if b, _ := d.expect(200, "GET", wbFile, nil, nil); string(b) != "FIRST!" {
		t.Fatalf("after the refused save: %s", b)
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held WHERE kind = 'gone'`); n != 0 {
		t.Fatalf("gone under signal: %d", n)
	}
}

// Under capture, a save that fails after the original was moved away shows
// the original again at once; one never finished shows it again soon.
func TestWriteBackFailedSaveShowsOriginal(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	d := f.dav(f.writer.tokenFor("Word", nil))
	tmp, away := wbFolder+"~WRD0001.tmp", wbFolder+"~WRL0002.tmp"
	d.expect(201, "PUT", tmp, strings.NewReader("office bytes"), nil)
	d.expect(201, "MOVE", wbFile, nil, map[string]string{"Destination": away})
	d.expect(404, "PROPFIND", wbFile, nil, map[string]string{"Depth": "0"})
	if n := f.count(`SELECT count(*) FROM transform_writeback_held WHERE kind = 'gone' AND expires_at < now() + interval '3 minutes'`); n != 1 {
		t.Fatal("a name moved away mid-save is hidden for long")
	}
	old := core.WriteBackPendingPerBinding
	core.WriteBackPendingPerBinding = 0
	t.Cleanup(func() { core.WriteBackPendingPerBinding = old })
	d.expect(507, "MOVE", tmp, nil, map[string]string{"Destination": wbFile, "Overwrite": "F"})
	if b, _ := d.expect(200, "GET", wbFile, nil, nil); string(b) != "FIRST!" {
		t.Fatalf("after the failed save: %s", b)
	}
	f.events(0)
}

// The bodies-in-flight limit is per person across rules, even when the
// requests race.
func TestWriteBackInFlightPerPerson(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	second := map[string]any{}
	for k, v := range f.rule {
		second[k] = v
	}
	second["folder_name"] = "preview2"
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", second)
	folders := []string{f.folder, f.h.ok("GET", "/api/v1/resolve?path=/Library/Item/preview2", nil)["id"].(string)}
	if _, err := f.pool.Exec(f.ctx, `CREATE FUNCTION wb_slow_held() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_sleep(0.2); RETURN NEW; END $$;
		CREATE TRIGGER wb_slow_held AFTER INSERT ON transform_writeback_held FOR EACH ROW WHEN (NEW.kind = 'upload') EXECUTE FUNCTION wb_slow_held()`); err != nil {
		t.Fatal(err)
	}
	tok := f.writer.tokenFor("api", nil)
	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], _, _ = wbDo(f.env, false, tok, "POST", "/api/v1/uploads",
				map[string]any{"parent_id": folders[i%2], "name": fmt.Sprintf("p%d.txt", i), "size": 3, "mime": "text/plain"}, nil)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		switch c {
		case 201:
			ok++
		case 429:
		default:
			t.Fatalf("tickets: %v", codes)
		}
	}
	if ok != core.WriteBackInFlightPerActor {
		t.Fatalf("admitted %d tickets across two rules, limit %d: %v", ok, core.WriteBackInFlightPerActor, codes)
	}
}

// Tickets abandoned (a closed browser) stop blocking their person after a
// while, though their bytes hold quota until the URL expires.
func TestWriteBackAbandonedTickets(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	w := f.writer
	start := func(name string) map[string]any {
		return map[string]any{"parent_id": f.folder, "name": name, "size": 3, "mime": "text/plain"}
	}
	for i := 0; i < core.WriteBackInFlightPerActor; i++ {
		w.expect(201, "POST", "/api/v1/uploads", start(fmt.Sprintf("t%d.txt", i)))
	}
	w.expect(429, "POST", "/api/v1/uploads", start("more.txt"))
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writeback_held SET created_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	w.expect(201, "POST", "/api/v1/uploads", start("more.txt"))
	if n := f.count(`SELECT coalesce(sum(size), 0)::int FROM transform_writeback_held WHERE expires_at > now()`); n != 3*(core.WriteBackInFlightPerActor+1) {
		t.Fatalf("quota held: %d", n)
	}
}
