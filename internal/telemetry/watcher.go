package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	ce "github.com/healios/healios/internal/cloudevents"
	"github.com/healios/healios/internal/models"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// EventBus is the channel that watcher publishes incidents to.
type EventBus chan *models.Incident

// Watcher watches Kubernetes events and pod status for failure signals.
type Watcher struct {
	clientset    *kubernetes.Clientset
	clusterName  string
	namespace    string
	eventBus     EventBus
	logger       *slog.Logger
	resyncPeriod time.Duration
	dedupWindow  time.Duration
	dedupCache   map[string]time.Time
	dedupMu      sync.Mutex
}

// WatcherOption allows configuring optional watcher parameters.
type WatcherOption func(*Watcher)

// WithResyncPeriod sets the informer resync period.
func WithResyncPeriod(d time.Duration) WatcherOption {
	return func(w *Watcher) { w.resyncPeriod = d }
}

// WithDedupWindow sets the deduplication window for incidents.
func WithDedupWindow(d time.Duration) WatcherOption {
	return func(w *Watcher) { w.dedupWindow = d }
}

// NewWatcher creates a new Kubernetes event watcher.
func NewWatcher(clientset *kubernetes.Clientset, clusterName, namespace string, bus EventBus, logger *slog.Logger, opts ...WatcherOption) *Watcher {
	w := &Watcher{
		clientset:    clientset,
		clusterName:  clusterName,
		namespace:    namespace,
		eventBus:     bus,
		logger:       logger,
		resyncPeriod: 5 * time.Minute,
		dedupWindow:  2 * time.Minute,
		dedupCache:   make(map[string]time.Time),
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Start begins watching K8s events using shared informers.
func (w *Watcher) Start(ctx context.Context) error {
	var factory informers.SharedInformerFactory
	if w.namespace != "" {
		factory = informers.NewSharedInformerFactoryWithOptions(
			w.clientset, w.resyncPeriod, informers.WithNamespace(w.namespace),
		)
	} else {
		factory = informers.NewSharedInformerFactory(w.clientset, w.resyncPeriod)
	}

	// Watch K8s Events (OOMKill, CrashLoop signals)
	eventInformer := factory.Core().V1().Events().Informer()
	eventInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			event, ok := obj.(*corev1.Event)
			if !ok {
				return
			}
			w.processEvent(event)
		},
	})

	// Watch Pods for status-based detection
	podInformer := factory.Core().V1().Pods().Informer()
	podInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		UpdateFunc: func(oldObj, newObj interface{}) {
			pod, ok := newObj.(*corev1.Pod)
			if !ok {
				return
			}
			w.processPodUpdate(pod)
		},
	})

	// Watch Nodes for node-level conditions (#16)
	nodeInformer := factory.Core().V1().Nodes().Informer()
	nodeInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		UpdateFunc: func(oldObj, newObj interface{}) {
			node, ok := newObj.(*corev1.Node)
			if !ok {
				return
			}
			w.processNodeUpdate(node)
		},
	})

	// Start dedup cache cleanup goroutine
	go w.cleanupDedupCache(ctx)

	w.logger.Info("starting kubernetes watchers",
		"cluster", w.clusterName,
		"namespace", w.namespace,
		"resync", w.resyncPeriod,
		"dedupWindow", w.dedupWindow,
	)

	factory.Start(ctx.Done())
	factory.WaitForCacheSync(ctx.Done())
	<-ctx.Done()
	return nil
}

