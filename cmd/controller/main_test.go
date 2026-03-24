package main

import (
	"testing"

	"github.com/healios/healios/internal/api"
)

func TestSimulationFailurePolicy_StrictBlocks(t *testing.T) {
	runtimeCfg := api.RuntimeSettings{SimulationFallbackEnabled: false}
	confidence, block := simulationFailurePolicy(runtimeCfg, 0.7)
	if !block {
		t.Fatal("expected strict mode to block when simulation fails")
	}
	if confidence != 0 {
		t.Fatalf("expected confidence 0 when blocked, got %v", confidence)
	}
}

func TestSimulationFailurePolicy_FallbackAllowed(t *testing.T) {
	runtimeCfg := api.RuntimeSettings{SimulationFallbackEnabled: true}
	confidence, block := simulationFailurePolicy(runtimeCfg, 0.72)
	if block {
		t.Fatal("expected fallback mode not to block")
	}
	if confidence != 0.72 {
		t.Fatalf("expected fallback confidence 0.72, got %v", confidence)
	}
}
