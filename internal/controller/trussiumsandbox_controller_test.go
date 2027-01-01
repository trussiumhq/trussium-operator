package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const testSandboxServerTLSSecretName = "sandbox-server-cert"

const (
	testSandboxName               = "sbx-test"
	testSandboxRepoURL            = "https://github.com/trussiumhq/trussium.git"
	testSandboxRepoName           = "sbx-repo"
	testSandboxDefaultBranchName  = "sbx-default-branch"
	testSandboxFleetName          = "sbx-fleet"
	testSandboxAutoRegName        = "sbx-autoreg"
	testSandboxHarnessName        = "my-harness"
	testSandboxTokenSecretName    = "sandbox-token"
	testSandboxApprovalSecretName = "sandbox-approval"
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
			RepoURL:   testSandboxRepoURL,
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
		tokenEnv.ValueFrom.SecretKeyRef.Name != "git-creds" || tokenEnv.ValueFrom.SecretKeyRef.Key != mcpSandboxDefaultSecretKey {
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
		Spec: runtimev1alpha1.TrussiumSandboxSpec{RepoURL: testSandboxRepoURL},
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
	sandboxContainer := pod.Spec.Containers[0]
	target, ok := envVarByName(clone.Env, "GIT_CLONE_TARGET")
	if !ok || target.Value != "/workspace/checkout" {
		t.Fatalf("expected Git to own the checkout directory, got %+v", target)
	}
	if _, ok := envVarByName(clone.Env, "SANDBOX_REVIEW_TOKEN"); ok {
		t.Fatal("the clone container must not receive the review credential")
	}
	if len(sandboxContainer.VolumeMounts) != 1 || sandboxContainer.VolumeMounts[0].MountPath != "/workspace" ||
		sandboxContainer.VolumeMounts[0].SubPath != "checkout" {
		t.Fatalf("expected the checkout to be mounted at /workspace, got %+v", sandboxContainer.VolumeMounts)
	}
	review, ok := envVarByName(sandboxContainer.Env, "SANDBOX_REVIEW_TOKEN")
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
			RepoURL:   testSandboxRepoURL,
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

func TestTrussiumSandboxReconcilerFleetWiring(t *testing.T) {
	scheme := newSandboxTestScheme()

	sbx := &runtimev1alpha1.TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              testSandboxFleetName,
			Namespace:         testTrussiumNamespace,
			CreationTimestamp: metav1.Now(),
		},
		Spec: runtimev1alpha1.TrussiumSandboxSpec{
			ProjectID:            "proj-fleet",
			EnforceNetworkPolicy: true,
			HarnessRef:           &runtimev1alpha1.NamedReference{Name: testSandboxHarnessName},
			TokenSecretRef: &runtimev1alpha1.SecretKeyReference{
				Name: testSandboxTokenSecretName,
				Key:  mcpSandboxDefaultSecretKey,
			},
			ApprovalSecretRef: &runtimev1alpha1.SecretKeyReference{
				Name: testSandboxApprovalSecretName,
				Key:  testSecretKey,
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(sbx,
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: testSandboxTokenSecretName, Namespace: testTrussiumNamespace},
				Data:       map[string][]byte{mcpSandboxDefaultSecretKey: []byte("tok-fleet")},
			},
			&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: testSandboxApprovalSecretName, Namespace: testTrussiumNamespace},
				Data:       map[string][]byte{testSecretKey: []byte("appr-fleet")},
			},
		).
		WithStatusSubresource(sbx).
		Build()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	rec := &TrussiumSandboxReconciler{
		Client:            cl,
		Scheme:            scheme,
		HarnessHTTPClient: rewriteHostClient(srv.URL),
	}
	if _, err := rec.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: testSandboxFleetName, Namespace: testTrussiumNamespace},
	}); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var pod corev1.Pod
	if err := cl.Get(context.Background(), types.NamespacedName{Name: testSandboxFleetName, Namespace: testTrussiumNamespace}, &pod); err != nil {
		t.Fatalf("expected pod: %v", err)
	}
	if len(pod.Spec.Containers) != 1 {
		t.Fatalf("expected 1 container, got %d", len(pod.Spec.Containers))
	}
	sandboxEnv := pod.Spec.Containers[0].Env

	tokenEnv, ok := envVarByName(sandboxEnv, "MCP_SANDBOX_TOKEN")
	if !ok || tokenEnv.ValueFrom == nil || tokenEnv.ValueFrom.SecretKeyRef == nil ||
		tokenEnv.ValueFrom.SecretKeyRef.Name != testSandboxTokenSecretName || tokenEnv.ValueFrom.SecretKeyRef.Key != mcpSandboxDefaultSecretKey {
		t.Fatalf("expected MCP_SANDBOX_TOKEN from SecretKeyRef sandbox-token/token, got %+v (present=%v)", tokenEnv, ok)
	}

	approvalEnv, ok := envVarByName(sandboxEnv, envSandboxFleetApprovalSecret)
	if !ok || approvalEnv.ValueFrom == nil || approvalEnv.ValueFrom.SecretKeyRef == nil ||
		approvalEnv.ValueFrom.SecretKeyRef.Name != testSandboxApprovalSecretName || approvalEnv.ValueFrom.SecretKeyRef.Key != testSecretKey {
		t.Fatalf("expected SANDBOX_FLEET_APPROVAL_SECRET from SecretKeyRef sandbox-approval/secret, got %+v (present=%v)", approvalEnv, ok)
	}

	var np networkingv1.NetworkPolicy
	if err := cl.Get(context.Background(), types.NamespacedName{Name: testSandboxFleetName, Namespace: testTrussiumNamespace}, &np); err != nil {
		t.Fatalf("expected networkpolicy: %v", err)
	}
	if len(np.Spec.Ingress) != 1 {
		t.Fatalf("expected 1 ingress rule, got %d", len(np.Spec.Ingress))
	}
	rule := np.Spec.Ingress[0]
	if len(rule.Ports) != 1 || rule.Ports[0].Port == nil || rule.Ports[0].Port.IntVal != 8080 {
		t.Fatalf("expected ingress port 8080, got %+v", rule.Ports)
	}
	if len(rule.From) != 1 || rule.From[0].PodSelector == nil {
		t.Fatalf("expected 1 podSelector peer, got %+v", rule.From)
	}
	gotLabels := rule.From[0].PodSelector.MatchLabels
	if gotLabels["app.kubernetes.io/name"] != harnessAppName ||
		gotLabels["app.kubernetes.io/instance"] != testSandboxHarnessName {
		t.Fatalf("unexpected harness ingress peer labels: %+v", gotLabels)
	}
}