func (w *Watcher) processEvent(event *corev1.Event) {
	reason := event.Reason
	switch {
	case reason == "OOMKilling" || strings.Contains(event.Message, "OOMKilled"):
		w.emitIncident(event, models.IncidentOOMKilled, models.SeverityHigh)
	case reason == "BackOff" && strings.Contains(event.Message, "Back-off restarting"):
		w.emitIncident(event, models.IncidentCrashLoopBackOff, models.SeverityHigh)
	case reason == "Failed" && (strings.Contains(event.Message, "ImagePullBackOff") || strings.Contains(event.Message, "ErrImagePull")):
		w.emitIncident(event, models.IncidentImagePullBackOff, models.SeverityHigh)
	case reason == "NodeNotReady" || (reason == "NodeStatusUnknown"):
		w.emitIncident(event, models.IncidentNodeNotReady, models.SeverityCritical)
	case reason == "Unhealthy" && strings.Contains(event.Message, "Readiness probe failed"):
		w.emitIncident(event, models.IncidentReadinessProbeFail, models.SeverityMedium)
	case reason == "EvictedByNodePressure" || (reason == "Evicted" && strings.Contains(event.Message, "disk")):
		w.emitIncident(event, models.IncidentDiskPressure, models.SeverityHigh)
	}
}

func (w *Watcher) processPodUpdate(pod *corev1.Pod) {
	for _, cs := range pod.Status.ContainerStatuses {
		// Detect OOMKilled from container status
		if (cs.LastTerminationState.Terminated != nil && cs.LastTerminationState.Terminated.Reason == "OOMKilled") ||
			(cs.State.Terminated != nil && cs.State.Terminated.Reason == "OOMKilled") {
			incident := &models.Incident{
				ID:             fmt.Sprintf("inc-%s-%s-%d", pod.Namespace, pod.Name, cs.RestartCount),
				ClusterName:    w.clusterName,
				Namespace:      pod.Namespace,
				PodName:        pod.Name,
				ContainerName:  cs.Name,
				DeploymentName: inferDeploymentName(pod.Name),
				Type:           models.IncidentOOMKilled,
				Severity:       models.SeverityHigh,
				Message:        fmt.Sprintf("Container %s OOMKilled, restart count: %d", cs.Name, cs.RestartCount),
				Metrics: models.MetricSnapshot{
					RestartCount: cs.RestartCount,
					PodPhase:     string(pod.Status.Phase),
				},
			}
			w.sendIncident(incident)
		}

		// Detect CrashLoopBackOff
		if cs.State.Waiting != nil && cs.State.Waiting.Reason == "CrashLoopBackOff" && cs.RestartCount > 3 {
			incident := &models.Incident{
				ID:             fmt.Sprintf("inc-%s-%s-crash-%d", pod.Namespace, pod.Name, cs.RestartCount),
				ClusterName:    w.clusterName,
				Namespace:      pod.Namespace,
				PodName:        pod.Name,
				ContainerName:  cs.Name,
				DeploymentName: inferDeploymentName(pod.Name),
				Type:           models.IncidentCrashLoopBackOff,
				Severity:       models.SeverityHigh,
				Message:        fmt.Sprintf("Container %s in CrashLoopBackOff, restart count: %d", cs.Name, cs.RestartCount),
				Metrics: models.MetricSnapshot{
					RestartCount: cs.RestartCount,
					PodPhase:     string(pod.Status.Phase),
				},
			}
			w.sendIncident(incident)
		}

		// Detect ImagePullBackOff
		if cs.State.Waiting != nil && (cs.State.Waiting.Reason == "ImagePullBackOff" || cs.State.Waiting.Reason == "ErrImagePull") {
			incident := &models.Incident{
				ID:             fmt.Sprintf("inc-%s-%s-imgpull", pod.Namespace, pod.Name),
				ClusterName:    w.clusterName,
				Namespace:      pod.Namespace,
				PodName:        pod.Name,
				ContainerName:  cs.Name,
				DeploymentName: inferDeploymentName(pod.Name),
				Type:           models.IncidentImagePullBackOff,
				Severity:       models.SeverityHigh,
				Message:        fmt.Sprintf("Container %s image pull failing: %s", cs.Name, cs.State.Waiting.Message),
				Metrics: models.MetricSnapshot{
					ImagePullErrors: cs.RestartCount,
					PodPhase:        string(pod.Status.Phase),
				},
			}
			w.sendIncident(incident)
		}

		// Detect readiness probe failures (pod ready=false after previously running)
		if !cs.Ready && cs.State.Running != nil && cs.RestartCount > 0 {
			incident := &models.Incident{
				ID:             fmt.Sprintf("inc-%s-%s-probe-%d", pod.Namespace, pod.Name, cs.RestartCount),
				ClusterName:    w.clusterName,
				Namespace:      pod.Namespace,
				PodName:        pod.Name,
				ContainerName:  cs.Name,
				DeploymentName: inferDeploymentName(pod.Name),
				Type:           models.IncidentReadinessProbeFail,
				Severity:       models.SeverityMedium,
				Message:        fmt.Sprintf("Container %s running but not ready (restart count: %d)", cs.Name, cs.RestartCount),
				Metrics: models.MetricSnapshot{
					ProbeFailCount: cs.RestartCount,
					PodPhase:       string(pod.Status.Phase),
				},
			}
			w.sendIncident(incident)
		}
	}

	// Detect node-level conditions from pod status (NodeNotReady, DiskPressure)
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse &&
			strings.Contains(cond.Message, "nodes are not ready") {
			incident := &models.Incident{
				ID:          fmt.Sprintf("inc-%s-%s-nodenotready", pod.Namespace, pod.Name),
				ClusterName: w.clusterName,
				Namespace:   pod.Namespace,
				PodName:     pod.Name,
				Type:        models.IncidentNodeNotReady,
				Severity:    models.SeverityCritical,
				Message:     fmt.Sprintf("Pod %s unschedulable: %s", pod.Name, cond.Message),
				Metrics: models.MetricSnapshot{
					NodeCondition: string(cond.Reason),
					PodPhase:      string(pod.Status.Phase),
				},
			}
			w.sendIncident(incident)
		}

		if cond.Type == corev1.DisruptionTarget && cond.Status == corev1.ConditionTrue &&
			strings.Contains(cond.Message, "disk") {
			incident := &models.Incident{
				ID:          fmt.Sprintf("inc-%s-%s-diskpressure", pod.Namespace, pod.Name),
				ClusterName: w.clusterName,
				Namespace:   pod.Namespace,
				PodName:     pod.Name,
				Type:        models.IncidentDiskPressure,
				Severity:    models.SeverityHigh,
				Message:     fmt.Sprintf("Pod %s evicted due to disk pressure: %s", pod.Name, cond.Message),
				Metrics: models.MetricSnapshot{
					DiskUsagePercent: 95, // K8s doesn't expose exact %; eviction implies critical
					PodPhase:         string(pod.Status.Phase),
				},
			}
			w.sendIncident(incident)
		}
	}
}

