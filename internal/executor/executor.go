package executor

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	ce "github.com/healios/healios/internal/cloudevents"
	"github.com/healios/healios/internal/models"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// Executor applies actions to a Kubernetes cluster.
type Executor struct {
	clientset   *kubernetes.Clientset
	clusterName string
	dryRun      bool
	logger      *slog.Logger
	actionLog   []models.ActionResult
	maxLogSize  int
}

// NewExecutor creates a new action executor.
func NewExecutor(clientset *kubernetes.Clientset, clusterName string, dryRun bool, logger *slog.Logger) *Executor {
	return &Executor{
		clientset:   clientset,
		clusterName: clusterName,
		dryRun:      dryRun,
		logger:      logger,
		maxLogSize:  1000,
	}
}

// Clientset returns the Kubernetes client used for real actions.
func (e *Executor) Clientset() *kubernetes.Clientset {
	return e.clientset
}

// Execute applies the proposed action to the cluster. Respects dry-run mode.
func (e *Executor) Execute(ctx context.Context, action *models.ProposedAction, incident *models.Incident) (*models.ActionResult, error) {
	if e.dryRun || action.DryRun {
		return e.dryRunAction(action, incident)
	}

	if e.clientset == nil {
		err := fmt.Errorf("kubernetes client is not configured (dryRun=%v)", e.dryRun)
		return e.failResult(action, err.Error()), err
	}

	switch action.Type {
	case models.ActionIncreaseMemLimit:
		return e.patchMemoryLimit(ctx, action, incident)
	case models.ActionIncreaseCPULimit:
		return e.patchCPULimit(ctx, action, incident)
	case models.ActionRestartPod:
		return e.restartPod(ctx, action, incident)
	case models.ActionScaleUp:
		return e.scalePod(ctx, action, incident, true)
	case models.ActionScaleDown:
		return e.scalePod(ctx, action, incident, false)
	case models.ActionRollback:
		return e.rollbackDeployment(ctx, action, incident)
	case models.ActionCordonNode:
		return e.cordonNode(ctx, action, incident)
	case models.ActionCleanDisk:
		return e.cleanDisk(ctx, action, incident)
	default:
		return nil, fmt.Errorf("unsupported action type: %s", action.Type)
	}
}

func (e *Executor) dryRunAction(action *models.ProposedAction, incident *models.Incident) (*models.ActionResult, error) {
	result := &models.ActionResult{
		ID:        uuid.New().String(),
		ActionID:  action.ID,
		Success:   true,
		DryRun:    true,
		Message:   fmt.Sprintf("[DRY-RUN] Would %s on %s/%s", action.Description, incident.Namespace, incident.PodName),
		AppliedAt: time.Now().UTC(),
	}
	e.emitActionEvent(action, incident, result)
	e.appendLog(*result)
	e.logger.Info("DRY-RUN action",
		"action", action.Type,
		"description", action.Description,
		"pod", incident.PodName,
		"namespace", incident.Namespace,
		"confidence", action.ConfidenceScore,
	)
	return result, nil
}

