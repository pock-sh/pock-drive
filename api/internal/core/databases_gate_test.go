package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// One actor can't take every database slot: past its share its own calls
// wait (and are refused once the queue wait runs out), while another
// actor still gets a slot at once. The whole wait, share and gate, is
// bounded by the queue wait.
func TestDBGateShares(t *testing.T) {
	ctx := context.Background()
	g := newDBGate(5, 8, 200*time.Millisecond) // a share of 2 (dbPerKey)
	var held []func()
	for range 2 {
		rel, err := g.acquire(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, rel)
	}
	start := time.Now()
	_, err := g.acquire(ctx, "a")
	var rr *RunRetry
	if !errors.As(err, &rr) || rr.Reason.(*Error).Msg != errDBBusyYou().(*RunRetry).Reason.(*Error).Msg {
		t.Fatalf("a's third call past its share: %v", err)
	}
	if d := time.Since(start); d < 150*time.Millisecond || d > time.Second {
		t.Fatalf("a's third call waited %s, want the queue wait", d)
	}
	for range 2 {
		start := time.Now()
		rel, err := g.acquire(ctx, "b")
		if err != nil || time.Since(start) > 50*time.Millisecond {
			t.Fatalf("b waited behind a: %v after %s", err, time.Since(start))
		}
		held = append(held, rel)
	}
	// Two callers at their shares still leave c a slot.
	rel, err := g.acquire(ctx, "c")
	if err != nil {
		t.Fatalf("c with two callers at their shares: %v", err)
	}
	held = append(held, rel)
	// Every slot is taken: d waits for one, at most the queue wait in all.
	start = time.Now()
	if _, err := g.acquire(ctx, "d"); !errors.As(err, &rr) {
		t.Fatalf("d with every slot taken: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("d waited %s", d)
	}
	// A slot freed: a's waiting call gets it.
	got := make(chan error, 1)
	go func() {
		rel, err := g.acquire(ctx, "a")
		if err == nil {
			rel()
		}
		got <- err
	}()
	time.Sleep(20 * time.Millisecond)
	held[0]()
	if err := <-got; err != nil {
		t.Fatalf("a after its own slot freed: %v", err)
	}
	for _, rel := range held[1:] {
		rel()
	}
	if len(g.keys) != 0 || g.waiting.Load() != 0 {
		t.Fatalf("leaked: keys %v, waiting %d", g.keys, g.waiting.Load())
	}
}

// A caller's share is under half the slots, so one caller always leaves
// one to the others: 1 of the 3 read slots and of the 2 write slots.
func TestDBPerKey(t *testing.T) {
	for n, want := range map[int]int{1: 1, 2: 1, 3: 1, 4: 1, 5: 2, 8: 3} {
		if got := dbPerKey(n); got != want {
			t.Errorf("dbPerKey(%d) = %d, want %d", n, got, want)
		}
	}
	d := DefaultDatabaseLimits()
	if dbPerKey(d.Reads) >= d.Reads || dbPerKey(d.Copies) >= d.Copies {
		t.Fatalf("one caller can take every slot: reads %d, copies %d", d.Reads, d.Copies)
	}
}

// Slots are shared per person, whatever they call through: a share link
// counts against whoever made it; each service account is a caller of its
// own.
func TestDBActorKey(t *testing.T) {
	person := &User{ID: newID()}
	other := &User{ID: newID()}
	svc1, svc2 := &User{ID: newID(), Kind: "service"}, &User{ID: newID(), Kind: "service"}
	link1, link2 := newID(), newID()
	tok := &TokenScope{TokenID: newID()}
	key := dbActorKey(Actor{User: person, Channel: "web"})
	for name, a := range map[string]Actor{
		"api token":    {User: person, Channel: "api", Scope: tok},
		"mcp":          {User: person, Channel: "mcp", Scope: tok},
		"their link":   {LinkID: &link1, LinkOwner: &person.ID, Channel: "link"},
		"another link": {LinkID: &link2, LinkOwner: &person.ID, Channel: "link"},
	} {
		if got := dbActorKey(a); got != key {
			t.Errorf("%s: key %q, want the person's %q", name, got, key)
		}
	}
	if dbActorKey(Actor{User: other}) == key {
		t.Error("two people share a key")
	}
	if dbActorKey(Actor{User: svc1}) == dbActorKey(Actor{User: svc2}) {
		t.Error("two service accounts share one share")
	}
	if dbActorKey(Actor{User: svc1}) == key {
		t.Error("service accounts share a person's key")
	}
}

// Fairness between service accounts, through the gate: one integration's
// account at its share leaves another's calls a slot at once (they are
// not pooled under one share), while its own next call waits its turn.
func TestDBGateServiceAccountsOwnShares(t *testing.T) {
	ctx := context.Background()
	g := newDBGate(5, 8, 100*time.Millisecond) // a share of 2
	busy := &User{ID: newID(), Kind: "service"}
	other := &User{ID: newID(), Kind: "service"}
	var held []func()
	for range 2 {
		rel, err := g.acquire(ctx, dbActorKey(Actor{User: busy}))
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, rel)
	}
	var rr *RunRetry
	if _, err := g.acquire(ctx, dbActorKey(Actor{User: busy})); !errors.As(err, &rr) {
		t.Fatalf("the busy account past its share: %v", err)
	}
	start := time.Now()
	rel, err := g.acquire(ctx, dbActorKey(Actor{User: other}))
	if err != nil || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("another service account behind the busy one: %v after %s", err, time.Since(start))
	}
	rel()
	for _, rel := range held {
		rel()
	}
}

