package rules

import (
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/healios/healios/internal/models"
)

// OOMKillRule detects OOMKilled pods and proposes memory limit increases.
type OOMKillRule struct{}

func (r *OOMKillRule) Name() string { return "oom-kill-detector" }

func (r *OOMKillRule) Evaluate(incident *models.Incident) (*models.ProposedAction, bool) {
	if incident.Type != models.IncidentOOMKilled {
		return nil, false
	}

	currentLimit := incident.Metrics.MemLimitMiB
	if currentLimit == 0 {
		currentLimit = 512 // default assumption
	}

	observedUsage := incident.Metrics.MemUsageMiB
	if observedUsage == 0 {
		// If usage is missing, assume near-limit memory pressure.
		observedUsage = int64(float64(currentLimit) * 0.95)
	}

	// Use whichever is safer: +30% from current limit, or +35% headroom above observed usage.
	fromLimit := int64(float64(currentLimit) * 1.30)
	fromUsage := int64(math.Ceil(float64(observedUsage) * 1.35))
	newLimit := fromLimit
	if fromUsage > newLimit {
		newLimit = fromUsage
	}

	return &models.ProposedAction{
		ID:          uuid.New().String(),
		IncidentID:  incident.ID,
		Type:        models.ActionIncreaseMemLimit,
		Description: fmt.Sprintf("Increase memory limit from %dMi to %dMi (usage-aware sizing)", currentLimit, newLimit),
		Parameters: map[string]interface{}{
			"currentLimitMiB": currentLimit,
			"observedUsageMiB": observedUsage,
			"newLimitMiB":     newLimit,
			"namespace":       incident.Namespace,
			"podName":         incident.PodName,
			"deploymentName":  incident.DeploymentName,
		},
		CreatedAt: time.Now().UTC(),
	}, true
}

// CrashLoopRule detects CrashLoopBackOff and proposes pod restart.
type CrashLoopRule struct{}

func (r *CrashLoopRule) Name() string { return "crashloop-detector" }

func (r *CrashLoopRule) Evaluate(incident *models.Incident) (*models.ProposedAction, bool) {
	if incident.Type != models.IncidentCrashLoopBackOff {
		return nil, false
	}

	if incident.Metrics.RestartCount < 3 {
		return nil, false
	}

	return &models.ProposedAction{
		ID:          uuid.New().String(),
		IncidentID:  incident.ID,
		Type:        models.ActionRestartPod,
		Description: fmt.Sprintf("Restart pod %s (restart count: %d, CrashLoopBackOff)", incident.PodName, incident.Metrics.RestartCount),
		Parameters: map[string]interface{}{
			"namespace":    incident.Namespace,
			"podName":      incident.PodName,
			"restartCount": incident.Metrics.RestartCount,
		},
		CreatedAt: time.Now().UTC(),
	}, true
}

// CPUThrottleRule detects high CPU throttling and proposes CPU limit increases.
type CPUThrottleRule struct{}

func (r *CPUThrottleRule) Name() string { return "cpu-throttle-detector" }

func (r *CPUThrottleRule) Evaluate(incident *models.Incident) (*models.ProposedAction, bool) {
	if incident.Type != models.IncidentCPUThrottle {
		return nil, false
	}

	if incident.Metrics.CPUThrottlePercent < 80 {
		return nil, false
	}

	currentLimit := incident.Metrics.CPULimitMillicores
	if currentLimit == 0 {
		currentLimit = 500
	}
	newLimit := int64(float64(currentLimit) * 1.20) // increase by 20%

	return &models.ProposedAction{
		ID:          uuid.New().String(),
		IncidentID:  incident.ID,
		Type:        models.ActionIncreaseCPULimit,
		Description: fmt.Sprintf("Increase CPU limit from %dm to %dm (+20%%)", currentLimit, newLimit),
		Parameters: map[string]interface{}{
			"currentLimitMillicores": currentLimit,
			"newLimitMillicores":     newLimit,
			"namespace":              incident.Namespace,
			"podName":                incident.PodName,
			"deploymentName":         incident.DeploymentName,
		},
		CreatedAt: time.Now().UTC(),
	}, true
}