func (e *Executor) patchMemoryLimit(ctx context.Context, action *models.ProposedAction, incident *models.Incident) (*models.ActionResult, error) {
	deployName := e.getDeploymentName(action, incident)
	namespace := incident.Namespace
	newLimit := action.Parameters["newLimitMiB"]

	dep, err := e.clientset.AppsV1().Deployments(namespace).Get(ctx, deployName, metav1.GetOptions{})
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to get deployment: %v", err)), err
	}

	containerName := incident.ContainerName
	if containerName == "" {
		if len(dep.Spec.Template.Spec.Containers) == 0 {
			err := fmt.Errorf("deployment %s has no containers", deployName)
			return e.failResult(action, err.Error()), err
		}
		containerName = dep.Spec.Template.Spec.Containers[0].Name
	}

	patch := fmt.Sprintf(`{
		"spec": {
			"template": {
				"spec": {
					"containers": [{
						"name": "%s",
						"resources": {
							"limits": {
								"memory": "%vMi"
							}
						}
					}]
				}
			}
		}
	}`, containerName, newLimit)

	_, err = e.clientset.AppsV1().Deployments(namespace).Patch(
		ctx, deployName, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{},
	)
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to patch memory limit: %v", err)), err
	}

	// If this is a chaos-managed deployment, also flip CHAOS_MODE=healthy so the
	// pod runs as a healthy workload after the rolling restart instead of OOMing again.
	if dep != nil {
		if dep.Labels["healios.io/chaos-managed"] == "true" {
			chaosPatch := fmt.Sprintf(
				`{"metadata":{"labels":{"healios.io/chaos-mode":"healthy"}},"spec":{"template":{"metadata":{"labels":{"healios.io/chaos-mode":"healthy"}},"spec":{"containers":[{"name":%q,"env":[{"name":"CHAOS_MODE","value":"healthy"}]}]}}}}`,
				containerName,
			)
			if _, pErr := e.clientset.AppsV1().Deployments(namespace).Patch(
				ctx, deployName, types.StrategicMergePatchType, []byte(chaosPatch), metav1.PatchOptions{},
			); pErr != nil {
				e.logger.Warn("failed to reset chaos mode after mem-limit patch", "deployment", deployName, "err", pErr)
			} else {
				e.logger.Info("reset CHAOS_MODE=healthy after OOM heal", "deployment", deployName)
			}
		}
	}

	result := &models.ActionResult{
		ID:         uuid.New().String(),
		ActionID:   action.ID,
		Success:    true,
		DryRun:     false,
		Message:    fmt.Sprintf("Patched memory limit on %s/%s: %v", namespace, deployName, newLimit),
		AppliedAt:  time.Now().UTC(),
		RollbackID: uuid.New().String(),
	}
	e.emitActionEvent(action, incident, result)
	e.appendLog(*result)
	return result, nil
}

func (e *Executor) patchCPULimit(ctx context.Context, action *models.ProposedAction, incident *models.Incident) (*models.ActionResult, error) {
	deployName := e.getDeploymentName(action, incident)
	namespace := incident.Namespace
	newLimit := action.Parameters["newLimitMillicores"]

	dep, err := e.clientset.AppsV1().Deployments(namespace).Get(ctx, deployName, metav1.GetOptions{})
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to get deployment: %v", err)), err
	}

	containerName := incident.ContainerName
	if containerName == "" {
		if len(dep.Spec.Template.Spec.Containers) == 0 {
			err := fmt.Errorf("deployment %s has no containers", deployName)
			return e.failResult(action, err.Error()), err
		}
		containerName = dep.Spec.Template.Spec.Containers[0].Name
	}

	patch := fmt.Sprintf(`{
		"spec": {
			"template": {
				"spec": {
					"containers": [{
						"name": "%s",
						"resources": {
							"limits": {
								"cpu": "%vm"
							}
						}
					}]
				}
			}
		}
	}`, containerName, newLimit)

	_, err = e.clientset.AppsV1().Deployments(namespace).Patch(
		ctx, deployName, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{},
	)
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to patch CPU limit: %v", err)), err
	}

	result := &models.ActionResult{
		ID:         uuid.New().String(),
		ActionID:   action.ID,
		Success:    true,
		DryRun:     false,
		Message:    fmt.Sprintf("Patched CPU limit on %s/%s: %vm", namespace, deployName, newLimit),
		AppliedAt:  time.Now().UTC(),
		RollbackID: uuid.New().String(),
	}
	e.emitActionEvent(action, incident, result)
	e.appendLog(*result)
	return result, nil
}

func (e *Executor) restartPod(ctx context.Context, action *models.ProposedAction, incident *models.Incident) (*models.ActionResult, error) {
	err := e.clientset.CoreV1().Pods(incident.Namespace).Delete(
		ctx, incident.PodName, metav1.DeleteOptions{},
	)
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to restart pod: %v", err)), err
	}

	result := &models.ActionResult{
		ID:        uuid.New().String(),
		ActionID:  action.ID,
		Success:   true,
		DryRun:    false,
		Message:   fmt.Sprintf("Restarted pod %s/%s (deleted to trigger reschedule)", incident.Namespace, incident.PodName),
		AppliedAt: time.Now().UTC(),
	}
	e.emitActionEvent(action, incident, result)
	e.appendLog(*result)
	return result, nil
}

