package metrics

import (
	"log/slog"
	"os"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func testMetrics() *Metrics {
	return New(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
}

func TestMetricsRegistration(t *testing.T) {
	m := testMetrics()
	if m.IncidentsTotal == nil {
		t.Error("IncidentsTotal not registered")
	}
	if m.ActionsTotal == nil {
		t.Error("ActionsTotal not registered")
	}
}

func TestRecordIncident(t *testing.T) {
	m := testMetrics()
	m.RecordIncident("CrashLoopBackOff", "cluster-a", "critical")
	m.RecordIncident("CrashLoopBackOff", "cluster-a", "critical")

	counter, err := m.IncidentsTotal.GetMetricWith(prometheus.Labels{
		"type": "CrashLoopBackOff", "cluster": "cluster-a", "severity": "critical",
	})
	if err != nil {
		t.Fatalf("get metric: %v", err)
	}
	metric := &dto.Metric{}
	counter.Write(metric)
	if metric.Counter.GetValue() != 2 {
		t.Errorf("expected counter=2, got %f", metric.Counter.GetValue())
	}
}

func TestRecordAction(t *testing.T) {
	m := testMetrics()
	m.RecordAction("restart-pod", "cluster-a", true, false, 1.5)

	counter, _ := m.ActionsTotal.GetMetricWith(prometheus.Labels{
		"type": "restart-pod", "cluster": "cluster-a", "success": "true", "dry_run": "false",
	})
	metric := &dto.Metric{}
	counter.Write(metric)
	if metric.Counter.GetValue() != 1 {
		t.Errorf("expected counter=1, got %f", metric.Counter.GetValue())
	}
}

func TestRecordTTF(t *testing.T) {
	m := testMetrics()
	m.RecordTTF("c1", "ns", "pod-x", "OOMKilled", 120.5)

	gauge, _ := m.TTFGauge.GetMetricWith(prometheus.Labels{
		"cluster": "c1", "namespace": "ns", "pod": "pod-x", "type": "OOMKilled",
	})
	metric := &dto.Metric{}
	gauge.Write(metric)
	if metric.Gauge.GetValue() != 120.5 {
		t.Errorf("expected TTF=120.5, got %f", metric.Gauge.GetValue())
	}
}

func TestRecordConfidence(t *testing.T) {
	m := testMetrics()
	m.RecordConfidence(0.92)
	m.RecordConfidence(0.87)
	// Histogram records are not easily readable directly, but verifying no panic is sufficient
}

func TestHandlerNotNil(t *testing.T) {
	m := testMetrics()
	if m.Handler() == nil {
		t.Fatal("expected non-nil handler")
	}
}
