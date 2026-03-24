package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/healios/healios/internal/ai"
	"github.com/healios/healios/internal/guardrails"
	"github.com/healios/healios/internal/models"
	"github.com/healios/healios/internal/prediction"
	"github.com/healios/healios/internal/rules"
	"github.com/healios/healios/internal/statemachine"
)

//go:embed dashboard.html
var dashboardHTML []byte

type sseEvent struct {
	Type string      `json:"type"`
	Time string      `json:"time"`
	Data interface{} `json:"data"`
}

var (
	clients   = make(map[chan sseEvent]bool)
	clientsMu sync.Mutex

	totalIncidents int
	totalHealed    int
	totalBlocked   int
	sumConfidence  float64
	statsMu        sync.Mutex

	eng      *rules.Engine
	reg      *statemachine.MachineRegistry
	guard    *guardrails.Enforcer
	aiClient *ai.Client
	predEng  *prediction.Engine
	logger   *slog.Logger

	demoOn   bool
	demoStop chan struct{}
	demoMu   sync.Mutex

	// time-series data for charts
	confHistory   []confPoint
	confHistoryMu sync.Mutex

	incidentCounts   = map[string]int{"OOMKilled": 0, "CrashLoopBackOff": 0, "CPUThrottle": 0, "ImagePullBackOff": 0, "NodeNotReady": 0, "DiskPressure": 0, "ReadinessProbeFail": 0}
	incidentCountsMu sync.Mutex
)

type confPoint struct {
	Time  string  `json:"t"`
	Value float64 `json:"v"`
	ID    string  `json:"id"`
}

func main() {
	logger = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	eng = rules.NewEngine()
	reg = statemachine.NewRegistry(logger)
	guard = guardrails.NewEnforcer("demo-cluster", 0.60, 30, logger)
	aiClient = ai.NewClient(logger, true)
	predEng = prediction.NewEngine(logger)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveDashboard)
	mux.HandleFunc("GET /api/events", handleSSE)
	mux.HandleFunc("GET /api/stats", handleStats)
	mux.HandleFunc("GET /api/chart-data", handleChartData)
	mux.HandleFunc("POST /api/chaos/oom", func(w http.ResponseWriter, r *http.Request) {
		go runPipeline(models.IncidentOOMKilled)
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/chaos/crashloop", func(w http.ResponseWriter, r *http.Request) {
		go runPipeline(models.IncidentCrashLoopBackOff)
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/chaos/cpu", func(w http.ResponseWriter, r *http.Request) {
		go runPipeline(models.IncidentCPUThrottle)
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/chaos/imagepull", func(w http.ResponseWriter, r *http.Request) {
		go runPipeline(models.IncidentImagePullBackOff)
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/chaos/nodenotready", func(w http.ResponseWriter, r *http.Request) {
		go runPipeline(models.IncidentNodeNotReady)
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/chaos/diskpressure", func(w http.ResponseWriter, r *http.Request) {
		go runPipeline(models.IncidentDiskPressure)
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/chaos/readiness", func(w http.ResponseWriter, r *http.Request) {
		go runPipeline(models.IncidentReadinessProbeFail)
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/chaos/random", func(w http.ResponseWriter, r *http.Request) {
		types := []models.IncidentType{models.IncidentOOMKilled, models.IncidentCrashLoopBackOff, models.IncidentCPUThrottle, models.IncidentImagePullBackOff, models.IncidentNodeNotReady, models.IncidentDiskPressure, models.IncidentReadinessProbeFail}
		go runPipeline(types[rand.Intn(len(types))])
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/demo/toggle", handleDemoToggle)
	mux.HandleFunc("GET /api/predictions", handlePredictions)
	mux.HandleFunc("POST /api/replay", handleReplay)

	aiMode := "MOCK"
	if aiClient.Enabled() {
		aiMode = "LIVE (" + aiClient.Model() + ")"
	}

	port := "3000"
	fmt.Println()
	fmt.Println("  ╔══════════════════════════════════════════════╗")
	fmt.Println("  ║       HEALIOS — Self-Healing Terminal        ║")
	fmt.Printf("  ║  Dashboard  → http://localhost:%s            ║\n", port)
	fmt.Printf("  ║  AI Agents  → %s                    ║\n", pad(aiMode, 13))
	fmt.Println("  ╚══════════════════════════════════════════════╝")
	fmt.Println()

	if err := http.ListenAndServe(":"+port, mux); err != nil {
		logger.Error("server failed", "error", err)
		os.Exit(1)
	}
}

func pad(s string, width int) string {
	for len(s) < width {
		s += " "
	}
	return s
}

func serveDashboard(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(dashboardHTML)
}

func handleSSE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	ch := make(chan sseEvent, 64)
	clientsMu.Lock()
	clients[ch] = true
	clientsMu.Unlock()
	defer func() {
		clientsMu.Lock()
		delete(clients, ch)
		clientsMu.Unlock()
	}()

	sendOne(w, flusher, sseEvent{Type: "connected", Time: now(), Data: map[string]interface{}{
		"aiEnabled": aiClient.Enabled(),
		"aiModel":   aiClient.Model(),
		"agents":    []string{"triage", "root_cause", "confidence", "validator", "postmortem"},
	}})
	sendOne(w, flusher, sseEvent{Type: "stats", Time: now(), Data: snapStats()})

	for {
		select {
		case evt := <-ch:
			sendOne(w, flusher, evt)
		case <-r.Context().Done():
			return
		}
	}
}

