package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/healios/healios/internal/models"
	_ "modernc.org/sqlite"
)

// Store provides persistent storage for incidents, actions, and predictions.
type Store struct {
	db     *sql.DB
	logger *slog.Logger
}

// New opens a database connection from a DSN string.
// Supported formats: "sqlite:///path/to/db" or "postgres://..."
func New(dsn string, logger *slog.Logger) (*Store, error) {
	driver, connStr := parseDSN(dsn)
	db, err := sql.Open(driver, connStr)
	if err != nil {
		return nil, fmt.Errorf("storage open: %w", err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("storage ping: %w", err)
	}
	s := &Store{db: db, logger: logger}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("storage migrate: %w", err)
	}
	return s, nil
}

func parseDSN(dsn string) (driver, connStr string) {
	if strings.HasPrefix(dsn, "sqlite://") {
		return "sqlite", strings.TrimPrefix(dsn, "sqlite://")
	}
	if strings.HasPrefix(dsn, "postgres://") {
		return "postgres", dsn
	}
	// Default: treat as sqlite file path
	return "sqlite", dsn
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS incidents (
			id TEXT PRIMARY KEY,
			cluster_name TEXT NOT NULL,
			namespace TEXT NOT NULL,
			pod_name TEXT NOT NULL,
			container_name TEXT,
			deployment_name TEXT,
			type TEXT NOT NULL,
			severity TEXT NOT NULL,
			detected_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			message TEXT,
			metrics_json TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS actions (
			id TEXT PRIMARY KEY,
			incident_id TEXT NOT NULL,
			action_id TEXT NOT NULL,
			success BOOLEAN NOT NULL,
			dry_run BOOLEAN NOT NULL,
			message TEXT,
			applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			rollback_id TEXT,
			FOREIGN KEY (incident_id) REFERENCES incidents(id)
		)`,
		`CREATE TABLE IF NOT EXISTS predictions (
			id TEXT PRIMARY KEY,
			cluster_name TEXT NOT NULL,
			namespace TEXT NOT NULL,
			pod_name TEXT NOT NULL,
			predicted_type TEXT NOT NULL,
			severity TEXT NOT NULL,
			ttf_seconds REAL NOT NULL,
			confidence REAL NOT NULL,
			current_value REAL,
			threshold REAL,
			trend_per_second REAL,
			recommendation TEXT,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_incidents_cluster ON incidents(cluster_name)`,
		`CREATE INDEX IF NOT EXISTS idx_incidents_type ON incidents(type)`,
		`CREATE INDEX IF NOT EXISTS idx_incidents_detected ON incidents(detected_at)`,
		`CREATE INDEX IF NOT EXISTS idx_actions_incident ON actions(incident_id)`,
		`CREATE INDEX IF NOT EXISTS idx_predictions_cluster ON predictions(cluster_name)`,
		`CREATE INDEX IF NOT EXISTS idx_predictions_created ON predictions(created_at)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate %q: %w", stmt[:40], err)
		}
	}
	s.logger.Info("storage migration complete")
	return nil
}

// SaveIncident persists an incident.
func (s *Store) SaveIncident(inc *models.Incident) error {
	metricsJSON, _ := json.Marshal(inc.Metrics)
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO incidents (id, cluster_name, namespace, pod_name, container_name, deployment_name, type, severity, detected_at, message, metrics_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		inc.ID, inc.ClusterName, inc.Namespace, inc.PodName, inc.ContainerName, inc.DeploymentName,
		string(inc.Type), string(inc.Severity), inc.DetectedAt, inc.Message, string(metricsJSON),
	)
	return err
}

// SaveAction persists an action result.
func (s *Store) SaveAction(result *models.ActionResult, incidentID string) error {
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO actions (id, incident_id, action_id, success, dry_run, message, applied_at, rollback_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		result.ID, incidentID, result.ActionID, result.Success, result.DryRun,
		result.Message, result.AppliedAt, result.RollbackID,
	)
	return err
}

// SavePrediction persists a prediction.
func (s *Store) SavePrediction(p *models.Prediction) error {
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO predictions (id, cluster_name, namespace, pod_name, predicted_type, severity, ttf_seconds, confidence, current_value, threshold, trend_per_second, recommendation, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.ClusterName, p.Namespace, p.PodName, string(p.PredictedType), string(p.Severity),
		p.TTFSeconds, p.Confidence, p.CurrentValue, p.Threshold, p.TrendPerSecond, p.Recommendation, p.CreatedAt,
	)
	return err
}

