package controller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const (
	testSandboxName              = "sbx-test"
	testSandboxRepoName          = "sbx-repo"
	testSandboxDefaultBranchName = "sbx-default-branch"
)

func newSandboxTestScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = runtimev1alpha1.AddToScheme(scheme)
	return scheme
}

func envVarByName(envs []corev1.EnvVar, name string) (corev1.EnvVar, bool) {
	for _, e := range envs {
		if e.Name == name {
			return e, true
		}
	}
	return corev1.EnvVar{}, false
}

func hasVolumeMount(mounts []corev1.VolumeMount, name, path string) bool {
	for _, m := range mounts {
		if m.Name == name && m.MountPath == path {
			return true
		}
	}
	return false
}

func TestTrussiumSandboxReconcilerCreatesPodServiceAndNetworkPolicy(t *testing.T) {
	scheme := newSandboxTestScheme()

	sbx := &runtimev1alpha1.TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              testSandboxName,
			Namespace:         testTrussiumNamespace,
			CreationTimestamp: metav1.Now(),
		},
		Spec: runtimev1alpha1.TrussiumSandboxSpec{
			ProjectID:            "proj-1",
			EnforceNetworkPolicy: true,
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(sbx).
		WithStatusSubresource(sbx).
		Build()

	rec := &TrussiumSandboxReconciler{Client: cl, Scheme: scheme}
	_, err := rec.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: testSandboxName, Namespace: testTrussiumNamespace},
	})
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var pod corev1.Pod
	if err := cl.Get(context.Background(), types.NamespacedName{Name: testSandboxName, Namespace: testTrussiumNamespace}, &pod); err != nil {
		t.Fatalf("expected pod: %v", err)
	}
	if len(pod.Spec.InitContainers) != 0 {
		t.Fatalf("expected no init containers when RepoURL is empty, got %d", len(pod.Spec.InitContainers))
	}
	var svc corev1.Service
	if err := cl.Get(context.Background(), types.NamespacedName{Name: testSandboxName, Namespace: testTrussiumNamespace}, &svc); err != nil {
		t.Fatalf("expected service: %v", err)
	}
	var np networkingv1.NetworkPolicy
	if err := cl.Get(context.Background(), types.NamespacedName{Name: testSandboxName, Namespace: testTrussiumNamespace}, &np); err != nil {
		t.Fatalf("expected networkpolicy: %v", err)
	}
}

