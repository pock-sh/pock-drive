package core

import (
	"context"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// A called action's worker takes a run slot of its own (integration of F3's
// drive.actions.call with the slot accounting): a replica never has more
// live script workers than slots, so the memory arithmetic in
// docs/scripts.md ("Memory") holds with nested calls. Before, a nested call
// held no slot and every slot could carry two workers.
func TestCalledActionTakesASlot(t *testing.T) {
	ctx := context.Background()
	s := &Service{Scripts: &Scripts{slots: make(chan struct{}, 2), QueueWait: 20 * time.Millisecond,
		Automation: AutomationConfig{On: true, Slots: 1}}}
	live := func() int { return len(s.Scripts.slots) }

	// A click holds a slot; its call takes the other.
	s.Scripts.slots <- struct{}{}
	release, herr := s.takeCallSlot(ctx, true)
	if herr != nil || live() != 2 {
		t.Fatalf("a call beside one click: %v, %d slots held", herr, live())
	}
	// Every slot busy: a second call waits as a click would, then is refused
	// in the click's words.
	if _, herr := s.takeCallSlot(ctx, true); herr == nil || herr.Code != scriptexec.CodeUnavailable {
		t.Fatalf("a call with every slot busy: %v", herr)
	}
	// Past the call's deadline it never waits.
	dl, cancel := context.WithTimeout(ctx, time.Millisecond)
	defer cancel()
	time.Sleep(2 * time.Millisecond)
	if _, herr := s.takeCallSlot(dl, true); herr == nil || herr.Code != scriptexec.CodeTimeout {
		t.Fatalf("a call past its deadline: %v", herr)
	}
	release()
	<-s.Scripts.slots
	if live() != 0 {
		t.Fatalf("%d slots left held", live())
	}

	// No person: a hook holds automation's one slot; its call can't take
	// another (automation never takes the last slot, S-28).
	hook, ok := s.takeAutomationSlot()
	if !ok {
		t.Fatal("the hook took no slot")
	}
	if _, herr := s.takeCallSlot(ctx, false); herr == nil || herr.Code != scriptexec.CodeUnavailable {
		t.Fatalf("a hook's call with automation's only slot held: %v", herr)
	}
	hook()

	// Three slots, automation two: a hook and its call fit, in automation's
	// own pool (review B), and leave every click slot free; a third is
	// refused.
	s3 := &Service{Scripts: &Scripts{slots: make(chan struct{}, 3), Automation: AutomationConfig{On: true, Slots: 2}}}
	hook, ok = s3.takeAutomationSlot()
	call, herr := s3.takeCallSlot(ctx, false)
	if !ok || herr != nil || len(s3.Scripts.slots) != 0 || len(s3.Scripts.automationSem()) != 2 {
		t.Fatalf("hook and call on three slots: %v %v clicks %d automation %d", ok, herr, len(s3.Scripts.slots), len(s3.Scripts.automationSem()))
	}
	if _, herr := s3.takeCallSlot(ctx, false); herr == nil {
		t.Fatal("automation took more than its pool")
	}
	call()
	hook()
	if len(s3.Scripts.automationSem()) != 0 {
		t.Fatal("automation's slots left held")
	}
}
