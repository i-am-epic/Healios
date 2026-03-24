package api

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/healios/healios/internal/approval"
	"github.com/healios/healios/internal/eventstream"
	"github.com/healios/healios/internal/executor"
	"github.com/healios/healios/internal/models"
	"github.com/healios/healios/internal/prediction"
	"github.com/healios/healios/internal/rbac"
	"github.com/healios/healios/internal/storage"
)

//go:embed dashboard.html
var dashboardHTML []byte

// Server provides the HTTP API for the dashboard and external consumers.
type Server struct {
	executor        *executor.Executor
	predEngine      *prediction.Engine
	store           *storage.Store
	rbacEnforcer    *rbac.Enforcer
	approvalQueue   *approval.Queue
	logger          *slog.Logger
	mux             *http.ServeMux
	Events          *eventstream.Hub
	settingsGetter  func() RuntimeSettings
	settingsUpdater func(RuntimeSettingsUpdate) (RuntimeSettings, error)
	incidentSink    chan<- *models.Incident
	simulationURL   string
	httpClient      *http.Client
}

// Dependencies groups the API server runtime dependencies.
type Dependencies struct {
	Executor        *executor.Executor
	PredEngine      *prediction.Engine
	Store           *storage.Store
	RBACEnforcer    *rbac.Enforcer
	ApprovalQueue   *approval.Queue
	SettingsGetter  func() RuntimeSettings
	SettingsUpdater func(RuntimeSettingsUpdate) (RuntimeSettings, error)
	IncidentSink    chan<- *models.Incident
	SimulationURL   string
	Logger          *slog.Logger
}

// NewServer creates a new API server.
func NewServer(deps Dependencies) *Server {
	s := &Server{
		executor:        deps.Executor,
		predEngine:      deps.PredEngine,
		store:           deps.Store,
		rbacEnforcer:    deps.RBACEnforcer,
		approvalQueue:   deps.ApprovalQueue,
		logger:          deps.Logger,
		mux:             http.NewServeMux(),
		Events:          eventstream.NewHub(200),
		settingsGetter:  deps.SettingsGetter,
		settingsUpdater: deps.SettingsUpdater,
		incidentSink:    deps.IncidentSink,
		simulationURL:   deps.SimulationURL,
		httpClient:      &http.Client{Timeout: 30 * time.Second},
	}
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	// OpenAPI / Swagger docs
	s.mux.HandleFunc("GET /api/v1/openapi.json", handleOpenAPISpec)
	s.mux.HandleFunc("GET /swagger", handleSwaggerUI)

	// SSE live event stream
	s.mux.Handle("GET /api/v1/events", s.Events)

	// REST endpoints
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/actions", s.rbacEnforcer.Middleware(rbac.PermRead, s.handleActionLog))
	s.mux.HandleFunc("GET /api/v1/predictions", s.rbacEnforcer.Middleware(rbac.PermRead, s.handlePredictions))
	s.mux.HandleFunc("GET /api/v1/incidents", s.rbacEnforcer.Middleware(rbac.PermRead, s.handleIncidents))
	s.mux.HandleFunc("GET /api/v1/incidents/history", s.rbacEnforcer.Middleware(rbac.PermRead, s.handleIncidentHistory))
	s.mux.HandleFunc("GET /api/v1/approvals", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.approvalQueue.ListHTTP()))
	s.mux.HandleFunc("POST /api/v1/approvals/{id}/approve", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.approvalQueue.ApproveHTTP()))
	s.mux.HandleFunc("POST /api/v1/approvals/{id}/reject", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.approvalQueue.RejectHTTP()))
	s.mux.HandleFunc("POST /api/v1/auth/token", s.handleGenerateToken)
	s.mux.HandleFunc("GET /api/v1/chaos/status", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.handleChaosStatus))
	s.mux.HandleFunc("POST /api/v1/chaos/bootstrap", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.handleChaosBootstrap))
	s.mux.HandleFunc("POST /api/v1/chaos/apply", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.handleChaosApply))
	s.mux.HandleFunc("POST /api/v1/chaos/reset", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.handleChaosReset))
	s.mux.HandleFunc("GET /api/v1/settings", s.rbacEnforcer.Middleware(rbac.PermRead, s.handleSettingsGet))
	s.mux.HandleFunc("PUT /api/v1/settings", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.handleSettingsPut))
	s.mux.HandleFunc("POST /api/v1/incidents/ingest", s.rbacEnforcer.Middleware(rbac.PermApproveAction, s.handleIncidentIngest))
	s.mux.HandleFunc("POST /api/v1/simulation/simulate", s.rbacEnforcer.Middleware(rbac.PermRead, s.handleSimulationSimulate))
	s.mux.HandleFunc("POST /api/v1/simulation/predict", s.rbacEnforcer.Middleware(rbac.PermRead, s.handleSimulationPredict))

	// Dashboard
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(dashboardHTML)
	})
}

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	if s.settingsGetter == nil {
		s.writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "runtime settings are not configured"})
		return
	}
	s.writeJSON(w, http.StatusOK, s.settingsGetter())
}

