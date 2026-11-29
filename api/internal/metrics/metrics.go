// Package metrics holds the API's Prometheus series.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type M struct {
	reg                    *prometheus.Registry
	Requests               *prometheus.CounterVec
	Duration               *prometheus.HistogramVec
	Events                 *prometheus.CounterVec
	Jobs                   *prometheus.CounterVec
	TransformRuns          *prometheus.CounterVec
	TransformStuckDeletes  prometheus.Gauge
	TransformStepCacheHits *prometheus.CounterVec
	TransformStepSeconds   *prometheus.HistogramVec
	TransformRunSeconds    prometheus.Histogram
	TransformWaitSeconds   prometheus.Histogram
	TransformCacheHits     prometheus.Counter
	SSEClients             prometheus.Gauge
	Access                 *prometheus.CounterVec
	// Databases: no node or actor labels (those are in the operations log).
	DatabaseOps         *prometheus.CounterVec
	DatabaseRefusals    *prometheus.CounterVec
	DatabaseQueueWait   prometheus.Histogram
	DatabaseRunSeconds  *prometheus.HistogramVec
	DatabaseInflight    *prometheus.GaugeVec
	DatabaseReads       *prometheus.CounterVec
	DatabaseReadSeconds prometheus.Histogram
}

// OnDatabaseOp counts one database write attempt (kind: transaction, edit,
// migrate, create, statements, settings; outcome: committed, replayed,
// conflict, refused, error; reason: an error code, for refusals and errors).
func (m *M) OnDatabaseOp(kind, outcome, reason string, queueSeconds, runSeconds float64) {
	m.DatabaseOps.WithLabelValues(kind, outcome).Inc()
	if outcome == "refused" || outcome == "error" || outcome == "conflict" {
		m.DatabaseRefusals.WithLabelValues(reason).Inc()
	}
	m.DatabaseQueueWait.Observe(queueSeconds)
	m.DatabaseRunSeconds.WithLabelValues(kind).Observe(runSeconds)
}

func (m *M) OnDatabaseRead(outcome string, seconds float64) {
	m.DatabaseReads.WithLabelValues(outcome).Inc()
	m.DatabaseReadSeconds.Observe(seconds)
}

func (m *M) OnDatabaseInflight(state string, delta int) {
	m.DatabaseInflight.WithLabelValues(state).Add(float64(delta))
}

func New() *M {
	m := &M{
		reg: prometheus.NewRegistry(),
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_http_requests_total", Help: "HTTP requests by route and status."},
			[]string{"route", "method", "code"}),
		Duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "drive_http_request_seconds", Help: "HTTP request latency.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5}}, []string{"route"}),
		Events: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_events_total", Help: "Events recorded by type."},
			[]string{"type", "routine"}),
		Jobs: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_api_jobs_total", Help: "API-run jobs by kind and outcome."},
			[]string{"kind", "outcome"}),
		TransformRuns:          prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_transform_runs_total", Help: "Completed inline runs by state."}, []string{"state"}),
		TransformStuckDeletes:  prometheus.NewGauge(prometheus.GaugeOpts{Name: "drive_transform_stuck_deletions", Help: "Queued transform object deletions with at least one failed attempt."}),
		TransformStepCacheHits: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_transform_step_cache_hits_total", Help: "Worker steps served from cached results."}, []string{"provider", "op"}),
		TransformStepSeconds:   prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "drive_transform_step_seconds", Help: "Elapsed worker time per completed step."}, []string{"provider", "op", "state"}),
		TransformRunSeconds:    prometheus.NewHistogram(prometheus.HistogramOpts{Name: "drive_transform_run_seconds", Help: "Elapsed worker time per completed run."}),
		TransformWaitSeconds:   prometheus.NewHistogram(prometheus.HistogramOpts{Name: "drive_transform_wait_seconds", Help: "Time readers spent awaiting inline builds."}),
		TransformCacheHits:     prometheus.NewCounter(prometheus.CounterOpts{Name: "drive_transform_cache_hits_total", Help: "Generated opens served from completed results."}),
		SSEClients:             prometheus.NewGauge(prometheus.GaugeOpts{Name: "drive_sse_clients", Help: "Connected live-update streams."}),
		Access: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_access_decisions_total", Help: "Service-access decisions by outcome."},
			[]string{"outcome"}),
		// No account, path or token labels: those are in the event log.
		DatabaseOps: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_database_operations_total", Help: "Database write attempts by kind and outcome."},
			[]string{"kind", "outcome"}),
		DatabaseRefusals: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_database_refusals_total", Help: "Database writes that did not commit, by reason (error code)."},
			[]string{"reason"}),
		DatabaseQueueWait: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "drive_database_queue_wait_seconds", Help: "Time a database write waited for a private copy.",
			Buckets: []float64{.001, .01, .05, .1, .25, .5, 1, 2.5, 5, 10}}),
		DatabaseRunSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "drive_database_transaction_seconds", Help: "Time a database write held a private copy (all attempts).",
			Buckets: []float64{.01, .05, .1, .25, .5, 1, 2.5, 5, 10, 15}}, []string{"kind"}),
		DatabaseInflight: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "drive_database_inflight", Help: "Database writes on this replica, queued or running."},
			[]string{"state"}),
		DatabaseReads: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "drive_database_reads_total", Help: "Database reads (info, query, rows) by outcome."},
			[]string{"outcome"}),
		DatabaseReadSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "drive_database_read_seconds", Help: "Database read latency.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5}}),
	}
	m.reg.MustRegister(m.DatabaseOps, m.DatabaseRefusals, m.DatabaseQueueWait, m.DatabaseRunSeconds, m.DatabaseInflight, m.DatabaseReads, m.DatabaseReadSeconds, m.TransformStuckDeletes, m.TransformStepCacheHits, m.TransformStepSeconds, m.TransformRuns, m.TransformRunSeconds, m.TransformWaitSeconds, m.TransformCacheHits, m.Requests, m.Duration, m.Events, m.Jobs, m.SSEClients, m.Access,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

func (m *M) Handler() http.Handler { return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{}) }

func (m *M) OnEvent(typ string, routine bool) {
	r := "false"
	if routine {
		r = "true"
	}
	m.Events.WithLabelValues(typ, r).Inc()
}

func (m *M) OnJob(kind, outcome string) { m.Jobs.WithLabelValues(kind, outcome).Inc() }
