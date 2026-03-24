package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	intstr "k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
)

const (
	chaosManagedLabel = "healios.io/chaos-managed"
	chaosModeLabel    = "healios.io/chaos-mode"
	baseImageAnno     = "healios.io/base-image"
	basePullAnno      = "healios.io/base-pull-policy"
)

type chaosBootstrapRequest struct {
	Namespace  string `json:"namespace"`
	Count      int    `json:"count"`
	NamePrefix string `json:"namePrefix"`
	Image      string `json:"image"`
	PullPolicy string `json:"pullPolicy"`
}

type chaosTarget struct {
	Type         string   `json:"type"`
	Count        int      `json:"count"`
	Names        []string `json:"names"`
	DelaySeconds int      `json:"delaySeconds"`
	MemMiB       int      `json:"memMiB"`
	CPUThreads   int      `json:"cpuThreads"`
	Image        string   `json:"image"`
}

type chaosApplyRequest struct {
	Namespace string        `json:"namespace"`
	Targets   []chaosTarget `json:"targets"`
}

type chaosResetRequest struct {
	Namespace string   `json:"namespace"`
	Names     []string `json:"names"`
}

type chaosWorkloadStatus struct {
	Deployment string `json:"deployment"`
	Mode       string `json:"mode"`
	Ready      int32  `json:"ready"`
	Desired    int32  `json:"desired"`
	Image      string `json:"image"`
}

func (s *Server) handleChaosStatus(w http.ResponseWriter, r *http.Request) {
	clientset := s.executor.Clientset()
	if clientset == nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kubernetes client unavailable; disable dry-run and configure cluster access"})
		return
	}

	namespace := r.URL.Query().Get("namespace")
	if namespace == "" {
		namespace = "healios-chaos"
	}

	list, err := clientset.AppsV1().Deployments(namespace).List(r.Context(), metav1.ListOptions{LabelSelector: chaosManagedLabel + "=true"})
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := make([]chaosWorkloadStatus, 0, len(list.Items))
	for _, dep := range list.Items {
		image := ""
		if len(dep.Spec.Template.Spec.Containers) > 0 {
			image = dep.Spec.Template.Spec.Containers[0].Image
		}
		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}
		items = append(items, chaosWorkloadStatus{
			Deployment: dep.Name,
			Mode:       dep.Labels[chaosModeLabel],
			Ready:      dep.Status.ReadyReplicas,
			Desired:    desired,
			Image:      image,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Deployment < items[j].Deployment })
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"namespace": namespace, "workloads": items})
}

func (s *Server) handleChaosBootstrap(w http.ResponseWriter, r *http.Request) {
	clientset := s.executor.Clientset()
	if clientset == nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kubernetes client unavailable; disable dry-run and configure cluster access"})
		return
	}

	var req chaosBootstrapRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if req.Namespace == "" {
		req.Namespace = "healios-chaos"
	}
	if req.Count <= 0 {
		req.Count = 10
	}
	if req.NamePrefix == "" {
		req.NamePrefix = "healios-app"
	}
	if req.Image == "" {
		req.Image = "healios/chaosapp:latest"
	}
	if req.PullPolicy == "" {
		req.PullPolicy = string(corev1.PullIfNotPresent)
	}

	if err := ensureNamespace(r.Context(), clientset, req.Namespace); err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	created := 0
	for index := 1; index <= req.Count; index++ {
		name := fmt.Sprintf("%s-%02d", req.NamePrefix, index)
		dep := healthyDeployment(req.Namespace, name, req.Image, corev1.PullPolicy(req.PullPolicy))
		_, err := clientset.AppsV1().Deployments(req.Namespace).Create(r.Context(), dep, metav1.CreateOptions{})
		if err == nil {
			created++
			continue
		}
		if apierrors.IsAlreadyExists(err) {
			continue
		}
		s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	s.Events.Publish("chaos_control", map[string]interface{}{"action": "bootstrap", "namespace": req.Namespace, "count": req.Count, "created": created})
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"namespace": req.Namespace, "requested": req.Count, "created": created})
}

func (s *Server) handleChaosApply(w http.ResponseWriter, r *http.Request) {
	clientset := s.executor.Clientset()
	if clientset == nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kubernetes client unavailable; disable dry-run and configure cluster access"})
		return
	}

	var req chaosApplyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if req.Namespace == "" {
		req.Namespace = "healios-chaos"
	}
	if len(req.Targets) == 0 {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "targets required"})
		return
	}

	used := map[string]bool{}
	applied := map[string][]string{}
	for _, target := range req.Targets {
		names, err := s.pickChaosTargets(r.Context(), clientset, req.Namespace, target, used)
		if err != nil {
			s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		for _, name := range names {
			if err := s.patchChaosDeployment(r.Context(), clientset, req.Namespace, name, target); err != nil {
				s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			used[name] = true
			applied[target.Type] = append(applied[target.Type], name)
		}
	}

	s.Events.Publish("chaos_control", map[string]interface{}{"action": "apply", "namespace": req.Namespace, "applied": applied})
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"namespace": req.Namespace, "applied": applied})
}

