package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const (
	defaultSandboxGitImage        = "alpine/git:latest"
	sandboxWorkspaceVolumeName    = "workspace"
	sandboxWorkspaceMountPath     = "/workspace"
	sandboxReviewAnnotation       = "runtime.trussium.io/workspace-review"
	sandboxReviewCheckout         = "checkout"
	envSandboxFleetApprovalSecret = "SANDBOX_FLEET_APPROVAL_SECRET"
	harnessFleetFinalizer         = "runtime.trussium.io/harness-fleet-cleanup"
	defaultHarnessHTTPTimeout     = 5 * time.Second
	harnessFleetRequeueInterval   = 10 * time.Second
	sandboxTLSVolumeName          = "sandbox-tls"
	sandboxTLSMountPath           = "/etc/trussium/mcp-sandbox/tls"
)

const gitCloneScript = `set -eu
clone_target="${GIT_CLONE_TARGET:-/workspace}"
if [ -n "${GIT_TOKEN:-}" ]; then
  askpass="$(mktemp)"
  printf '#!/bin/sh\nprintf "%%s\n" "$GIT_TOKEN"\n' > "$askpass"
  chmod 700 "$askpass"
  export GIT_ASKPASS="$askpass"
  export GIT_TERMINAL_PROMPT=0
  set -- -c credential.username=x-access-token
else
  set --
fi
if [ -n "${GIT_BRANCH:-}" ]; then
  exec git "$@" clone --branch "$GIT_BRANCH" -- "$REPO_URL" "$clone_target"
else
  exec git "$@" clone -- "$REPO_URL" "$clone_target"
fi`

func sandboxGitImage() string {
	if img := os.Getenv("SANDBOX_GIT_IMAGE"); img != "" {
		return img
	}
	return defaultSandboxGitImage
}

func buildSandboxGitCloneInitContainer(sbx *runtimev1alpha1.TrussiumSandbox, reviewEnabled bool) corev1.Container {
	env := []corev1.EnvVar{
		{Name: "REPO_URL", Value: sbx.Spec.RepoURL},
	}
	if sbx.Spec.Branch != "" {
		env = append(env, corev1.EnvVar{Name: "GIT_BRANCH", Value: sbx.Spec.Branch})
	}
	if reviewEnabled {
		env = append(env, corev1.EnvVar{
			Name: "GIT_CLONE_TARGET", Value: sandboxWorkspaceMountPath + "/" + sandboxReviewCheckout,
		})
	}
	if sbx.Spec.GitTokenSecretRef != nil && sbx.Spec.GitTokenSecretRef.Name != "" && sbx.Spec.GitTokenSecretRef.Key != "" {
		env = append(env, corev1.EnvVar{
			Name: "GIT_TOKEN",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: sbx.Spec.GitTokenSecretRef.Name},
					Key:                  sbx.Spec.GitTokenSecretRef.Key,
				},
			},
		})
	}
	container := corev1.Container{
		Name:    "git-clone",
		Image:   sandboxGitImage(),
		Command: []string{"/bin/sh", "-c"},
		Args:    []string{gitCloneScript},
		Env:     env,
		VolumeMounts: []corev1.VolumeMount{
			{Name: sandboxWorkspaceVolumeName, MountPath: sandboxWorkspaceMountPath},
		},
	}
	if reviewEnabled {
		container.WorkingDir = sandboxWorkspaceMountPath
	}
	return container
}

// TrussiumSandboxReconciler reconciles a TrussiumSandbox object.
type TrussiumSandboxReconciler struct {
	client.Client
	Scheme            *runtime.Scheme
	HarnessHTTPClient *http.Client
}

type harnessFleetNodeRegistration struct {
	NodeID              string   `json:"node_id"`
	MCPURL              string   `json:"mcp_url"`
	MCPToken            string   `json:"mcp_token"`
	ApprovalSecret      string   `json:"approval_secret"`
	ConfirmInsecureHTTP bool     `json:"confirm_insecure_http"`
	Tags                []string `json:"tags"`
}

func (r *TrussiumSandboxReconciler) harnessHTTPClient() *http.Client {
	if r.HarnessHTTPClient != nil {
		return r.HarnessHTTPClient
	}
	return &http.Client{Timeout: defaultHarnessHTTPTimeout}
}

