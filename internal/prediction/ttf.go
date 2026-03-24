package prediction

import (
	"fmt"
	"math"
	"time"

	"github.com/healios/healios/internal/models"
)

// TTFResult is the time-to-failure prediction for one metric.
type TTFResult struct {
	MetricName     string
	TTFSeconds     float64
	TTFHuman       string
	CurrentValue   float64
	Threshold      float64
	TrendPerSecond float64
	Confidence     float64
	WillExceed     bool
}

// Threshold defines the failure boundary for a metric.
type Threshold struct {
	MetricName string
	Value      float64
}

// DefaultThresholds returns the built-in thresholds for each metric.
func DefaultThresholds() []Threshold {
	return []Threshold{
		{MetricName: "memory", Value: 512}, // MiB — typical OOM limit
		{MetricName: "cpu", Value: 1000},   // millicores — typical CPU limit
		{MetricName: "disk", Value: 90},    // percent — eviction threshold
		{MetricName: "restarts", Value: 5}, // restart count — CrashLoop threshold
	}
}

// CalculateTTF uses linear regression on recent samples to predict when
// the metric will exceed the given threshold.
func CalculateTTF(samples []models.MetricSample, threshold float64) TTFResult {
	n := len(samples)
	if n < 3 {
		return TTFResult{WillExceed: false}
	}

	// Use the first sample's timestamp as T0 for numerical stability
	t0 := samples[0].Timestamp

	// Compute linear regression: y = slope*x + intercept
	// where x = seconds since t0
	var sumX, sumY, sumXX, sumXY float64
	for _, s := range samples {
		x := s.Timestamp.Sub(t0).Seconds()
		y := s.Value
		sumX += x
		sumY += y
		sumXX += x * x
		sumXY += x * y
	}

	nf := float64(n)
	denom := nf*sumXX - sumX*sumX
	if math.Abs(denom) < 1e-12 {
		return TTFResult{
			CurrentValue: samples[n-1].Value,
			Threshold:    threshold,
			WillExceed:   false,
		}
	}

	slope := (nf*sumXY - sumX*sumY) / denom
	intercept := (sumY - slope*sumX) / nf

	lastVal := samples[n-1].Value
	lastX := samples[n-1].Timestamp.Sub(t0).Seconds()

	// R² goodness of fit
	meanY := sumY / nf
	var ssRes, ssTot float64
	for _, s := range samples {
		x := s.Timestamp.Sub(t0).Seconds()
		predicted := slope*x + intercept
		ssRes += (s.Value - predicted) * (s.Value - predicted)
		ssTot += (s.Value - meanY) * (s.Value - meanY)
	}
	rSquared := 0.0
	if ssTot > 1e-12 {
		rSquared = 1.0 - ssRes/ssTot
	}
	if rSquared < 0 {
		rSquared = 0
	}

	result := TTFResult{
		CurrentValue:   lastVal,
		Threshold:      threshold,
		TrendPerSecond: slope,
		Confidence:     rSquared,
	}

	// Only predict failure if trend is increasing toward threshold
	if slope <= 0 || lastVal >= threshold {
		if lastVal >= threshold {
			result.WillExceed = true
			result.TTFSeconds = 0
			result.TTFHuman = "now"
		}
		return result
	}

	// Time to threshold from current position
	secsToThreshold := (threshold - (slope*lastX + intercept)) / slope
	if secsToThreshold <= 0 {
		result.WillExceed = true
		result.TTFSeconds = 0
		result.TTFHuman = "now"
		return result
	}

	// Absolute TTF from now
	ttfFromNow := secsToThreshold - (time.Since(samples[n-1].Timestamp).Seconds())
	if ttfFromNow < 0 {
		ttfFromNow = 0
	}

	result.WillExceed = true
	result.TTFSeconds = ttfFromNow
	result.TTFHuman = formatDuration(ttfFromNow)

	return result
}

// CalculateAllTTF computes TTF for all metrics of a service using default thresholds.
func CalculateAllTTF(sm *models.ServiceMetrics) []TTFResult {
	thresholds := DefaultThresholds()
	var results []TTFResult

	for _, th := range thresholds {
		var samples []models.MetricSample
		switch th.MetricName {
		case "memory":
			samples = sm.MemUsage
		case "cpu":
			samples = sm.CPUUsage
		case "disk":
			samples = sm.DiskUsage
		case "restarts":
			samples = sm.RestartCount
		}

		r := CalculateTTF(samples, th.Value)
		r.MetricName = th.MetricName
		r.Threshold = th.Value
		if r.WillExceed && r.Confidence > 0.3 {
			results = append(results, r)
		}
	}

	return results
}

func formatDuration(secs float64) string {
	if secs <= 0 {
		return "now"
	}
	d := time.Duration(secs * float64(time.Second))
	if d < time.Minute {
		return fmt.Sprintf("~%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("~%dm", int(d.Minutes()))
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if m == 0 {
		return fmt.Sprintf("~%dh", h)
	}
	return fmt.Sprintf("~%dh %dm", h, m)
}
