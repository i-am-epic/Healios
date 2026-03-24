package prediction

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/healios/healios/internal/models"
)

// Engine is the prediction layer orchestrator. It collects metrics,
// detects anomalies, computes TTF, and emits predictions.
type Engine struct {
	collector *MetricCollector
	logger    *slog.Logger
}

// NewEngine creates a new prediction engine.
func NewEngine(logger *slog.Logger) *Engine {
	return &Engine{
		collector: NewMetricCollector(),
		logger:    logger,
	}
}

// Collector returns the underlying metric collector (for direct recording).
func (e *Engine) Collector() *MetricCollector { return e.collector }

// Ingest records an incident's metrics into the time-series store.
func (e *Engine) Ingest(incident *models.Incident) {
	e.collector.Record(incident)
}

// Predict scans all tracked services for anomalies and TTF predictions.
// Returns predictions only for services where a future failure is likely.
func (e *Engine) Predict(clusterName string) []*models.Prediction {
	allSeries := e.collector.GetAll()
	var predictions []*models.Prediction

	for _, sm := range allSeries {
		// Step 1: Anomaly detection
		anomalies := DetectAllAnomalies(sm)

		// Step 2: TTF calculation
		ttfResults := CalculateAllTTF(sm)

		// Combine: if we see both anomaly + TTF for the same metric, high confidence
		for _, ttf := range ttfResults {
			if !ttf.WillExceed || ttf.TTFSeconds <= 0 {
				continue
			}

			// Boost confidence if anomaly detected on same metric
			conf := ttf.Confidence
			for _, a := range anomalies {
				if a.MetricName == ttf.MetricName {
					conf = conf*0.6 + 0.4 // Blend: anomaly detection adds 40% confidence floor
					break
				}
			}

			// Map metric to predicted incident type
			incType, severity, rec := mapMetricToIncident(ttf)

			p := &models.Prediction{
				ID:             fmt.Sprintf("pred-%s", uuid.New().String()[:8]),
				ClusterName:    clusterName,
				Namespace:      sm.Namespace,
				PodName:        sm.PodName,
				PredictedType:  incType,
				Severity:       severity,
				TimeToFailure:  ttf.TTFHuman,
				TTFSeconds:     ttf.TTFSeconds,
				Confidence:     conf,
				CurrentValue:   ttf.CurrentValue,
				Threshold:      ttf.Threshold,
				TrendPerSecond: ttf.TrendPerSecond,
				Recommendation: rec,
				CreatedAt:      time.Now().UTC(),
			}

			predictions = append(predictions, p)
			e.logger.Info("prediction emitted",
				"id", p.ID,
				"pod", p.PodName,
				"type", p.PredictedType,
				"ttf", p.TimeToFailure,
				"confidence", fmt.Sprintf("%.0f%%", p.Confidence*100),
			)
		}
	}

	return predictions
}

// PredictForPod returns predictions for a specific pod.
func (e *Engine) PredictForPod(clusterName, namespace, podName string) []*models.Prediction {
	sm := e.collector.Get(namespace, podName)
	if sm == nil {
		return nil
	}

	all := e.Predict(clusterName)
	var filtered []*models.Prediction
	for _, p := range all {
		if p.Namespace == namespace && p.PodName == podName {
			filtered = append(filtered, p)
		}
	}
	return filtered
}

// EnrichConfidence adjusts a simulation confidence score using TTF data.
// If there are active predictions for the target pod, the score is weighted.
func (e *Engine) EnrichConfidence(incident *models.Incident, baseConfidence float64) float64 {
	sm := e.collector.Get(incident.Namespace, incident.PodName)
	if sm == nil {
		return baseConfidence
	}

	ttfResults := CalculateAllTTF(sm)
	if len(ttfResults) == 0 {
		return baseConfidence
	}

	// Find the most urgent TTF
	var minTTF float64 = 1e18
	for _, t := range ttfResults {
		if t.WillExceed && t.TTFSeconds < minTTF {
			minTTF = t.TTFSeconds
		}
	}

	// Urgency multiplier: shorter TTF = more confidence in acting now
	urgencyBoost := 0.0
	switch {
	case minTTF < 300: // < 5 min
		urgencyBoost = 0.10
	case minTTF < 1800: // < 30 min
		urgencyBoost = 0.05
	case minTTF < 7200: // < 2 hours
		urgencyBoost = 0.02
	}

	enriched := baseConfidence + urgencyBoost
	if enriched > 0.99 {
		enriched = 0.99
	}
	return enriched
}

func mapMetricToIncident(ttf TTFResult) (models.IncidentType, models.Severity, string) {
	switch ttf.MetricName {
	case "memory":
		return models.IncidentOOMKilled, models.SeverityHigh,
			fmt.Sprintf("Memory trending toward %0.fMi limit at +%.1fMi/min. Increase memory limit or investigate leak.",
				ttf.Threshold, ttf.TrendPerSecond*60)
	case "cpu":
		return models.IncidentCPUThrottle, models.SeverityMedium,
			fmt.Sprintf("CPU trending toward %0.fm throttle threshold at +%.1fm/min. Consider CPU limit increase.",
				ttf.Threshold, ttf.TrendPerSecond*60)
	case "disk":
		return models.IncidentDiskPressure, models.SeverityHigh,
			fmt.Sprintf("Disk usage trending toward %.0f%% at +%.2f%%/min. Clean unused images/logs.",
				ttf.Threshold, ttf.TrendPerSecond*60)
	case "restarts":
		return models.IncidentCrashLoopBackOff, models.SeverityCritical,
			fmt.Sprintf("Restart count accelerating toward %0.f. Investigate root cause before CrashLoopBackOff.",
				ttf.Threshold)
	default:
		return models.IncidentOOMKilled, models.SeverityMedium,
			"Resource trending toward failure threshold."
	}
}
