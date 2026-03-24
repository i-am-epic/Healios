package diagnosis

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/healios/healios/internal/models"
)

// SimulationClient calls the Python simulation service.
type SimulationClient struct {
	baseURL    string
	httpClient *http.Client
	logger     *slog.Logger
}

// NewSimulationClient creates a client for the Python sim service.
func NewSimulationClient(baseURL string, logger *slog.Logger) *SimulationClient {
	return &SimulationClient{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		logger: logger,
	}
}

// Simulate sends an incident + proposed action to the simulation engine
// and returns the confidence score and result.
func (c *SimulationClient) Simulate(ctx context.Context, incident *models.Incident, action *models.ProposedAction) (*models.SimulationResult, error) {
	req := models.SimulationRequest{
		IncidentID: incident.ID,
		Incident:   *incident,
		Action:     *action,
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal simulation request: %w", err)
	}

	url := fmt.Sprintf("%s/api/v1/simulate", c.baseURL)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	c.logger.Info("sending simulation request",
		"incidentId", incident.ID,
		"actionType", action.Type,
		"url", url,
	)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("simulation request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("simulation service returned %d: %s", resp.StatusCode, string(respBody))
	}

	var result models.SimulationResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode simulation result: %w", err)
	}

	c.logger.Info("simulation completed",
		"simulationId", result.SimulationID,
		"confidence", result.ConfidenceScore,
		"risk", result.RiskScore,
		"cascadeRisk", result.CascadeRisk,
	)

	return &result, nil
}
