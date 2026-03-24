package cloudevents

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// CloudEvent follows the CNCF CloudEvents spec v1.0.
type CloudEvent struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Subject         string          `json:"subject,omitempty"`
	Time            time.Time       `json:"time"`
	DataContentType string          `json:"datacontenttype"`
	Data            json.RawMessage `json:"data"`
}

// Healios event types following io.healios.* namespace.
const (
	TypeIncidentDetected    = "io.healios.incident.detected"
	TypeSimulationCompleted = "io.healios.simulation.completed"
	TypeActionApplied       = "io.healios.action.applied"
	TypeActionBlocked       = "io.healios.action.blocked"
	TypePredictionEmitted   = "io.healios.prediction.emitted"
	TypeRollbackTriggered   = "io.healios.rollback.triggered"
)

// NewEvent creates a CloudEvent with the standard Healios envelope.
func NewEvent(eventType, source, subject string, data interface{}) (*CloudEvent, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return &CloudEvent{
		SpecVersion:     "1.0",
		ID:              uuid.New().String(),
		Source:          source,
		Type:            eventType,
		Subject:         subject,
		Time:            time.Now().UTC(),
		DataContentType: "application/json",
		Data:            raw,
	}, nil
}

// Marshal serialises the CloudEvent to JSON bytes.
func (ce *CloudEvent) Marshal() ([]byte, error) {
	return json.Marshal(ce)
}
