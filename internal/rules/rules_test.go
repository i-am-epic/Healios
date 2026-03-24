package rules

import (
	"testing"

	"github.com/healios/healios/internal/models"
)

func makeIncident(iType models.IncidentType, metrics models.MetricSnapshot) *models.Incident {
	return &models.Incident{
		ID:             "test-incident-1",
		ClusterName:    "test-cluster",
		Namespace:      "default",
		PodName:        "test-pod-abc",
		ContainerName:  "app",
		DeploymentName: "test-deploy",
		Type:           iType,
		Severity:       models.SeverityHigh,
		Metrics:        metrics,
	}
}

// --- OOMKillRule tests ---

func TestOOMKillRule_Match(t *testing.T) {
	rule := &OOMKillRule{}
	incident := makeIncident(models.IncidentOOMKilled, models.MetricSnapshot{
		MemLimitMiB: 256,
		MemUsageMiB: 220,
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected OOMKillRule to match")
	}
	if action.Type != models.ActionIncreaseMemLimit {
		t.Errorf("action type = %q, want %q", action.Type, models.ActionIncreaseMemLimit)
	}
	newLimit := action.Parameters["newLimitMiB"].(int64)
	var base float64 = 256
	expected := int64(base * 1.30)
	if newLimit != expected {
		t.Errorf("newLimitMiB = %d, want %d", newLimit, expected)
	}
}

func TestOOMKillRule_UsesObservedUsageWhenHigher(t *testing.T) {
	rule := &OOMKillRule{}
	incident := makeIncident(models.IncidentOOMKilled, models.MetricSnapshot{
		MemLimitMiB: 512,
		MemUsageMiB: 920,
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected OOMKillRule to match")
	}

	newLimit := action.Parameters["newLimitMiB"].(int64)
	expected := int64(float64(920) * 1.35)
	if newLimit != expected {
		t.Errorf("newLimitMiB = %d, want %d (observed usage based)", newLimit, expected)
	}
}

func TestOOMKillRule_NoMatch_WrongType(t *testing.T) {
	rule := &OOMKillRule{}
	incident := makeIncident(models.IncidentCrashLoopBackOff, models.MetricSnapshot{})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("OOMKillRule should not match CrashLoopBackOff")
	}
}

func TestOOMKillRule_DefaultMemLimit(t *testing.T) {
	rule := &OOMKillRule{}
	incident := makeIncident(models.IncidentOOMKilled, models.MetricSnapshot{
		MemLimitMiB: 0, // triggers default of 512
		MemUsageMiB: 0,
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected OOMKillRule to match")
	}
	newLimit := action.Parameters["newLimitMiB"].(int64)
	var base float64 = 512
	expected := int64(base * 1.30)
	if newLimit != expected {
		t.Errorf("newLimitMiB = %d, want %d (default 512 * 1.30)", newLimit, expected)
	}
}

// --- CrashLoopRule tests ---

func TestCrashLoopRule_Match(t *testing.T) {
	rule := &CrashLoopRule{}
	incident := makeIncident(models.IncidentCrashLoopBackOff, models.MetricSnapshot{
		RestartCount: 5,
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected CrashLoopRule to match")
	}
	if action.Type != models.ActionRestartPod {
		t.Errorf("action type = %q, want %q", action.Type, models.ActionRestartPod)
	}
}

func TestCrashLoopRule_NoMatch_LowRestarts(t *testing.T) {
	rule := &CrashLoopRule{}
	incident := makeIncident(models.IncidentCrashLoopBackOff, models.MetricSnapshot{
		RestartCount: 2,
	})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("CrashLoopRule should not match when restartCount < 3")
	}
}

// --- CPUThrottleRule tests ---

func TestCPUThrottleRule_Match(t *testing.T) {
	rule := &CPUThrottleRule{}
	incident := makeIncident(models.IncidentCPUThrottle, models.MetricSnapshot{
		CPUThrottlePercent: 90,
		CPULimitMillicores: 500,
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected CPUThrottleRule to match")
	}
	if action.Type != models.ActionIncreaseCPULimit {
		t.Errorf("action type = %q, want %q", action.Type, models.ActionIncreaseCPULimit)
	}
	newLimit := action.Parameters["newLimitMillicores"].(int64)
	expected := int64(float64(500) * 1.20)
	if newLimit != expected {
		t.Errorf("newLimitMillicores = %d, want %d", newLimit, expected)
	}
}

func TestCPUThrottleRule_NoMatch_LowThrottle(t *testing.T) {
	rule := &CPUThrottleRule{}
	incident := makeIncident(models.IncidentCPUThrottle, models.MetricSnapshot{
		CPUThrottlePercent: 50,
	})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("CPUThrottleRule should not match when throttle < 80%%")
	}
}

// --- Engine tests ---

func TestEngine_FirstMatch(t *testing.T) {
	engine := NewEngine()
	incident := makeIncident(models.IncidentOOMKilled, models.MetricSnapshot{
		MemLimitMiB: 256,
	})

	action, matched := engine.Evaluate(incident)
	if !matched {
		t.Fatal("engine should match OOMKilled incident")
	}
	if action.Type != models.ActionIncreaseMemLimit {
		t.Errorf("action type = %q, want %q", action.Type, models.ActionIncreaseMemLimit)
	}
}

// --- ImagePullBackOffRule tests ---

func TestImagePullBackOffRule_Match(t *testing.T) {
	rule := &ImagePullBackOffRule{}
	incident := makeIncident(models.IncidentImagePullBackOff, models.MetricSnapshot{
		ImagePullErrors: 3,
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected ImagePullBackOffRule to match")
	}
	if action.Type != models.ActionRollback {
		t.Errorf("action type = %q, want %q", action.Type, models.ActionRollback)
	}
}

func TestImagePullBackOffRule_NoMatch_ZeroErrors(t *testing.T) {
	rule := &ImagePullBackOffRule{}
	incident := makeIncident(models.IncidentImagePullBackOff, models.MetricSnapshot{
		ImagePullErrors: 0,
	})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("ImagePullBackOffRule should not match when imagePullErrors < 1")
	}
}

func TestImagePullBackOffRule_NoMatch_WrongType(t *testing.T) {
	rule := &ImagePullBackOffRule{}
	incident := makeIncident(models.IncidentOOMKilled, models.MetricSnapshot{ImagePullErrors: 5})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("ImagePullBackOffRule should not match OOMKilled")
	}
}

// --- NodeNotReadyRule tests ---

func TestNodeNotReadyRule_Match(t *testing.T) {
	rule := &NodeNotReadyRule{}
	incident := makeIncident(models.IncidentNodeNotReady, models.MetricSnapshot{
		NodeCondition: "NetworkUnavailable",
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected NodeNotReadyRule to match")
	}
	if action.Type != models.ActionCordonNode {
		t.Errorf("action type = %q, want %q", action.Type, models.ActionCordonNode)
	}
}

func TestNodeNotReadyRule_NoMatch_WrongType(t *testing.T) {
	rule := &NodeNotReadyRule{}
	incident := makeIncident(models.IncidentCPUThrottle, models.MetricSnapshot{})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("NodeNotReadyRule should not match CPUThrottle")
	}
}

// --- DiskPressureRule tests ---

func TestDiskPressureRule_Match(t *testing.T) {
	rule := &DiskPressureRule{}
	incident := makeIncident(models.IncidentDiskPressure, models.MetricSnapshot{
		DiskUsagePercent: 92,
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected DiskPressureRule to match")
	}
	if action.Type != models.ActionCleanDisk {
		t.Errorf("action type = %q, want %q", action.Type, models.ActionCleanDisk)
	}
}

func TestDiskPressureRule_NoMatch_LowDisk(t *testing.T) {
	rule := &DiskPressureRule{}
	incident := makeIncident(models.IncidentDiskPressure, models.MetricSnapshot{
		DiskUsagePercent: 60,
	})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("DiskPressureRule should not match when disk < 85%%")
	}
}

// --- ReadinessProbeRule tests ---

func TestReadinessProbeRule_Match(t *testing.T) {
	rule := &ReadinessProbeRule{}
	incident := makeIncident(models.IncidentReadinessProbeFail, models.MetricSnapshot{
		ProbeFailCount: 5,
	})

	action, matched := rule.Evaluate(incident)
	if !matched {
		t.Fatal("expected ReadinessProbeRule to match")
	}
	if action.Type != models.ActionRestartPod {
		t.Errorf("action type = %q, want %q", action.Type, models.ActionRestartPod)
	}
}

func TestReadinessProbeRule_NoMatch_LowCount(t *testing.T) {
	rule := &ReadinessProbeRule{}
	incident := makeIncident(models.IncidentReadinessProbeFail, models.MetricSnapshot{
		ProbeFailCount: 2,
	})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("ReadinessProbeRule should not match when probeFailCount < 3")
	}
}

func TestReadinessProbeRule_NoMatch_WrongType(t *testing.T) {
	rule := &ReadinessProbeRule{}
	incident := makeIncident(models.IncidentOOMKilled, models.MetricSnapshot{ProbeFailCount: 10})
	_, matched := rule.Evaluate(incident)
	if matched {
		t.Fatal("ReadinessProbeRule should not match OOMKilled")
	}
}

func TestEngine_NoMatch(t *testing.T) {
	engine := NewEngine()
	// An incident type we handle but with metrics that don't trigger any rule
	incident := makeIncident(models.IncidentCPUThrottle, models.MetricSnapshot{
		CPUThrottlePercent: 10, // below 80% threshold
	})

	_, matched := engine.Evaluate(incident)
	if matched {
		t.Fatal("engine should not match when no rule fires")
	}
}
