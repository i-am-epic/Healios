package storage

import (
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/healios/healios/internal/models"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := New("sqlite://"+t.TempDir()+"/test.db", slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	if err != nil {
		t.Fatalf("failed to create test store: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSaveAndQueryIncident(t *testing.T) {
	s := testStore(t)
	inc := &models.Incident{
		ID:          "inc-1",
		ClusterName: "test-cluster",
		Namespace:   "default",
		PodName:     "web-abc",
		Type:        models.IncidentCrashLoopBackOff,
		Severity:    models.SeverityCritical,
		DetectedAt:  time.Now().UTC().Truncate(time.Second),
		Message:     "CrashLoopBackOff",
	}
	if err := s.SaveIncident(inc); err != nil {
		t.Fatalf("SaveIncident: %v", err)
	}
	incidents, err := s.QueryIncidents("test-cluster", "", "", time.Time{}, 10)
	if err != nil {
		t.Fatalf("QueryIncidents: %v", err)
	}
	if len(incidents) != 1 {
		t.Fatalf("expected 1 incident, got %d", len(incidents))
	}
	if incidents[0].ID != "inc-1" {
		t.Errorf("expected id inc-1, got %s", incidents[0].ID)
	}
}

func TestSaveAndQueryAction(t *testing.T) {
	s := testStore(t)
	result := &models.ActionResult{
		ID:        "act-1",
		ActionID:  "action-1",
		Success:   true,
		DryRun:    false,
		Message:   "restarted",
		AppliedAt: time.Now().UTC().Truncate(time.Second),
	}
	if err := s.SaveAction(result, "inc-1"); err != nil {
		t.Fatalf("SaveAction: %v", err)
	}
	actions, err := s.QueryActions("inc-1", 10)
	if err != nil {
		t.Fatalf("QueryActions: %v", err)
	}
	if len(actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(actions))
	}
	if !actions[0].Success {
		t.Error("expected action to be successful")
	}
}

func TestSaveAndQueryPrediction(t *testing.T) {
	s := testStore(t)
	pred := &models.Prediction{
		ID:            "pred-1",
		ClusterName:   "cluster-a",
		Namespace:     "ns",
		PodName:       "pod-x",
		PredictedType: models.IncidentOOMKilled,
		Severity:      models.SeverityMedium,
		TTFSeconds:    120.5,
		Confidence:    0.85,
		CreatedAt:     time.Now().UTC().Truncate(time.Second),
	}
	if err := s.SavePrediction(pred); err != nil {
		t.Fatalf("SavePrediction: %v", err)
	}
	preds, err := s.QueryPredictions("cluster-a", 10)
	if err != nil {
		t.Fatalf("QueryPredictions: %v", err)
	}
	if len(preds) != 1 {
		t.Fatalf("expected 1 prediction, got %d", len(preds))
	}
	if preds[0].TTFSeconds != 120.5 {
		t.Errorf("expected TTF=120.5, got %f", preds[0].TTFSeconds)
	}
}

func TestPurge(t *testing.T) {
	s := testStore(t)
	inc := &models.Incident{
		ID:          "old-inc",
		ClusterName: "c",
		Namespace:   "ns",
		PodName:     "p",
		Type:        models.IncidentCrashLoopBackOff,
		Severity:    models.SeverityMedium,
		DetectedAt:  time.Now().AddDate(0, 0, -200).UTC(),
		Message:     "old",
	}
	if err := s.SaveIncident(inc); err != nil {
		t.Fatalf("SaveIncident: %v", err)
	}
	if err := s.Purge(90); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	incidents, _ := s.QueryIncidents("", "", "", time.Time{}, 100)
	if len(incidents) != 0 {
		t.Errorf("expected 0 incidents after purge, got %d", len(incidents))
	}
}

func TestQueryFilters(t *testing.T) {
	s := testStore(t)
	for i, ns := range []string{"alpha", "beta"} {
		inc := &models.Incident{
			ID:          fmt.Sprintf("inc-%d", i),
			ClusterName: "c1",
			Namespace:   ns,
			PodName:     "pod",
			Type:        models.IncidentCrashLoopBackOff,
			Severity:    models.SeverityMedium,
			DetectedAt:  time.Now().UTC(),
		}
		s.SaveIncident(inc)
	}
	incidents, _ := s.QueryIncidents("c1", "alpha", "", time.Time{}, 10)
	if len(incidents) != 1 {
		t.Errorf("expected 1 incident for namespace alpha, got %d", len(incidents))
	}
}
