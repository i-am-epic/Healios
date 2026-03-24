package prediction

import (
	"math"

	"github.com/healios/healios/internal/models"
)

// AnomalyResult is the output of anomaly detection on a metric series.
type AnomalyResult struct {
	IsAnomaly  bool
	ZScore     float64
	EWMA       float64
	StdDev     float64
	LastValue  float64
	MetricName string
}

// DetectAnomaly runs EWMA-based anomaly detection on a time-series.
// Alpha controls the smoothing factor (higher = more weight on recent values).
// Threshold is the z-score above which a point is considered anomalous.
func DetectAnomaly(samples []models.MetricSample, alpha, threshold float64) AnomalyResult {
	n := len(samples)
	if n < 5 {
		return AnomalyResult{}
	}

	// Calculate EWMA and EWMA-based variance up to n-2,
	// then score the last point against the prior model.
	ewma := samples[0].Value
	ewmaVar := 0.0

	for i := 1; i < n-1; i++ {
		v := samples[i].Value
		diff := v - ewma
		ewmaVar = alpha*(diff*diff) + (1-alpha)*ewmaVar
		ewma = alpha*v + (1-alpha)*ewma
	}

	stdDev := math.Sqrt(ewmaVar)
	lastVal := samples[n-1].Value

	if stdDev < 1e-9 {
		// No variance — can't detect anomaly
		return AnomalyResult{
			EWMA:      ewma,
			StdDev:    stdDev,
			LastValue: lastVal,
		}
	}

	zScore := (lastVal - ewma) / stdDev
	isAnomaly := math.Abs(zScore) > threshold

	return AnomalyResult{
		IsAnomaly: isAnomaly,
		ZScore:    zScore,
		EWMA:      ewma,
		StdDev:    stdDev,
		LastValue: lastVal,
	}
}

// DetectAllAnomalies checks all metric streams for a service and returns anomalies found.
func DetectAllAnomalies(sm *models.ServiceMetrics) []AnomalyResult {
	const alpha = 0.3
	const threshold = 2.0

	var results []AnomalyResult

	check := func(samples []models.MetricSample, name string) {
		r := DetectAnomaly(samples, alpha, threshold)
		r.MetricName = name
		if r.IsAnomaly {
			results = append(results, r)
		}
	}

	check(sm.MemUsage, "memory")
	check(sm.CPUUsage, "cpu")
	check(sm.DiskUsage, "disk")
	check(sm.RestartCount, "restarts")

	return results
}
