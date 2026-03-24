package ai

import (
	"context"
	"log/slog"
	"os"
	"testing"
)

func TestNewClientStrictModeNoAPIKey(t *testing.T) {
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("HEALIOS_AI_MODEL", "gemini-2.5-flash")

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	client := NewClient(logger, false)
	if client.Enabled() {
		t.Fatal("expected AI client to be disabled when key is missing")
	}

	agent := &Agent{
		Name: "test-agent",
		Mock: func(_ string) *AgentResult {
			return &AgentResult{Agent: "test-agent", Summary: "mock", IsMock: true}
		},
	}
	res := client.RunAgent(context.Background(), agent, "hello")
	if res.IsMock {
		t.Fatal("expected strict mode to avoid mock response")
	}
	if res.Summary != "AI disabled (strict mode)" {
		t.Fatalf("unexpected summary: %q", res.Summary)
	}
}
