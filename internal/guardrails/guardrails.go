package guardrails

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	ce "github.com/healios/healios/internal/cloudevents"
	"github.com/healios/healios/internal/models"
)

// Guardrail represents a safety check that can block an action.
type Guardrail interface {
	Name() string
	Check(action *models.ProposedAction, incident *models.Incident) (bool, string)
}

// Enforcer runs all guardrails before an action is executed.
type Enforcer struct {
	clusterName      string
	logger           *slog.Logger
	mu               sync.RWMutex
	guardrailEnabled map[string]bool

	noDelete        *NoDeleteNamespace
	minReplica      *MinReplicaGuard
	rateLimit       *RateLimitGuard
	confidenceFloor *ConfidenceFloorGuard
	noCascade       *NoCascadingActions
}

// NewEnforcer creates a guardrail enforcer with the default safety checks.
func NewEnforcer(clusterName string, confidenceThreshold float64, maxPatchesPerHour int, logger *slog.Logger) *Enforcer {
	noDelete := &NoDeleteNamespace{}
	minReplica := &MinReplicaGuard{}
	rateLimit := NewRateLimitGuard(maxPatchesPerHour)
	confidenceFloor := &ConfidenceFloorGuard{threshold: confidenceThreshold}
	noCascade := NewNoCascadingActions()

	enabled := map[string]bool{
		noDelete.Name():        true,
		minReplica.Name():      true,
		rateLimit.Name():       true,
		confidenceFloor.Name(): true,
		noCascade.Name():       true,
	}

	return &Enforcer{
		clusterName:      clusterName,
		logger:           logger,
		guardrailEnabled: enabled,
		noDelete:         noDelete,
		minReplica:       minReplica,
		rateLimit:        rateLimit,
		confidenceFloor:  confidenceFloor,
		noCascade:        noCascade,
	}
}

// Check runs all guardrails. Returns (allowed, reason).
func (e *Enforcer) Check(action *models.ProposedAction, incident *models.Incident) (bool, string) {
	for _, g := range []Guardrail{e.noDelete, e.minReplica, e.rateLimit, e.confidenceFloor, e.noCascade} {
		if !e.IsEnabled(g.Name()) {
			continue
		}
		allowed, reason := g.Check(action, incident)
		if !allowed {
			e.logger.Warn("guardrail blocked action",
				"guardrail", g.Name(),
				"action", action.Type,
				"incident", incident.ID,
				"reason", reason,
			)
			// Emit blocked event
			source := fmt.Sprintf("healios/clusters/%s", e.clusterName)
			subject := fmt.Sprintf("namespaces/%s/pods/%s", incident.Namespace, incident.PodName)
			evt, err := ce.NewEvent(ce.TypeActionBlocked, source, subject, map[string]interface{}{
				"guardrail": g.Name(),
				"reason":    reason,
				"actionId":  action.ID,
			})
			if err == nil {
				eventJSON, _ := evt.Marshal()
				e.logger.Info("guardrail event emitted", "cloudEvent", string(eventJSON))
			}
			return false, reason
		}
	}
	return true, ""
}

// SetEnabled toggles a guardrail by name.
func (e *Enforcer) SetEnabled(name string, enabled bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.guardrailEnabled[name]; !ok {
		return false
	}
	e.guardrailEnabled[name] = enabled
	return true
}

// IsEnabled returns true if the guardrail is currently enabled.
func (e *Enforcer) IsEnabled(name string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.guardrailEnabled[name]
}

// SnapshotEnabled returns a copy of current guardrail toggles.
func (e *Enforcer) SnapshotEnabled() map[string]bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]bool, len(e.guardrailEnabled))
	for k, v := range e.guardrailEnabled {
		out[k] = v
	}
	return out
}

// SetConfidenceThreshold updates the confidence floor guardrail threshold.
func (e *Enforcer) SetConfidenceThreshold(threshold float64) {
	e.confidenceFloor.threshold = threshold
}

// SetRateLimit updates the hourly patch limit in the rate-limit guardrail.
func (e *Enforcer) SetRateLimit(limit int) {
	e.rateLimit.SetLimit(limit)
}

