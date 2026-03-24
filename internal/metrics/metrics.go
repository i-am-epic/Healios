package metrics

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds all Prometheus metric collectors for Healios.
type Metrics struct {
	IncidentsTotal   *prometheus.CounterVec
	ActionsTotal     *prometheus.CounterVec
	ActionLatency    *prometheus.HistogramVec
	PredictionsGauge *prometheus.GaugeVec
	ConfidenceHist   prometheus.Histogram
	TTFGauge         *prometheus.GaugeVec
	GuardrailBlocks  *prometheus.CounterVec
	EventBusSize     prometheus.Gauge
	registry         *prometheus.Registry
	logger           *slog.Logger
}

// New creates and registers all Healios Prometheus metrics.
func New(logger *slog.Logger) *Metrics {
	reg := prometheus.NewRegistry()
	// Include default Go + process collectors
	reg.MustRegister(prometheus.NewGoCollector())
	reg.MustRegister(prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))

	m := &Metrics{
		IncidentsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "healios",
			Name:      "incidents_total",
			Help:      "Total number of incidents detected, by type, cluster, severity.",
		}, []string{"type", "cluster", "severity"}),

		ActionsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "healios",
			Name:      "actions_total",
			Help:      "Total number of actions executed, by type, cluster, success.",
		}, []string{"type", "cluster", "success", "dry_run"}),

		ActionLatency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "healios",
			Name:      "action_latency_seconds",
			Help:      "Action execution latency in seconds.",
			Buckets:   prometheus.DefBuckets,
		}, []string{"type", "cluster"}),

		PredictionsGauge: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "healios",
			Name:      "active_predictions",
			Help:      "Number of active predictions, by cluster.",
		}, []string{"cluster"}),

		ConfidenceHist: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "healios",
			Name:      "action_confidence",
			Help:      "Distribution of action confidence scores.",
			Buckets:   []float64{0.5, 0.6, 0.7, 0.8, 0.85, 0.9, 0.95, 1.0},
		}),

		TTFGauge: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "healios",
			Name:      "ttf_seconds",
			Help:      "Time-to-failure prediction in seconds, by pod and type.",
		}, []string{"cluster", "namespace", "pod", "type"}),

		GuardrailBlocks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "healios",
			Name:      "guardrail_blocks_total",
			Help:      "Total actions blocked by guardrails, by guardrail name.",
		}, []string{"guardrail", "cluster"}),

		EventBusSize: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "healios",
			Name:      "event_bus_size",
			Help:      "Current number of items in the event bus channel.",
		}),

		registry: reg,
		logger:   logger,
	}

	reg.MustRegister(m.IncidentsTotal)
	reg.MustRegister(m.ActionsTotal)
	reg.MustRegister(m.ActionLatency)
	reg.MustRegister(m.PredictionsGauge)
	reg.MustRegister(m.ConfidenceHist)
	reg.MustRegister(m.TTFGauge)
	reg.MustRegister(m.GuardrailBlocks)
	reg.MustRegister(m.EventBusSize)

	return m
}

// Handler returns the HTTP handler serving Prometheus metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Serve starts the metrics HTTP server on the given port and path.
func (m *Metrics) Serve(port int, path string) *http.Server {
	mux := http.NewServeMux()
	mux.Handle(path, m.Handler())
	srv := &http.Server{
		Addr:    fmt.Sprintf(":%d", port),
		Handler: mux,
	}
	go func() {
		m.logger.Info("metrics server starting", "port", port, "path", path)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			m.logger.Error("metrics server failed", "error", err)
		}
	}()
	return srv
}

// RecordIncident increments the incident counter.
func (m *Metrics) RecordIncident(incType, cluster, severity string) {
	m.IncidentsTotal.With(prometheus.Labels{
		"type": incType, "cluster": cluster, "severity": severity,
	}).Inc()
}

// RecordAction increments the action counter and records latency.
func (m *Metrics) RecordAction(actionType, cluster string, success, dryRun bool, latencySeconds float64) {
	m.ActionsTotal.With(prometheus.Labels{
		"type": actionType, "cluster": cluster,
		"success": fmt.Sprintf("%t", success), "dry_run": fmt.Sprintf("%t", dryRun),
	}).Inc()
	m.ActionLatency.With(prometheus.Labels{
		"type": actionType, "cluster": cluster,
	}).Observe(latencySeconds)
}

// RecordConfidence records a confidence value in the histogram.
func (m *Metrics) RecordConfidence(score float64) {
	m.ConfidenceHist.Observe(score)
}

// RecordTTF sets the TTF gauge for a specific pod.
func (m *Metrics) RecordTTF(cluster, namespace, pod, predType string, ttfSeconds float64) {
	m.TTFGauge.With(prometheus.Labels{
		"cluster": cluster, "namespace": namespace, "pod": pod, "type": predType,
	}).Set(ttfSeconds)
}

// RecordGuardrailBlock increments the guardrail block counter.
func (m *Metrics) RecordGuardrailBlock(guardrail, cluster string) {
	m.GuardrailBlocks.With(prometheus.Labels{
		"guardrail": guardrail, "cluster": cluster,
	}).Inc()
}
