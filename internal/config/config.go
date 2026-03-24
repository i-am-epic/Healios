package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all Healios runtime configuration.
type Config struct {
	// Core
	ClusterName             string
	Namespace               string
	DryRunMode              bool
	ConfidenceThreshold     float64
	MaxPatchesPerHour       int
	SimulationURL           string
	LogLevel                string
	APIPort                 int
	ObservationPeriod       time.Duration
	FallbackConfidence      float64
	AllowSimulationFallback bool
	AIAllowMock             bool

	// Multi-cluster (#19)
	Clusters []ClusterConfig

	// Kubernetes watcher (#16)
	WatchResyncPeriod time.Duration
	WatchNamespaces   []string // empty = all
	DeduplicateWindow time.Duration

	// Storage (#17)
	StorageDSN        string // "sqlite:///path/to/db" or "postgres://..."
	StorageRetainDays int

	// Notifications (#18)
	Notifications NotificationConfig

	// Prometheus (#21)
	MetricsEnabled bool
	MetricsPort    int
	MetricsPath    string

	// RBAC (#20)
	RBACEnabled      bool
	RBACTokenSecret  string
	ApprovalRequired []string // action types requiring human approval
	ApprovalTimeout  time.Duration

	// Demo
	DemoPort int
}

// ClusterConfig represents one Kubernetes cluster for multi-cluster support.
type ClusterConfig struct {
	Name       string
	Kubeconfig string // path; empty = in-cluster
	Namespace  string // empty = all namespaces
	Enabled    bool
}

// NotificationConfig holds webhook / notification settings.
type NotificationConfig struct {
	SlackWebhookURL    string
	SlackChannel       string
	PagerDutyKey       string
	PagerDutyURL       string
	GenericWebhookURLs []string
	EmailSMTPHost      string
	EmailSMTPPort      int
	EmailFrom          string
	EmailTo            []string
	EmailPassword      string
	TTFCriticalMinutes int // Notify when TTF drops below this
	NotifyOnHealed     bool
	NotifyOnBlocked    bool
	Enabled            bool
}

// Load reads config from environment variables with sensible defaults.
func Load() *Config {
	loadEnvFileIfEnabled(".env")

	cfg := &Config{
		// Core
		ClusterName:             getEnv("HEALIOS_CLUSTER_NAME", "local-kind"),
		Namespace:               getEnv("HEALIOS_NAMESPACE", ""),
		DryRunMode:              getEnvBool("HEALIOS_DRY_RUN", true),
		ConfidenceThreshold:     getEnvFloat("HEALIOS_CONFIDENCE_THRESHOLD", 0.85),
		MaxPatchesPerHour:       getEnvInt("HEALIOS_MAX_PATCHES_PER_HOUR", 2),
		SimulationURL:           getEnv("HEALIOS_SIMULATION_URL", "http://localhost:8100"),
		LogLevel:                getEnv("HEALIOS_LOG_LEVEL", "info"),
		APIPort:                 getEnvInt("HEALIOS_API_PORT", 8080),
		ObservationPeriod:       getEnvDuration("HEALIOS_OBSERVATION_PERIOD", time.Duration(getEnvInt("HEALIOS_OBSERVATION_DAYS", 14))*24*time.Hour),
		FallbackConfidence:      getEnvFloat("HEALIOS_FALLBACK_CONFIDENCE", 0.70),
		AllowSimulationFallback: getEnvBool("HEALIOS_ALLOW_SIMULATION_FALLBACK", true),
		AIAllowMock:             getEnvBool("HEALIOS_AI_ALLOW_MOCK", true),

		// Kubernetes (#16)
		WatchResyncPeriod: time.Duration(getEnvInt("HEALIOS_RESYNC_SECONDS", 300)) * time.Second,
		WatchNamespaces:   getEnvSlice("HEALIOS_WATCH_NAMESPACES", nil),
		DeduplicateWindow: time.Duration(getEnvInt("HEALIOS_DEDUP_WINDOW_SECONDS", 120)) * time.Second,

		// Storage (#17)
		StorageDSN:        getEnv("HEALIOS_STORAGE_DSN", "sqlite:///tmp/healios.db"),
		StorageRetainDays: getEnvInt("HEALIOS_STORAGE_RETAIN_DAYS", 90),

		// Prometheus (#21)
		MetricsEnabled: getEnvBool("HEALIOS_METRICS_ENABLED", true),
		MetricsPort:    getEnvInt("HEALIOS_METRICS_PORT", 9090),
		MetricsPath:    getEnv("HEALIOS_METRICS_PATH", "/metrics"),

		// RBAC (#20)
		RBACEnabled:      getEnvBool("HEALIOS_RBAC_ENABLED", false),
		RBACTokenSecret:  getEnv("HEALIOS_RBAC_TOKEN_SECRET", ""),
		ApprovalRequired: getEnvSlice("HEALIOS_APPROVAL_REQUIRED", nil),
		ApprovalTimeout:  time.Duration(getEnvInt("HEALIOS_APPROVAL_TIMEOUT_MINUTES", 30)) * time.Minute,

		// Notifications (#18)
		Notifications: NotificationConfig{
			SlackWebhookURL:    getEnv("HEALIOS_SLACK_WEBHOOK_URL", ""),
			SlackChannel:       getEnv("HEALIOS_SLACK_CHANNEL", "#healios-alerts"),
			PagerDutyKey:       getEnv("HEALIOS_PAGERDUTY_KEY", ""),
			PagerDutyURL:       getEnv("HEALIOS_PAGERDUTY_URL", "https://events.pagerduty.com/v2/enqueue"),
			GenericWebhookURLs: getEnvSlice("HEALIOS_WEBHOOK_URLS", nil),
			EmailSMTPHost:      getEnv("HEALIOS_EMAIL_SMTP_HOST", ""),
			EmailSMTPPort:      getEnvInt("HEALIOS_EMAIL_SMTP_PORT", 587),
			EmailFrom:          getEnv("HEALIOS_EMAIL_FROM", ""),
			EmailTo:            getEnvSlice("HEALIOS_EMAIL_TO", nil),
			EmailPassword:      getEnv("HEALIOS_EMAIL_PASSWORD", ""),
			TTFCriticalMinutes: getEnvInt("HEALIOS_TTF_CRITICAL_MINUTES", 10),
			NotifyOnHealed:     getEnvBool("HEALIOS_NOTIFY_ON_HEALED", true),
			NotifyOnBlocked:    getEnvBool("HEALIOS_NOTIFY_ON_BLOCKED", true),
			Enabled:            getEnvBool("HEALIOS_NOTIFICATIONS_ENABLED", false),
		},

		// Demo
		DemoPort: getEnvInt("HEALIOS_DEMO_PORT", 3000),
	}

	// Multi-cluster: parse HEALIOS_CLUSTERS="name1:kubeconfig1:ns1,name2::ns2"
	cfg.Clusters = parseClusters(getEnv("HEALIOS_CLUSTERS", ""))
	if len(cfg.Clusters) == 0 {
		// Default: single-cluster from core config
		cfg.Clusters = []ClusterConfig{{
			Name:      cfg.ClusterName,
			Namespace: cfg.Namespace,
			Enabled:   true,
		}}
	}

	return cfg
}

