package ai

import (
	"fmt"
	"math/rand"

	"github.com/healios/healios/internal/models"
)

// AgentResult is the output of running an AI agent.
type AgentResult struct {
	Agent   string `json:"agent"`
	Summary string `json:"summary"`
	Details string `json:"details"`
	Model   string `json:"model"`
	IsMock  bool   `json:"isMock"`
}

// Agent defines a specialised AI agent with a system prompt and mock fallback.
type Agent struct {
	Name         string
	Icon         string
	Description  string
	SystemPrompt string
	UseThinking  bool
	Mock         func(prompt string) *AgentResult
}

// ── Agent Definitions ───────────────────────────────────────────────────

var TriageAgent = &Agent{
	Name: "triage", Icon: "\U0001f50d",
	Description: "Fast severity assessment and initial diagnosis",
	SystemPrompt: "You are a Kubernetes incident triage specialist for Healios, " +
		"an autonomous self-healing platform. Analyse the incident and respond " +
		"with a concise triage: severity (1-10), urgency, and one-line diagnosis. " +
		"Be precise and technical. 2-3 sentences max.",
	Mock: mockTriage,
}

var RootCauseAgent = &Agent{
	Name: "root_cause", Icon: "\U0001f9e0",
	Description:  "Deep root cause analysis using thinking model",
	SystemPrompt: "You are a Kubernetes root cause analysis expert for Healios. " +
		"Given an incident with metrics, determine the most likely root cause. " +
		"Consider: resource contention, application bugs, configuration drift, " +
		"infrastructure issues. Think step-by-step. 3-5 sentences.",
	UseThinking: true,
	Mock:        mockRootCause,
}

var ConfidenceAgent = &Agent{
	Name: "confidence", Icon: "\U0001f4ca",
	Description: "Hybrid math+AI confidence scoring",
	SystemPrompt: "You are a confidence scorer for Kubernetes healing actions. " +
		"Given an incident, proposed action, and math-based confidence score, " +
		"assess whether the score is appropriate. Consider risk factors and " +
		"historical patterns. 2-3 sentences.",
	Mock: mockConfidence,
}

var ValidatorAgent = &Agent{
	Name: "validator", Icon: "\U0001f6e1\ufe0f",
	Description: "Safety validation of proposed actions",
	SystemPrompt: "You are a safety validator for autonomous Kubernetes " +
		"remediation. Review the proposed action against the incident and " +
		"guardrail results. Assess appropriateness, blast radius, and " +
		"reversibility. Give a clear APPROVED or CAUTION verdict. 2-3 sentences.",
	Mock: mockValidator,
}

var PostMortemAgent = &Agent{
	Name: "postmortem", Icon: "\U0001f4dd",
	Description:  "Post-incident analysis and pattern recognition",
	SystemPrompt: "You are a post-incident analyst for Healios. Review the " +
		"incident lifecycle (detection -> action -> outcome) and provide: one " +
		"key lesson learned and one improvement suggestion. 2-3 sentences.",
	UseThinking: true,
	Mock:        mockPostMortem,
}

// LogAnalysisAgent reads raw container logs to find the real failure signal.
var LogAnalysisAgent = &Agent{
	Name: "log_analysis", Icon: "\U0001f50e",
	Description: "Deep log analysis to identify root cause and recommend action",
	SystemPrompt: "You are a Kubernetes log analyst for Healios. You are given " +
		"recent container logs from a failing pod. Identify the specific error, " +
		"stack trace, or pattern that caused the failure. State: what crashed, " +
		"why it crashed, and whether the proposed remediation (restart/resource change/rollback) " +
		"directly addresses the root cause. 3-4 sentences, be specific about log evidence.",
	UseThinking: true,
	Mock:        mockLogAnalysis,
}

// ── Prompt Formatters ───────────────────────────────────────────────────

func FormatTriagePrompt(inc *models.Incident) string {
	base := fmt.Sprintf(
		"Incident %s: %s in %s/%s\nSeverity: %s\n"+
			"Metrics: mem_usage=%dMi mem_limit=%dMi cpu_limit=%dm "+
			"cpu_throttle=%.1f%% restarts=%d\nMessage: %s",
		inc.ID, inc.Type, inc.Namespace, inc.PodName, inc.Severity,
		inc.Metrics.MemUsageMiB, inc.Metrics.MemLimitMiB,
		inc.Metrics.CPULimitMillicores, inc.Metrics.CPUThrottlePercent,
		inc.Metrics.RestartCount, inc.Message)
	if inc.PodLogs != "" {
		base += "\n\nRecent container logs (last 100 lines):\n```\n" + inc.PodLogs + "\n```"
	}
	return base
}

