package statemachine

import (
	"log/slog"
	"os"
	"testing"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestMachine_InitialState(t *testing.T) {
	m := NewMachine("inc-1", testLogger())
	if m.Current() != StateIdle {
		t.Errorf("initial state = %q, want %q", m.Current(), StateIdle)
	}
}

func TestMachine_ValidTransitions(t *testing.T) {
	m := NewMachine("inc-2", testLogger())

	steps := []struct {
		to     State
		reason string
	}{
		{StateMonitoring, "start monitoring"},
		{StateIncident, "incident detected"},
		{StateDeciding, "evaluating rules"},
		{StateActing, "applying action"},
		{StateMonitoring, "back to monitoring"},
	}

	for _, step := range steps {
		if err := m.TransitionTo(step.to, step.reason); err != nil {
			t.Fatalf("TransitionTo(%s) failed: %v", step.to, err)
		}
		if m.Current() != step.to {
			t.Errorf("state after transition = %q, want %q", m.Current(), step.to)
		}
	}

	transitions := m.Transitions()
	if len(transitions) != len(steps) {
		t.Errorf("transition count = %d, want %d", len(transitions), len(steps))
	}
}

func TestMachine_InvalidTransition(t *testing.T) {
	m := NewMachine("inc-3", testLogger())

	// IDLE -> ACTING is not valid
	err := m.TransitionTo(StateActing, "skip ahead")
	if err == nil {
		t.Fatal("expected error for invalid transition IDLE -> ACTING")
	}
	if m.Current() != StateIdle {
		t.Errorf("state should remain IDLE, got %q", m.Current())
	}
}

func TestMachine_ResetToIdle(t *testing.T) {
	m := NewMachine("inc-4", testLogger())
	_ = m.TransitionTo(StateMonitoring, "start")
	_ = m.TransitionTo(StateIncident, "incident")

	m.Reset("cleanup")
	if m.Current() != StateIdle {
		t.Errorf("state after reset = %q, want %q", m.Current(), StateIdle)
	}
}

func TestRegistry_GetCreatesNew(t *testing.T) {
	reg := NewRegistry(testLogger())
	m := reg.Get("inc-10")
	if m == nil {
		t.Fatal("Get should create a new machine")
	}
	if m.Current() != StateIdle {
		t.Errorf("new machine state = %q, want %q", m.Current(), StateIdle)
	}

	// Getting again should return the same one
	m2 := reg.Get("inc-10")
	if m != m2 {
		t.Error("Get should return the same machine for the same ID")
	}
}

func TestRegistry_Remove(t *testing.T) {
	reg := NewRegistry(testLogger())
	reg.Get("inc-20")
	reg.Remove("inc-20")

	// A new Get should create a fresh machine
	m := reg.Get("inc-20")
	if m.Current() != StateIdle {
		t.Errorf("fresh machine after remove state = %q, want %q", m.Current(), StateIdle)
	}
	if reg.ActiveCount() != 1 {
		t.Errorf("active count = %d, want 1", reg.ActiveCount())
	}
}

func TestRegistry_ActiveCount(t *testing.T) {
	reg := NewRegistry(testLogger())

	if reg.ActiveCount() != 0 {
		t.Errorf("initial active count = %d, want 0", reg.ActiveCount())
	}

	reg.Get("a")
	reg.Get("b")
	reg.Get("c")

	if reg.ActiveCount() != 3 {
		t.Errorf("active count = %d, want 3", reg.ActiveCount())
	}

	reg.Remove("b")
	if reg.ActiveCount() != 2 {
		t.Errorf("active count after remove = %d, want 2", reg.ActiveCount())
	}
}
