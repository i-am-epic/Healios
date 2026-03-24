package main

import (
	"log/slog"
	"os"
	"testing"

	"github.com/healios/healios/internal/api"
	"github.com/healios/healios/internal/guardrails"
	"github.com/healios/healios/internal/rules"
)

func TestRuntimeSettingsStoreUpdate(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	re := rules.NewEngine()
	ge := guardrails.NewEnforcer("test", 0.85, 30, logger)

	store := NewRuntimeSettingsStore(api.RuntimeSettings{
		AutoRemediationEnabled:    true,
		ConfidenceThreshold:       0.85,
		RateLimitPerHour:          30,
		SimulationFallbackEnabled: true,
		Rules:                     re.SnapshotEnabled(),
		Guardrails:                ge.SnapshotEnabled(),
	}, re, ge)

	newThreshold := 0.91
	newRate := 120
	auto := false
	simFallback := false

	_, err := store.Update(api.RuntimeSettingsUpdate{
		AutoRemediationEnabled:    &auto,
		ConfidenceThreshold:       &newThreshold,
		RateLimitPerHour:          &newRate,
		SimulationFallbackEnabled: &simFallback,
		Rules: map[string]bool{
			"oom-kill-detector": false,
		},
		Guardrails: map[string]bool{
			"rate-limit-guard": false,
		},
	})
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}

	got := store.Get()
	if got.AutoRemediationEnabled {
		t.Fatal("expected auto remediation disabled")
	}
	if got.SimulationFallbackEnabled {
		t.Fatal("expected simulation fallback disabled")
	}
	if got.ConfidenceThreshold != newThreshold {
		t.Fatalf("expected threshold %v got %v", newThreshold, got.ConfidenceThreshold)
	}
	if got.RateLimitPerHour != newRate {
		t.Fatalf("expected rate limit %d got %d", newRate, got.RateLimitPerHour)
	}
	if re.IsEnabled("oom-kill-detector") {
		t.Fatal("expected oom-kill-detector to be disabled")
	}
	if ge.IsEnabled("rate-limit-guard") {
		t.Fatal("expected rate-limit-guard to be disabled")
	}
}