func FormatRootCausePrompt(inc *models.Incident, action *models.ProposedAction) string {
	base := fmt.Sprintf(
		"Incident %s: %s in %s/%s\nProposed action: %s - %s\n"+
			"Metrics: mem=%dMi/%dMi cpu_limit=%dm cpu_throttle=%.1f%% restarts=%d\n"+
			"Message: %s",
		inc.ID, inc.Type, inc.Namespace, inc.PodName,
		action.Type, action.Description,
		inc.Metrics.MemUsageMiB, inc.Metrics.MemLimitMiB,
		inc.Metrics.CPULimitMillicores, inc.Metrics.CPUThrottlePercent,
		inc.Metrics.RestartCount, inc.Message)
	if inc.PodLogs != "" {
		base += "\n\nRecent container logs:\n```\n" + inc.PodLogs + "\n```"
	}
	return base
}

// FormatLogAnalysisPrompt builds a prompt exclusively from raw pod logs and the incident context.
func FormatLogAnalysisPrompt(inc *models.Incident, action *models.ProposedAction) string {
	logs := inc.PodLogs
	if logs == "" {
		logs = "(no logs available)"
	}
	return fmt.Sprintf(
		"Pod %s/%s failed with incident type %s.\n"+
			"Proposed fix: %s — %s\n\n"+
			"Container logs (last 100 lines):\n```\n%s\n```\n\n"+
			"Analyse the logs. Does the proposed fix directly address what you see? "+
			"What specific error caused this failure?",
		inc.Namespace, inc.PodName, inc.Type,
		action.Type, action.Description, logs)
}

func FormatConfidencePrompt(inc *models.Incident, action *models.ProposedAction, mathConf float64) string {
	return fmt.Sprintf(
		"Incident %s (%s) in %s/%s\nAction: %s - %s\n"+
			"Math-based confidence: %.0f%%\n"+
			"Should this confidence be adjusted? Assess risk factors.",
		inc.ID, inc.Type, inc.Namespace, inc.PodName,
		action.Type, action.Description, mathConf*100)
}

func FormatValidatorPrompt(inc *models.Incident, action *models.ProposedAction, guardrailPassed bool, conf float64) string {
	guard := "PASSED"
	if !guardrailPassed {
		guard = "BLOCKED"
	}
	return fmt.Sprintf(
		"Incident %s (%s) in %s/%s\nAction: %s - %s\n"+
			"Confidence: %.0f%%\nGuardrails: %s\nValidate this action for safety.",
		inc.ID, inc.Type, inc.Namespace, inc.PodName,
		action.Type, action.Description, conf*100, guard)
}

func FormatPostMortemPrompt(inc *models.Incident, action *models.ProposedAction, outcome string, conf float64) string {
	return fmt.Sprintf(
		"Incident %s (%s) in %s/%s\nAction taken: %s - %s\n"+
			"Outcome: %s | Confidence: %.0f%%\nProvide lessons learned.",
		inc.ID, inc.Type, inc.Namespace, inc.PodName,
		action.Type, action.Description, outcome, conf*100)
}

// ── Mock Responses ──────────────────────────────────────────────────────

func mockTriage(_ string) *AgentResult {
	r := []string{
		"Severity 8/10, HIGH urgency. OOMKilled due to memory pressure - container exceeded limit with no headroom. Immediate resource adjustment recommended.",
		"Severity 9/10, CRITICAL. CrashLoopBackOff with escalating restarts - likely startup dependency failure or config error. Needs immediate investigation.",
		"Severity 6/10, MEDIUM urgency. CPU throttling indicates resource starvation - workload needs CPU limit increase or HPA tuning.",
		"Severity 7/10, HIGH urgency. Memory utilisation at 95%% of limit - OOM imminent without intervention. Pattern suggests gradual memory leak.",
	}
	s := r[rand.Intn(len(r))]
	return &AgentResult{Agent: "triage", Summary: s, Details: s, IsMock: true, Model: "mock"}
}

