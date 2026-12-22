package controller

import (
	"context"
	"fmt"
	"os"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const (
	defaultSandboxGitImage        = "alpine/git:latest"
	sandboxWorkspaceVolumeName    = "workspace"
	sandboxWorkspaceMountPath     = "/workspace"
	envSandboxFleetApprovalSecret = "SANDBOX_FLEET_APPROVAL_SECRET"
)

const gitCloneScript = `set -eu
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
  exec git "$@" clone --branch "$GIT_BRANCH" -- "$REPO_URL" /workspace
else
  exec git "$@" clone -- "$REPO_URL" /workspace
fi`

func sandboxGitImage() string {
	if img := os.Getenv("SANDBOX_GIT_IMAGE"); img != "" {
		return img
	}
	return defaultSandboxGitImage
}

func buildSandboxGitCloneInitContainer(sbx *runtimev1alpha1.TrussiumSandbox) corev1.Container {
	env := []corev1.EnvVar{
		{Name: "REPO_URL", Value: sbx.Spec.RepoURL},
	}
	if sbx.Spec.Branch != "" {
		env = append(env, corev1.EnvVar{Name: "GIT_BRANCH", Value: sbx.Spec.Branch})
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
	return corev1.Container{
		Name:    "git-clone",
		Image:   sandboxGitImage(),
		Command: []string{"/bin/sh", "-c"},
		Args:    []string{gitCloneScript},
		Env:     env,
		VolumeMounts: []corev1.VolumeMount{
			{Name: sandboxWorkspaceVolumeName, MountPath: sandboxWorkspaceMountPath},
		},
	}
}

// TrussiumSandboxReconciler reconciles a TrussiumSandbox object.
type TrussiumSandboxReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=runtime.trussium.io,resources=trussiumsandboxes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=runtime.trussium.io,resources=trussiumsandboxes/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=runtime.trussium.io,resources=trussiumsandboxes/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete

// Reconcile ensures the isolated Pod, Service, and optional NetworkPolicy exist for a TrussiumSandbox.
func (r *TrussiumSandboxReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var sbx runtimev1alpha1.TrussiumSandbox
	if err := r.Get(ctx, req.NamespacedName, &sbx); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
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
			if sbx.Spec.RepoURL != "" {
				pod.Spec.Volumes = []corev1.Volume{{
					Name:         sandboxWorkspaceVolumeName,
					VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
				}}
				pod.Spec.InitContainers = []corev1.Container{buildSandboxGitCloneInitContainer(&sbx)}
				volumeMounts = []corev1.VolumeMount{{
					Name:      sandboxWorkspaceVolumeName,
					MountPath: sandboxWorkspaceMountPath,
				}}
			}
			sandboxEnv := []corev1.EnvVar{
				{Name: "SANDBOX_NODE_ID", Value: sbx.Name},
				{Name: "SANDBOX_PROJECT_ID", Value: sbx.Spec.ProjectID},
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
			pod.Spec.Containers = []corev1.Container{{
				Name:         "sandbox",
				Image:        "ghcr.io/trussiumhq/trussium-mcp-sandbox:latest",
				Ports:        []corev1.ContainerPort{{ContainerPort: 8080}},
				Env:          sandboxEnv,
				VolumeMounts: volumeMounts,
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
	sbx.Status.EndpointURL = fmt.Sprintf("http://%s.%s.svc.cluster.local:8080/v1/mcp", sbx.Name, sbx.Namespace)
	if err := r.Status().Update(ctx, &sbx); err != nil && !errors.IsNotFound(err) {
		return ctrl.Result{}, err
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
