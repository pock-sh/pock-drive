package scriptapi

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// External review (2026-11), finding K: the automation guide still stated
// the chain's old shared limits (200 writes, 120 s of running for all runs
// together) after each run's allowance became fixed by its depth.
func TestXReviewAutomationGuideStatesTheChainLimits(t *testing.T) {
	b, err := os.ReadFile("../../../docs/scripts-automation.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, stale := range []string{"| writes | 200 |", "120 s of running, all runs together"} {
		if strings.Contains(doc, stale) {
			t.Errorf("docs/scripts-automation.md still says %q", stale)
		}
	}
	var writes, secs []string
	for d := 0; d <= ChainMaxDepth; d++ {
		writes = append(writes, fmt.Sprint(HopWrites(d)))
		secs = append(secs, fmt.Sprint(HopTime(120*time.Second, d).Seconds()))
	}
	for _, want := range []string{strings.Join(writes, ", "), fmt.Sprint(ChainMaxRuns), fmt.Sprint(MaxCallsPerRun)} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/scripts-automation.md does not state %q (from scriptapi)", want)
		}
	}
	t.Logf("per-depth writes %v, seconds %v", writes, secs)
}

// Finding L: list operations answer in different shapes; the reference
// says which, and that a page has to be followed.
func TestXReviewReferenceStatesListShapes(t *testing.T) {
	ref := Reference()
	for _, want := range []string{
		"`{items, next}`",       // drive.nodes.list: one page, follow next
		"`{tags}`",              // drive.tags.list: every tag, no page
		"a list, newest first",  // drive.files.versions: a bare list
		"`truncated`",           // files.text and db.query cut their answers
		"### Shapes of answers", // the section that says so
	} {
		if !strings.Contains(ref, want) {
			t.Errorf("the reference does not say %q", want)
		}
	}
}
