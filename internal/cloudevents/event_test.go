package cloudevents

import (
	"encoding/json"
	"testing"
)

func TestNewEvent(t *testing.T) {
	data := map[string]string{"key": "value"}
	evt, err := NewEvent(TypeIncidentDetected, "healios/test", "ns/pod", data)
	if err != nil {
		t.Fatalf("NewEvent failed: %v", err)
	}

	if evt.SpecVersion != "1.0" {
		t.Errorf("SpecVersion = %q, want %q", evt.SpecVersion, "1.0")
	}
	if evt.Type != TypeIncidentDetected {
		t.Errorf("Type = %q, want %q", evt.Type, TypeIncidentDetected)
	}
	if evt.Source != "healios/test" {
		t.Errorf("Source = %q, want %q", evt.Source, "healios/test")
	}
	if evt.Subject != "ns/pod" {
		t.Errorf("Subject = %q, want %q", evt.Subject, "ns/pod")
	}
	if evt.ID == "" {
		t.Error("ID should be a non-empty UUID")
	}
	if evt.Time.IsZero() {
		t.Error("Time should be set")
	}
	if evt.DataContentType != "application/json" {
		t.Errorf("DataContentType = %q, want %q", evt.DataContentType, "application/json")
	}

	var parsed map[string]string
	if err := json.Unmarshal(evt.Data, &parsed); err != nil {
		t.Fatalf("data is not valid JSON: %v", err)
	}
	if parsed["key"] != "value" {
		t.Errorf("data[key] = %q, want %q", parsed["key"], "value")
	}
}

func TestCloudEvent_Marshal(t *testing.T) {
	evt, err := NewEvent(TypeActionApplied, "src", "sub", "test")
	if err != nil {
		t.Fatalf("NewEvent failed: %v", err)
	}

	bytes, err := evt.Marshal()
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}

	var roundtrip CloudEvent
	if err := json.Unmarshal(bytes, &roundtrip); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}
	if roundtrip.ID != evt.ID {
		t.Errorf("roundtrip ID mismatch: %q != %q", roundtrip.ID, evt.ID)
	}
	if roundtrip.Type != TypeActionApplied {
		t.Errorf("roundtrip Type = %q, want %q", roundtrip.Type, TypeActionApplied)
	}
}

func TestNewEvent_InvalidData(t *testing.T) {
	_, err := NewEvent(TypeIncidentDetected, "src", "sub", make(chan int))
	if err == nil {
		t.Error("expected error when marshaling a channel")
	}
}