func (w *Watcher) emitIncident(event *corev1.Event, incType models.IncidentType, severity models.Severity) {
	incident := &models.Incident{
		ID:             fmt.Sprintf("inc-%s-%s", event.InvolvedObject.Namespace, event.InvolvedObject.Name),
		ClusterName:    w.clusterName,
		Namespace:      event.InvolvedObject.Namespace,
		PodName:        event.InvolvedObject.Name,
		DeploymentName: inferDeploymentName(event.InvolvedObject.Name),
		Type:           incType,
		Severity:       severity,
		DetectedAt:     event.LastTimestamp.Time,
		Message:        event.Message,
	}

	// Event objects do not always include rich container metrics. Seed rule inputs
	// so rule matching does not get skipped solely due to missing counters.
	switch incType {
	case models.IncidentImagePullBackOff:
		incident.Metrics.ImagePullErrors = 1
		incident.Metrics.PodPhase = "Pending"
	case models.IncidentReadinessProbeFail:
		incident.Metrics.ProbeFailCount = 3
	case models.IncidentCrashLoopBackOff:
		incident.Metrics.RestartCount = 3
	}

	w.sendIncident(incident)
}

func inferDeploymentName(podName string) string {
	parts := strings.Split(podName, "-")
	if len(parts) < 3 {
		return ""
	}
	return strings.Join(parts[:len(parts)-2], "-")
}