func TestTrussiumSandboxReconcilerGitCloneInitContainer(t *testing.T) {
	scheme := newSandboxTestScheme()

	sbx := &runtimev1alpha1.TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              testSandboxRepoName,
			Namespace:         testTrussiumNamespace,
			CreationTimestamp: metav1.Now(),
		},
		Spec: runtimev1alpha1.TrussiumSandboxSpec{
			ProjectID: "proj-repo",
			RepoURL:   "https://github.com/trussiumhq/trussium.git",
			Branch:    "feature/test",
			GitTokenSecretRef: &runtimev1alpha1.SecretKeyReference{
				Name: "git-creds",
				Key:  mcpSandboxDefaultSecretKey,
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(sbx).
		WithStatusSubresource(sbx).
		Build()

	rec := &TrussiumSandboxReconciler{Client: cl, Scheme: scheme}
	if _, err := rec.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: testSandboxRepoName, Namespace: testTrussiumNamespace},
	}); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var pod corev1.Pod
	if err := cl.Get(context.Background(), types.NamespacedName{Name: testSandboxRepoName, Namespace: testTrussiumNamespace}, &pod); err != nil {
		t.Fatalf("expected pod: %v", err)
	}

	var hasWorkspaceEmptyDir bool
	for _, v := range pod.Spec.Volumes {
		if v.Name == "workspace" && v.EmptyDir != nil {
			hasWorkspaceEmptyDir = true
			break
		}
	}
	if !hasWorkspaceEmptyDir {
		t.Fatalf("expected emptyDir volume 'workspace', got %+v", pod.Spec.Volumes)
	}

	if len(pod.Spec.Containers) != 1 || !hasVolumeMount(pod.Spec.Containers[0].VolumeMounts, "workspace", "/workspace") {
		t.Fatalf("expected main sandbox container to mount 'workspace' at '/workspace', got %+v", pod.Spec.Containers)
	}

	if len(pod.Spec.InitContainers) != 1 {
		t.Fatalf("expected 1 init container, got %d", len(pod.Spec.InitContainers))
	}
	initC := pod.Spec.InitContainers[0]
	if initC.Name != "git-clone" {
		t.Fatalf("expected init container name 'git-clone', got %q", initC.Name)
	}
	if initC.Image != defaultSandboxGitImage {
		t.Fatalf("expected default git image %q, got %q", defaultSandboxGitImage, initC.Image)
	}
	if !hasVolumeMount(initC.VolumeMounts, "workspace", "/workspace") {
		t.Fatalf("expected init container to mount 'workspace' at '/workspace', got %+v", initC.VolumeMounts)
	}

	repoEnv, ok := envVarByName(initC.Env, "REPO_URL")
	if !ok || repoEnv.Value != sbx.Spec.RepoURL {
		t.Fatalf("expected REPO_URL=%q, got %+v (present=%v)", sbx.Spec.RepoURL, repoEnv, ok)
	}
	branchEnv, ok := envVarByName(initC.Env, "GIT_BRANCH")
	if !ok || branchEnv.Value != sbx.Spec.Branch {
		t.Fatalf("expected GIT_BRANCH=%q, got %+v (present=%v)", sbx.Spec.Branch, branchEnv, ok)
	}
	tokenEnv, ok := envVarByName(initC.Env, "GIT_TOKEN")
	if !ok || tokenEnv.ValueFrom == nil || tokenEnv.ValueFrom.SecretKeyRef == nil ||
		tokenEnv.ValueFrom.SecretKeyRef.Name != "git-creds" || tokenEnv.ValueFrom.SecretKeyRef.Key != "token" {
		t.Fatalf("expected GIT_TOKEN from SecretKeyRef git-creds/token, got %+v (present=%v)", tokenEnv, ok)
	}

	if len(initC.Args) == 0 || !strings.Contains(initC.Args[0], `--branch "$GIT_BRANCH"`) || !strings.Contains(initC.Args[0], "/workspace") {
		t.Fatalf("expected git clone script with branch and /workspace target, got %+v", initC.Args)
	}
	if _, ok := envVarByName(pod.Spec.Containers[0].Env, "SANDBOX_REVIEW_TOKEN"); ok {
		t.Fatal("expected review authentication to be absent on an unannotated sandbox")
	}
	if pod.Spec.Containers[0].VolumeMounts[0].SubPath != "" || pod.Spec.SecurityContext != nil {
		t.Fatal("expected an unannotated sandbox to retain the original workspace mount and user settings")
	}
}

