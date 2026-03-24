package approval

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/healios/healios/internal/models"
)

func testQueue() *Queue {
	return NewQueue(
		[]string{"cordon-node", "rollback"},
		30*time.Minute,
		slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	)
}

func TestRequiresApproval(t *testing.T) {
	q := testQueue()
	if !q.RequiresApproval(models.ActionCordonNode) {
		t.Error("expected cordon-node to require approval")
	}
	if q.RequiresApproval(models.ActionRestartPod) {
		t.Error("expected restart-pod to NOT require approval")
	}
}

func TestSubmitAndApprove(t *testing.T) {
	q := testQueue()
	approved := make(chan string, 1)
	q.OnApprove(func(req *Request) {
		approved <- req.ID
	})

	action := &models.ProposedAction{ID: "a-1", Type: models.ActionCordonNode}
	reqID := q.Submit(action, "inc-1")

	reqs := q.List(StatusPending)
	if len(reqs) != 1 {
		t.Fatalf("expected 1 pending, got %d", len(reqs))
	}

	if err := q.Approve(reqID, "alice"); err != nil {
		t.Fatalf("approve: %v", err)
	}

	req, ok := q.Get(reqID)
	if !ok || req.Status != StatusApproved {
		t.Errorf("expected approved, got %v", req.Status)
	}

	select {
	case id := <-approved:
		if id != reqID {
			t.Errorf("callback got wrong ID: %s", id)
		}
	case <-time.After(time.Second):
		t.Error("approve callback not called")
	}
}

func TestSubmitAndReject(t *testing.T) {
	q := testQueue()
	action := &models.ProposedAction{ID: "a-2", Type: models.ActionRollback}
	reqID := q.Submit(action, "inc-2")

	if err := q.Reject(reqID, "too risky"); err != nil {
		t.Fatalf("reject: %v", err)
	}

	req, _ := q.Get(reqID)
	if req.Status != StatusRejected {
		t.Errorf("expected rejected, got %v", req.Status)
	}
	if req.Reason != "too risky" {
		t.Errorf("expected reason 'too risky', got %s", req.Reason)
	}
}

func TestDoubleApprove(t *testing.T) {
	q := testQueue()
	action := &models.ProposedAction{ID: "a-3", Type: models.ActionCordonNode}
	reqID := q.Submit(action, "inc-3")
	_ = q.Approve(reqID, "alice")

	err := q.Approve(reqID, "bob")
	if err == nil {
		t.Error("expected error on double approve")
	}
}

func TestExpiredRequest(t *testing.T) {
	q := NewQueue([]string{"cordon-node"}, 1*time.Millisecond,
		slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	action := &models.ProposedAction{ID: "a-4", Type: models.ActionCordonNode}
	reqID := q.Submit(action, "inc-4")

	time.Sleep(5 * time.Millisecond)

	err := q.Approve(reqID, "alice")
	if err == nil {
		t.Error("expected error for expired request")
	}

	req, _ := q.Get(reqID)
	if req.Status != StatusExpired {
		t.Errorf("expected expired, got %v", req.Status)
	}
}

func TestHTTPApproveEndpoint(t *testing.T) {
	q := testQueue()
	mux := http.NewServeMux()
	q.RegisterRoutes(mux)

	action := &models.ProposedAction{ID: "a-5", Type: models.ActionCordonNode}
	reqID := q.Submit(action, "inc-5")

	body, _ := json.Marshal(map[string]string{"approvedBy": "admin"})
	req := httptest.NewRequest("POST", "/api/v1/approvals/"+reqID+"/approve", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestHTTPListEndpoint(t *testing.T) {
	q := testQueue()
	mux := http.NewServeMux()
	q.RegisterRoutes(mux)

	q.Submit(&models.ProposedAction{ID: "a-6", Type: models.ActionCordonNode}, "inc-6")
	q.Submit(&models.ProposedAction{ID: "a-7", Type: models.ActionRollback}, "inc-7")

	req := httptest.NewRequest("GET", "/api/v1/approvals?status=pending", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)

	var result []*Request
	json.NewDecoder(rr.Body).Decode(&result)
	if len(result) != 2 {
		t.Errorf("expected 2 pending, got %d", len(result))
	}
}