// Validate returns configuration errors that should stop startup.
func (c *Config) Validate() error {
	if c.ConfidenceThreshold < 0 || c.ConfidenceThreshold > 1 {
		return fmt.Errorf("HEALIOS_CONFIDENCE_THRESHOLD must be between 0 and 1")
	}
	if c.FallbackConfidence < 0 || c.FallbackConfidence > 1 {
		return fmt.Errorf("HEALIOS_FALLBACK_CONFIDENCE must be between 0 and 1")
	}
	if c.MaxPatchesPerHour <= 0 {
		return fmt.Errorf("HEALIOS_MAX_PATCHES_PER_HOUR must be > 0")
	}
	if c.APIPort <= 0 || c.APIPort > 65535 {
		return fmt.Errorf("HEALIOS_API_PORT must be in range 1-65535")
	}
	if c.MetricsEnabled && (c.MetricsPort <= 0 || c.MetricsPort > 65535) {
		return fmt.Errorf("HEALIOS_METRICS_PORT must be in range 1-65535")
	}
	if c.ObservationPeriod <= 0 {
		return fmt.Errorf("HEALIOS_OBSERVATION_PERIOD must be > 0")
	}
	if c.StorageRetainDays <= 0 {
		return fmt.Errorf("HEALIOS_STORAGE_RETAIN_DAYS must be > 0")
	}
	if c.DeduplicateWindow <= 0 {
		return fmt.Errorf("HEALIOS_DEDUP_WINDOW_SECONDS must be > 0")
	}
	if c.WatchResyncPeriod <= 0 {
		return fmt.Errorf("HEALIOS_RESYNC_SECONDS must be > 0")
	}
	return nil
}

func parseClusters(raw string) []ClusterConfig {
	if raw == "" {
		return nil
	}
	var clusters []ClusterConfig
	for _, entry := range strings.Split(raw, ",") {
		parts := strings.SplitN(strings.TrimSpace(entry), ":", 3)
		if len(parts) < 1 || parts[0] == "" {
			continue
		}
		c := ClusterConfig{Name: parts[0], Enabled: true}
		if len(parts) > 1 {
			c.Kubeconfig = parts[1]
		}
		if len(parts) > 2 {
			c.Namespace = parts[2]
		}
		clusters = append(clusters, c)
	}
	return clusters
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func getEnvFloat(key string, fallback float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return f
}

func getEnvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return i
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

func loadEnvFileIfEnabled(path string) {
	if strings.EqualFold(os.Getenv("HEALIOS_AUTO_LOAD_DOTENV"), "false") {
		return
	}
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
			_ = os.Setenv(k, v)
		}
	}
}

func getEnvSlice(key string, fallback []string) []string {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	var result []string
	for _, s := range strings.Split(v, ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			result = append(result, s)
		}
	}
	return result
}
