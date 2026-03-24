package prediction

import (
	"sync"
	"time"

	"github.com/healios/healios/internal/models"
)

const (
	// maxSamples is the number of metric samples to retain per series.
	maxSamples = 120
	// sampleInterval is the minimum time between retained samples.
	sampleInterval = 30 * time.Second
)

// serviceKey uniquely identifies a pod.
type serviceKey struct {
	Namespace string
	PodName   string
}

// MetricCollector stores per-pod time-series metric data in ring buffers.
type MetricCollector struct {
	mu      sync.RWMutex
	series  map[serviceKey]*models.ServiceMetrics
	maxSize int
}

// NewMetricCollector creates a new collector.
func NewMetricCollector() *MetricCollector {
	return &MetricCollector{
		series:  make(map[serviceKey]*models.ServiceMetrics),
		maxSize: maxSamples,
	}
}

// Record adds a metric snapshot from an incident to the time-series store.
func (c *MetricCollector) Record(incident *models.Incident) {
	key := serviceKey{Namespace: incident.Namespace, PodName: incident.PodName}
	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	sm, ok := c.series[key]
	if !ok {
		sm = &models.ServiceMetrics{
			Namespace:      incident.Namespace,
			PodName:        incident.PodName,
			DeploymentName: incident.DeploymentName,
		}
		c.series[key] = sm
	}

	// Throttle: skip if last update was too recent
	if !sm.LastUpdated.IsZero() && now.Sub(sm.LastUpdated) < sampleInterval {
		return
	}
	sm.LastUpdated = now

	m := incident.Metrics
	sample := func(val float64) models.MetricSample {
		return models.MetricSample{Timestamp: now, Value: val}
	}

	if m.MemUsageMiB > 0 {
		sm.MemUsage = appendCapped(sm.MemUsage, sample(float64(m.MemUsageMiB)), c.maxSize)
	}
	if m.CPUUsageMillicores > 0 {
		sm.CPUUsage = appendCapped(sm.CPUUsage, sample(float64(m.CPUUsageMillicores)), c.maxSize)
	}
	if m.DiskUsagePercent > 0 {
		sm.DiskUsage = appendCapped(sm.DiskUsage, sample(m.DiskUsagePercent), c.maxSize)
	}
	if m.RestartCount > 0 {
		sm.RestartCount = appendCapped(sm.RestartCount, sample(float64(m.RestartCount)), c.maxSize)
	}
}

// RecordSample records a single named metric value for a pod at the given time.
func (c *MetricCollector) RecordSample(namespace, podName, deployment, metric string, value float64, ts time.Time) {
	key := serviceKey{Namespace: namespace, PodName: podName}

	c.mu.Lock()
	defer c.mu.Unlock()

	sm, ok := c.series[key]
	if !ok {
		sm = &models.ServiceMetrics{
			Namespace:      namespace,
			PodName:        podName,
			DeploymentName: deployment,
		}
		c.series[key] = sm
	}
	sm.LastUpdated = ts

	s := models.MetricSample{Timestamp: ts, Value: value}
	switch metric {
	case "mem":
		sm.MemUsage = appendCapped(sm.MemUsage, s, c.maxSize)
	case "cpu":
		sm.CPUUsage = appendCapped(sm.CPUUsage, s, c.maxSize)
	case "disk":
		sm.DiskUsage = appendCapped(sm.DiskUsage, s, c.maxSize)
	case "restarts":
		sm.RestartCount = appendCapped(sm.RestartCount, s, c.maxSize)
	}
}

// GetAll returns a snapshot of all tracked services.
func (c *MetricCollector) GetAll() []*models.ServiceMetrics {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := make([]*models.ServiceMetrics, 0, len(c.series))
	for _, sm := range c.series {
		out = append(out, sm)
	}
	return out
}

// Get returns the metric series for a specific pod.
func (c *MetricCollector) Get(namespace, podName string) *models.ServiceMetrics {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.series[serviceKey{Namespace: namespace, PodName: podName}]
}

func appendCapped(slice []models.MetricSample, s models.MetricSample, max int) []models.MetricSample {
	slice = append(slice, s)
	if len(slice) > max {
		slice = slice[len(slice)-max:]
	}
	return slice
}
