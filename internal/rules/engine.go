package rules

import (
	"sync"

	"github.com/healios/healios/internal/models"
)

// Rule evaluates an incident and returns a proposed action if applicable.
type Rule interface {
	Name() string
	Evaluate(incident *models.Incident) (*models.ProposedAction, bool)
}

// Engine holds all registered rules and evaluates incidents against them.
type Engine struct {
	rules   []Rule
	mu      sync.RWMutex
	enabled map[string]bool
}

// NewEngine creates a rule engine preloaded with the MVP rules.
func NewEngine() *Engine {
	rules := []Rule{
		&OOMKillRule{},
		&CrashLoopRule{},
		&CPUThrottleRule{},
		&ImagePullBackOffRule{},
		&NodeNotReadyRule{},
		&DiskPressureRule{},
		&ReadinessProbeRule{},
	}
	enabled := make(map[string]bool, len(rules))
	for _, r := range rules {
		enabled[r.Name()] = true
	}
	return &Engine{rules: rules, enabled: enabled}
}

// Evaluate runs all rules against an incident, returns the first matching proposed action.
func (e *Engine) Evaluate(incident *models.Incident) (*models.ProposedAction, bool) {
	for _, rule := range e.rules {
		if !e.IsEnabled(rule.Name()) {
			continue
		}
		if action, matched := rule.Evaluate(incident); matched {
			return action, true
		}
	}
	return nil, false
}

// SetEnabled toggles a rule by name.
func (e *Engine) SetEnabled(name string, enabled bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.enabled[name]; !ok {
		return false
	}
	e.enabled[name] = enabled
	return true
}

// IsEnabled returns true if the rule is enabled.
func (e *Engine) IsEnabled(name string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	v, ok := e.enabled[name]
	if !ok {
		return false
	}
	return v
}

// SnapshotEnabled returns a copy of all rule toggles.
func (e *Engine) SnapshotEnabled() map[string]bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]bool, len(e.enabled))
	for k, v := range e.enabled {
		out[k] = v
	}
	return out
}