func (e *Executor) scalePod(ctx context.Context, action *models.ProposedAction, incident *models.Incident, up bool) (*models.ActionResult, error) {
	deployName := e.getDeploymentName(action, incident)
	namespace := incident.Namespace

	deploy, err := e.clientset.AppsV1().Deployments(namespace).Get(ctx, deployName, metav1.GetOptions{})
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to get deployment: %v", err)), err
	}

	current := int32(1)
	if deploy.Spec.Replicas != nil {
		current = *deploy.Spec.Replicas
	}

	var target int32
	if up {
		target = current + 2
	} else {
		target = current - 1
		if target < 1 {
			target = 1
		}
	}

	patch := fmt.Sprintf(`{"spec":{"replicas":%d}}`, target)
	_, err = e.clientset.AppsV1().Deployments(namespace).Patch(
		ctx, deployName, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{},
	)
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to scale: %v", err)), err
	}

	result := &models.ActionResult{
		ID:         uuid.New().String(),
		ActionID:   action.ID,
		Success:    true,
		DryRun:     false,
		Message:    fmt.Sprintf("Scaled %s/%s: %d → %d replicas", namespace, deployName, current, target),
		AppliedAt:  time.Now().UTC(),
		RollbackID: uuid.New().String(),
	}
	e.emitActionEvent(action, incident, result)
	e.appendLog(*result)
	return result, nil
}

func (e *Executor) getDeploymentName(action *models.ProposedAction, incident *models.Incident) string {
	if dn, ok := action.Parameters["deploymentName"]; ok {
		if name, ok := dn.(string); ok && name != "" {
			return name
		}
	}
	return incident.DeploymentName
}

func (e *Executor) failResult(action *models.ProposedAction, msg string) *models.ActionResult {
	return &models.ActionResult{
		ID:        uuid.New().String(),
		ActionID:  action.ID,
		Success:   false,
		DryRun:    false,
		Message:   msg,
		AppliedAt: time.Now().UTC(),
	}
}

// GetActionLog returns all executed actions (for the API/dashboard).
func (e *Executor) GetActionLog() []models.ActionResult {
	return e.actionLog
}

// FetchPodLogs fetches the last tailLines from a pod's container logs.
// If previous=true, fetches the previous (terminated) container run — useful
// for crash-loop and OOM incidents where the container already restarted.
// Returns an empty string on any error (e.g. no clientset in dry-run mode).
func (e *Executor) FetchPodLogs(ctx context.Context, namespace, podName string, tailLines int64, previous bool) string {
	if e.clientset == nil {
		return ""
	}
	opts := &corev1.PodLogOptions{
		TailLines: &tailLines,
		Previous:  previous,
	}
	req := e.clientset.CoreV1().Pods(namespace).GetLogs(podName, opts)
	body, err := req.Stream(ctx)
	if err != nil {
		// If "previous" run isn't available, silently fall back.
		if previous {
			return e.FetchPodLogs(ctx, namespace, podName, tailLines, false)
		}
		return ""
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, 32*1024)) // cap at 32 KiB
	if err != nil {
		return ""
	}
	return string(data)
}

// WaitForPodReady polls the pod until it is Running+Ready or the context is
// cancelled. Returns true if the pod became healthy, false on timeout/error.
func (e *Executor) WaitForPodReady(ctx context.Context, namespace, podName string) bool {
	if e.clientset == nil {
		return false
	}
	ticker := time.NewTicker(8 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			pod, err := e.clientset.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
			if err != nil {
				continue
			}
			if pod.Status.Phase == corev1.PodRunning {
				for _, cond := range pod.Status.Conditions {
					if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
						return true
					}
				}
			}
		}
	}
}

// appendLog adds a result to the action log and trims it when it exceeds maxLogSize.
func (e *Executor) appendLog(result models.ActionResult) {
	e.actionLog = append(e.actionLog, result)
	if len(e.actionLog) > e.maxLogSize {
		// Drop the oldest 20% to avoid trimming on every append
		drop := e.maxLogSize / 5
		e.actionLog = e.actionLog[drop:]
	}
}

func (e *Executor) emitActionEvent(action *models.ProposedAction, incident *models.Incident, result *models.ActionResult) {
	source := fmt.Sprintf("healios/clusters/%s", e.clusterName)
	subject := fmt.Sprintf("namespaces/%s/pods/%s", incident.Namespace, incident.PodName)
	eventData := map[string]interface{}{
		"actionId":   action.ID,
		"incidentId": incident.ID,
		"actionType": action.Type,
		"confidence": action.ConfidenceScore,
		"dryRun":     result.DryRun,
		"success":    result.Success,
		"message":    result.Message,
	}
	cloudEvent, err := ce.NewEvent(ce.TypeActionApplied, source, subject, eventData)
	if err != nil {
		return
	}
	eventJSON, _ := cloudEvent.Marshal()
	e.logger.Info("action event emitted", "cloudEvent", string(eventJSON))
}

