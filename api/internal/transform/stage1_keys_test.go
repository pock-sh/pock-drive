package transform

import "testing"

func TestStage1Keys(t *testing.T) {
	p := mustPlan(t, chain(graph(true)), registry(), inputs(), "")
	want := []string{
		"c1c94138880e820f213b513c498cb81a506f8578c48cda00f481aab7f1b4cafa",
		"6f4829863fc3047f0a116e534648354dbdaecb87970de30da9affdffd53de0a8",
		"1095c41e451fb5c7a14bc83470135af110a300747911fc69f67df9412f01f33b",
	}
	for i, got := range []string{p.Steps[0].Key, p.Steps[1].Key, p.Key} {
		if got != want[i] {
			t.Errorf("key %d = %s, want %s", i, got, want[i])
		}
	}
}
