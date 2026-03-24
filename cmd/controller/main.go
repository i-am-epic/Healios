package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/healios/healios/internal/ai"
	"github.com/healios/healios/internal/api"
	"github.com/healios/healios/internal/approval"
	"github.com/healios/healios/internal/config"
	"github.com/healios/healios/internal/diagnosis"
	"github.com/healios/healios/internal/eventstream"
	"github.com/healios/healios/internal/executor"
	"github.com/healios/healios/internal/guardrails"
	"github.com/healios/healios/internal/metrics"
	"github.com/healios/healios/internal/models"
	"github.com/healios/healios/internal/multicluster"
	"github.com/healios/healios/internal/notify"
	"github.com/healios/healios/internal/prediction"
	"github.com/healios/healios/internal/rbac"
	"github.com/healios/healios/internal/rules"
	"github.com/healios/healios/internal/statemachine"
	"github.com/healios/healios/internal/storage"
	"github.com/healios/healios/internal/telemetry"
	"github.com/healios/healios/pkg/k8s"
	"github.com/healios/healios/pkg/logger"
	"k8s.io/client-go/kubernetes"
)

const (
	logStateTransitionFailed = "state transition failed"
	pctFmt                   = "%.0f%%"
)

func main() {
	cfg := config.Load()
	log := logger.Init(cfg.LogLevel)

	log.Info("starting Healios controller",
		"cluster", cfg.ClusterName,
		"dryRun", cfg.DryRunMode,
		"confidenceThreshold", cfg.ConfidenceThreshold,
		"clusters", len(cfg.Clusters),
	)

	// --- Storage (#17) ---
	store, err := storage.New(cfg.StorageDSN, log)
	if err != nil {
		log.Error("failed to open storage", "dsn", cfg.StorageDSN, "error", err)
		os.Exit(1)
	}
	defer store.Close()

	// --- Prometheus Metrics (#21) ---
	var met *metrics.Metrics
	var metricsSrv *http.Server
	if cfg.MetricsEnabled {
		met = metrics.New(log)
		metricsSrv = met.Serve(cfg.MetricsPort, cfg.MetricsPath)
	}

	// --- Notifications (#18) ---
	notifier := notify.New(cfg.Notifications, log)

	// --- RBAC (#20) ---
	rbacEnforcer := rbac.NewEnforcer(cfg.RBACEnabled, cfg.RBACTokenSecret, log)

	// --- Approval Queue (#20) ---
	approvalQueue := approval.NewQueue(cfg.ApprovalRequired, cfg.ApprovalTimeout, log)

	// --- Core components ---
	eventBus := make(telemetry.EventBus, 100)
	ruleEngine := rules.NewEngine()
	registry := statemachine.NewRegistry(log)
	guardrailEnforcer := guardrails.NewEnforcer(cfg.ClusterName, cfg.ConfidenceThreshold, cfg.MaxPatchesPerHour, log)
	simClient := diagnosis.NewSimulationClient(cfg.SimulationURL, log)
	predEngine := prediction.NewEngine(log)
	aiClient := ai.NewClient(log, cfg.AIAllowMock)
	if !cfg.AIAllowMock && !aiClient.Enabled() {
		log.Error("strict AI mode enabled but Gemini client is unavailable")
		os.Exit(1)
	}
	if !cfg.AllowSimulationFallback {
		log.Info("strict simulation mode enabled: fallback confidence is disabled")
	}

	// --- Graceful shutdown ---
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		log.Info("received shutdown signal", "signal", sig)
		cancel()
	}()

	if err := cfg.Validate(); err != nil {
		log.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	// --- Multi-cluster watchers (#19) ---
	clusterMgr := multicluster.NewManager(cfg.Clusters, eventBus, cfg.WatchResyncPeriod, cfg.DeduplicateWindow, log)
	if err := clusterMgr.Start(ctx); err != nil {
		log.Error("multi-cluster manager start failed", "error", err)
		os.Exit(1)
	}

	// Create executor client. In non-dry-run mode we require a working K8s client.
	var execClientset *kubernetes.Clientset
	if !cfg.DryRunMode {
		cs, csErr := k8s.NewClient()
		if csErr != nil {
			log.Error("failed to create executor kubernetes client", "error", csErr)
			os.Exit(1)
		}
		execClientset = cs
	}
	exec := executor.NewExecutor(execClientset, cfg.ClusterName, cfg.DryRunMode, log)

	// Wire approval callback to execute approved actions
	approvalQueue.OnApprove(func(req *approval.Request) {
		log.Info("executing approved action", "requestId", req.ID, "action", req.Action.Type)
		result, execErr := exec.Execute(ctx, req.Action, &models.Incident{ID: req.IncidentID, ClusterName: cfg.ClusterName})
		if execErr != nil {
			log.Error("approved action failed", "error", execErr)
			return
		}
		_ = store.SaveAction(result, req.IncidentID)
	})

	runtimeStore := NewRuntimeSettingsStore(api.RuntimeSettings{
		AutoRemediationEnabled:    true,
		ConfidenceThreshold:       cfg.ConfidenceThreshold,
		RateLimitPerHour:          cfg.MaxPatchesPerHour,
		SimulationFallbackEnabled: cfg.AllowSimulationFallback,
		Rules:                     ruleEngine.SnapshotEnabled(),
		Guardrails:                guardrailEnforcer.SnapshotEnabled(),
	}, ruleEngine, guardrailEnforcer)

	apiServer := api.NewServer(api.Dependencies{
		Executor:        exec,
		PredEngine:      predEngine,
		Store:           store,
		RBACEnforcer:    rbacEnforcer,
		ApprovalQueue:   approvalQueue,
		SettingsGetter:  runtimeStore.Get,
		SettingsUpdater: runtimeStore.Update,
		IncidentSink:    eventBus,
		SimulationURL:   cfg.SimulationURL,
		Logger:          log,
	})

	// --- Start API server ---
	httpServer := &http.Server{
		Addr:    fmt.Sprintf(":%d", cfg.APIPort),
		Handler: apiServer.Handler(),
	}
	go func() {
		log.Info("API server starting", "port", cfg.APIPort)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("API server failed", "error", err)
			cancel()
		}
	}()

	// --- Storage purge ticker ---
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := store.Purge(cfg.StorageRetainDays); err != nil {
					log.Error("storage purge failed", "error", err)
				}
			}
		}
	}()

	// --- Control loop ---
	log.Info("entering control loop")
	apiServer.Events.Publish("connected", map[string]interface{}{
		"aiEnabled": aiClient.Enabled(),
		"aiModel":   aiClient.Model(),
	})
	go controlLoop(ctx, log, cfg, runtimeStore.Get, controlLoopDeps{
		eventBus:      eventBus,
		ruleEngine:    ruleEngine,
		registry:      registry,
		guardrails:    guardrailEnforcer,
		executor:      exec,
		simClient:     simClient,
		predEngine:    predEngine,
		store:         store,
		metrics:       met,
		notifier:      notifier,
		approvalQueue: approvalQueue,
		events:        apiServer.Events,
		aiClient:      aiClient,
	})

	<-ctx.Done()

	// Graceful HTTP shutdown
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = httpServer.Shutdown(shutdownCtx)
	if metricsSrv != nil {
		_ = metricsSrv.Shutdown(shutdownCtx)
	}
	log.Info("Healios controller shut down")
}

