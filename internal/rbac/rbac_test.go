package rbac

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func testEnforcer() *Enforcer {
	return NewEnforcer(true, "test-secret-key", slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
}

func TestGenerateAndValidateToken(t *testing.T) {
	e := testEnforcer()
	token, err := e.GenerateToken("alice", RoleAdmin, time.Hour)
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	payload, err := e.ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken: %v", err)
	}
	if payload.Username != "alice" {
		t.Errorf("username = %q, want alice", payload.Username)
	}
	if payload.Role != RoleAdmin {
		t.Errorf("role = %q, want admin", payload.Role)
	}
}

func TestExpiredToken(t *testing.T) {
	e := testEnforcer()
	token, _ := e.GenerateToken("bob", RoleViewer, -time.Hour)
	_, err := e.ValidateToken(token)
	if err == nil {
		t.Fatal("expected error for expired token")
	}
}

func TestTamperedToken(t *testing.T) {
	e := testEnforcer()
	token, _ := e.GenerateToken("alice", RoleAdmin, time.Hour)
	// Tamper with the token
	tampered := "aa" + token[2:]
	_, err := e.ValidateToken(tampered)
	if err == nil {
		t.Fatal("expected error for tampered token")
	}
}

func TestHasPermission(t *testing.T) {
	tests := []struct {
		role Role
		perm Permission
		want bool
	}{
		{RoleAdmin, PermManageUsers, true},
		{RoleOperator, PermExecuteAction, true},
		{RoleOperator, PermManageUsers, false},
		{RoleViewer, PermRead, true},
		{RoleViewer, PermExecuteAction, false},
	}
	for _, tt := range tests {
		got := HasPermission(tt.role, tt.perm)
		if got != tt.want {
			t.Errorf("HasPermission(%s, %s) = %v, want %v", tt.role, tt.perm, got, tt.want)
		}
	}
}

func TestMiddleware_Disabled(t *testing.T) {
	e := NewEnforcer(false, "", slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	called := false
	handler := e.Middleware(PermRead, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest("GET", "/test", nil)
	rr := httptest.NewRecorder()
	handler(rr, req)
	if !called {
		t.Error("expected handler to be called when RBAC disabled")
	}
}

func TestMiddleware_NoToken(t *testing.T) {
	e := testEnforcer()
	handler := e.Middleware(PermRead, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest("GET", "/test", nil)
	rr := httptest.NewRecorder()
	handler(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rr.Code)
	}
}

func TestMiddleware_ValidToken(t *testing.T) {
	e := testEnforcer()
	token, _ := e.GenerateToken("alice", RoleAdmin, time.Hour)
	called := false
	handler := e.Middleware(PermRead, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest("GET", "/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	handler(rr, req)
	if !called {
		t.Error("expected handler to be called with valid token")
	}
}

func TestMiddleware_InsufficientPermission(t *testing.T) {
	e := testEnforcer()
	token, _ := e.GenerateToken("viewer", RoleViewer, time.Hour)
	handler := e.Middleware(PermExecuteAction, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest("POST", "/action", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	handler(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403 for viewer trying to execute, got %d", rr.Code)
	}
}
