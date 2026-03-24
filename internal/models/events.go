package models

import "time"

// Severity levels for incidents.
type Severity string

const (
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
)

// IncidentType represents the kind of Kubernetes failure detected.
type IncidentType string

const (
	IncidentOOMKilled          IncidentType = "OOMKilled"
	IncidentCrashLoopBackOff   IncidentType = "CrashLoopBackOff"
	IncidentCPUThrottle        IncidentType = "CPUThrottle"
	IncidentImagePullBackOff   IncidentType = "ImagePullBackOff"
	IncidentNodeNotReady       IncidentType = "NodeNotReady"
	IncidentDiskPressure       IncidentType = "DiskPressure"
	IncidentReadinessProbeFail IncidentType = "ReadinessProbeFail"
)

// ActionType represents what Healios can do to fix an incident.
type ActionType string

const (
	ActionIncreaseMemLimit ActionType = "increase-mem-limit"
	ActionIncreaseCPULimit ActionType = "increase-cpu-limit"
	ActionRestartPod       ActionType = "restart-pod"
	ActionScaleUp          ActionType = "scale-up"
	ActionScaleDown        ActionType = "scale-down"
	ActionRollback         ActionType = "rollback"
	ActionCordonNode       ActionType = "cordon-node"
	ActionCleanDisk        ActionType = "clean-disk"
)

// Incident represents a detected Kubernetes failure event.
type Incident struct {
	ID             string         `json:"id"`
	ClusterName    string         `json:"clusterName"`
	Namespace      string         `json:"namespace"`
	PodName        string         `json:"podName"`
	ContainerName  string         `json:"containerName"`
	DeploymentName string         `json:"deploymentName"`
	Type           IncidentType   `json:"type"`
	Severity       Severity       `json:"severity"`
	DetectedAt     time.Time      `json:"detectedAt"`
	Metrics        MetricSnapshot `json:"metrics"`
	Message        string         `json:"message"`
	// PodLogs contains recent container logs fetched at incident time for AI analysis.
	PodLogs string `json:"podLogs,omitempty"`
}

// MetricSnapshot captures resource metrics at the time of an incident.
type MetricSnapshot struct {
	CPUUsageMillicores int64   `json:"cpuUsageMillicores"`
	CPULimitMillicores int64   `json:"cpuLimitMillicores"`
	CPUThrottlePercent float64 `json:"cpuThrottlePercent"`
	MemUsageMiB        int64   `json:"memUsageMiB"`
	MemLimitMiB        int64   `json:"memLimitMiB"`
	RestartCount       int32   `json:"restartCount"`
	PodPhase           string  `json:"podPhase"`
	ImagePullErrors    int32   `json:"imagePullErrors,omitempty"`
	DiskUsagePercent   float64 `json:"diskUsagePercent,omitempty"`
	ProbeFailCount     int32   `json:"probeFailCount,omitempty"`
	NodeCondition      string  `json:"nodeCondition,omitempty"`
}

// ProposedAction is a fix that Healios wants to apply.
type ProposedAction struct {
	ID              string                 `json:"id"`
	IncidentID      string                 `json:"incidentId"`
	Type            ActionType             `json:"type"`
	Description     string                 `json:"description"`
	Parameters      map[string]interface{} `json:"parameters"`
	ConfidenceScore float64                `json:"confidenceScore"`
	SimulationID    string                 `json:"simulationId"`
	DryRun          bool                   `json:"dryRun"`
	CreatedAt       time.Time              `json:"createdAt"`
}

// ActionResult is the outcome after an action is applied (or dry-run logged).
type ActionResult struct {
	ID         string    `json:"id"`
	ActionID   string    `json:"actionId"`
	Success    bool      `json:"success"`
	DryRun     bool      `json:"dryRun"`
	Message    string    `json:"message"`
	AppliedAt  time.Time `json:"appliedAt"`
	RollbackID string    `json:"rollbackId,omitempty"`
}

// SimulationRequest is sent to the Python simulation service.
type SimulationRequest struct {
	IncidentID string         `json:"incidentId"`
	Incident   Incident       `json:"incident"`
	Action     ProposedAction `json:"action"`
}

// SimulationResult comes back from the Python simulation service.
type SimulationResult struct {
	SimulationID     string  `json:"simulationId"`
	IncidentID       string  `json:"incidentId"`
	ConfidenceScore  float64 `json:"confidenceScore"`
	PredictedOutcome string  `json:"predictedOutcome"`
	RiskScore        float64 `json:"riskScore"`
	CascadeRisk      bool    `json:"cascadeRisk"`
	Explanation      string  `json:"explanation"`
}

// Prediction represents a predicted future failure before it happens.
type Prediction struct {
	ID             string       `json:"id"`
	ClusterName    string       `json:"clusterName"`
	Namespace      string       `json:"namespace"`
	PodName        string       `json:"podName"`
	PredictedType  IncidentType `json:"predictedType"`
	Severity       Severity     `json:"severity"`
	TimeToFailure  string       `json:"timeToFailure"`
	TTFSeconds     float64      `json:"ttfSeconds"`
	Confidence     float64      `json:"confidence"`
	CurrentValue   float64      `json:"currentValue"`
	Threshold      float64      `json:"threshold"`
	TrendPerSecond float64      `json:"trendPerSecond"`
	Recommendation string       `json:"recommendation"`
	CreatedAt      time.Time    `json:"createdAt"`
}

// MetricSample is a single timestamped metric reading for time-series tracking.
type MetricSample struct {
	Timestamp time.Time `json:"timestamp"`
	Value     float64   `json:"value"`
}

// ServiceMetrics holds the current time-series state for one service/pod.
type ServiceMetrics struct {
	Namespace      string         `json:"namespace"`
	PodName        string         `json:"podName"`
	DeploymentName string         `json:"deploymentName"`
	MemUsage       []MetricSample `json:"memUsage"`
	CPUUsage       []MetricSample `json:"cpuUsage"`
	DiskUsage      []MetricSample `json:"diskUsage"`
	RestartCount   []MetricSample `json:"restartCount"`
	LastUpdated    time.Time      `json:"lastUpdated"`
}