type hostRewriteRoundTripper struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt hostRewriteRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

func rewriteHostClient(serverURL string) *http.Client {
	u, err := url.Parse(serverURL)
	if err != nil {
		panic(err)
	}
	return &http.Client{
		Transport: hostRewriteRoundTripper{target: u, base: http.DefaultTransport},
	}
}

func TestTrussiumSandboxReconcilerHarnessAutoRegisterAndDeregister(t *testing.T) {
	scheme := newSandboxTestScheme()

	var (
		gotPostHost   string
		gotPostPath   string
		gotPostBody   harnessFleetNodeRegistration
		gotDeleteHost string
		gotDeletePath string
		deleteStatus  = http.StatusOK
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			gotPostHost = r.Host
			gotPostPath = r.URL.Path
			if err := json.NewDecoder(r.Body).Decode(&gotPostBody); err != nil {
				t.Errorf("failed to decode POST body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			gotDeleteHost = r.Host
			gotDeletePath = r.URL.Path
			w.WriteHeader(deleteStatus)
		default:
			t.Errorf("unexpected method: %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	tokenSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: testSandboxTokenSecretName, Namespace: testTrussiumNamespace},
		Data:       map[string][]byte{mcpSandboxDefaultSecretKey: []byte("tok-123")},
	}
	approvalSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: testSandboxApprovalSecretName, Namespace: testTrussiumNamespace},
		Data:       map[string][]byte{testSecretKey: []byte("appr-456")},
	}
	sbx := &runtimev1alpha1.TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              testSandboxAutoRegName,
			Namespace:         testTrussiumNamespace,
			CreationTimestamp: metav1.Now(),
		},
		Spec: runtimev1alpha1.TrussiumSandboxSpec{
			ProjectID:  "proj-autoreg",
			HarnessRef: &runtimev1alpha1.NamedReference{Name: testSandboxHarnessName},
			TLS: &runtimev1alpha1.TrussiumSandboxTLSSpec{
				ServerSecretRef: runtimev1alpha1.NamedReference{Name: testSandboxServerTLSSecretName},
			},
			AllowInsecureHTTP: true, // TLS takes precedence; no insecure acknowledgement is sent.
			TokenSecretRef: &runtimev1alpha1.SecretKeyReference{
				Name: testSandboxTokenSecretName,
				Key:  mcpSandboxDefaultSecretKey,
			},
			ApprovalSecretRef: &runtimev1alpha1.SecretKeyReference{
				Name: testSandboxApprovalSecretName,
				Key:  testSecretKey,
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(sbx, tokenSecret, approvalSecret).
		WithStatusSubresource(sbx).
		Build()

	rec := &TrussiumSandboxReconciler{
		Client:            cl,
		Scheme:            scheme,
		HarnessHTTPClient: rewriteHostClient(srv.URL),
	}

	nn := types.NamespacedName{Name: testSandboxAutoRegName, Namespace: testTrussiumNamespace}
	res, err := rec.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn})
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no requeue on successful registration, got %v", res.RequeueAfter)
	}

	expectedHost := "my-harness-harness." + testTrussiumNamespace + ".svc.cluster.local:8787"
	if gotPostHost != expectedHost || gotPostPath != "/api/nodes" {
		t.Fatalf("unexpected POST target: host=%q path=%q", gotPostHost, gotPostPath)
	}
	expectedMCPURL := "https://sbx-autoreg." + testTrussiumNamespace + ".svc.cluster.local:8080/v1/mcp"
	if gotPostBody.NodeID != testSandboxAutoRegName ||
		gotPostBody.MCPURL != expectedMCPURL ||
		gotPostBody.MCPToken != "tok-123" ||
		gotPostBody.ApprovalSecret != "appr-456" ||
		gotPostBody.ConfirmInsecureHTTP ||
		len(gotPostBody.Tags) != 2 || gotPostBody.Tags[0] != "kubernetes" || gotPostBody.Tags[1] != "sandbox" {
		t.Fatalf("unexpected registration payload: %+v", gotPostBody)
	}
	updated := assertSandboxTLSAndFleetFinalizer(t, cl, nn)

	// Delete CR and verify DELETE /api/nodes/<name> is called and finalizer removed.
	if err := cl.Delete(context.Background(), &updated); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if _, err := rec.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile on delete failed: %v", err)
	}
	if gotDeleteHost != expectedHost || gotDeletePath != "/api/nodes/sbx-autoreg" {
		t.Fatalf("unexpected DELETE target: host=%q path=%q", gotDeleteHost, gotDeletePath)
	}
	err = cl.Get(context.Background(), nn, &updated)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected sandbox CR to be deleted after finalizer removal, got err=%v", err)
	}

	// Verify 404 on DELETE is non-fatal.
	deleteStatus = http.StatusNotFound
	gotDeletePath = ""
	sbx404 := sbx.DeepCopy()
	sbx404.Name = "sbx-404"
	sbx404.ResourceVersion = ""
	sbx404.Finalizers = []string{harnessFleetFinalizer}
	nn404 := types.NamespacedName{Name: "sbx-404", Namespace: testTrussiumNamespace}
	if err := cl.Create(context.Background(), sbx404); err != nil {
		t.Fatalf("create sbx404 failed: %v", err)
	}
	if err := cl.Delete(context.Background(), sbx404); err != nil {
		t.Fatalf("delete sbx404 failed: %v", err)
	}
	if _, err := rec.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn404}); err != nil {
		t.Fatalf("reconcile on delete with 404 should succeed, got: %v", err)
	}
	if gotDeletePath != "/api/nodes/sbx-404" {
		t.Fatalf("expected DELETE /api/nodes/sbx-404, got %q", gotDeletePath)
	}
	err = cl.Get(context.Background(), nn404, &updated)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected sbx-404 to be deleted after 404 deregister, got err=%v", err)
	}
}

