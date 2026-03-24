package guardrails

import (
	"log/slog"
	"os"
	"testing"

	"github.com/healios/healios/internal/models"
)

func testAction(aType models.ActionType, confidence float64, params map[string]interface{}) *models.ProposedAction {
	return &models.ProposedAction{
		ID:              "action-1",
		IncidentID:      "inc-1",
		Type:            aType,
		ConfidenceScore: confidence,
		Parameters:      params,
	}
}

func testIncident() *models.Incident {
	return &models.Incident{
		ID:        "inc-1",
		Namespace: "default",
		PodName:   "test-pod",
	}
}

func TestNoDeleteNamespace(t *testing.T) {
	g := &NoDeleteNamespace{}
	action := testAction("delete-namespace", 0.9, nil)
	allowed, reason := g.Check(action, testIncident())
	if allowed {
		t.Fatal("should block delete-namespace")
	}
	if reason == "" {
		t.Error("reason should be non-empty")
	}

	// Other action types should pass
	action2 := testAction(models.ActionRestartPod, 0.9, nil)
	allowed2, _ := g.Check(action2, testIncident())
	if !allowed2 {
		t.Error("should allow non-delete-namespace actions")
	}
}

func TestMinReplicaGuard(t *testing.T) {
	g := &MinReplicaGuard{}
	action := testAction(models.ActionScaleDown, 0.9, map[string]interface{}{
		"targetReplicas": float64(0),
	})
	allowed, _ := g.Check(action, testIncident())
	if allowed {
		t.Fatal("should block scale to 0 replicas")
	}

	// Scale to 1 should be allowed
	action2 := testAction(models.ActionScaleDown, 0.9, map[string]interface{}{
		"targetReplicas": float64(1),
	})
	allowed2, _ := g.Check(action2, testIncident())
	if !allowed2 {
		t.Error("should allow scale to 1 replica")
	}
}

func TestRateLimitGuard(t *testing.T) {
	g := NewRateLimitGuard(2) // max 2 per hour
	action := testAction(models.ActionRestartPod, 0.9, nil)
	inc := testIncident()

	// First two should pass
	if allowed, _ := g.Check(action, inc); !allowed {
		t.Fatal("first check should pass")
	}
	if allowed, _ := g.Check(action, inc); !allowed {
		t.Fatal("second check should pass")
	}

	// Third should be blocked
	allowed, reason := g.Check(action, inc)
	if allowed {
		t.Fatal("third check should be blocked by rate limit")
	}
	if reason == "" {
		t.Error("reason should be non-empty")
	}
}

func TestConfidenceFloorGuard_BelowThreshold(t *testing.T) {
	g := &ConfidenceFloorGuard{threshold: 0.85}
	action := testAction(models.ActionRestartPod, 0.50, nil)
	allowed, _ := g.Check(action, testIncident())
	if allowed {
		t.Fatal("should block when confidence 0.50 < threshold 0.85")
	}
}

func TestConfidenceFloorGuard_AboveThreshold(t *testing.T) {
	g := &ConfidenceFloorGuard{threshold: 0.85}
	action := testAction(models.ActionRestartPod, 0.90, nil)
	allowed, _ := g.Check(action, testIncident())
	if !allowed {
		t.Error("should allow when confidence 0.90 >= threshold 0.85")
	}
}

func TestConfidenceFloorGuard_ZeroConfidencePassesThrough(t *testing.T) {
	g := &ConfidenceFloorGuard{threshold: 0.85}
	// ConfidenceScore == 0 means "not yet scored" and should pass (guard only blocks > 0 && < threshold)
	action := testAction(models.ActionRestartPod, 0.0, nil)
	allowed, _ := g.Check(action, testIncident())
	if !allowed {
		t.Error("should allow when confidence is 0 (not yet scored)")
	}
}

func TestEnforcer_AllPass(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	enforcer := NewEnforcer("test-cluster", 0.80, 100, logger)
	action := testAction(models.ActionRestartPod, 0.90, nil)
	allowed, reason := enforcer.Check(action, testIncident())
	if !allowed {
		t.Fatalf("all guardrails should pass, blocked with reason: %s", reason)
	}
}

func TestEnforcer_BlockedByConfidence(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	enforcer := NewEnforcer("test-cluster", 0.85, 100, logger)
	action := testAction(models.ActionRestartPod, 0.50, nil)
	allowed, _ := enforcer.Check(action, testIncident())
	if allowed {
		t.Fatal("should be blocked by confidence floor guard")
	}
}