// QueryIncidents returns incidents matching the filter.
func (s *Store) QueryIncidents(cluster, namespace, incType string, since time.Time, limit int) ([]models.Incident, error) {
	query := `SELECT id, cluster_name, namespace, pod_name, container_name, deployment_name, type, severity, detected_at, message, metrics_json FROM incidents WHERE 1=1`
	var args []interface{}
	if cluster != "" {
		query += ` AND cluster_name = ?`
		args = append(args, cluster)
	}
	if namespace != "" {
		query += ` AND namespace = ?`
		args = append(args, namespace)
	}
	if incType != "" {
		query += ` AND type = ?`
		args = append(args, incType)
	}
	if !since.IsZero() {
		query += ` AND detected_at >= ?`
		args = append(args, since)
	}
	query += ` ORDER BY detected_at DESC`
	if limit > 0 {
		query += fmt.Sprintf(` LIMIT %d`, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var incidents []models.Incident
	for rows.Next() {
		var inc models.Incident
		var metricsJSON string
		var containerName, deploymentName sql.NullString
		err := rows.Scan(&inc.ID, &inc.ClusterName, &inc.Namespace, &inc.PodName, &containerName, &deploymentName,
			&inc.Type, &inc.Severity, &inc.DetectedAt, &inc.Message, &metricsJSON)
		if err != nil {
			return nil, err
		}
		if containerName.Valid {
			inc.ContainerName = containerName.String
		}
		if deploymentName.Valid {
			inc.DeploymentName = deploymentName.String
		}
		_ = json.Unmarshal([]byte(metricsJSON), &inc.Metrics)
		incidents = append(incidents, inc)
	}
	return incidents, rows.Err()
}

// QueryActions returns action results matching the filter.
func (s *Store) QueryActions(incidentID string, limit int) ([]models.ActionResult, error) {
	query := `SELECT id, action_id, success, dry_run, message, applied_at, rollback_id FROM actions WHERE 1=1`
	var args []interface{}
	if incidentID != "" {
		query += ` AND incident_id = ?`
		args = append(args, incidentID)
	}
	query += ` ORDER BY applied_at DESC`
	if limit > 0 {
		query += fmt.Sprintf(` LIMIT %d`, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var results []models.ActionResult
	for rows.Next() {
		var r models.ActionResult
		var rollbackID sql.NullString
		err := rows.Scan(&r.ID, &r.ActionID, &r.Success, &r.DryRun, &r.Message, &r.AppliedAt, &rollbackID)
		if err != nil {
			return nil, err
		}
		if rollbackID.Valid {
			r.RollbackID = rollbackID.String
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

// QueryPredictions returns recent predictions.
func (s *Store) QueryPredictions(cluster string, limit int) ([]models.Prediction, error) {
	query := `SELECT id, cluster_name, namespace, pod_name, predicted_type, severity, ttf_seconds, confidence, current_value, threshold, trend_per_second, recommendation, created_at FROM predictions WHERE 1=1`
	var args []interface{}
	if cluster != "" {
		query += ` AND cluster_name = ?`
		args = append(args, cluster)
	}
	query += ` ORDER BY created_at DESC`
	if limit > 0 {
		query += fmt.Sprintf(` LIMIT %d`, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var predictions []models.Prediction
	for rows.Next() {
		var p models.Prediction
		err := rows.Scan(&p.ID, &p.ClusterName, &p.Namespace, &p.PodName, &p.PredictedType, &p.Severity,
			&p.TTFSeconds, &p.Confidence, &p.CurrentValue, &p.Threshold, &p.TrendPerSecond, &p.Recommendation, &p.CreatedAt)
		if err != nil {
			return nil, err
		}
		predictions = append(predictions, p)
	}
	return predictions, rows.Err()
}

// Purge deletes records older than the given duration.
func (s *Store) Purge(retainDays int) error {
	cutoff := time.Now().AddDate(0, 0, -retainDays)
	tables := []struct {
		name string
		col  string
	}{
		{"incidents", "detected_at"},
		{"actions", "applied_at"},
		{"predictions", "created_at"},
	}
	for _, t := range tables {
		res, err := s.db.Exec(fmt.Sprintf("DELETE FROM %s WHERE %s < ?", t.name, t.col), cutoff)
		if err != nil {
			return fmt.Errorf("purge %s: %w", t.name, err)
		}
		n, _ := res.RowsAffected()
		if n > 0 {
			s.logger.Info("purged old records", "table", t.name, "deleted", n)
		}
	}
	return nil
}

// Close closes the database connection.
func (s *Store) Close() error {
	return s.db.Close()
}