func assertSandboxTLSAndFleetFinalizer(t *testing.T, cl client.Client, nn types.NamespacedName) runtimev1alpha1.TrussiumSandbox {
	t.Helper()
	var sandboxPod corev1.Pod
	if err := cl.Get(context.Background(), nn, &sandboxPod); err != nil {
		t.Fatalf("expected sandbox pod: %v", err)
	}
	container := sandboxPod.Spec.Containers[0]
	if !hasVolumeMount(container.VolumeMounts, sandboxTLSVolumeName, sandboxTLSMountPath) {
		t.Fatalf("expected TLS Secret mount %s at %s, got %+v", sandboxTLSVolumeName, sandboxTLSMountPath, container.VolumeMounts)
	}
	if cert, ok := envVarByName(container.Env, "SANDBOX_TLS_CERTFILE"); !ok || cert.Value != sandboxTLSMountPath+"/"+tlsCertSecretKey {
		t.Fatalf("unexpected SANDBOX_TLS_CERTFILE env: %+v", cert)
	}
	if key, ok := envVarByName(container.Env, "SANDBOX_TLS_KEYFILE"); !ok || key.Value != sandboxTLSMountPath+"/"+tlsKeySecretKey {
		t.Fatalf("unexpected SANDBOX_TLS_KEYFILE env: %+v", key)
	}

	var updated runtimev1alpha1.TrussiumSandbox
	if err := cl.Get(context.Background(), nn, &updated); err != nil {
		t.Fatalf("expected sandbox CR: %v", err)
	}
	if !controllerutil.ContainsFinalizer(&updated, harnessFleetFinalizer) {
		t.Fatalf("expected finalizer %q to be added, got %v", harnessFleetFinalizer, updated.Finalizers)
	}
	return updated
}

func TestTrussiumSandboxReconcilerSkipsRegistrationWithoutTokenSecretRef(t *testing.T) {
	scheme := newSandboxTestScheme()

	var called bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sbx := &runtimev1alpha1.TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "sbx-notoken",
			Namespace:         testTrussiumNamespace,
			CreationTimestamp: metav1.Now(),
		},
		Spec: runtimev1alpha1.TrussiumSandboxSpec{
			ProjectID:  "proj-notoken",
			HarnessRef: &runtimev1alpha1.NamedReference{Name: testSandboxHarnessName},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(sbx).
		WithStatusSubresource(sbx).
		Build()

	rec := &TrussiumSandboxReconciler{
		Client:            cl,
		Scheme:            scheme,
		HarnessHTTPClient: rewriteHostClient(srv.URL),
	}
	res, err := rec.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "sbx-notoken", Namespace: testTrussiumNamespace},
	})
	if err != nil {
		t.Fatalf("expected clean skip without tokenSecretRef, got err: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no requeue, got %v", res.RequeueAfter)
	}
	if called {
		t.Fatalf("expected no HTTP call when tokenSecretRef is unset")
	}
}
