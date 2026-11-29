package core

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// Automation has a pool of its own (review B), of at most the replica's
// run slots less one: however many it is configured for, and however long
// its runs take, every run slot stays the clicks' (spec S-28, R4).
func TestAutomationNeverTakesTheLastSlot(t *testing.T) {
	for _, slots := range []int{1, 2, 4} {
		s := &Service{Scripts: &Scripts{slots: make(chan struct{}, slots), Automation: AutomationConfig{On: true, Slots: 99}}}
		var held []func()
		for {
			release, ok := s.takeAutomationSlot()
			if !ok {
				break
			}
			held = append(held, release)
		}
		if len(held) != slots-1 {
			t.Errorf("%d slots: automation took %d", slots, len(held))
		}
		// Clicks still get every run slot at once.
		for i := 0; i < slots; i++ {
			select {
			case s.Scripts.slots <- struct{}{}:
			default:
				t.Errorf("%d slots: automation holds a click's slot (%d free)", slots, i)
			}
		}
		for len(s.Scripts.slots) > 0 {
			<-s.Scripts.slots
		}
		for _, r := range held {
			r()
		}
	}
	// Every run slot taken by clicks: automation runs on its own pool, and
	// clicks never wait for it.
	s := &Service{Scripts: &Scripts{slots: make(chan struct{}, 3), Automation: AutomationConfig{On: true, Slots: 2}}}
	s.Scripts.slots <- struct{}{}
	s.Scripts.slots <- struct{}{}
	s.Scripts.slots <- struct{}{}
	release, ok := s.takeAutomationSlot()
	if !ok {
		t.Fatal("automation waits on the clicks' slots")
	}
	if len(s.Scripts.slots) != 3 {
		t.Error("automation took a click's slot")
	}
	release()
}

// The jitter is fixed per binding and schedule, under a tenth of the
// interval and a minute.
func TestScheduleJitter(t *testing.T) {
	c, _ := scriptdecl.ParseCron("*/5 * * * *")
	b := uuid.New()
	j := scheduleJitter(c, time.UTC, b, "tidy")
	if j != scheduleJitter(c, time.UTC, b, "tidy") || j < 0 || j >= 30*time.Second {
		t.Fatalf("jitter %s", j)
	}
	h, _ := scriptdecl.ParseCron("@daily")
	if j := scheduleJitter(h, time.UTC, b, "tidy"); j >= time.Minute {
		t.Fatalf("daily jitter %s", j)
	}
	next, err := nextTick("0 8 * * mon", "Australia/Sydney", b, "weekly", time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	syd, _ := scriptdecl.LoadZone("Australia/Sydney")
	if l := next.In(syd); l.Weekday() != time.Monday || l.Hour() != 8 || l.Minute() != 0 {
		t.Fatalf("next weekly: %s", l)
	}
}

// ctx.event's data: only the allow-listed keys of each type.
func TestHookDataAllowList(t *testing.T) {
	for typ := range hookData {
		if !scriptdecl.IsHookEventType(typ) {
			t.Errorf("%s: not a hook event type", typ)
		}
	}
	for _, typ := range scriptdecl.HookEventTypes {
		if _, ok := hookData[typ]; !ok {
			t.Errorf("%s: no allow-list", typ)
		}
	}
	if v := plainValue(map[string]any{"x": 1}); v != nil {
		t.Errorf("an object passed: %v", v)
	}
	if k := hookActorKind(&evRow{actor: "user", cause: &Cause{Kind: "script"}}); k != "script" {
		t.Errorf("caused by a script: %s", k)
	}
	if k := hookActorKind(&evRow{actor: "admin_override"}); k != "person" {
		t.Errorf("override: %s", k)
	}
}