func (s *Server) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	if s.settingsUpdater == nil {
		s.writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "runtime settings are not configurable"})
		return
	}
	var req RuntimeSettingsUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	updated, err := s.settingsUpdater(req)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.Events.Publish("settings", updated)
	s.writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleIncidentIngest(w http.ResponseWriter, r *http.Request) {
	if s.incidentSink == nil {
		s.writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "incident ingest is not configured"})
		return
	}

	var inc models.Incident
	if err := json.NewDecoder(r.Body).Decode(&inc); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if inc.Type == "" || inc.Namespace == "" || inc.PodName == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "type, namespace and podName are required"})
		return
	}
	if inc.ID == "" {
		inc.ID = uuid.New().String()
	}
	if inc.DetectedAt.IsZero() {
		inc.DetectedAt = time.Now().UTC()
	}
	if inc.Severity == "" {
		inc.Severity = models.SeverityMedium
	}
	if inc.Message == "" {
		inc.Message = fmt.Sprintf("ingested external incident: %s", inc.Type)
	}

	select {
	case s.incidentSink <- &inc:
		s.writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted", "incidentId": inc.ID})
	case <-time.After(2 * time.Second):
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "incident pipeline is busy"})
	}
}

// Handler returns the HTTP handler for use with http.Server.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]string{
		"status":  "healthy",
		"service": "healios-controller",
	})
}

func (s *Server) handleActionLog(w http.ResponseWriter, r *http.Request) {
	incidentID := r.URL.Query().Get("incident_id")
	limit := queryInt(r, "limit", 100)
	results, err := s.store.QueryActions(incidentID, limit)
	if err != nil {
		s.logger.Error("query actions failed", "error", err)
		fallback := s.executor.GetActionLog()
		s.writeJSON(w, http.StatusOK, fallback)
		return
	}
	s.writeJSON(w, http.StatusOK, results)
}

func (s *Server) handlePredictions(w http.ResponseWriter, r *http.Request) {
	cluster := r.URL.Query().Get("cluster")
	if cluster == "" {
		cluster = "healios-cluster"
	}
	limit := queryInt(r, "limit", 50)
	stored, err := s.store.QueryPredictions(cluster, limit)
	if err == nil && len(stored) > 0 {
		s.writeJSON(w, http.StatusOK, stored)
		return
	}
	predictions := s.predEngine.Predict(cluster)
	s.writeJSON(w, http.StatusOK, predictions)
}

func (s *Server) handleIncidents(w http.ResponseWriter, r *http.Request) {
	cluster := r.URL.Query().Get("cluster")
	namespace := r.URL.Query().Get("namespace")
	incType := r.URL.Query().Get("type")
	limit := queryInt(r, "limit", 100)
	incidents, err := s.store.QueryIncidents(cluster, namespace, incType, time.Time{}, limit)
	if err != nil {
		s.logger.Error("query incidents failed", "error", err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "query failed"})
		return
	}
	s.writeJSON(w, http.StatusOK, incidents)
}

func (s *Server) handleIncidentHistory(w http.ResponseWriter, r *http.Request) {
	cluster := r.URL.Query().Get("cluster")
	sinceStr := r.URL.Query().Get("since")
	limit := queryInt(r, "limit", 500)

	var since time.Time
	if sinceStr != "" {
		if t, err := time.Parse(time.RFC3339, sinceStr); err == nil {
			since = t
		}
	}

	incidents, err := s.store.QueryIncidents(cluster, "", "", since, limit)
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "query failed"})
		return
	}
	s.writeJSON(w, http.StatusOK, incidents)
}

func (s *Server) handleGenerateToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Role     string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Username == "" || body.Role == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username and role required"})
		return
	}
	token, err := s.rbacEnforcer.GenerateToken(body.Username, rbac.Role(body.Role), 24*time.Hour)
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "token generation failed"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		s.logger.Error("failed to write JSON response", "error", err)
	}
}

func queryInt(r *http.Request, key string, fallback int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return fallback
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return i
}
