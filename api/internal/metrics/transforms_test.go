package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTransformMetrics(t *testing.T) {
	m := New()
	counter, err := m.TransformRuns.GetMetricWithLabelValues("done")
	if err != nil {
		t.Fatal(err)
	}
	counter.Inc()
	m.TransformRunSeconds.Observe(5)
	m.TransformStepSeconds.WithLabelValues("first", "first.copy", "done").Observe(2)
	m.TransformStepSeconds.WithLabelValues("second", "second.convert", "failed").Observe(3)
	m.TransformStepCacheHits.WithLabelValues("first", "first.copy").Inc()
	m.TransformStuckDeletes.Set(3)
	response := httptest.NewRecorder()
	m.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/metrics", nil))
	for _, line := range []string{
		`drive_transform_runs_total{state="done"} 1`,
		"drive_transform_stuck_deletions 3",
		`drive_transform_step_cache_hits_total{op="first.copy",provider="first"} 1`,
		"drive_transform_run_seconds_count 1",
		`drive_transform_step_seconds_sum{op="first.copy",provider="first",state="done"} 2`,
		`drive_transform_step_seconds_sum{op="second.convert",provider="second",state="failed"} 3`,
	} {
		if !strings.Contains(response.Body.String(), line+"\n") {
			t.Errorf("missing %s", line)
		}
	}
}