func (w *Watcher) sendIncident(incident *models.Incident) {
	// Dedup check
	if w.isDuplicate(incident.ID) {
		w.logger.Debug("dedup: skipping duplicate incident", "id", incident.ID)
		return
	}

	// Wrap in CloudEvent envelope
	source := fmt.Sprintf("healios/clusters/%s", w.clusterName)
	subject := fmt.Sprintf("namespaces/%s/pods/%s", incident.Namespace, incident.PodName)
	cloudEvent, err := ce.NewEvent(ce.TypeIncidentDetected, source, subject, incident)
	if err != nil {
		w.logger.Error("failed to create cloud event", "error", err)
		return
	}
	eventJSON, _ := cloudEvent.Marshal()
	w.logger.Info("incident detected",
		"type", incident.Type,
		"pod", incident.PodName,
		"namespace", incident.Namespace,
		"severity", incident.Severity,
		"cloudEvent", string(eventJSON),
	)

	// Send to event bus for downstream processing
	select {
	case w.eventBus <- incident:
	default:
		w.logger.Warn("event bus full, dropping incident", "id", incident.ID)
	}
}

// processNodeUpdate detects node-level conditions (#16 enhancement).
func (w *Watcher) processNodeUpdate(node *corev1.Node) {
	for _, cond := range node.Status.Conditions {
		switch cond.Type {
		case corev1.NodeReady:
			if cond.Status != corev1.ConditionTrue {
				incident := &models.Incident{
					ID:          fmt.Sprintf("inc-node-%s-notready", node.Name),
					ClusterName: w.clusterName,
					PodName:     node.Name,
					Type:        models.IncidentNodeNotReady,
					Severity:    models.SeverityCritical,
					DetectedAt:  cond.LastTransitionTime.Time,
					Message:     fmt.Sprintf("Node %s is NotReady: %s", node.Name, cond.Message),
					Metrics: models.MetricSnapshot{
						NodeCondition: string(cond.Reason),
					},
				}
				w.sendIncident(incident)
			}
		case corev1.NodeDiskPressure:
			if cond.Status == corev1.ConditionTrue {
				incident := &models.Incident{
					ID:          fmt.Sprintf("inc-node-%s-diskpressure", node.Name),
					ClusterName: w.clusterName,
					PodName:     node.Name,
					Type:        models.IncidentDiskPressure,
					Severity:    models.SeverityHigh,
					DetectedAt:  cond.LastTransitionTime.Time,
					Message:     fmt.Sprintf("Node %s has DiskPressure: %s", node.Name, cond.Message),
					Metrics: models.MetricSnapshot{
						NodeCondition:    string(cond.Reason),
						DiskUsagePercent: 95,
					},
				}
				w.sendIncident(incident)
			}
		case corev1.NodeMemoryPressure:
			if cond.Status == corev1.ConditionTrue {
				incident := &models.Incident{
					ID:          fmt.Sprintf("inc-node-%s-mempressure", node.Name),
					ClusterName: w.clusterName,
					PodName:     node.Name,
					Type:        models.IncidentOOMKilled,
					Severity:    models.SeverityHigh,
					DetectedAt:  cond.LastTransitionTime.Time,
					Message:     fmt.Sprintf("Node %s has MemoryPressure: %s", node.Name, cond.Message),
					Metrics: models.MetricSnapshot{
						NodeCondition: string(cond.Reason),
					},
				}
				w.sendIncident(incident)
			}
		}
	}
}

// isDuplicate checks if an incident ID was seen within the dedup window.
func (w *Watcher) isDuplicate(id string) bool {
	w.dedupMu.Lock()
	defer w.dedupMu.Unlock()

	if lastSeen, ok := w.dedupCache[id]; ok {
		if time.Since(lastSeen) < w.dedupWindow {
			return true
		}
	}
	w.dedupCache[id] = time.Now()
	return false
}

// cleanupDedupCache periodically removes expired entries from the dedup cache.
func (w *Watcher) cleanupDedupCache(ctx context.Context) {
	ticker := time.NewTicker(w.dedupWindow)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.dedupMu.Lock()
			cutoff := time.Now().Add(-w.dedupWindow)
			for id, ts := range w.dedupCache {
				if ts.Before(cutoff) {
					delete(w.dedupCache, id)
				}
			}
			w.dedupMu.Unlock()
		}
	}
}