func handleStats(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snapStats())
}

func handleChartData(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	confHistoryMu.Lock()
	data := make([]confPoint, len(confHistory))
	copy(data, confHistory)
	confHistoryMu.Unlock()
	json.NewEncoder(w).Encode(data)
}

func handleDemoToggle(w http.ResponseWriter, _ *http.Request) {
	demoMu.Lock()
	defer demoMu.Unlock()
	if demoOn {
		close(demoStop)
		demoOn = false
	} else {
		demoStop = make(chan struct{})
		demoOn = true
		go runAutoDemo(demoStop)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"running": demoOn})
}

func runAutoDemo(stop chan struct{}) {
	types := []models.IncidentType{
		models.IncidentOOMKilled,
		models.IncidentCrashLoopBackOff,
		models.IncidentCPUThrottle,
		models.IncidentImagePullBackOff,
		models.IncidentNodeNotReady,
		models.IncidentDiskPressure,
		models.IncidentReadinessProbeFail,
	}
	for {
		select {
		case <-stop:
			return
		case <-time.After(time.Duration(4+rand.Intn(5)) * time.Second):
			runPipeline(types[rand.Intn(len(types))])
		}
	}
}

func handlePredictions(w http.ResponseWriter, _ *http.Request) {
	predictions := predEng.Predict("demo-cluster")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(predictions)
}

