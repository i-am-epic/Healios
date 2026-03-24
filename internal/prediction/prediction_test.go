package prediction

import (
	"testing"
	"time"

	"github.com/healios/healios/internal/models"
)

// ── Collector Tests ─────────────────────────────────────────────

func TestCollector_RecordAndGet(t *testing.T) {
	c := NewMetricCollector()
	inc := &models.Incident{
		Namespace:      "prod",
		PodName:        "api-1",
		DeploymentName: "api-deploy",
		Metrics: models.MetricSnapshot{
			MemUsageMiB:        400,
			CPUUsageMillicores: 300,
			DiskUsagePercent:   75.0,
			RestartCount:       2,
		},
	}

	c.Record(inc)
	sm := c.Get("prod", "api-1")
	if sm == nil {
		t.Fatal("expected service metrics, got nil")
	}
	if len(sm.MemUsage) != 1 {
		t.Fatalf("expected 1 mem sample, got %d", len(sm.MemUsage))
	}
	if sm.MemUsage[0].Value != 400 {
		t.Fatalf("expected mem value 400, got %f", sm.MemUsage[0].Value)
	}
	if sm.DeploymentName != "api-deploy" {
		t.Fatalf("expected deployment name api-deploy, got %s", sm.DeploymentName)
	}
}

func TestCollector_GetAll(t *testing.T) {
	c := NewMetricCollector()
	c.RecordSample("ns1", "pod1", "dep1", "mem", 100, time.Now())
	c.RecordSample("ns2", "pod2", "dep2", "cpu", 200, time.Now())

	all := c.GetAll()
	if len(all) != 2 {
		t.Fatalf("expected 2 services, got %d", len(all))
	}
}

func TestCollector_RingBuffer(t *testing.T) {
	c := &MetricCollector{
		series:  make(map[serviceKey]*models.ServiceMetrics),
		maxSize: 5,
	}

	now := time.Now()
	for i := 0; i < 10; i++ {
		c.RecordSample("ns1", "pod1", "dep1", "mem", float64(i*100), now.Add(time.Duration(i)*time.Minute))
	}

	sm := c.Get("ns1", "pod1")
	if len(sm.MemUsage) != 5 {
		t.Fatalf("expected 5 samples (capped), got %d", len(sm.MemUsage))
	}
	// Oldest should be sample 5 (value 500)
	if sm.MemUsage[0].Value != 500 {
		t.Fatalf("expected oldest sample value 500, got %f", sm.MemUsage[0].Value)
	}
}

// ── Anomaly Detector Tests ──────────────────────────────────────

func TestDetectAnomaly_NoAnomaly(t *testing.T) {
	// Stable series: no anomaly
	samples := makeSamples([]float64{100, 101, 99, 100, 102, 98, 101, 100})
	r := DetectAnomaly(samples, 0.3, 2.0)

	if r.IsAnomaly {
		t.Fatalf("expected no anomaly in stable series, got z=%.2f", r.ZScore)
	}
}

func TestDetectAnomaly_SpikeDetected(t *testing.T) {
	// Stable then sudden spike
	samples := makeSamples([]float64{100, 101, 99, 100, 102, 98, 101, 100, 500})
	r := DetectAnomaly(samples, 0.3, 2.0)

	if !r.IsAnomaly {
		t.Fatalf("expected anomaly for spike to 200, got z=%.2f", r.ZScore)
	}
	if r.ZScore <= 2.0 {
		t.Fatalf("expected z-score > 2.0, got %.2f", r.ZScore)
	}
}

func TestDetectAnomaly_TooFewSamples(t *testing.T) {
	samples := makeSamples([]float64{100, 200})
	r := DetectAnomaly(samples, 0.3, 2.0)

	if r.IsAnomaly {
		t.Fatal("expected no result for < 5 samples")
	}
}

func TestDetectAllAnomalies(t *testing.T) {
	sm := &models.ServiceMetrics{
		MemUsage: makeSamples([]float64{100, 101, 99, 100, 102, 98, 101, 100, 500}),
		CPUUsage: makeSamples([]float64{200, 201, 199, 200}), // too few
	}

	results := DetectAllAnomalies(sm)
	if len(results) != 1 {
		t.Fatalf("expected 1 anomaly (memory), got %d", len(results))
	}
	if results[0].MetricName != "memory" {
		t.Fatalf("expected memory anomaly, got %s", results[0].MetricName)
	}
}

