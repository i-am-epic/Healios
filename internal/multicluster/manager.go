package multicluster

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/healios/healios/internal/config"
	"github.com/healios/healios/internal/telemetry"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Manager manages watchers across multiple Kubernetes clusters.
type Manager struct {
	clusters     []config.ClusterConfig
	eventBus     telemetry.EventBus
	logger       *slog.Logger
	watchers     []*telemetry.Watcher
	resyncPeriod time.Duration
	dedupWindow  time.Duration
	mu           sync.Mutex
}

// NewManager creates a multi-cluster manager from cluster configs.
func NewManager(clusters []config.ClusterConfig, bus telemetry.EventBus, resync, dedup time.Duration, logger *slog.Logger) *Manager {
	return &Manager{
		clusters:     clusters,
		eventBus:     bus,
		logger:       logger,
		resyncPeriod: resync,
		dedupWindow:  dedup,
	}
}

// Start initializes and starts watchers for all enabled clusters.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, cluster := range m.clusters {
		if !cluster.Enabled {
			m.logger.Info("skipping disabled cluster", "name", cluster.Name)
			continue
		}
		clientset, err := m.createClient(cluster)
		if err != nil {
			m.logger.Error("failed to create client for cluster",
				"cluster", cluster.Name, "error", err)
			continue
		}
		watcher := telemetry.NewWatcher(
			clientset, cluster.Name, cluster.Namespace, m.eventBus, m.logger,
			telemetry.WithResyncPeriod(m.resyncPeriod),
			telemetry.WithDedupWindow(m.dedupWindow),
		)
		m.watchers = append(m.watchers, watcher)
		go func(name string) {
			m.logger.Info("starting watcher for cluster", "cluster", name)
			if err := watcher.Start(ctx); err != nil {
				m.logger.Error("watcher failed", "cluster", name, "error", err)
			}
		}(cluster.Name)
	}
	m.logger.Info("multi-cluster manager started", "clusters", len(m.watchers))
	return nil
}

func (m *Manager) createClient(cluster config.ClusterConfig) (*kubernetes.Clientset, error) {
	var cfg *rest.Config
	var err error
	if cluster.Kubeconfig != "" {
		cfg, err = clientcmd.BuildConfigFromFlags("", cluster.Kubeconfig)
		if err != nil {
			return nil, fmt.Errorf("kubeconfig %s: %w", cluster.Kubeconfig, err)
		}
	} else {
		cfg, err = rest.InClusterConfig()
		if err != nil {
			// Fallback to default kubeconfig
			loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
			configOverrides := &clientcmd.ConfigOverrides{}
			cfg, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, configOverrides).ClientConfig()
			if err != nil {
				return nil, fmt.Errorf("no kubeconfig available: %w", err)
			}
		}
	}
	return kubernetes.NewForConfig(cfg)
}

// ClusterCount returns the number of active watchers.
func (m *Manager) ClusterCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.watchers)
}
