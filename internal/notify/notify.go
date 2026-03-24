package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/healios/healios/internal/config"
	"github.com/healios/healios/internal/models"
)

// Alert is the common payload sent to generic webhooks.
type Alert struct {
	Level     string      `json:"level"`
	Title     string      `json:"title"`
	Message   string      `json:"message"`
	Cluster   string      `json:"cluster,omitempty"`
	Namespace string      `json:"namespace,omitempty"`
	Pod       string      `json:"pod,omitempty"`
	Timestamp time.Time   `json:"timestamp"`
	Data      interface{} `json:"data,omitempty"`
}

// Notifier sends notifications to configured channels.
type Notifier struct {
	cfg    config.NotificationConfig
	client *http.Client
	logger *slog.Logger
}

// New creates a Notifier.
func New(cfg config.NotificationConfig, logger *slog.Logger) *Notifier {
	return &Notifier{
		cfg:    cfg,
		client: &http.Client{Timeout: 10 * time.Second},
		logger: logger,
	}
}

// NotifyIncident sends an alert when a new incident is detected.
func (n *Notifier) NotifyIncident(ctx context.Context, inc *models.Incident) {
	if !n.cfg.Enabled {
		return
	}
	alert := Alert{
		Level:     string(inc.Severity),
		Title:     fmt.Sprintf("Incident: %s", inc.Type),
		Message:   fmt.Sprintf("Pod %s/%s: %s", inc.Namespace, inc.PodName, inc.Message),
		Cluster:   inc.ClusterName,
		Namespace: inc.Namespace,
		Pod:       inc.PodName,
		Timestamp: inc.DetectedAt,
		Data:      inc,
	}
	n.send(ctx, alert)
}

// NotifyPrediction sends an alert for predictions below the TTF critical threshold.
func (n *Notifier) NotifyPrediction(ctx context.Context, pred *models.Prediction) {
	if !n.cfg.Enabled {
		return
	}
	thresholdSec := float64(n.cfg.TTFCriticalMinutes) * 60
	if pred.TTFSeconds > thresholdSec {
		return
	}
	alert := Alert{
		Level:     "warning",
		Title:     fmt.Sprintf("Predicted failure: %s", pred.PredictedType),
		Message:   fmt.Sprintf("Pod %s/%s predicted to fail in %s (confidence %.0f%%)", pred.Namespace, pred.PodName, pred.TimeToFailure, pred.Confidence*100),
		Cluster:   pred.ClusterName,
		Namespace: pred.Namespace,
		Pod:       pred.PodName,
		Timestamp: pred.CreatedAt,
		Data:      pred,
	}
	n.send(ctx, alert)
}

// NotifyAction sends an alert when an action is executed (if NotifyOnHealed).
func (n *Notifier) NotifyAction(ctx context.Context, action *models.ProposedAction, result *models.ActionResult, inc *models.Incident) {
	if !n.cfg.Enabled || !n.cfg.NotifyOnHealed {
		return
	}
	status := "failed"
	if result.Success {
		status = "healed"
	}
	alert := Alert{
		Level:     "info",
		Title:     fmt.Sprintf("Action %s: %s", status, action.Type),
		Message:   fmt.Sprintf("Pod %s/%s — %s (dryRun=%v)", inc.Namespace, inc.PodName, result.Message, result.DryRun),
		Cluster:   inc.ClusterName,
		Namespace: inc.Namespace,
		Pod:       inc.PodName,
		Timestamp: result.AppliedAt,
		Data:      result,
	}
	n.send(ctx, alert)
}

// NotifyBlocked sends an alert when an action is blocked by guardrails.
func (n *Notifier) NotifyBlocked(ctx context.Context, action *models.ProposedAction, inc *models.Incident, reason string) {
	if !n.cfg.Enabled || !n.cfg.NotifyOnBlocked {
		return
	}
	alert := Alert{
		Level:     "warning",
		Title:     fmt.Sprintf("Blocked: %s", action.Type),
		Message:   fmt.Sprintf("Pod %s/%s — guardrail blocked: %s", inc.Namespace, inc.PodName, reason),
		Cluster:   inc.ClusterName,
		Namespace: inc.Namespace,
		Pod:       inc.PodName,
		Timestamp: time.Now().UTC(),
		Data:      map[string]string{"reason": reason},
	}
	n.send(ctx, alert)
}

func (n *Notifier) send(ctx context.Context, alert Alert) {
	if n.cfg.SlackWebhookURL != "" {
		go n.sendSlack(ctx, alert)
	}
	if n.cfg.PagerDutyKey != "" {
		go n.sendPagerDuty(ctx, alert)
	}
	for _, url := range n.cfg.GenericWebhookURLs {
		go n.sendGeneric(ctx, url, alert)
	}
}

func (n *Notifier) sendSlack(ctx context.Context, alert Alert) {
	emoji := ":information_source:"
	switch alert.Level {
	case "critical":
		emoji = ":rotating_light:"
	case "warning":
		emoji = ":warning:"
	}
	payload := map[string]interface{}{
		"channel": n.cfg.SlackChannel,
		"text":    fmt.Sprintf("%s *%s*\n%s", emoji, alert.Title, alert.Message),
	}
	n.postJSON(ctx, n.cfg.SlackWebhookURL, payload)
}

func (n *Notifier) sendPagerDuty(ctx context.Context, alert Alert) {
	severity := "info"
	if alert.Level == "critical" {
		severity = "critical"
	} else if alert.Level == "warning" {
		severity = "warning"
	}
	payload := map[string]interface{}{
		"routing_key":  n.cfg.PagerDutyKey,
		"event_action": "trigger",
		"payload": map[string]interface{}{
			"summary":  alert.Title + ": " + alert.Message,
			"severity": severity,
			"source":   fmt.Sprintf("%s/%s/%s", alert.Cluster, alert.Namespace, alert.Pod),
		},
	}
	n.postJSON(ctx, n.cfg.PagerDutyURL, payload)
}

func (n *Notifier) sendGeneric(ctx context.Context, url string, alert Alert) {
	n.postJSON(ctx, url, alert)
}

func (n *Notifier) postJSON(ctx context.Context, url string, payload interface{}) {
	body, err := json.Marshal(payload)
	if err != nil {
		n.logger.Error("notify: failed to marshal payload", "error", err)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		n.logger.Error("notify: failed to create request", "url", url, "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		n.logger.Warn("notify: send failed", "url", url, "error", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		n.logger.Warn("notify: non-2xx response", "url", url, "status", resp.StatusCode)
	}
}
