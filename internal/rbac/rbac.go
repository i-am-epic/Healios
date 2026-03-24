package rbac

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Role represents a user access role.
type Role string

const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

// Permission represents an action permission.
type Permission string

const (
	PermRead          Permission = "read"
	PermExecuteAction Permission = "execute_action"
	PermApproveAction Permission = "approve_action"
	PermManageConfig  Permission = "manage_config"
	PermManageUsers   Permission = "manage_users"
)

var rolePermissions = map[Role][]Permission{
	RoleAdmin:    {PermRead, PermExecuteAction, PermApproveAction, PermManageConfig, PermManageUsers},
	RoleOperator: {PermRead, PermExecuteAction, PermApproveAction},
	RoleViewer:   {PermRead},
}

// TokenPayload is the decoded content of a bearer token.
type TokenPayload struct {
	Username  string    `json:"username"`
	Role      Role      `json:"role"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Enforcer handles RBAC enforcement.
type Enforcer struct {
	enabled bool
	secret  []byte
	logger  *slog.Logger
}

// NewEnforcer creates an RBAC enforcer.
func NewEnforcer(enabled bool, secret string, logger *slog.Logger) *Enforcer {
	return &Enforcer{
		enabled: enabled,
		secret:  []byte(secret),
		logger:  logger,
	}
}

// GenerateToken creates a signed HMAC token for a user.
func (e *Enforcer) GenerateToken(username string, role Role, ttl time.Duration) (string, error) {
	payload := TokenPayload{
		Username:  username,
		Role:      role,
		ExpiresAt: time.Now().Add(ttl),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, e.secret)
	mac.Write(data)
	sig := mac.Sum(nil)
	token := hex.EncodeToString(data) + "." + hex.EncodeToString(sig)
	return token, nil
}

// ValidateToken verifies a token and returns the payload.
func (e *Enforcer) ValidateToken(token string) (*TokenPayload, error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid token format")
	}
	data, err := hex.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("invalid token encoding")
	}
	sig, err := hex.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid signature encoding")
	}
	mac := hmac.New(sha256.New, e.secret)
	mac.Write(data)
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(sig, expectedSig) {
		return nil, fmt.Errorf("invalid token signature")
	}
	var payload TokenPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("invalid token payload")
	}
	if time.Now().After(payload.ExpiresAt) {
		return nil, fmt.Errorf("token expired")
	}
	return &payload, nil
}

// HasPermission checks if a role has the given permission.
func HasPermission(role Role, perm Permission) bool {
	for _, p := range rolePermissions[role] {
		if p == perm {
			return true
		}
	}
	return false
}

// Middleware returns an HTTP handler that enforces RBAC.
func (e *Enforcer) Middleware(requiredPerm Permission, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !e.enabled {
			next(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			http.Error(w, `{"error":"missing or invalid authorization header"}`, http.StatusUnauthorized)
			return
		}
		token := strings.TrimPrefix(auth, "Bearer ")
		payload, err := e.ValidateToken(token)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"%s"}`, err.Error()), http.StatusUnauthorized)
			return
		}
		if !HasPermission(payload.Role, requiredPerm) {
			http.Error(w, `{"error":"insufficient permissions"}`, http.StatusForbidden)
			return
		}
		next(w, r)
	}
}
