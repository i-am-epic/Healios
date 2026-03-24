package config

import (
	"os"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("HEALIOS_AUTO_LOAD_DOTENV", "false")
	envVars := []string{
		"HEALIOS_CLUSTER_NAME", "HEALIOS_NAMESPACE", "HEALIOS_DRY_RUN",
		"HEALIOS_CONFIDENCE_THRESHOLD", "HEALIOS_MAX_PATCHES_PER_HOUR",
		"HEALIOS_SIMULATION_URL", "HEALIOS_LOG_LEVEL", "HEALIOS_API_PORT",
		"HEALIOS_METRICS_PORT", "HEALIOS_OBSERVATION_DAYS", "HEALIOS_SLACK_WEBHOOK_URL",
	}
	for _, k := range envVars {
		os.Unsetenv(k)
	}

	cfg := Load()

	if cfg.ClusterName != "local-kind" {
		t.Errorf("ClusterName = %q, want %q", cfg.ClusterName, "local-kind")
	}
	if cfg.DryRunMode != true {
		t.Error("DryRunMode should default to true")
	}
	if cfg.ConfidenceThreshold != 0.85 {
		t.Errorf("ConfidenceThreshold = %f, want 0.85", cfg.ConfidenceThreshold)
	}
	if cfg.MaxPatchesPerHour != 2 {
		t.Errorf("MaxPatchesPerHour = %d, want 2", cfg.MaxPatchesPerHour)
	}
	if cfg.SimulationURL != "http://localhost:8100" {
		t.Errorf("SimulationURL = %q, want %q", cfg.SimulationURL, "http://localhost:8100")
	}
	if cfg.APIPort != 8080 {
		t.Errorf("APIPort = %d, want 8080", cfg.APIPort)
	}
	if cfg.ObservationPeriod != 14*24*time.Hour {
		t.Errorf("ObservationPeriod = %v, want %v", cfg.ObservationPeriod, 14*24*time.Hour)
	}
}

func TestLoadEnvOverrides(t *testing.T) {
	t.Setenv("HEALIOS_AUTO_LOAD_DOTENV", "false")
	t.Setenv("HEALIOS_CLUSTER_NAME", "prod-east")
	t.Setenv("HEALIOS_DRY_RUN", "false")
	t.Setenv("HEALIOS_CONFIDENCE_THRESHOLD", "0.95")
	t.Setenv("HEALIOS_MAX_PATCHES_PER_HOUR", "10")
	t.Setenv("HEALIOS_API_PORT", "9090")

	cfg := Load()

	if cfg.ClusterName != "prod-east" {
		t.Errorf("ClusterName = %q, want %q", cfg.ClusterName, "prod-east")
	}
	if cfg.DryRunMode != false {
		t.Error("DryRunMode should be false")
	}
	if cfg.ConfidenceThreshold != 0.95 {
		t.Errorf("ConfidenceThreshold = %f, want 0.95", cfg.ConfidenceThreshold)
	}
	if cfg.MaxPatchesPerHour != 10 {
		t.Errorf("MaxPatchesPerHour = %d, want 10", cfg.MaxPatchesPerHour)
	}
	if cfg.APIPort != 9090 {
		t.Errorf("APIPort = %d, want 9090", cfg.APIPort)
	}
}

func TestLoadInvalidEnvFallsBackToDefaults(t *testing.T) {
	t.Setenv("HEALIOS_AUTO_LOAD_DOTENV", "false")
	t.Setenv("HEALIOS_DRY_RUN", "not-a-bool")
	t.Setenv("HEALIOS_CONFIDENCE_THRESHOLD", "not-a-float")
	t.Setenv("HEALIOS_API_PORT", "not-a-number")

	cfg := Load()

	if cfg.DryRunMode != true {
		t.Error("DryRunMode should fallback to true on invalid input")
	}
	if cfg.ConfidenceThreshold != 0.85 {
		t.Errorf("ConfidenceThreshold should fallback to 0.85, got %f", cfg.ConfidenceThreshold)
	}
	if cfg.APIPort != 8080 {
		t.Errorf("APIPort should fallback to 8080, got %d", cfg.APIPort)
	}
}

func TestValidateInvalidThreshold(t *testing.T) {
	t.Setenv("HEALIOS_AUTO_LOAD_DOTENV", "false")
	t.Setenv("HEALIOS_CONFIDENCE_THRESHOLD", "1.2")

	cfg := Load()
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for invalid confidence threshold")
	}
}
