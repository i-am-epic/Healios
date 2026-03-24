package ai

import (
	"bufio"
	"context"
	"log/slog"
	"os"
	"strings"

	"google.golang.org/genai"
)

// thinkingSupported tracks whether the current model handles ThinkingConfig.
// Set to false on the first INVALID_ARGUMENT error so we stop sending it.
var thinkingSupported = true

// Client wraps the Gemini AI client with .env support and mock fallback.
type Client struct {
	gc        *genai.Client
	model     string
	enabled   bool
	allowMock bool
	logger    *slog.Logger
}

// NewClient creates a Client. If GEMINI_API_KEY is not set it returns a
// disabled client that serves mock responses.
func NewClient(logger *slog.Logger, allowMock bool) *Client {
	loadEnvFile(".env")
	apiKey := os.Getenv("GEMINI_API_KEY")
	model := os.Getenv("HEALIOS_AI_MODEL")
	if model == "" {
		model = "gemini-2.5-flash"
	}

	if apiKey == "" {
		if allowMock {
			logger.Info("AI client disabled - set GEMINI_API_KEY in .env for live mode")
		} else {
			logger.Error("AI strict mode is enabled but GEMINI_API_KEY is not set")
		}
		return &Client{model: model, allowMock: allowMock, logger: logger}
	}

	ctx := context.Background()
	gc, err := genai.NewClient(ctx, nil)
	if err != nil {
		if allowMock {
			logger.Warn("Failed to create Gemini client, falling back to mock", "error", err)
		} else {
			logger.Error("Failed to create Gemini client in strict mode", "error", err)
		}
		return &Client{model: model, allowMock: allowMock, logger: logger}
	}

	logger.Info("AI client enabled", "model", model)
	return &Client{gc: gc, model: model, enabled: true, allowMock: allowMock, logger: logger}
}

// Enabled returns true when a live Gemini connection is available.
func (c *Client) Enabled() bool { return c.enabled }

// Model returns the configured model name.
func (c *Client) Model() string { return c.model }

// RunAgent calls the Gemini model with the agent's system prompt, falling
// back to a mock result when the client is disabled or the call fails.
func (c *Client) RunAgent(ctx context.Context, agent *Agent, prompt string) *AgentResult {
	if !c.enabled {
		if !c.allowMock {
			return strictModeResult(agent, c.model, "AI disabled (strict mode)", "GEMINI_API_KEY is missing or AI client init failed while HEALIOS_AI_ALLOW_MOCK=false")
		}
		return agent.Mock(prompt)
	}

	config := &genai.GenerateContentConfig{}
	if agent.SystemPrompt != "" {
		config.SystemInstruction = genai.NewContentFromText(agent.SystemPrompt, "user")
	}
	if agent.UseThinking && thinkingSupported {
		config.ThinkingConfig = &genai.ThinkingConfig{
			ThinkingLevel: genai.ThinkingLevelLow,
		}
	}

	resp, err := c.gc.Models.GenerateContent(ctx, c.model, genai.Text(prompt), config)
	if err != nil {
		// If thinking is not supported by the model, disable it and retry.
		if agent.UseThinking && thinkingSupported && strings.Contains(err.Error(), "Thinking") {
			c.logger.Warn("Thinking not supported, retrying without it", "agent", agent.Name)
			thinkingSupported = false
			config.ThinkingConfig = nil
			resp, err = c.gc.Models.GenerateContent(ctx, c.model, genai.Text(prompt), config)
		}
		if err != nil {
			if c.allowMock {
				c.logger.Warn("Agent call failed, using mock", "agent", agent.Name, "error", err)
				return agent.Mock(prompt)
			}
			c.logger.Error("Agent call failed in strict mode", "agent", agent.Name, "error", err)
			return strictModeResult(agent, c.model, "AI request failed (strict mode)", err.Error())
		}
	}

	text := resp.Text()
	summary := text
	if len(summary) > 200 {
		summary = summary[:200]
	}

	return &AgentResult{
		Agent:   agent.Name,
		Summary: summary,
		Details: text,
		Model:   c.model,
	}
}

func strictModeResult(agent *Agent, model, summary, details string) *AgentResult {
	return &AgentResult{
		Agent:   agent.Name,
		Summary: summary,
		Details: details,
		Model:   model,
		IsMock:  false,
	}
}

// loadEnvFile reads a .env file and sets values not already in the process env.
func loadEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, "\"'")
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
}
