package main

import (
	"fmt"
	"sync"

	"github.com/healios/healios/internal/api"
	"github.com/healios/healios/internal/guardrails"
	"github.com/healios/healios/internal/rules"
)

// RuntimeSettingsStore keeps mutable settings that can be changed from dashboard/API.
type RuntimeSettingsStore struct {
	mu       sync.RWMutex
	settings api.RuntimeSettings
	rules    *rules.Engine
	guards   *guardrails.Enforcer
}

func NewRuntimeSettingsStore(initial api.RuntimeSettings, rulesEngine *rules.Engine, guardEnforcer *guardrails.Enforcer) *RuntimeSettingsStore {
	return &RuntimeSettingsStore{
		settings: initial,
		rules:    rulesEngine,
		guards:   guardEnforcer,
	}
}

func (s *RuntimeSettingsStore) Get() api.RuntimeSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return api.RuntimeSettings{
		AutoRemediationEnabled:    s.settings.AutoRemediationEnabled,
		ConfidenceThreshold:       s.settings.ConfidenceThreshold,
		RateLimitPerHour:          s.settings.RateLimitPerHour,
		SimulationFallbackEnabled: s.settings.SimulationFallbackEnabled,
		Rules:                     copyBoolMap(s.settings.Rules),
		Guardrails:                copyBoolMap(s.settings.Guardrails),
	}
}

func (s *RuntimeSettingsStore) Update(req api.RuntimeSettingsUpdate) (api.RuntimeSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if req.ConfidenceThreshold != nil {
		if *req.ConfidenceThreshold < 0 || *req.ConfidenceThreshold > 1 {
			return api.RuntimeSettings{}, fmt.Errorf("confidenceThreshold must be between 0 and 1")
		}
		s.settings.ConfidenceThreshold = *req.ConfidenceThreshold
		s.guards.SetConfidenceThreshold(*req.ConfidenceThreshold)
	}
	if req.RateLimitPerHour != nil {
		if *req.RateLimitPerHour <= 0 {
			return api.RuntimeSettings{}, fmt.Errorf("rateLimitPerHour must be > 0")
		}
		s.settings.RateLimitPerHour = *req.RateLimitPerHour
		s.guards.SetRateLimit(*req.RateLimitPerHour)
	}
	if req.AutoRemediationEnabled != nil {
		s.settings.AutoRemediationEnabled = *req.AutoRemediationEnabled
	}
	if req.SimulationFallbackEnabled != nil {
		s.settings.SimulationFallbackEnabled = *req.SimulationFallbackEnabled
	}

	for name, enabled := range req.Rules {
		if !s.rules.SetEnabled(name, enabled) {
			return api.RuntimeSettings{}, fmt.Errorf("unknown rule: %s", name)
		}
		s.settings.Rules[name] = enabled
	}
	for name, enabled := range req.Guardrails {
		if !s.guards.SetEnabled(name, enabled) {
			return api.RuntimeSettings{}, fmt.Errorf("unknown guardrail: %s", name)
		}
		s.settings.Guardrails[name] = enabled
	}

	return api.RuntimeSettings{
		AutoRemediationEnabled:    s.settings.AutoRemediationEnabled,
		ConfidenceThreshold:       s.settings.ConfidenceThreshold,
		RateLimitPerHour:          s.settings.RateLimitPerHour,
		SimulationFallbackEnabled: s.settings.SimulationFallbackEnabled,
		Rules:                     copyBoolMap(s.settings.Rules),
		Guardrails:                copyBoolMap(s.settings.Guardrails),
	}, nil
}

func copyBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