// ImagePullBackOffRule detects image pull failures and proposes a rollback.
type ImagePullBackOffRule struct{}

func (r *ImagePullBackOffRule) Name() string { return "imagepull-detector" }

func (r *ImagePullBackOffRule) Evaluate(incident *models.Incident) (*models.ProposedAction, bool) {
	if incident.Type != models.IncidentImagePullBackOff {
		return nil, false
	}

	if incident.Metrics.ImagePullErrors < 1 {
		return nil, false
	}

	return &models.ProposedAction{
		ID:          uuid.New().String(),
		IncidentID:  incident.ID,
		Type:        models.ActionRollback,
		Description: fmt.Sprintf("Rollback deployment %s — image pull failing (%d errors)", incident.DeploymentName, incident.Metrics.ImagePullErrors),
		Parameters: map[string]interface{}{
			"namespace":       incident.Namespace,
			"deploymentName":  incident.DeploymentName,
			"imagePullErrors": incident.Metrics.ImagePullErrors,
		},
		CreatedAt: time.Now().UTC(),
	}, true
}

// NodeNotReadyRule detects nodes in NotReady state and proposes cordon + reschedule.
type NodeNotReadyRule struct{}

func (r *NodeNotReadyRule) Name() string { return "node-notready-detector" }

func (r *NodeNotReadyRule) Evaluate(incident *models.Incident) (*models.ProposedAction, bool) {
	if incident.Type != models.IncidentNodeNotReady {
		return nil, false
	}

	return &models.ProposedAction{
		ID:          uuid.New().String(),
		IncidentID:  incident.ID,
		Type:        models.ActionCordonNode,
		Description: fmt.Sprintf("Cordon node and reschedule pods from %s (condition: %s)", incident.PodName, incident.Metrics.NodeCondition),
		Parameters: map[string]interface{}{
			"namespace":     incident.Namespace,
			"podName":       incident.PodName,
			"nodeCondition": incident.Metrics.NodeCondition,
		},
		CreatedAt: time.Now().UTC(),
	}, true
}

// DiskPressureRule detects disk pressure on nodes and proposes cleanup.
type DiskPressureRule struct{}

func (r *DiskPressureRule) Name() string { return "disk-pressure-detector" }

func (r *DiskPressureRule) Evaluate(incident *models.Incident) (*models.ProposedAction, bool) {
	if incident.Type != models.IncidentDiskPressure {
		return nil, false
	}

	if incident.Metrics.DiskUsagePercent < 85 {
		return nil, false
	}

	return &models.ProposedAction{
		ID:          uuid.New().String(),
		IncidentID:  incident.ID,
		Type:        models.ActionCleanDisk,
		Description: fmt.Sprintf("Clean unused images & logs on node — disk at %.0f%%", incident.Metrics.DiskUsagePercent),
		Parameters: map[string]interface{}{
			"namespace":        incident.Namespace,
			"podName":          incident.PodName,
			"diskUsagePercent": incident.Metrics.DiskUsagePercent,
		},
		CreatedAt: time.Now().UTC(),
	}, true
}

// ReadinessProbeRule detects readiness probe failures and proposes a pod restart.
type ReadinessProbeRule struct{}

func (r *ReadinessProbeRule) Name() string { return "readiness-probe-detector" }

func (r *ReadinessProbeRule) Evaluate(incident *models.Incident) (*models.ProposedAction, bool) {
	if incident.Type != models.IncidentReadinessProbeFail {
		return nil, false
	}

	if incident.Metrics.ProbeFailCount < 3 {
		return nil, false
	}

	return &models.ProposedAction{
		ID:          uuid.New().String(),
		IncidentID:  incident.ID,
		Type:        models.ActionRestartPod,
		Description: fmt.Sprintf("Restart pod %s — readiness probe failed %d times", incident.PodName, incident.Metrics.ProbeFailCount),
		Parameters: map[string]interface{}{
			"namespace":      incident.Namespace,
			"podName":        incident.PodName,
			"probeFailCount": incident.Metrics.ProbeFailCount,
		},
		CreatedAt: time.Now().UTC(),
	}, true
}