func handleReplay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Type string `json:"type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	iType := models.IncidentType(req.Type)
	// Replay: run the same pipeline but inject metric history first
	inc := fakeIncident(iType)
	// Simulate accumulating metrics over time (historical replay)
	now := time.Now()
	collector := predEng.Collector()
	for i := 0; i < 20; i++ {
		ts := now.Add(time.Duration(-20+i) * time.Minute)
		// Memory growing steadily for replay
		collector.RecordSample(inc.Namespace, inc.PodName, inc.DeploymentName, "mem",
			float64(100+i*20), ts)
		collector.RecordSample(inc.Namespace, inc.PodName, inc.DeploymentName, "cpu",
			float64(200+i*10), ts)
	}
	go runPipeline(iType)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "replaying", "incidentType": string(iType)})
}

// ── Pipeline with AI Agents ───────────────────────────────────────

func runPipeline(iType models.IncidentType) {
	ctx := context.Background()
	inc := fakeIncident(iType)
	id := inc.ID

	// Track incident type for charts
	incidentCountsMu.Lock()
	incidentCounts[string(iType)]++
	incidentCountsMu.Unlock()

	statsMu.Lock()
	totalIncidents++
	statsMu.Unlock()

	// ── Stage 1: Detect ──
	emit("incident", map[string]interface{}{
		"id": id, "type": string(inc.Type), "pod": inc.PodName,
		"namespace": inc.Namespace, "severity": string(inc.Severity), "message": inc.Message,
	})
	sleep(400)

	// ── AI Agent: Triage ──
	emit("agent_start", map[string]string{"id": id, "agent": "triage"})
	triageResult := aiClient.RunAgent(ctx, ai.TriageAgent, ai.FormatTriagePrompt(&inc))
	emit("agent_result", map[string]interface{}{
		"id": id, "agent": "triage", "icon": "🔍",
		"summary": triageResult.Summary, "details": triageResult.Details,
		"isMock": triageResult.IsMock, "model": triageResult.Model,
	})
	sleep(300)

	// ── Stage 2: State transitions ──
	sm := reg.Get(id)
	sm.TransitionTo(statemachine.StateMonitoring, "telemetry anomaly")
	sm.TransitionTo(statemachine.StateIncident, "incident confirmed")

	// ── Stage 3: Rules ──
	action, matched := eng.Evaluate(&inc)
	if !matched {
		emit("no_match", map[string]string{"id": id, "message": "No rule matched"})
		sm.Reset("no match")
		reg.Remove(id)
		broadcastStats()
		return
	}
	emit("rule", map[string]interface{}{
		"id": id, "actionType": string(action.Type), "description": action.Description,
	})
	sm.TransitionTo(statemachine.StateDeciding, "rule matched")
	sleep(400)

	// ── AI Agent: Root Cause (thinking model) ──
	emit("agent_start", map[string]string{"id": id, "agent": "root_cause"})
	rcResult := aiClient.RunAgent(ctx, ai.RootCauseAgent, ai.FormatRootCausePrompt(&inc, action))
	emit("agent_result", map[string]interface{}{
		"id": id, "agent": "root_cause", "icon": "🧠",
		"summary": rcResult.Summary, "details": rcResult.Details,
		"isMock": rcResult.IsMock, "model": rcResult.Model,
		"thinking": true,
	})
	sleep(400)

	// ── Stage 4: Simulation (math) ──
	conf := mathConfidence(inc)
	outcome := "pod_stabilised"
	if conf < 0.60 {
		outcome = "insufficient_fix"
	} else if conf < 0.85 {
		outcome = "marginal_fix"
	}
	emit("simulation", map[string]interface{}{
		"id": id, "confidence": fmt.Sprintf("%.0f%%", conf*100), "outcome": outcome, "raw": conf,
	})
	sleep(300)

	// ── AI Agent: Confidence ──
	emit("agent_start", map[string]string{"id": id, "agent": "confidence"})
	confResult := aiClient.RunAgent(ctx, ai.ConfidenceAgent, ai.FormatConfidencePrompt(&inc, action, conf))
	emit("agent_result", map[string]interface{}{
		"id": id, "agent": "confidence", "icon": "📊",
		"summary": confResult.Summary, "details": confResult.Details,
		"isMock": confResult.IsMock, "model": confResult.Model,
	})
	sleep(300)

	action.ConfidenceScore = conf

	// ── Stage 4b: Prediction (TTF + anomaly) ──
	predEng.Ingest(&inc)
	predictions := predEng.PredictForPod("demo-cluster", inc.Namespace, inc.PodName)
	if len(predictions) > 0 {
		for _, p := range predictions {
			emit("prediction", map[string]interface{}{
				"id": id, "pod": p.PodName, "predictedType": string(p.PredictedType),
				"ttf": p.TimeToFailure, "ttfSeconds": p.TTFSeconds,
				"confidence":     fmt.Sprintf("%.0f%%", p.Confidence*100),
				"recommendation": p.Recommendation, "severity": string(p.Severity),
				"currentValue": p.CurrentValue, "threshold": p.Threshold,
				"trendPerSecond": p.TrendPerSecond,
			})
		}
		// Enrich confidence with TTF
		conf = predEng.EnrichConfidence(&inc, conf)
		action.ConfidenceScore = conf
		emit("prediction_enrichment", map[string]interface{}{
			"id": id, "enrichedConfidence": fmt.Sprintf("%.0f%%", conf*100),
			"predictionCount": len(predictions),
		})
		sleep(300)
	}

	// Record confidence for chart
	confHistoryMu.Lock()
	confHistory = append(confHistory, confPoint{Time: now(), Value: conf * 100, ID: id})
	if len(confHistory) > 50 {
		confHistory = confHistory[len(confHistory)-50:]
	}
	confHistoryMu.Unlock()

	// ── Stage 5: Guardrails ──
	allowed, reason := guard.Check(action, &inc)
	if allowed {
		emit("guardrail", map[string]interface{}{"id": id, "result": "passed", "reason": "All 5 guardrails passed"})
	} else {
		emit("guardrail", map[string]interface{}{"id": id, "result": "blocked", "reason": reason})
	}
	sleep(300)

	// ── AI Agent: Validator ──
	emit("agent_start", map[string]string{"id": id, "agent": "validator"})
	valResult := aiClient.RunAgent(ctx, ai.ValidatorAgent, ai.FormatValidatorPrompt(&inc, action, allowed, conf))
	emit("agent_result", map[string]interface{}{
		"id": id, "agent": "validator", "icon": "🛡️",
		"summary": valResult.Summary, "details": valResult.Details,
		"isMock": valResult.IsMock, "model": valResult.Model,
	})
	sleep(300)

	// ── Stage 6: Execute or Block ──
	finalOutcome := "healed"
	if !allowed {
		finalOutcome = "blocked"
		statsMu.Lock()
		totalBlocked++
		statsMu.Unlock()
		emit("action", map[string]interface{}{
			"id": id, "status": "blocked", "reason": reason, "type": string(action.Type),
			"pod": inc.PodName, "namespace": inc.Namespace,
		})
		sm.Reset("guardrail blocked")
		reg.Remove(id)
	} else {
		sm.TransitionTo(statemachine.StateActing, "executing")
		sleep(300)
		statsMu.Lock()
		totalHealed++
		sumConfidence += conf
		statsMu.Unlock()
		emit("action", map[string]interface{}{
			"id": id, "status": "healed", "type": string(action.Type),
			"description": action.Description, "confidence": fmt.Sprintf("%.0f%%", conf*100),
			"pod": inc.PodName, "namespace": inc.Namespace,
		})
		sm.TransitionTo(statemachine.StateMonitoring, "applied")
		sm.Reset("resolved")
		reg.Remove(id)
	}

	// ── AI Agent: Post-Mortem ──
	emit("agent_start", map[string]string{"id": id, "agent": "postmortem"})
	pmResult := aiClient.RunAgent(ctx, ai.PostMortemAgent, ai.FormatPostMortemPrompt(&inc, action, finalOutcome, conf))
	emit("agent_result", map[string]interface{}{
		"id": id, "agent": "postmortem", "icon": "📝",
		"summary": pmResult.Summary, "details": pmResult.Details,
		"isMock": pmResult.IsMock, "model": pmResult.Model,
	})

	broadcastStats()
}

// ── Helpers ───────────────────────────────────────────────────────

func broadcast(evt sseEvent) {
	clientsMu.Lock()
	defer clientsMu.Unlock()
	for ch := range clients {
		select {
		case ch <- evt:
		default:
		}
	}
}

func emit(typ string, data interface{}) {
	broadcast(sseEvent{Type: typ, Time: now(), Data: data})
}

func broadcastStats() { emit("stats", snapStats()) }

func snapStats() map[string]interface{} {
	statsMu.Lock()
	defer statsMu.Unlock()
	avg := 0.0
	if totalHealed > 0 {
		avg = sumConfidence / float64(totalHealed) * 100
	}
	healRate := 0.0
	total := totalHealed + totalBlocked
	if total > 0 {
		healRate = float64(totalHealed) / float64(total) * 100
	}
	incidentCountsMu.Lock()
	dist := map[string]int{
		"OOMKilled":          incidentCounts["OOMKilled"],
		"CrashLoopBackOff":   incidentCounts["CrashLoopBackOff"],
		"CPUThrottle":        incidentCounts["CPUThrottle"],
		"ImagePullBackOff":   incidentCounts["ImagePullBackOff"],
		"NodeNotReady":       incidentCounts["NodeNotReady"],
		"DiskPressure":       incidentCounts["DiskPressure"],
		"ReadinessProbeFail": incidentCounts["ReadinessProbeFail"],
	}
	incidentCountsMu.Unlock()
	return map[string]interface{}{
		"totalIncidents":    totalIncidents,
		"totalHealed":       totalHealed,
		"totalBlocked":      totalBlocked,
		"avgConfidence":     fmt.Sprintf("%.0f", avg),
		"healRate":          fmt.Sprintf("%.0f", healRate),
		"aiEnabled":         aiClient.Enabled(),
		"distribution":      dist,
		"activePredictions": len(predEng.Predict("demo-cluster")),
	}
}

func sendOne(w http.ResponseWriter, f http.Flusher, evt sseEvent) {
	data, _ := json.Marshal(evt)
	fmt.Fprintf(w, "data: %s\n\n", data)
	f.Flush()
}

func now() string  { return time.Now().Format("15:04:05") }
func sleep(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }

func mathConfidence(inc models.Incident) float64 {
	switch inc.Type {
	case models.IncidentOOMKilled:
		return 0.85 + rand.Float64()*0.12
	case models.IncidentCrashLoopBackOff:
		if inc.Metrics.RestartCount > 10 {
			return 0.25 + rand.Float64()*0.15
		}
		return 0.75 + rand.Float64()*0.15
	case models.IncidentCPUThrottle:
		return 0.80 + rand.Float64()*0.15
	case models.IncidentImagePullBackOff:
		return 0.88 + rand.Float64()*0.10
	case models.IncidentNodeNotReady:
		return 0.60 + rand.Float64()*0.20
	case models.IncidentDiskPressure:
		return 0.70 + rand.Float64()*0.18
	case models.IncidentReadinessProbeFail:
		if inc.Metrics.ProbeFailCount > 10 {
			return 0.40 + rand.Float64()*0.15
		}
		return 0.78 + rand.Float64()*0.15
	}
	return 0.50
}

func fakeIncident(iType models.IncidentType) models.Incident {
	ns := []string{"production", "staging", "api-gateway", "payments", "auth"}[rand.Intn(5)]
	pods := map[models.IncidentType][]string{
		models.IncidentOOMKilled:          {"redis-cache-0", "worker-7f8d9", "ml-inference-abc", "data-processor-v2", "session-store-3k"},
		models.IncidentCrashLoopBackOff:   {"api-server-xyz", "webhook-handler-k9", "cron-job-45f", "auth-service-m3", "notification-svc"},
		models.IncidentCPUThrottle:        {"load-balancer-3d", "data-pipeline-8x", "search-index-qr", "recommendation-ai", "analytics-etl"},
		models.IncidentImagePullBackOff:   {"frontend-v3-abc", "canary-deploy-9f", "sidecar-proxy-2x", "batch-worker-img", "api-gateway-new"},
		models.IncidentNodeNotReady:       {"node-pool-a-vm1", "node-pool-b-vm3", "spot-worker-7z", "gpu-node-4k", "arm-builder-2m"},
		models.IncidentDiskPressure:       {"log-collector-8d", "prometheus-shard", "elastic-data-0", "minio-store-5f", "registry-mirror"},
		models.IncidentReadinessProbeFail: {"checkout-svc-3r", "payment-gw-7x", "inventory-api-q2", "user-profile-4d", "order-processor"},
	}
	podList := pods[iType]
	pod := podList[rand.Intn(len(podList))]
	id := fmt.Sprintf("inc-%05d", rand.Intn(99999))

	var m models.MetricSnapshot
	var sev models.Severity
	var msg string
	switch iType {
	case models.IncidentOOMKilled:
		lim := int64(256 + rand.Intn(768))
		usage := lim - int64(rand.Intn(30))
		m = models.MetricSnapshot{MemLimitMiB: lim, MemUsageMiB: usage, RestartCount: int32(1 + rand.Intn(5))}
		sev = models.SeverityHigh
		msg = fmt.Sprintf("OOMKilled: using %dMi of %dMi limit (%.0f%% utilisation)", usage, lim, float64(usage)/float64(lim)*100)
	case models.IncidentCrashLoopBackOff:
		restarts := int32(3 + rand.Intn(18))
		m = models.MetricSnapshot{RestartCount: restarts}
		sev = models.SeverityCritical
		msg = fmt.Sprintf("CrashLoopBackOff: %d restarts, container failing on startup", restarts)
	case models.IncidentCPUThrottle:
		cpu := int64(250 + rand.Intn(500))
		thr := 80.0 + rand.Float64()*15
		m = models.MetricSnapshot{CPULimitMillicores: cpu, CPUThrottlePercent: thr}
		sev = models.SeverityMedium
		msg = fmt.Sprintf("CPU throttle %.0f%% at %dm limit — workload starved", thr, cpu)
	case models.IncidentImagePullBackOff:
		errs := int32(1 + rand.Intn(8))
		m = models.MetricSnapshot{ImagePullErrors: errs, PodPhase: "Pending"}
		sev = models.SeverityHigh
		msg = fmt.Sprintf("ImagePullBackOff: %d pull errors — image tag may not exist", errs)
	case models.IncidentNodeNotReady:
		cond := []string{"NetworkUnavailable", "MemoryPressure", "PIDPressure", "KubeletDown"}[rand.Intn(4)]
		m = models.MetricSnapshot{NodeCondition: cond, PodPhase: "Unknown"}
		sev = models.SeverityCritical
		msg = fmt.Sprintf("Node NotReady — condition: %s, pods unschedulable", cond)
	case models.IncidentDiskPressure:
		disk := 85.0 + rand.Float64()*14
		m = models.MetricSnapshot{DiskUsagePercent: disk}
		sev = models.SeverityHigh
		msg = fmt.Sprintf("DiskPressure: node disk at %.0f%% — evictions imminent", disk)
	case models.IncidentReadinessProbeFail:
		fails := int32(3 + rand.Intn(12))
		m = models.MetricSnapshot{ProbeFailCount: fails, PodPhase: "Running"}
		sev = models.SeverityMedium
		msg = fmt.Sprintf("Readiness probe failed %d times — pod removed from service", fails)
	}

	return models.Incident{
		ID: id, ClusterName: "demo-cluster", Namespace: ns,
		PodName: pod, ContainerName: "app", DeploymentName: pod + "-deploy",
		Type: iType, Severity: sev, DetectedAt: time.Now(), Metrics: m, Message: msg,
	}
}