// ── TTF Tests ───────────────────────────────────────────────────

func TestCalculateTTF_LinearGrowth(t *testing.T) {
	// Memory growing linearly: 100, 200, 300, 400 over 4 minutes
	now := time.Now()
	samples := []models.MetricSample{
		{Timestamp: now.Add(-3 * time.Minute), Value: 100},
		{Timestamp: now.Add(-2 * time.Minute), Value: 200},
		{Timestamp: now.Add(-1 * time.Minute), Value: 300},
		{Timestamp: now, Value: 400},
	}

	r := CalculateTTF(samples, 512)
	if !r.WillExceed {
		t.Fatal("expected WillExceed=true for linear growth toward 512")
	}
	if r.TTFSeconds <= 0 {
		t.Fatal("expected positive TTF")
	}
	// At ~100MiB/min, should take ~1.12 min to reach 512 from 400
	if r.TTFSeconds > 180 { // generous bound
		t.Fatalf("expected TTF < 3 min, got %.0f sec", r.TTFSeconds)
	}
	if r.Confidence < 0.9 {
		t.Fatalf("expected R² > 0.9 for perfect linear data, got %.2f", r.Confidence)
	}
}

func TestCalculateTTF_StableMetric(t *testing.T) {
	// Stable around 100 — should not predict exceeding 512
	now := time.Now()
	samples := []models.MetricSample{
		{Timestamp: now.Add(-3 * time.Minute), Value: 100},
		{Timestamp: now.Add(-2 * time.Minute), Value: 101},
		{Timestamp: now.Add(-1 * time.Minute), Value: 99},
		{Timestamp: now, Value: 100},
	}

	r := CalculateTTF(samples, 512)
	// The slope is ~0 so TTF should be huge or WillExceed=false
	if r.WillExceed && r.TTFSeconds < 3600 {
		t.Fatalf("stable metric should not predict near-term failure, got TTF=%.0f", r.TTFSeconds)
	}
}

func TestCalculateTTF_AlreadyExceeded(t *testing.T) {
	now := time.Now()
	samples := []models.MetricSample{
		{Timestamp: now.Add(-2 * time.Minute), Value: 500},
		{Timestamp: now.Add(-1 * time.Minute), Value: 510},
		{Timestamp: now, Value: 520},
	}

	r := CalculateTTF(samples, 512)
	if !r.WillExceed {
		t.Fatal("expected WillExceed=true when already above threshold")
	}
}

func TestCalculateTTF_TooFewSamples(t *testing.T) {
	samples := []models.MetricSample{
		{Timestamp: time.Now(), Value: 400},
	}
	r := CalculateTTF(samples, 512)
	if r.WillExceed {
		t.Fatal("expected no prediction with < 3 samples")
	}
}

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		secs     float64
		expected string
	}{
		{0, "now"},
		{-5, "now"},
		{45, "~45s"},
		{120, "~2m"},
		{1080, "~18m"},
		{3600, "~1h"},
		{7200, "~2h"},
		{5400, "~1h 30m"},
	}
	for _, tc := range tests {
		got := formatDuration(tc.secs)
		if got != tc.expected {
			t.Errorf("formatDuration(%.0f): got %q, want %q", tc.secs, got, tc.expected)
		}
	}
}

// ── Engine Tests ────────────────────────────────────────────────

func TestEngine_EnrichConfidence_NoData(t *testing.T) {
	e := NewEngine(nil)
	inc := &models.Incident{Namespace: "ns1", PodName: "pod1"}
	result := e.EnrichConfidence(inc, 0.85)
	if result != 0.85 {
		t.Fatalf("expected unchanged confidence 0.85, got %.2f", result)
	}
}

// ── Helpers ─────────────────────────────────────────────────────

func makeSamples(values []float64) []models.MetricSample {
	now := time.Now()
	samples := make([]models.MetricSample, len(values))
	for i, v := range values {
		samples[i] = models.MetricSample{
			Timestamp: now.Add(time.Duration(i-len(values)) * time.Minute),
			Value:     v,
		}
	}
	return samples
}
