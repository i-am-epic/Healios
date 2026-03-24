"""Pydantic models matching the Go models for cross-service communication."""

from datetime import datetime
from enum import Enum
from pydantic import BaseModel


class IncidentType(str, Enum):
    OOM_KILLED = "OOMKilled"
    CRASH_LOOP_BACK_OFF = "CrashLoopBackOff"
    CPU_THROTTLE = "CPUThrottle"
    IMAGE_PULL_BACK_OFF = "ImagePullBackOff"
    NODE_NOT_READY = "NodeNotReady"
    DISK_PRESSURE = "DiskPressure"
    READINESS_PROBE_FAIL = "ReadinessProbeFail"


class Severity(str, Enum):
    LOW = "low"
    MEDIUM = "medium"
    HIGH = "high"
    CRITICAL = "critical"


class ActionType(str, Enum):
    INCREASE_MEM_LIMIT = "increase-mem-limit"
    INCREASE_CPU_LIMIT = "increase-cpu-limit"
    RESTART_POD = "restart-pod"
    SCALE_UP = "scale-up"
    SCALE_DOWN = "scale-down"
    ROLLBACK = "rollback"
    CORDON_NODE = "cordon-node"
    CLEAN_DISK = "clean-disk"


class MetricSnapshot(BaseModel):
    cpuUsageMillicores: int = 0
    cpuLimitMillicores: int = 0
    cpuThrottlePercent: float = 0.0
    memUsageMiB: int = 0
    memLimitMiB: int = 0
    restartCount: int = 0
    podPhase: str = ""
    imagePullErrors: int = 0
    diskUsagePercent: float = 0.0
    probeFailCount: int = 0
    nodeCondition: str = ""


class Incident(BaseModel):
    id: str
    clusterName: str = ""
    namespace: str = ""
    podName: str = ""
    containerName: str = ""
    deploymentName: str = ""
    type: IncidentType
    severity: Severity
    detectedAt: datetime | None = None
    metrics: MetricSnapshot = MetricSnapshot()
    message: str = ""


class ProposedAction(BaseModel):
    id: str
    incidentId: str
    type: ActionType
    description: str = ""
    parameters: dict = {}
    confidenceScore: float = 0.0
    simulationId: str = ""
    dryRun: bool = False
    createdAt: datetime | None = None


class SimulationRequest(BaseModel):
    incidentId: str
    incident: Incident
    action: ProposedAction


class SimulationResult(BaseModel):
    simulationId: str
    incidentId: str
    confidenceScore: float
    predictedOutcome: str
    riskScore: float
    cascadeRisk: bool
    explanation: str


# ── Prediction models (Phase 2) ─────────────────────────────────


class PredictionRequest(BaseModel):
    """Request from Go prediction engine to enrich confidence with TTF data."""
    incidentId: str
    incident: Incident
    action: ProposedAction
    baseConfidence: float = 0.0
    ttfSeconds: float = 0.0
    trendPerSecond: float = 0.0
    metricName: str = ""


class PredictionResult(BaseModel):
    """Enriched simulation result with TTF-weighted confidence."""
    simulationId: str
    incidentId: str
    confidenceScore: float
    enrichedConfidence: float
    predictedOutcome: str
    riskScore: float
    cascadeRisk: bool
    ttfAdjustment: float
    urgencyLevel: str
    explanation: str