// ConfidenceThreshold returns current guardrail threshold.
func (e *Enforcer) ConfidenceThreshold() float64 {
	return e.confidenceFloor.threshold
}

// RateLimit returns current guardrail hourly limit.
func (e *Enforcer) RateLimit() int {
	return e.rateLimit.Limit()
}

// --- Guardrail 1: Never delete a namespace ---

type NoDeleteNamespace struct{}

func (g *NoDeleteNamespace) Name() string { return "no-delete-namespace" }

func (g *NoDeleteNamespace) Check(action *models.ProposedAction, _ *models.Incident) (bool, string) {
	if action.Type == "delete-namespace" {
		return false, "Healios will never delete a namespace"
	}
	return true, ""
}

// --- Guardrail 2: Never scale below 1 replica ---

type MinReplicaGuard struct{}

func (g *MinReplicaGuard) Name() string { return "min-replica-guard" }

func (g *MinReplicaGuard) Check(action *models.ProposedAction, _ *models.Incident) (bool, string) {
	if action.Type == models.ActionScaleDown {
		if target, ok := action.Parameters["targetReplicas"]; ok {
			if t, ok := target.(float64); ok && t < 1 {
				return false, "cannot scale below 1 replica"
			}
		}
	}
	return true, ""
}

// --- Guardrail 3: Rate limit (max N patches per hour) ---

type RateLimitGuard struct {
	mu     sync.Mutex
	limit  int
	window []time.Time
}

func NewRateLimitGuard(maxPerHour int) *RateLimitGuard {
	return &RateLimitGuard{limit: maxPerHour}
}

func (g *RateLimitGuard) Name() string { return "rate-limit-guard" }

// SetLimit updates the max patches allowed per hour.
func (g *RateLimitGuard) SetLimit(limit int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if limit > 0 {
		g.limit = limit
	}
}

// Limit returns current max patches per hour.
func (g *RateLimitGuard) Limit() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.limit
}

func (g *RateLimitGuard) Check(_ *models.ProposedAction, _ *models.Incident) (bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-1 * time.Hour)

	// Prune old entries
	fresh := g.window[:0]
	for _, t := range g.window {
		if t.After(cutoff) {
			fresh = append(fresh, t)
		}
	}
	g.window = fresh

	if len(g.window) >= g.limit {
		return false, fmt.Sprintf("rate limit reached: %d patches in the last hour (limit %d)", len(g.window), g.limit)
	}
	g.window = append(g.window, now)
	return true, ""
}

// --- Guardrail 4: Confidence floor ---

type ConfidenceFloorGuard struct {
	threshold float64
}

func (g *ConfidenceFloorGuard) Name() string { return "confidence-floor" }

func (g *ConfidenceFloorGuard) Check(action *models.ProposedAction, _ *models.Incident) (bool, string) {
	if action.ConfidenceScore > 0 && action.ConfidenceScore < g.threshold {
		return false, fmt.Sprintf("confidence %.2f is below threshold %.2f", action.ConfidenceScore, g.threshold)
	}
	return true, ""
}

// --- Guardrail 5: No cascading actions within a short window for the same target ---

type NoCascadingActions struct {
	mu     sync.Mutex
	recent map[string]time.Time
	window time.Duration
}

func NewNoCascadingActions() *NoCascadingActions {
	return &NoCascadingActions{
		recent: make(map[string]time.Time),
		window: 2 * time.Minute,
	}
}

func (g *NoCascadingActions) Name() string { return "no-cascading-actions" }

func (g *NoCascadingActions) Check(action *models.ProposedAction, incident *models.Incident) (bool, string) {
	key := fmt.Sprintf("%s/%s/%s", incident.Namespace, incident.PodName, action.Type)

	g.mu.Lock()
	defer g.mu.Unlock()

	now := time.Now()

	// Prune entries older than the window
	for k, t := range g.recent {
		if now.Sub(t) > g.window {
			delete(g.recent, k)
		}
	}

	if last, exists := g.recent[key]; exists && now.Sub(last) < g.window {
		return false, fmt.Sprintf("duplicate action %s on %s/%s within %v — blocked to prevent cascade",
			action.Type, incident.Namespace, incident.PodName, g.window)
	}

	g.recent[key] = now
	return true, ""
}