func harnessNodesBaseURL(sbx *runtimev1alpha1.TrussiumSandbox) string {
	return fmt.Sprintf("http://%s-harness.%s.svc.cluster.local:%d/api/nodes", sbx.Spec.HarnessRef.Name, sbx.Namespace, harnessHTTPPort)
}

func sandboxEndpointURL(sbx *runtimev1alpha1.TrussiumSandbox) string {
	scheme := "http"
	if sbx.Spec.TLS != nil {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s.%s.svc.cluster.local:8080/v1/mcp", scheme, sbx.Name, sbx.Namespace)
}

func (r *TrussiumSandboxReconciler) readSecretKey(ctx context.Context, namespace string, ref *runtimev1alpha1.SecretKeyReference) (string, error) {
	if ref == nil || ref.Name == "" || ref.Key == "" {
		return "", nil
	}
	var secret corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, &secret); err != nil {
		return "", err
	}
	val, ok := secret.Data[ref.Key]
	if !ok {
		return "", fmt.Errorf("key %q not found in secret %s/%s", ref.Key, namespace, ref.Name)
	}
	return string(val), nil
}

func (r *TrussiumSandboxReconciler) registerHarnessNode(ctx context.Context, sbx *runtimev1alpha1.TrussiumSandbox) (bool, error) {
	if sbx.Spec.TokenSecretRef == nil || sbx.Spec.TokenSecretRef.Name == "" || sbx.Spec.TokenSecretRef.Key == "" {
		return false, nil
	}
	token, err := r.readSecretKey(ctx, sbx.Namespace, sbx.Spec.TokenSecretRef)
	if err != nil {
		return false, err
	}
	approvalSecret, err := r.readSecretKey(ctx, sbx.Namespace, sbx.Spec.ApprovalSecretRef)
	if err != nil {
		return false, err
	}

	payload := harnessFleetNodeRegistration{
		NodeID:              sbx.Name,
		MCPURL:              sandboxEndpointURL(sbx),
		MCPToken:            token,
		ApprovalSecret:      approvalSecret,
		ConfirmInsecureHTTP: sbx.Spec.AllowInsecureHTTP && sbx.Spec.TLS == nil,
		Tags:                []string{"kubernetes", "sandbox"},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, harnessNodesBaseURL(sbx), bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.harnessHTTPClient().Do(req)
	if err != nil {
		logf.FromContext(ctx).Info("Harness not reachable for sandbox registration; will requeue",
			"sandbox", sbx.Name, "harness", sbx.Spec.HarnessRef.Name, "error", err.Error())
		return true, nil
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("harness node registration failed with status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return false, nil
}

func (r *TrussiumSandboxReconciler) deregisterHarnessNode(ctx context.Context, sbx *runtimev1alpha1.TrussiumSandbox) {
	deleteURL := harnessNodesBaseURL(sbx) + "/" + url.PathEscape(sbx.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, deleteURL, nil)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to build harness node deregistration request", "sandbox", sbx.Name)
		return
	}
	resp, err := r.harnessHTTPClient().Do(req)
	if err != nil {
		logf.FromContext(ctx).Info("Harness unreachable during sandbox deregistration; continuing deletion",
			"sandbox", sbx.Name, "harness", sbx.Spec.HarnessRef.Name, "error", err.Error())
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		logf.FromContext(ctx).Info("Harness node deregistration returned unexpected status; continuing deletion",
			"sandbox", sbx.Name, "status", resp.StatusCode, "body", strings.TrimSpace(string(respBody)))
	}
}

// +kubebuilder:rbac:groups=runtime.trussium.io,resources=trussiumsandboxes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=runtime.trussium.io,resources=trussiumsandboxes/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=runtime.trussium.io,resources=trussiumsandboxes/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete

func (r *TrussiumSandboxReconciler) reconcileDeletion(ctx context.Context, sbx *runtimev1alpha1.TrussiumSandbox, hasHarnessRef bool) (ctrl.Result, error) {
	if controllerutil.ContainsFinalizer(sbx, harnessFleetFinalizer) {
		if hasHarnessRef {
			r.deregisterHarnessNode(ctx, sbx)
		}
		controllerutil.RemoveFinalizer(sbx, harnessFleetFinalizer)
		if err := r.Update(ctx, sbx); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, nil
}

func (r *TrussiumSandboxReconciler) ensureHarnessFleetFinalizer(ctx context.Context, sbx *runtimev1alpha1.TrussiumSandbox) error {
	if !controllerutil.ContainsFinalizer(sbx, harnessFleetFinalizer) {
		controllerutil.AddFinalizer(sbx, harnessFleetFinalizer)
		return r.Update(ctx, sbx)
	}
	return nil
}

// Reconcile ensures the isolated Pod, Service, and optional NetworkPolicy exist for a TrussiumSandbox.
func (r *TrussiumSandboxReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var sbx runtimev1alpha1.TrussiumSandbox
	if err := r.Get(ctx, req.NamespacedName, &sbx); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	hasHarnessRef := sbx.Spec.HarnessRef != nil && sbx.Spec.HarnessRef.Name != ""

	if !sbx.DeletionTimestamp.IsZero() {
		return r.reconcileDeletion(ctx, &sbx, hasHarnessRef)
	}

	if hasHarnessRef {
		if err := r.ensureHarnessFleetFinalizer(ctx, &sbx); err != nil {
			return ctrl.Result{}, err
		}
	}

	if sbx.Spec.IdleTimeoutSeconds > 0 {
		idleCutoff := sbx.CreationTimestamp.Add(time.Duration(sbx.Spec.IdleTimeoutSeconds) * time.Second)
		if time.Now().After(idleCutoff) {
			sbx.Status.Phase = "Terminated"
			_ = r.Status().Update(ctx, &sbx)
			_ = r.Delete(ctx, &sbx)
			return ctrl.Result{}, nil
		}
	}

	labels := map[string]string{
		"app.kubernetes.io/name":     "trussium-sandbox",
		"app.kubernetes.io/instance": sbx.Name,
		"trussium.io/project-id":     sbx.Spec.ProjectID,
	}

	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: sbx.Name, Namespace: sbx.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, pod, func() error {
		pod.Labels = labels
		if len(pod.Spec.Containers) == 0 {
			var volumeMounts []corev1.VolumeMount
			sandboxEnv := []corev1.EnvVar{
				{Name: "SANDBOX_NODE_ID", Value: sbx.Name},
				{Name: "SANDBOX_PROJECT_ID", Value: sbx.Spec.ProjectID},
			}
			if sbx.Spec.RepoURL != "" {
				reviewEnabled := sbx.Annotations[sandboxReviewAnnotation] == "true"
				pod.Spec.Volumes = []corev1.Volume{{
					Name:         sandboxWorkspaceVolumeName,
					VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
				}}
				pod.Spec.InitContainers = []corev1.Container{buildSandboxGitCloneInitContainer(&sbx, reviewEnabled)}
				volumeMounts = []corev1.VolumeMount{{
					Name:      sandboxWorkspaceVolumeName,
					MountPath: sandboxWorkspaceMountPath,
				}}
				if reviewEnabled {
					// Kubelet makes the emptyDir root writable by this group. Clone into
					// a child directory so the checkout itself is owned by the sandbox UID.
					pod.Spec.SecurityContext = &corev1.PodSecurityContext{
						RunAsNonRoot: ptr.To(true),
						RunAsUser:    ptr.To(runtimeUserID),
						RunAsGroup:   ptr.To(runtimeGroupID),
						FSGroup:      ptr.To(runtimeGroupID),
					}
					volumeMounts[0].SubPath = sandboxReviewCheckout
					sandboxEnv = append(sandboxEnv,
						corev1.EnvVar{Name: "WORKSPACE_ROOT", Value: sandboxWorkspaceMountPath},
						corev1.EnvVar{
							Name: "SANDBOX_REVIEW_TOKEN",
							ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: sbx.Name + "-review-token"},
								Key:                  "token",
							}},
						},
					)
				}
			}
			if sbx.Spec.TokenSecretRef != nil && sbx.Spec.TokenSecretRef.Name != "" && sbx.Spec.TokenSecretRef.Key != "" {
				sandboxEnv = append(sandboxEnv, corev1.EnvVar{
					Name: "MCP_SANDBOX_TOKEN",
					ValueFrom: &corev1.EnvVarSource{
						SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: sbx.Spec.TokenSecretRef.Name},
							Key:                  sbx.Spec.TokenSecretRef.Key,
						},
					},
				})
			}
			if sbx.Spec.ApprovalSecretRef != nil && sbx.Spec.ApprovalSecretRef.Name != "" && sbx.Spec.ApprovalSecretRef.Key != "" {
				sandboxEnv = append(sandboxEnv, corev1.EnvVar{
					Name: envSandboxFleetApprovalSecret,
					ValueFrom: &corev1.EnvVarSource{
						SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: sbx.Spec.ApprovalSecretRef.Name},
							Key:                  sbx.Spec.ApprovalSecretRef.Key,
						},
					},
				})
			}
			if sbx.Spec.TLS != nil {
				sandboxEnv = append(sandboxEnv,
					corev1.EnvVar{Name: "SANDBOX_TLS_CERTFILE", Value: sandboxTLSMountPath + "/" + tlsCertSecretKey},
					corev1.EnvVar{Name: "SANDBOX_TLS_KEYFILE", Value: sandboxTLSMountPath + "/" + tlsKeySecretKey},
				)
				pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
					Name: sandboxTLSVolumeName,
					VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
						SecretName: sbx.Spec.TLS.ServerSecretRef.Name,
						Items: []corev1.KeyToPath{
							{Key: tlsCertSecretKey, Path: tlsCertSecretKey},
							{Key: tlsKeySecretKey, Path: tlsKeySecretKey},
						},
					}},
				})
				volumeMounts = append(volumeMounts, corev1.VolumeMount{
					Name: sandboxTLSVolumeName, MountPath: sandboxTLSMountPath, ReadOnly: true,
				})
			}
			probeScheme := corev1.URISchemeHTTP
			if sbx.Spec.TLS != nil {
				probeScheme = corev1.URISchemeHTTPS
			}
			pod.Spec.Containers = []corev1.Container{{
				Name:         "sandbox",
				Image:        mcpSandboxDefaultRepo + ":" + mcpSandboxDefaultTag,
				Ports:        []corev1.ContainerPort{{ContainerPort: 8080}},
				Env:          sandboxEnv,
				VolumeMounts: volumeMounts,
				ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
					Path: "/health/live", Port: intstr.FromInt(8080), Scheme: probeScheme,
				}}},
			}}
		}
		return controllerutil.SetControllerReference(&sbx, pod, r.Scheme)
	}); err != nil {
		return ctrl.Result{}, err
	}

	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: sbx.Name, Namespace: sbx.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labels
		svc.Spec.Selector = labels
		svc.Spec.Ports = []corev1.ServicePort{{
			Port:       8080,
			TargetPort: intstr.FromInt(8080),
		}}
		return controllerutil.SetControllerReference(&sbx, svc, r.Scheme)
	}); err != nil {
		return ctrl.Result{}, err
	}

	if sbx.Spec.EnforceNetworkPolicy {
		np := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: sbx.Name, Namespace: sbx.Namespace}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, np, func() error {
			np.Labels = labels
			np.Spec.PodSelector = metav1.LabelSelector{MatchLabels: labels}
			np.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
			tcp := corev1.ProtocolTCP
			ingressRule := networkingv1.NetworkPolicyIngressRule{
				Ports: []networkingv1.NetworkPolicyPort{{
					Protocol: &tcp,
					Port:     &intstr.IntOrString{Type: intstr.Int, IntVal: 8080},
				}},
			}
			if sbx.Spec.HarnessRef != nil && sbx.Spec.HarnessRef.Name != "" {
				ingressRule.From = []networkingv1.NetworkPolicyPeer{{
					PodSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"app.kubernetes.io/name":     harnessAppName,
							"app.kubernetes.io/instance": sbx.Spec.HarnessRef.Name,
						},
					},
				}}
			}
			np.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{ingressRule}
			return controllerutil.SetControllerReference(&sbx, np, r.Scheme)
		}); err != nil {
			return ctrl.Result{}, err
		}
	}

	sbx.Status.Phase = "Ready"
	sbx.Status.EndpointURL = sandboxEndpointURL(&sbx)
	if err := r.Status().Update(ctx, &sbx); err != nil && !errors.IsNotFound(err) {
		return ctrl.Result{}, err
	}

	if hasHarnessRef {
		requeue, err := r.registerHarnessNode(ctx, &sbx)
		if err != nil {
			return ctrl.Result{}, err
		}
		if requeue {
			return ctrl.Result{RequeueAfter: harnessFleetRequeueInterval}, nil
		}
	}

	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *TrussiumSandboxReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&runtimev1alpha1.TrussiumSandbox{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.Service{}).
		Complete(r)
}