func mockRootCause(_ string) *AgentResult {
	r := []string{
		"Root cause: Memory leak in application heap. Container reached 95%% memory limit before OOM kill. Evidence: monotonically increasing memory usage across restarts. Likely cause: unbounded cache or connection pool growth.",
		"Root cause: Startup dependency failure. Container fails health check within 30s of launch. The crash loop pattern with 3+ restarts is consistent with a missing ConfigMap or unavailable upstream service.",
		"Root cause: CPU starvation from insufficient limits. P99 CPU usage exceeds the configured limit causing kernel throttling. Exacerbated by noisy-neighbour pods on the same node.",
	}
	s := r[rand.Intn(len(r))]
	return &AgentResult{Agent: "root_cause", Summary: s, Details: s, IsMock: true, Model: "mock"}
}

func mockConfidence(_ string) *AgentResult {
	adj := 85 + rand.Intn(12)
	r := []string{
		fmt.Sprintf("Math confidence looks reasonable. Adjusted score: %d%%. Risk factors: possible recurrence within 24h if root cause is not addressed. The fix is a valid short-term mitigation.", adj),
		fmt.Sprintf("Confidence adjusted to %d%%. The math model is slightly optimistic - similar incidents in this namespace have recurred 40%% of the time. Recommend applying fix with follow-up monitoring.", adj),
		fmt.Sprintf("Score %d%% is appropriate. The proposed action directly addresses the symptom with low blast radius. Historical success rate for this action type is above 90%%.", adj),
	}
	s := r[rand.Intn(len(r))]
	return &AgentResult{Agent: "confidence", Summary: s, Details: s, IsMock: true, Model: "mock"}
}

func mockValidator(_ string) *AgentResult {
	r := []string{
		"APPROVED - Action is safe and reversible. The resource adjustment targets only the affected pod with no cross-namespace impact. Blast radius: minimal. Rollback available via previous resource spec.",
		"APPROVED with CAUTION - Fix addresses symptom but may mask underlying issue. Recommend scheduling root cause investigation within 48h. Blast radius contained to single deployment.",
		"APPROVED - Restart action is the standard remediation for this failure mode. Container will be rescheduled on the same node. Service disruption under 5s with rolling update strategy.",
	}
	s := r[rand.Intn(len(r))]
	return &AgentResult{Agent: "validator", Summary: s, Details: s, IsMock: true, Model: "mock"}
}

func mockPostMortem(_ string) *AgentResult {
	r := []string{
		"Lesson: Automated remediation resolved the incident in under 10s. However this is the 3rd similar incident this week suggesting a systemic issue. Recommendation: add memory usage alerts at 80%% threshold and investigate application memory patterns.",
		"Lesson: Quick detection and healing prevented user impact. The guardrail system correctly validated the action. Improvement: consider adding predictive scaling based on observed traffic patterns.",
		"Lesson: The healing pipeline worked as designed. Key insight: restarts in this namespace correlate with deployment rollouts. Recommendation: add pre-deployment health checks and canary analysis.",
	}
	s := r[rand.Intn(len(r))]
	return &AgentResult{Agent: "postmortem", Summary: s, Details: s, IsMock: true, Model: "mock"}
}

func mockLogAnalysis(_ string) *AgentResult {
	r := []string{
		"Log analysis: container exited with OOM signal — heap usage exceeded limit with no headroom. Proposed memory increase directly addresses the observed allocation spike. Evidence: 'fatal error: runtime: out of memory' at the last log line.",
		"Log analysis: container failed readiness probe — health endpoint /healthz not responding within timeout. This is a transient startup issue (connection refused on TCP port 8080). A clean pod restart should allow the container to initialise correctly.",
		"Log analysis: crash-loop caused by missing environment variable 'DATABASE_URL' — application panics at startup before serving traffic. A pod restart alone will not fix this; the ConfigMap or Secret should be checked. Proposed restart is a short-term stabilisation only.",
		"Log analysis: CPU throttling visible in logs as high request latency (>2000ms). No application error, purely resource starvation. Proposed CPU limit increase is the correct fix.",
	}
	s := r[rand.Intn(len(r))]
	return &AgentResult{Agent: "log_analysis", Summary: s, Details: s, IsMock: true, Model: "mock"}
}