func (s *Server) handleChaosReset(w http.ResponseWriter, r *http.Request) {
	clientset := s.executor.Clientset()
	if clientset == nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kubernetes client unavailable; disable dry-run and configure cluster access"})
		return
	}

	var req chaosResetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if req.Namespace == "" {
		req.Namespace = "healios-chaos"
	}

	names := req.Names
	if len(names) == 0 {
		list, err := clientset.AppsV1().Deployments(req.Namespace).List(r.Context(), metav1.ListOptions{LabelSelector: chaosManagedLabel + "=true"})
		if err != nil {
			s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		for _, dep := range list.Items {
			names = append(names, dep.Name)
		}
	}

	reset := make([]string, 0, len(names))
	for _, name := range names {
		if err := s.resetChaosDeployment(r.Context(), clientset, req.Namespace, name); err != nil {
			s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		reset = append(reset, name)
	}

	s.Events.Publish("chaos_control", map[string]interface{}{"action": "reset", "namespace": req.Namespace, "names": reset})
	s.writeJSON(w, http.StatusOK, map[string]interface{}{"namespace": req.Namespace, "reset": reset})
}

func (s *Server) pickChaosTargets(ctx context.Context, clientset *kubernetes.Clientset, namespace string, target chaosTarget, used map[string]bool) ([]string, error) {
	if len(target.Names) > 0 {
		return target.Names, nil
	}
	count := target.Count
	if count <= 0 {
		count = 1
	}
	list, err := clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{LabelSelector: chaosManagedLabel + "=true"})
	if err != nil {
		return nil, err
	}
	var candidates []string
	for _, dep := range list.Items {
		if used[dep.Name] {
			continue
		}
		if dep.Labels[chaosModeLabel] != "" && dep.Labels[chaosModeLabel] != "healthy" {
			continue
		}
		candidates = append(candidates, dep.Name)
	}
	sort.Strings(candidates)
	if len(candidates) < count {
		return nil, fmt.Errorf("not enough healthy deployments in %s: requested %d, available %d", namespace, count, len(candidates))
	}
	return candidates[:count], nil
}

func (s *Server) patchChaosDeployment(ctx context.Context, clientset *kubernetes.Clientset, namespace, name string, target chaosTarget) error {
	dep, err := clientset.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if len(dep.Spec.Template.Spec.Containers) == 0 {
		return fmt.Errorf("deployment %s has no containers", name)
	}
	container := &dep.Spec.Template.Spec.Containers[0]
	container.ImagePullPolicy = corev1.PullIfNotPresent
	if dep.Labels == nil {
		dep.Labels = map[string]string{}
	}
	if dep.Spec.Template.Labels == nil {
		dep.Spec.Template.Labels = map[string]string{}
	}

	mode := strings.TrimSpace(target.Type)
	setEnv(container, "CHAOS_DELAY_SEC", fmt.Sprintf("%d", positiveOrDefault(target.DelaySeconds, 15)))

	switch mode {
	case "healthy":
		applyHealthyContainer(container)
	case "oom":
		applyHealthyContainer(container)
		setEnv(container, "CHAOS_MODE", "oom")
		setEnv(container, "CHAOS_MEM_MIB", fmt.Sprintf("%d", positiveOrDefault(target.MemMiB, 256)))
		container.Resources = corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("32Mi"),
				corev1.ResourceCPU:    resource.MustParse("50m"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("64Mi"),
				corev1.ResourceCPU:    resource.MustParse("100m"),
			},
		}
	case "crashloop":
		applyHealthyContainer(container)
		setEnv(container, "CHAOS_MODE", "crashloop")
	case "cpu":
		applyHealthyContainer(container)
		setEnv(container, "CHAOS_MODE", "cpu")
		setEnv(container, "CHAOS_CPU_THREADS", fmt.Sprintf("%d", positiveOrDefault(target.CPUThreads, 4)))
		container.Resources = corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("64Mi"),
				corev1.ResourceCPU:    resource.MustParse("50m"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("128Mi"),
				corev1.ResourceCPU:    resource.MustParse("100m"),
			},
		}
	case "readiness-fail":
		applyHealthyContainer(container)
		setEnv(container, "CHAOS_MODE", "readiness-fail")
		container.ReadinessProbe = readinessProbe()
	case "config-bad":
		applyHealthyContainer(container)
		setEnv(container, "CHAOS_MODE", "config-bad")
	case "imagepull":
		applyHealthyContainer(container)
		container.Image = target.Image
		if container.Image == "" {
			container.Image = "healios/this-image-does-not-exist:v999"
		}
		container.ImagePullPolicy = corev1.PullAlways
		setEnv(container, "CHAOS_MODE", "healthy")
	default:
		return fmt.Errorf("unsupported chaos type %q", mode)
	}

	dep.Labels[chaosModeLabel] = mode
	dep.Spec.Template.Labels[chaosModeLabel] = mode
	_, err = clientset.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{})
	return err
}

