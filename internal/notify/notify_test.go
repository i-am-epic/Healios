package notify

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/healios/healios/internal/config"
	"github.com/healios/healios/internal/models"
)

func testIncident() *models.Incident {
	return &models.Incident{
		ID:          "inc-1",
		ClusterName: "prod",
		Namespace:   "default",
		PodName:     "web-abc",
		Type:        models.IncidentCrashLoopBackOff,
		Severity:    models.SeverityCritical,
		DetectedAt:  time.Now(),
		Message:     "CrashLoopBackOff detected",
	}
}

func TestNotifyIncident_Disabled(t *testing.T) {
	n := New(config.NotificationConfig{Enabled: false}, slog.Default())
	n.NotifyIncident(context.Background(), testIncident())
}

func TestNotifyIncident_Slack(t *testing.T) {
	var received map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := New(config.NotificationConfig{
		Enabled:         true,
		SlackWebhookURL: srv.URL,
		SlackChannel:    "#test",
	}, slog.Default())

	n.sendSlack(context.Background(), Alert{
		Level:   "critical",
		Title:   "Test Incident",
		Message: "Something broke",
	})

	if received == nil {
		t.Fatal("expected Slack payload")
	}
	if ch, _ := received["channel"].(string); ch != "#test" {
		t.Errorf("channel = %q, want #test", ch)
	}
}

func TestNotifyPrediction_BelowThreshold(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := New(config.NotificationConfig{
		Enabled:            true,
		TTFCriticalMinutes: 10,
		GenericWebhookURLs: []string{srv.URL},
	}, slog.Default())

	pred := &models.Prediction{
		TTFSeconds: 300, // 5 min < 10 min threshold
		PodName:    "web-1",
		Namespace:  "default",
	}
	n.NotifyPrediction(context.Background(), pred)
	time.Sleep(100 * time.Millisecond)
	if !called {
		t.Error("expected webhook to be called for critical TTF")
	}
}

func TestNotifyPrediction_AboveThreshold(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := New(config.NotificationConfig{
		Enabled:            true,
		TTFCriticalMinutes: 10,
		GenericWebhookURLs: []string{srv.URL},
	}, slog.Default())

	pred := &models.Prediction{
		TTFSeconds: 900, // 15 min > 10 min threshold
		PodName:    "web-1",
		Namespace:  "default",
	}
	n.NotifyPrediction(context.Background(), pred)
	time.Sleep(100 * time.Millisecond)
	if called {
		t.Error("should not notify for TTF above threshold")
	}
}

func TestGenericWebhook(t *testing.T) {
	var received Alert
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := New(config.NotificationConfig{
		Enabled:            true,
		GenericWebhookURLs: []string{srv.URL},
	}, slog.Default())

	n.sendGeneric(context.Background(), srv.URL, Alert{
		Level:   "info",
		Title:   "Test",
		Message: "Hello",
	})

	if received.Title != "Test" {
		t.Errorf("title = %q, want Test", received.Title)
	}
}