func TestTrussiumSandboxHostedReviewMountAndCredentials(t *testing.T) {
	scheme := newSandboxTestScheme()
	sbx := &runtimev1alpha1.TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "sbx-review",
			Namespace:   testTrussiumNamespace,
			Annotations: map[string]string{"runtime.trussium.io/workspace-review": "true"},
		},
		Spec: runtimev1alpha1.TrussiumSandboxSpec{RepoURL: "https://github.com/trussiumhq/trussium.git"},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sbx).WithStatusSubresource(sbx).Build()
	rec := &TrussiumSandboxReconciler{Client: cl, Scheme: scheme}
	key := types.NamespacedName{Name: sbx.Name, Namespace: sbx.Namespace}
	ctx := context.Background()
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	var pod corev1.Pod
	if err := cl.Get(ctx, key, &pod); err != nil {
		t.Fatalf("expected pod: %v", err)
	}
	security := pod.Spec.SecurityContext
	if security == nil || security.RunAsNonRoot == nil || !*security.RunAsNonRoot ||
		security.RunAsUser == nil || *security.RunAsUser != 10001 ||
		security.RunAsGroup == nil || *security.RunAsGroup != 10001 ||
		security.FSGroup == nil || *security.FSGroup != 10001 {
		t.Fatalf("expected both containers to share nonroot UID/GID 10001, got %+v", security)
	}
	if len(pod.Spec.InitContainers) != 1 || len(pod.Spec.Containers) != 1 {
		t.Fatalf("expected a clone and runtime container, got %+v", pod.Spec)
	}
	clone := pod.Spec.InitContainers[0]
	runtime := pod.Spec.Containers[0]
	target, ok := envVarByName(clone.Env, "GIT_CLONE_TARGET")
	if !ok || target.Value != "/workspace/checkout" {
		t.Fatalf("expected Git to own the checkout directory, got %+v", target)
	}
	if _, ok := envVarByName(clone.Env, "SANDBOX_REVIEW_TOKEN"); ok {
		t.Fatal("the clone container must not receive the review credential")
	}
	if len(runtime.VolumeMounts) != 1 || runtime.VolumeMounts[0].MountPath != "/workspace" ||
		runtime.VolumeMounts[0].SubPath != "checkout" {
		t.Fatalf("expected the checkout to be mounted at /workspace, got %+v", runtime.VolumeMounts)
	}
	review, ok := envVarByName(runtime.Env, "SANDBOX_REVIEW_TOKEN")
	if !ok || review.Value != "" || review.ValueFrom == nil || review.ValueFrom.SecretKeyRef == nil {
		t.Fatalf("expected SANDBOX_REVIEW_TOKEN to use a Secret reference, got %+v", review.ValueFrom)
	}
	ref := review.ValueFrom.SecretKeyRef
	if ref.Name != "sbx-review-review-token" || ref.Key != "token" || (ref.Optional != nil && *ref.Optional) {
		t.Fatalf("expected a required per-sandbox review token reference, got %+v", ref)
	}
}

func TestTrussiumSandboxReconcilerGitCloneWithoutBranchAndCustomImage(t *testing.T) {
	t.Setenv("SANDBOX_GIT_IMAGE", "ghcr.io/trussiumhq/git:v1")
	scheme := newSandboxTestScheme()

	sbx := &runtimev1alpha1.TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              testSandboxDefaultBranchName,
			Namespace:         testTrussiumNamespace,
			CreationTimestamp: metav1.Now(),
		},
		Spec: runtimev1alpha1.TrussiumSandboxSpec{
			ProjectID: "proj-default",
			RepoURL:   "https://github.com/trussiumhq/trussium.git",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(sbx).
		WithStatusSubresource(sbx).
		Build()

	rec := &TrussiumSandboxReconciler{Client: cl, Scheme: scheme}
	if _, err := rec.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: testSandboxDefaultBranchName, Namespace: testTrussiumNamespace},
	}); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var pod corev1.Pod
	if err := cl.Get(context.Background(), types.NamespacedName{Name: testSandboxDefaultBranchName, Namespace: testTrussiumNamespace}, &pod); err != nil {
		t.Fatalf("expected pod: %v", err)
	}
	if len(pod.Spec.InitContainers) != 1 {
		t.Fatalf("expected 1 init container, got %d", len(pod.Spec.InitContainers))
	}
	initC := pod.Spec.InitContainers[0]
	if initC.Image != "ghcr.io/trussiumhq/git:v1" {
		t.Fatalf("expected custom git image, got %q", initC.Image)
	}
	if _, ok := envVarByName(initC.Env, "GIT_BRANCH"); ok {
		t.Fatalf("expected GIT_BRANCH to be omitted when Branch is empty")
	}
	if _, ok := envVarByName(initC.Env, "GIT_TOKEN"); ok {
		t.Fatalf("expected GIT_TOKEN to be omitted when GitTokenSecretRef is nil")
	}
}