func (s *Server) resetChaosDeployment(ctx context.Context, clientset *kubernetes.Clientset, namespace, name string) error {
	dep, err := clientset.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if len(dep.Spec.Template.Spec.Containers) == 0 {
		return fmt.Errorf("deployment %s has no containers", name)
	}
	container := &dep.Spec.Template.Spec.Containers[0]
	applyHealthyContainer(container)
	if baseImage := dep.Annotations[baseImageAnno]; baseImage != "" {
		container.Image = baseImage
	}
	if basePull := dep.Annotations[basePullAnno]; basePull != "" {
		container.ImagePullPolicy = corev1.PullPolicy(basePull)
	}
	dep.Labels[chaosModeLabel] = "healthy"
	dep.Spec.Template.Labels[chaosModeLabel] = "healthy"
	_, err = clientset.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{})
	return err
}

func ensureNamespace(ctx context.Context, clientset *kubernetes.Clientset, namespace string) error {
	_, err := clientset.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	_, err = clientset.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}, metav1.CreateOptions{})
	return err
}

func healthyDeployment(namespace, name, image string, pullPolicy corev1.PullPolicy) *appsv1.Deployment {
	replicas := int32(1)
	selectorLabels := map[string]string{
		"app":                 "chaosapp",
		chaosManagedLabel:     "true",
		"healios.io/workload": name,
	}
	labels := map[string]string{
		"app":                 "chaosapp",
		chaosManagedLabel:     "true",
		chaosModeLabel:        "healthy",
		"healios.io/workload": name,
	}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    labels,
			Annotations: map[string]string{
				baseImageAnno: image,
				basePullAnno:  string(pullPolicy),
			},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: selectorLabels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{healthyContainer(image, pullPolicy)}},
			},
		},
	}
}

func healthyContainer(image string, pullPolicy corev1.PullPolicy) corev1.Container {
	container := corev1.Container{
		Name:            "chaosapp",
		Image:           image,
		ImagePullPolicy: pullPolicy,
		Ports:           []corev1.ContainerPort{{ContainerPort: 8080}},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("64Mi"),
				corev1.ResourceCPU:    resource.MustParse("50m"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("128Mi"),
				corev1.ResourceCPU:    resource.MustParse("250m"),
			},
		},
		LivenessProbe:  livenessProbe(),
		ReadinessProbe: readinessProbe(),
	}
	applyHealthyContainer(&container)
	return container
}

func applyHealthyContainer(container *corev1.Container) {
	setEnv(container, "CHAOS_MODE", "healthy")
	setEnv(container, "CHAOS_DELAY_SEC", "30")
	removeEnv(container, "CHAOS_MEM_MIB")
	removeEnv(container, "CHAOS_CPU_THREADS")
	container.LivenessProbe = livenessProbe()
	container.ReadinessProbe = readinessProbe()
	container.Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("64Mi"),
			corev1.ResourceCPU:    resource.MustParse("50m"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("128Mi"),
			corev1.ResourceCPU:    resource.MustParse("250m"),
		},
	}
}

func livenessProbe() *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromInt(8080)}},
		InitialDelaySeconds: 5,
		PeriodSeconds:       5,
	}
}

func readinessProbe() *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromInt(8080)}},
		InitialDelaySeconds: 5,
		PeriodSeconds:       3,
		FailureThreshold:    3,
	}
}

func setEnv(container *corev1.Container, key, value string) {
	for index := range container.Env {
		if container.Env[index].Name == key {
			container.Env[index].Value = value
			return
		}
	}
	container.Env = append(container.Env, corev1.EnvVar{Name: key, Value: value})
}

func removeEnv(container *corev1.Container, key string) {
	filtered := container.Env[:0]
	for _, env := range container.Env {
		if env.Name != key {
			filtered = append(filtered, env)
		}
	}
	container.Env = filtered
}

func positiveOrDefault(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}
