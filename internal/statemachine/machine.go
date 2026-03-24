package statemachine

import (
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// State represents the current phase of Healios processing for an incident.
type State string

const (
	StateIdle       State = "IDLE"
	StateMonitoring State = "MONITORING"
	StateIncident   State = "INCIDENT"
	StateDeciding   State = "DECIDING"
	StateActing     State = "ACTING"
)

// Transition represents a state change event.
type Transition struct {
	From       State
	To         State
	IncidentID string
	Timestamp  time.Time
	Reason     string
}

// valid transitions map
var validTransitions = map[State][]State{
	StateIdle:       {StateMonitoring},
	StateMonitoring: {StateIncident, StateIdle},
	StateIncident:   {StateDeciding, StateIdle},
	StateDeciding:   {StateActing, StateIdle},
	StateActing:     {StateMonitoring, StateIdle},
}

// Machine manages the lifecycle state for a single incident.
type Machine struct {
	mu          sync.RWMutex
	state       State
	incidentID  string
	transitions []Transition
	logger      *slog.Logger
}

// NewMachine creates a new state machine starting in IDLE.
func NewMachine(incidentID string, logger *slog.Logger) *Machine {
	return &Machine{
		state:      StateIdle,
		incidentID: incidentID,
		logger:     logger,
	}
}

// Current returns the current state.
func (m *Machine) Current() State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.state
}

// Transitions returns the full history of state transitions.
func (m *Machine) Transitions() []Transition {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cp := make([]Transition, len(m.transitions))
	copy(cp, m.transitions)
	return cp
}

// TransitionTo moves the machine to the next state if the transition is valid.
func (m *Machine) TransitionTo(next State, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	allowed, ok := validTransitions[m.state]
	if !ok {
		return fmt.Errorf("no transitions defined from state %s", m.state)
	}

	for _, s := range allowed {
		if s == next {
			t := Transition{
				From:       m.state,
				To:         next,
				IncidentID: m.incidentID,
				Timestamp:  time.Now().UTC(),
				Reason:     reason,
			}
			m.transitions = append(m.transitions, t)
			m.state = next
			m.logger.Info("state transition",
				"incident", m.incidentID,
				"from", m.state,
				"to", next,
				"reason", reason,
			)
			return nil
		}
	}
	return fmt.Errorf("invalid transition from %s to %s", m.state, next)
}

// Reset returns the machine to IDLE.
func (m *Machine) Reset(reason string) {
	_ = m.TransitionTo(StateIdle, reason)
}

// MachineRegistry tracks state machines for all active incidents.
type MachineRegistry struct {
	mu       sync.RWMutex
	machines map[string]*Machine
	logger   *slog.Logger
}

// NewRegistry creates a new registry for tracking incident state machines.
func NewRegistry(logger *slog.Logger) *MachineRegistry {
	return &MachineRegistry{
		machines: make(map[string]*Machine),
		logger:   logger,
	}
}

// Get returns the machine for an incident, creating one if it doesn't exist.
func (r *MachineRegistry) Get(incidentID string) *Machine {
	r.mu.Lock()
	defer r.mu.Unlock()

	if m, ok := r.machines[incidentID]; ok {
		return m
	}
	m := NewMachine(incidentID, r.logger)
	r.machines[incidentID] = m
	return m
}

// Remove cleans up a completed incident's machine.
func (r *MachineRegistry) Remove(incidentID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.machines, incidentID)
}

// ActiveCount returns the number of active state machines.
func (r *MachineRegistry) ActiveCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.machines)
}