// One caller takes at most one place in the queue, however many calls it
// sends: with both write slots held by two callers, the first's extra
// calls are refused at once (busy: you), and everyone else still queues.
// So filling the queue takes as many callers as it has places.
func TestDBGateOneWaiterPerCaller(t *testing.T) {
	for _, tc := range []struct {
		name         string
		slots, queue int
	}{{"writes", 2, 16}, {"reads", 3, 64}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			g := newDBGate(tc.slots, tc.queue, 2*time.Second)
			var held []func()
			for i := range tc.slots {
				rel, err := g.acquire(ctx, fmt.Sprintf("holder-%d", i))
				if err != nil {
					t.Fatal(err)
				}
				held = append(held, rel)
			}
			// holder-0 parks one call (waiting for its own share), then
			// sends as many more as the queue has places.
			cctx, cancel := context.WithCancel(ctx)
			defer cancel()
			parked := make(chan error, 1)
			go func() { _, err := g.acquire(cctx, "holder-0"); parked <- err }()
			waitFor(t, func() bool { return g.waiting.Load() == 1 })
			for range tc.queue {
				start := time.Now()
				_, err := g.acquire(ctx, "holder-0")
				var rr *RunRetry
				if !errors.As(err, &rr) || rr.Reason.(*Error).Msg != errDBBusyYou().(*RunRetry).Reason.(*Error).Msg || time.Since(start) > 100*time.Millisecond {
					t.Fatalf("holder-0's extra call: %v after %s, want refused at once as its own", err, time.Since(start))
				}
			}
			if n := g.waiting.Load(); n != 1 {
				t.Fatalf("one caller holds %d places in the queue", n)
			}
			// Another caller still gets in line, and gets the next slot.
			got := make(chan error, 1)
			go func() {
				rel, err := g.acquire(ctx, "other")
				if err == nil {
					rel()
				}
				got <- err
			}()
			waitFor(t, func() bool { return g.waiting.Load() == 2 })
			held[1]()
			if err := <-got; err != nil {
				t.Fatalf("another caller behind one caller's calls: %v", err)
			}
			cancel()
			<-parked
			held[0]()
			for _, rel := range held[2:] {
				rel()
			}
			if len(g.keys) != 0 || g.waiting.Load() != 0 {
				t.Fatalf("leaked: keys %v, waiting %d", g.keys, g.waiting.Load())
			}
		})
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

// A request takes a slot once: the slot its body was decoded under is the
// one its work runs in (take reuses it), held until its response is
// written. Taking it again would queue the request behind its own share.
func TestDBGateTakeOncePerRequest(t *testing.T) {
	g := newDBGate(2, 4, 300*time.Millisecond) // a share of 1
	ctx, done := HoldDatabaseSlots(context.Background())
	if _, err := g.take(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := g.take(ctx, "a"); err != nil || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("the request's second take: %v after %s, want its own slot at once", err, time.Since(start))
	}
	if n := len(g.slots); n != 1 {
		t.Fatalf("one request holds %d slots", n)
	}
	// Another request of the same caller waits for that share.
	other, otherDone := HoldDatabaseSlots(context.Background())
	if _, err := g.take(other, "a"); err == nil {
		t.Fatal("a second request of the caller got past its share")
	}
	otherDone()
	done()
	if len(g.slots) != 0 || len(g.keys) != 0 {
		t.Fatalf("leaked: %d slots, keys %v", len(g.slots), g.keys)
	}
}
