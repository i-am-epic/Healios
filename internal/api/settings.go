package api

// RuntimeSettings represents dynamic, dashboard-configurable behavior.
type RuntimeSettings struct {
	AutoRemediationEnabled    bool            `json:"autoRemediationEnabled"`
	ConfidenceThreshold       float64         `json:"confidenceThreshold"`
	RateLimitPerHour          int             `json:"rateLimitPerHour"`
	SimulationFallbackEnabled bool            `json:"simulationFallbackEnabled"`
	Rules                     map[string]bool `json:"rules"`
	Guardrails                map[string]bool `json:"guardrails"`
}

// RuntimeSettingsUpdate supports partial updates from dashboard/API.
type RuntimeSettingsUpdate struct {
	AutoRemediationEnabled    *bool           `json:"autoRemediationEnabled"`
	ConfidenceThreshold       *float64        `json:"confidenceThreshold"`
	RateLimitPerHour          *int            `json:"rateLimitPerHour"`
	SimulationFallbackEnabled *bool           `json:"simulationFallbackEnabled"`
	Rules                     map[string]bool `json:"rules"`
	Guardrails                map[string]bool `json:"guardrails"`
}