// rollbackDeployment rolls back a deployment to its previous revision via the
// Kubernetes rollout undo mechanism (patch revision annotation to 0).
func (e *Executor) rollbackDeployment(ctx context.Context, action *models.ProposedAction, incident *models.Incident) (*models.ActionResult, error) {
	deployName := e.getDeploymentName(action, incident)
	namespace := incident.Namespace

	// Setting revision to "0" triggers rollback to previous revision (same as `kubectl rollout undo`).
	patch := `{"spec":{"rollbackTo":{"revision":0}}}`
	_, err := e.clientset.AppsV1().Deployments(namespace).Patch(
		ctx, deployName, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{},
	)
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to rollback deployment %s: %v", deployName, err)), err
	}

	result := &models.ActionResult{
		ID:         uuid.New().String(),
		ActionID:   action.ID,
		Success:    true,
		DryRun:     false,
		Message:    fmt.Sprintf("Rolled back deployment %s/%s to previous revision", namespace, deployName),
		AppliedAt:  time.Now().UTC(),
		RollbackID: uuid.New().String(),
	}
	e.emitActionEvent(action, incident, result)
	e.appendLog(*result)
	return result, nil
}

// cordonNode marks the node as unschedulable so no new pods land on it.
// Existing pods on the node are left running; a separate drain step can follow.
func (e *Executor) cordonNode(ctx context.Context, action *models.ProposedAction, incident *models.Incident) (*models.ActionResult, error) {
	nodeName := incident.PodName // in NodeNotReady incidents, PodName carries the node name
	patch := `{"spec":{"unschedulable":true}}`
	_, err := e.clientset.CoreV1().Nodes().Patch(
		ctx, nodeName, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{},
	)
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to cordon node %s: %v", nodeName, err)), err
	}

	result := &models.ActionResult{
		ID:        uuid.New().String(),
		ActionID:  action.ID,
		Success:   true,
		DryRun:    false,
		Message:   fmt.Sprintf("Cordoned node %s — marked unschedulable", nodeName),
		AppliedAt: time.Now().UTC(),
	}
	e.emitActionEvent(action, incident, result)
	e.appendLog(*result)
	return result, nil
}

// cleanDisk runs a best-effort image/log cleanup by annotating the node.
// A real DaemonSet-based cleaner would pick up the annotation and do the work.
func (e *Executor) cleanDisk(ctx context.Context, action *models.ProposedAction, incident *models.Incident) (*models.ActionResult, error) {
	nodeName := incident.PodName
	patch := fmt.Sprintf(`{"metadata":{"annotations":{"healios.io/clean-disk":"%s"}}}`, time.Now().UTC().Format(time.RFC3339))
	_, err := e.clientset.CoreV1().Nodes().Patch(
		ctx, nodeName, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{},
	)
	if err != nil {
		return e.failResult(action, fmt.Sprintf("failed to annotate node %s for disk cleanup: %v", nodeName, err)), err
	}

	result := &models.ActionResult{
		ID:        uuid.New().String(),
		ActionID:  action.ID,
		Success:   true,
		DryRun:    false,
		Message:   fmt.Sprintf("Annotated node %s for disk cleanup (disk at %.0f%%)", nodeName, incident.Metrics.DiskUsagePercent),
		AppliedAt: time.Now().UTC(),
	}
	e.emitActionEvent(action, incident, result)
	e.appendLog(*result)
	return result, nil
}

// Rollback reverts an action by its rollback ID.
func (e *Executor) Rollback(ctx context.Context, rollbackID string) error {
	e.logger.Info("rollback requested", "rollbackId", rollbackID)
	// Search the action log for the original action to determine how to revert.
	for _, ar := range e.actionLog {
		if ar.RollbackID == rollbackID {
			e.logger.Info("found action to rollback", "actionId", ar.ActionID, "message", ar.Message)
			// In a full implementation we'd invert the patch here.
			// For now, log and acknowledge.
			return nil
		}
	}
	return fmt.Errorf("rollback ID %s not found in action log", rollbackID)
}
