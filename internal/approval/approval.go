package approval

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/healios/healios/internal/models"
)

// Status represents the state of an approval request.
type Status string

const (
	StatusPending  Status = "pending"
	StatusApproved Status = "approved"
	StatusRejected Status = "rejected"
	StatusExpired  Status = "expired"
)

// Request represents a human approval request for a high-risk action.
type Request struct {
	ID         string                 `json:"id"`
	IncidentID string                 `json:"incidentId"`
	Action     *models.ProposedAction `json:"action"`
	Status     Status                 `json:"status"`
	Reason     string                 `json:"reason,omitempty"`
	ApprovedBy string                 `json:"approvedBy,omitempty"`
	CreatedAt  time.Time              `json:"createdAt"`
	ResolvedAt *time.Time             `json:"resolvedAt,omitempty"`
	ExpiresAt  time.Time              `json:"expiresAt"`
}

// Queue manages human approval requests for high-risk actions.
type Queue struct {
	mu              sync.RWMutex
	requests        map[string]*Request
	requiredActions map[string]bool
	timeout         time.Duration
	logger          *slog.Logger
	onApprove       func(*Request)
}

// NewQueue creates an approval queue.
func NewQueue(requiredActions []string, timeout time.Duration, logger *slog.Logger) *Queue {
	actionSet := make(map[string]bool, len(requiredActions))
	for _, a := range requiredActions {
		actionSet[a] = true
	}
	return &Queue{
		requests:        make(map[string]*Request),
		requiredActions: actionSet,
		timeout:         timeout,
		logger:          logger,
	}
}

// OnApprove sets a callback that fires when a request is approved.
func (q *Queue) OnApprove(fn func(*Request)) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.onApprove = fn
}

// RequiresApproval checks if an action type needs human approval.
func (q *Queue) RequiresApproval(actionType models.ActionType) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.requiredActions[string(actionType)]
}

// Submit creates a new approval request. Returns the request ID.
func (q *Queue) Submit(action *models.ProposedAction, incidentID string) string {
	q.mu.Lock()
	defer q.mu.Unlock()

	req := &Request{
		ID:         uuid.New().String(),
		IncidentID: incidentID,
		Action:     action,
		Status:     StatusPending,
		CreatedAt:  time.Now().UTC(),
		ExpiresAt:  time.Now().Add(q.timeout).UTC(),
	}
	q.requests[req.ID] = req
	q.logger.Info("approval request submitted",
		"requestId", req.ID,
		"action", action.Type,
		"incident", incidentID,
		"expiresAt", req.ExpiresAt,
	)
	return req.ID
}

// Approve approves a pending request.
func (q *Queue) Approve(requestID, approvedBy string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	req, ok := q.requests[requestID]
	if !ok {
		return fmt.Errorf("request %s not found", requestID)
	}
	if req.Status != StatusPending {
		return fmt.Errorf("request %s already %s", requestID, req.Status)
	}
	if time.Now().After(req.ExpiresAt) {
		req.Status = StatusExpired
		return fmt.Errorf("request %s has expired", requestID)
	}

	now := time.Now().UTC()
	req.Status = StatusApproved
	req.ApprovedBy = approvedBy
	req.ResolvedAt = &now

	q.logger.Info("approval granted", "requestId", requestID, "by", approvedBy)

	if q.onApprove != nil {
		go q.onApprove(req)
	}
	return nil
}

// Reject rejects a pending request.
func (q *Queue) Reject(requestID, reason string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	req, ok := q.requests[requestID]
	if !ok {
		return fmt.Errorf("request %s not found", requestID)
	}
	if req.Status != StatusPending {
		return fmt.Errorf("request %s already %s", requestID, req.Status)
	}

	now := time.Now().UTC()
	req.Status = StatusRejected
	req.Reason = reason
	req.ResolvedAt = &now

	q.logger.Info("approval rejected", "requestId", requestID, "reason", reason)
	return nil
}

// List returns all requests matching a status filter (empty = all).
func (q *Queue) List(status Status) []*Request {
	q.mu.RLock()
	defer q.mu.RUnlock()

	var result []*Request
	for _, req := range q.requests {
		if req.Status == StatusPending && time.Now().After(req.ExpiresAt) {
			req.Status = StatusExpired
		}
		if status == "" || req.Status == status {
			result = append(result, req)
		}
	}
	return result
}

// Get returns a single approval request.
func (q *Queue) Get(requestID string) (*Request, bool) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	req, ok := q.requests[requestID]
	if ok && req.Status == StatusPending && time.Now().After(req.ExpiresAt) {
		req.Status = StatusExpired
	}
	return req, ok
}

// RegisterRoutes adds approval API endpoints to the given mux.
func (q *Queue) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/approvals", q.handleList)
	mux.HandleFunc("POST /api/v1/approvals/{id}/approve", q.handleApprove)
	mux.HandleFunc("POST /api/v1/approvals/{id}/reject", q.handleReject)
}

// ListHTTP returns an HTTP handler for listing approvals.
func (q *Queue) ListHTTP() http.HandlerFunc {
	return q.handleList
}

// ApproveHTTP returns an HTTP handler for approving requests.
func (q *Queue) ApproveHTTP() http.HandlerFunc {
	return q.handleApprove
}

// RejectHTTP returns an HTTP handler for rejecting requests.
func (q *Queue) RejectHTTP() http.HandlerFunc {
	return q.handleReject
}

func (q *Queue) handleList(w http.ResponseWriter, r *http.Request) {
	status := Status(r.URL.Query().Get("status"))
	requests := q.List(status)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(requests)
}

func (q *Queue) handleApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		ApprovedBy string `json:"approvedBy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"invalid body"}`, http.StatusBadRequest)
		return
	}
	if body.ApprovedBy == "" {
		http.Error(w, `{"error":"approvedBy required"}`, http.StatusBadRequest)
		return
	}
	if err := q.Approve(id, body.ApprovedBy); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"%s"}`, err.Error()), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "approved"})
}

func (q *Queue) handleReject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Reason string `json:"reason"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	if err := q.Reject(id, body.Reason); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"%s"}`, err.Error()), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "rejected"})
}