type controlLoopDeps struct {
	eventBus      telemetry.EventBus
	ruleEngine    *rules.Engine
	registry      *statemachine.MachineRegistry
	guardrails    *guardrails.Enforcer
	executor      *executor.Executor
	simClient     *diagnosis.SimulationClient
	predEngine    *prediction.Engine
	store         *storage.Store
	metrics       *metrics.Metrics
	notifier      *notify.Notifier
	approvalQueue *approval.Queue
	events        *eventstream.Hub
	aiClient      *ai.Client
}

func controlLoop(ctx context.Context, log *slog.Logger, cfg *config.Config, getRuntimeSettings func() api.RuntimeSettings, deps controlLoopDeps) {
	eventBus := deps.eventBus
	ruleEngine := deps.ruleEngine
	registry := deps.registry
	guardrailEnforcer := deps.guardrails
	exec := deps.executor
	simClient := deps.simClient
	predEngine := deps.predEngine
	store := deps.store
	met := deps.metrics
	notifier := deps.notifier
	approvalQueue := deps.approvalQueue
	sse := deps.events
	aiClient := deps.aiClient
	totalIncidents := 0
	totalHealed := 0
	totalBlocked := 0
	totalConfidence := 0.0
	confidenceSamples := 0
	activePredictions := 0
	distribution := map[string]int{}

	emitStats := func() {
		healRate := 0.0
		if totalIncidents > 0 {
			healRate = (float64(totalHealed) / float64(totalIncidents)) * 100
		}
		avgConfidence := 0.0
		if confidenceSamples > 0 {
			avgConfidence = (totalConfidence / float64(confidenceSamples)) * 100
		}
		sse.Publish("stats", map[string]interface{}{
			"totalIncidents":    totalIncidents,
			"totalHealed":       totalHealed,
			"totalBlocked":      totalBlocked,
			"avgConfidence":     fmt.Sprintf("%.0f", avgConfidence),
			"healRate":          fmt.Sprintf("%.0f", healRate),
			"distribution":      distribution,
			"activePredictions": activePredictions,
			"aiEnabled":         aiClient.Enabled(),
		})
	}

	runAgent := func(agent *ai.Agent, prompt string) {
		sse.Publish("agent_start", map[string]interface{}{"agent": agent.Name})
		res := aiClient.RunAgent(ctx, agent, prompt)
		sse.Publish("agent_result", map[string]interface{}{
			"agent":   res.Agent,
			"summary": res.Summary,
			"details": res.Details,
			"model":   res.Model,
			"isMock":  res.IsMock,
		})
	}

	for {
		select {
		case <-ctx.Done():
			log.Info("control loop shutting down")
			return
		case incident := <-eventBus:
			runtimeCfg := getRuntimeSettings()
			log.Info("processing incident",
				"id", incident.ID,
				"type", incident.Type,
				"pod", incident.PodName,
				"namespace", incident.Namespace,
			)

			// Fetch pod logs immediately — used by AI agents for real analysis.
			// We try the previous (terminated) container first for crash/OOM incidents.
			fetchPrev := incident.Type == models.IncidentOOMKilled ||
				incident.Type == models.IncidentCrashLoopBackOff
			incident.PodLogs = exec.FetchPodLogs(ctx, incident.Namespace, incident.PodName, 100, fetchPrev)
			if incident.PodLogs != "" {
				log.Info("fetched pod logs for AI analysis",
					"pod", incident.PodName, "bytes", len(incident.PodLogs))
			}

			// Publish to SSE
			sse.Publish("incident", map[string]interface{}{
				"id": incident.ID, "type": string(incident.Type),
				"pod": incident.PodName, "namespace": incident.Namespace,
				"severity": string(incident.Severity), "message": incident.Message,
				"cluster": incident.ClusterName,
				"hasLogs": incident.PodLogs != "",
			})
			totalIncidents++
			distribution[string(incident.Type)]++
			runAgent(ai.TriageAgent, ai.FormatTriagePrompt(incident))
			emitStats()

			// Persist incident (#17)
			if err := store.SaveIncident(incident); err != nil {
				log.Error("failed to save incident", "error", err)
			}

			// Record metrics (#21)
			if met != nil {
				met.RecordIncident(string(incident.Type), incident.ClusterName, string(incident.Severity))
			}

			// Notify (#18)
			notifier.NotifyIncident(ctx, incident)

			// Ingest metrics into prediction engine
			predEngine.Ingest(incident)

			// State: IDLE → MONITORING → INCIDENT
			machine := registry.Get(incident.ID)
			if err := machine.TransitionTo(statemachine.StateMonitoring, "incident received"); err != nil {
				log.Warn(logStateTransitionFailed, "error", err)
				continue
			}
			if err := machine.TransitionTo(statemachine.StateIncident, "incident confirmed"); err != nil {
				log.Warn(logStateTransitionFailed, "error", err)
				continue
			}

			// Evaluate rules
			action, matched := ruleEngine.Evaluate(incident)
			if !matched {
				log.Info("no rule matched", "incident", incident.ID)
				sse.Publish("no_match", map[string]string{"id": incident.ID, "message": "No rule matched"})
				runAgent(ai.PostMortemAgent, "No rule matched for incident "+incident.ID+" ("+string(incident.Type)+")")
				emitStats()
				machine.Reset("no matching rule")
				continue
			}

			sse.Publish("rule", map[string]interface{}{
				"id": incident.ID, "actionType": string(action.Type),
				"description": action.Description,
			})
			runAgent(ai.RootCauseAgent, ai.FormatRootCausePrompt(incident, action))

			// Deep log analysis — runs when pod logs are available.
			// This gives the AI direct evidence from the container output.
			if incident.PodLogs != "" {
				runAgent(ai.LogAnalysisAgent, ai.FormatLogAnalysisPrompt(incident, action))
			}

			// State: INCIDENT → DECIDING
			if err := machine.TransitionTo(statemachine.StateDeciding, "rule matched"); err != nil {
				log.Warn(logStateTransitionFailed, "error", err)
				continue
			}

			// Run simulation
			simResult, err := simClient.Simulate(ctx, incident, action)
			if err != nil {
				fallbackConfidence, strictBlock := simulationFailurePolicy(runtimeCfg, cfg.FallbackConfidence)
				if strictBlock {
					log.Warn("simulation failed; strict mode blocks action", "error", err)
					sse.Publish("simulation", map[string]interface{}{
						"id":         incident.ID,
						"confidence": "0%",
						"raw":        0,
						"outcome":    "simulation_failed",
						"reason":     err.Error(),
					})
					sse.Publish("action", map[string]interface{}{
						"id": incident.ID, "status": "blocked", "reason": "simulation failed in strict mode",
						"type": string(action.Type), "pod": incident.PodName, "namespace": incident.Namespace,
					})
					totalBlocked++
					runAgent(ai.PostMortemAgent, ai.FormatPostMortemPrompt(incident, action, "simulation_failed", 0))
					emitStats()
					machine.Reset("simulation failed in strict mode")
					continue
				}

				log.Warn("simulation failed, falling back to rule-based confidence", "error", err)
				action.ConfidenceScore = fallbackConfidence
				sse.Publish("simulation", map[string]interface{}{
					"id":         incident.ID,
					"confidence": fmt.Sprintf(pctFmt, action.ConfidenceScore*100),
					"raw":        action.ConfidenceScore,
					"outcome":    "fallback_confidence",
				})
			} else {
				action.ConfidenceScore = simResult.ConfidenceScore
				action.SimulationID = simResult.SimulationID
				sse.Publish("simulation", map[string]interface{}{
					"id":         incident.ID,
					"confidence": fmt.Sprintf(pctFmt, action.ConfidenceScore*100),
					"raw":        action.ConfidenceScore,
					"outcome":    simResult.PredictedOutcome,
				})
			}

			// Enrich confidence with TTF predictions
			action.ConfidenceScore = predEngine.EnrichConfidence(incident, action.ConfidenceScore)

			// Record confidence metric (#21)
			if met != nil {
				met.RecordConfidence(action.ConfidenceScore)
			}

			runAgent(ai.ConfidenceAgent, ai.FormatConfidencePrompt(incident, action, action.ConfidenceScore))
			totalConfidence += action.ConfidenceScore
			confidenceSamples++
			emitStats()

			// Check guardrails
			allowed, reason := guardrailEnforcer.Check(action, incident)
			if !allowed {
				log.Warn("action blocked by guardrails",
					"reason", reason,
					"action", action.Type,
					"incident", incident.ID,
				)
				sse.Publish("guardrail", map[string]interface{}{"id": incident.ID, "result": "blocked", "reason": reason})
				sse.Publish("action", map[string]interface{}{
					"id": incident.ID, "status": "blocked", "reason": reason,
					"type": string(action.Type), "pod": incident.PodName, "namespace": incident.Namespace,
				})
				totalBlocked++
				runAgent(ai.ValidatorAgent, ai.FormatValidatorPrompt(incident, action, false, action.ConfidenceScore))
				runAgent(ai.PostMortemAgent, ai.FormatPostMortemPrompt(incident, action, "blocked", action.ConfidenceScore))
				emitStats()
				if met != nil {
					met.RecordGuardrailBlock(reason, incident.ClusterName)
				}
				notifier.NotifyBlocked(ctx, action, incident, reason)
				machine.Reset("blocked by guardrails: " + reason)
				continue
			}
			sse.Publish("guardrail", map[string]interface{}{"id": incident.ID, "result": "passed", "reason": "All guardrails passed"})
			runAgent(ai.ValidatorAgent, ai.FormatValidatorPrompt(incident, action, true, action.ConfidenceScore))

			// Confidence check
			if action.ConfidenceScore < runtimeCfg.ConfidenceThreshold {
				log.Warn("confidence below threshold, alerting human",
					"confidence", action.ConfidenceScore,
					"threshold", runtimeCfg.ConfidenceThreshold,
					"action", action.Type,
				)
				totalBlocked++
				runAgent(ai.PostMortemAgent, ai.FormatPostMortemPrompt(incident, action, "low_confidence", action.ConfidenceScore))
				emitStats()
				machine.Reset("low confidence — human review needed")
				continue
			}

			if !runtimeCfg.AutoRemediationEnabled {
				log.Warn("auto remediation disabled by runtime settings", "incident", incident.ID)
				sse.Publish("action", map[string]interface{}{
					"id": incident.ID, "status": "blocked", "reason": "auto remediation disabled in settings",
					"type": string(action.Type), "pod": incident.PodName, "namespace": incident.Namespace,
				})
				totalBlocked++
				emitStats()
				machine.Reset("auto remediation disabled")
				continue
			}

			// Approval check (#20)
			if approvalQueue.RequiresApproval(action.Type) {
				reqID := approvalQueue.Submit(action, incident.ID)
				log.Info("action requires approval",
					"requestId", reqID,
					"action", action.Type,
					"incident", incident.ID,
				)
				emitStats()
				machine.Reset("awaiting human approval")
				continue
			}

			// State: DECIDING → ACTING
			if err := machine.TransitionTo(statemachine.StateActing, "executing action"); err != nil {
				log.Warn(logStateTransitionFailed, "error", err)
				continue
			}

			// Execute
			actionStart := time.Now()
			result, err := exec.Execute(ctx, action, incident)
			actionDuration := time.Since(actionStart).Seconds()
			if err != nil {
				log.Error("action execution failed", "error", err, "action", action.Type)
				sse.Publish("action", map[string]interface{}{
					"id": incident.ID, "status": "failed", "error": err.Error(), "reason": err.Error(),
					"type": string(action.Type), "pod": incident.PodName, "namespace": incident.Namespace,
				})
				totalBlocked++
				runAgent(ai.PostMortemAgent, ai.FormatPostMortemPrompt(incident, action, "failed", action.ConfidenceScore))
				emitStats()
			} else {
				log.Info("action executed",
					"actionId", result.ActionID,
					"success", result.Success,
					"dryRun", result.DryRun,
					"message", result.Message,
				)
				sse.Publish("action", map[string]interface{}{
					"id": incident.ID, "status": "healed", "type": string(action.Type),
					"description": action.Description, "confidence": fmt.Sprintf(pctFmt, action.ConfidenceScore*100),
					"pod": incident.PodName, "namespace": incident.Namespace,
					"dryRun": result.DryRun, "message": result.Message,
				})
				totalHealed++
				runAgent(ai.PostMortemAgent, ai.FormatPostMortemPrompt(incident, action, "healed", action.ConfidenceScore))

				// Background: watch the pod for up to 3 min and report recovery outcome.
				if !result.DryRun && incident.PodName != "" {
					go func(ns, pod, incID string) {
						verifyCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
						defer cancel()
						recovered := exec.WaitForPodReady(verifyCtx, ns, pod)
						status := "recovered"
						if !recovered {
							status = "unrecovered"
						}
						log.Info("post-fix verification", "pod", pod, "status", status)
						sse.Publish("verification", map[string]interface{}{
							"incidentId": incID,
							"pod":        pod,
							"namespace":  ns,
							"status":     status,
						})
					}(incident.Namespace, incident.PodName, incident.ID)
				}

				// Persist action result (#17)
				if err := store.SaveAction(result, incident.ID); err != nil {
					log.Error("failed to save action", "error", err)
				}

				// Record action metrics (#21)
				if met != nil {
					met.RecordAction(string(action.Type), incident.ClusterName, result.Success, result.DryRun, actionDuration)
				}

				// Notify (#18)
				notifier.NotifyAction(ctx, action, result, incident)
			}

			// Persist predictions (#17)
			predictions := predEngine.Predict(incident.ClusterName)
			for i := range predictions {
				_ = store.SavePrediction(predictions[i])
				if met != nil {
					met.RecordTTF(predictions[i].ClusterName, predictions[i].Namespace, predictions[i].PodName, string(predictions[i].PredictedType), predictions[i].TTFSeconds)
				}
				notifier.NotifyPrediction(ctx, predictions[i])
				sse.Publish("prediction", map[string]interface{}{
					"id": incident.ID, "pod": predictions[i].PodName,
					"predictedType": string(predictions[i].PredictedType),
					"ttf":           predictions[i].TimeToFailure, "ttfSeconds": predictions[i].TTFSeconds,
					"confidence": fmt.Sprintf(pctFmt, predictions[i].Confidence*100),
					"severity":   string(predictions[i].Severity),
				})
			}
			activePredictions = len(predictions)
			emitStats()

			// State: ACTING → MONITORING (back to watch state)
			_ = machine.TransitionTo(statemachine.StateMonitoring, "action completed")
			registry.Remove(incident.ID)
		}
	}
}

func simulationFailurePolicy(runtimeCfg api.RuntimeSettings, fallbackConfidence float64) (confidence float64, strictBlock bool) {
	if !runtimeCfg.SimulationFallbackEnabled {
		return 0, true
	}
	return fallbackConfidence, false
}
