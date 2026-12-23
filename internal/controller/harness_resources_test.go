/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const (
	testHarnessName         = "demo-harness"
	testCustomSandboxSecret = "custom-sandbox-secret"
)

func findEnvVar(env []corev1.EnvVar, name string) (corev1.EnvVar, bool) {
	for _, e := range env {
		if e.Name == name {
			return e, true
		}
	}
	return corev1.EnvVar{}, false
}

func newTestHarnessRuntime() *runtimev1alpha1.TrussiumRuntime {
	return &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testTrussiumNamespace},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{
			Harness: &runtimev1alpha1.HarnessSpec{
				Enabled:     true,
				Port:        ptr.To(int32(8888)),
				CodingModel: "qwen2.5-coder:32b",
				VisionModel: "llama3.2-vision:11b",
			},
			MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{
				Enabled: true,
				Port:    ptr.To(int32(8088)),
				SecretRef: &runtimev1alpha1.SecretKeyReference{
					Name: testCustomSandboxSecret,
					Key:  "api-token",
				},
			},
		},
	}
}

func TestBuildHarnessDeploymentSecurityAndProbes(t *testing.T) {
	dep := buildHarnessDeployment(newTestHarnessRuntime())
	if dep.Name != testHarnessName {
		t.Fatalf("expected %s deployment, got %q", testHarnessName, dep.Name)
	}

	podSpec := dep.Spec.Template.Spec
	if podSpec.SecurityContext == nil || podSpec.SecurityContext.RunAsNonRoot == nil || !*podSpec.SecurityContext.RunAsNonRoot {
		t.Fatal("expected pod SecurityContext.RunAsNonRoot=true")
	}

	c := podSpec.Containers[0]
	if c.Image != harnessDefaultRepo+":"+harnessDefaultTag {
		t.Fatalf("expected default harness image %s:%s, got %q", harnessDefaultRepo, harnessDefaultTag, c.Image)
	}
	sc := c.SecurityContext
	if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
		sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
		t.Fatalf("expected allowPrivilegeEscalation=false and readOnlyRootFilesystem=true, got %+v", sc)
	}
	if sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != capabilityAll {
		t.Fatalf("expected capabilities.drop=[ALL], got %+v", sc.Capabilities)
	}

	for _, probe := range []*corev1.Probe{c.LivenessProbe, c.ReadinessProbe} {
		if probe == nil || probe.HTTPGet == nil || probe.HTTPGet.Path != healthLivePath || probe.HTTPGet.Port.IntVal != harnessHTTPPort {
			t.Fatalf("unexpected probe: %+v", probe)
		}
	}

	mountPaths := make(map[string]bool)
	for _, m := range c.VolumeMounts {
		mountPaths[m.MountPath] = true
	}
	if !mountPaths[harnessDataMount] || !mountPaths[harnessTmpMount] {
		t.Fatalf("expected mounts at %s and %s, got %+v", harnessDataMount, harnessTmpMount, c.VolumeMounts)
	}
}

func TestBuildHarnessDeploymentEnv(t *testing.T) {
	dep := buildHarnessDeployment(newTestHarnessRuntime())
	env := dep.Spec.Template.Spec.Containers[0].Env

	expected := map[string]string{
		"TRUSSIUM_URL":                "http://demo.trussium-system.svc.cluster.local:9000",
		"TRUSSIUM_HARNESS_DB":         harnessDBPath,
		"TRUSSIUM_HARNESS_FLEET_FILE": harnessFleetFilePath,
		"TRUSSIUM_CODING_MODEL":       "qwen2.5-coder:32b",
		"TRUSSIUM_VISION_MODEL":       "llama3.2-vision:11b",
		"MCP_SANDBOX_URL":             "http://demo-mcp-sandbox.trussium-system.svc.cluster.local:8088/v1/mcp",
	}
	for k, want := range expected {
		if got, ok := findEnvVar(env, k); !ok || got.Value != want {
			t.Fatalf("expected %s=%q, got %+v (ok=%t)", k, want, got, ok)
		}
	}
	tokenEnv, ok := findEnvVar(env, "MCP_SANDBOX_TOKEN")
	if !ok || tokenEnv.ValueFrom == nil || tokenEnv.ValueFrom.SecretKeyRef == nil ||
		tokenEnv.ValueFrom.SecretKeyRef.Name != testCustomSandboxSecret || tokenEnv.ValueFrom.SecretKeyRef.Key != "api-token" {
		t.Fatalf("unexpected MCP_SANDBOX_TOKEN env: %+v (ok=%t)", tokenEnv, ok)
	}
}

func TestBuildHarnessDeploymentTLSUsesHTTPSAndAppendsPrivateCA(t *testing.T) {
	rt := newTestHarnessRuntime()
	rt.Spec.MCPSandbox.TLS = &runtimev1alpha1.MCPSandboxTLSSpec{
		ServerSecretRef: runtimev1alpha1.NamedReference{Name: "sandbox-tls"},
		CASecretRef:     &runtimev1alpha1.SecretKeyReference{Name: "sandbox-ca", Key: "ca.crt"},
	}
	rt.Spec.Harness.AdditionalCASecretRef = &runtimev1alpha1.SecretKeyReference{Name: "extra-ca", Key: "root.pem"}

	dep := buildHarnessDeployment(rt)
	main := dep.Spec.Template.Spec.Containers[0]
	url, ok := findEnvVar(main.Env, "MCP_SANDBOX_URL")
	if !ok || url.Value != "https://demo-mcp-sandbox.trussium-system.svc.cluster.local:8088/v1/mcp" {
		t.Fatalf("expected HTTPS MCP endpoint, got %+v", url)
	}
	for _, name := range []string{"SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "TRUSSIUM_WORKER_CA_BUNDLE"} {
		if env, ok := findEnvVar(main.Env, name); !ok || env.Value != harnessCATrustPath {
			t.Fatalf("expected %s to point to appended CA bundle, got %+v", name, env)
		}
	}
	if len(dep.Spec.Template.Spec.InitContainers) == 0 || dep.Spec.Template.Spec.InitContainers[0].Name != "build-ca-trust-bundle" {
		t.Fatalf("expected CA trust init container, got %+v", dep.Spec.Template.Spec.InitContainers)
	}
	trustInit := dep.Spec.Template.Spec.InitContainers[0]
	if trustInit.Command[0] != "python" || !strings.Contains(trustInit.Command[2], "certifi.where()") || !strings.Contains(trustInit.Command[2], "TRUSSIUM_EXTRA_CA_FILES") {
		t.Fatalf("CA bundle builder must retain public certifi roots and append configured CA certificates: %q", trustInit.Command[2])
	}
	projected := false
	for _, volume := range dep.Spec.Template.Spec.Volumes {
		if volume.Name != harnessCAInputVolume || volume.Projected == nil {
			continue
		}
		for _, source := range volume.Projected.Sources {
			if source.Secret != nil && source.Secret.Name == "sandbox-ca" && source.Secret.Items[0].Key == "ca.crt" {
				projected = true
			}
			if source.Secret != nil && source.Secret.Name == "extra-ca" && source.Secret.Items[0].Key == "root.pem" {
				projected = true
			}
		}
	}
	if !projected {
		t.Fatal("expected private CA Secret keys to be projected into the Harness trust init container")
	}
}

func TestBuildHarnessServiceAndNetworkPolicy(t *testing.T) {
	rt := newTestHarnessRuntime()
	svc := buildHarnessService(rt)
	if svc.Name != testHarnessName || svc.Spec.Ports[0].Port != 8888 {
		t.Fatalf("expected service %s on port 8888, got %s:%d", testHarnessName, svc.Name, svc.Spec.Ports[0].Port)
	}

	np := buildHarnessNetworkPolicy(rt)
	if np.Name != testHarnessName || len(np.Spec.Ingress) != 1 || len(np.Spec.Egress) != 3 {
		t.Fatalf("unexpected NetworkPolicy spec: %+v", np.Spec)
	}
}

func TestBuildHarnessWithoutMCPSandbox(t *testing.T) {
	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testTrussiumNamespace},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{
			Harness:    &runtimev1alpha1.HarnessSpec{Enabled: true},
			MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{Enabled: false},
		},
	}

	dep := buildHarnessDeployment(rt)
	env := dep.Spec.Template.Spec.Containers[0].Env
	if _, ok := findEnvVar(env, "MCP_SANDBOX_URL"); ok {
		t.Fatal("MCP_SANDBOX_URL must be omitted when MCPSandbox is disabled")
	}
	if _, ok := findEnvVar(env, "MCP_SANDBOX_TOKEN"); ok {
		t.Fatal("MCP_SANDBOX_TOKEN must be omitted when MCPSandbox is disabled")
	}
	if _, ok := findEnvVar(env, "TRUSSIUM_CODING_MODEL"); ok {
		t.Fatal("TRUSSIUM_CODING_MODEL must be omitted when unset")
	}
	if _, ok := findEnvVar(env, "TRUSSIUM_VISION_MODEL"); ok {
		t.Fatal("TRUSSIUM_VISION_MODEL must be omitted when unset")
	}

	svc := buildHarnessService(rt)
	if svc.Spec.Ports[0].Port != harnessHTTPPort {
		t.Fatalf("expected default service port %d, got %d", harnessHTTPPort, svc.Spec.Ports[0].Port)
	}
}

func TestReconcileHarnessLifecycle(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = runtimev1alpha1.AddToScheme(scheme)

	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testDefaultNamespace},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{
			Harness: &runtimev1alpha1.HarnessSpec{Enabled: true},
			MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{
				Enabled: true,
			},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rt).Build()
	r := &TrussiumRuntimeReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()

	if err := r.reconcileHarness(ctx, rt); err != nil {
		t.Fatalf("reconcileHarness create failed: %v", err)
	}

	key := types.NamespacedName{Name: testHarnessName, Namespace: testDefaultNamespace}
	if err := c.Get(ctx, key, &appsv1.Deployment{}); err != nil {
		t.Fatalf("expected Deployment to exist: %v", err)
	}
	if err := c.Get(ctx, key, &corev1.Service{}); err != nil {
		t.Fatalf("expected Service to exist: %v", err)
	}
	if err := c.Get(ctx, key, &networkingv1.NetworkPolicy{}); err != nil {
		t.Fatalf("expected NetworkPolicy to exist: %v", err)
	}

	observation, err := r.loadRuntimeObservation(ctx, rt)
	if err != nil {
		t.Fatalf("loadRuntimeObservation failed: %v", err)
	}
	status := buildRuntimeStatus(rt, observation, validReferenceValidation())
	expectedURL := "http://demo-harness.default.svc.cluster.local:8787"
	if status.HarnessURL != expectedURL {
		t.Fatalf("expected HarnessURL %q, got %q", expectedURL, status.HarnessURL)
	}
	if status.HarnessReady {
		t.Fatal("expected HarnessReady=false before Deployment has ready replicas")
	}

	dep := &appsv1.Deployment{}
	if err := c.Get(ctx, key, dep); err != nil {
		t.Fatal(err)
	}
	dep.Status.ReadyReplicas = 1
	if err := c.Status().Update(ctx, dep); err != nil {
		t.Fatal(err)
	}
	observation, err = r.loadRuntimeObservation(ctx, rt)
	if err != nil {
		t.Fatalf("loadRuntimeObservation failed: %v", err)
	}
	status = buildRuntimeStatus(rt, observation, validReferenceValidation())
	if !status.HarnessReady {
		t.Fatal("expected HarnessReady=true when Deployment has ReadyReplicas=1")
	}

	rt.Spec.Harness.NetworkPolicy = &runtimev1alpha1.HarnessNetworkPolicySpec{Enabled: ptr.To(false)}
	if err := r.reconcileHarness(ctx, rt); err != nil {
		t.Fatalf("reconcileHarness network policy disable failed: %v", err)
	}
	if err := c.Get(ctx, key, &networkingv1.NetworkPolicy{}); err == nil {
		t.Fatal("expected NetworkPolicy to be deleted when networkPolicy.enabled is false")
	}

	rt.Spec.Harness.Enabled = false
	if err := r.reconcileHarness(ctx, rt); err != nil {
		t.Fatalf("reconcileHarness cleanup failed: %v", err)
	}
	if err := c.Get(ctx, key, &appsv1.Deployment{}); err == nil {
		t.Fatal("expected Deployment to be deleted when disabled")
	}
	if err := c.Get(ctx, key, &corev1.Service{}); err == nil {
		t.Fatal("expected Service to be deleted when disabled")
	}
	if err := c.Get(ctx, key, &networkingv1.NetworkPolicy{}); err == nil {
		t.Fatal("expected NetworkPolicy to remain deleted when disabled")
	}
}

func TestBuildHarnessPersistenceAndFleetSeed(t *testing.T) {
	rt := newTestHarnessRuntime()
	rt.Spec.Harness.Persistence = &runtimev1alpha1.HarnessPersistenceSpec{
		Enabled: true,
	}
	rt.Spec.Harness.Fleet = &runtimev1alpha1.HarnessFleetSpec{
		Enabled: true,
		ApprovalSecretRef: &runtimev1alpha1.SecretKeyReference{
			Name: "fleet-approval",
			Key:  testSecretKey,
		},
	}

	dep := buildHarnessDeployment(rt)
	if dep.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatalf("expected Recreate strategy, got %q", dep.Spec.Strategy.Type)
	}

	var dataVol *corev1.Volume
	for i := range dep.Spec.Template.Spec.Volumes {
		if dep.Spec.Template.Spec.Volumes[i].Name == "data" {
			dataVol = &dep.Spec.Template.Spec.Volumes[i]
			break
		}
	}
	if dataVol == nil || dataVol.PersistentVolumeClaim == nil || dataVol.PersistentVolumeClaim.ClaimName != "demo-harness-data" {
		t.Fatalf("expected data PVC demo-harness-data, got %+v", dataVol)
	}

	if len(dep.Spec.Template.Spec.InitContainers) != 1 {
		t.Fatalf("expected 1 initContainer, got %d", len(dep.Spec.Template.Spec.InitContainers))
	}
	ic := dep.Spec.Template.Spec.InitContainers[0]
	if ic.Name != "seed-fleet-nodes" {
		t.Fatalf("expected initContainer seed-fleet-nodes, got %q", ic.Name)
	}
	if ic.SecurityContext == nil || ic.SecurityContext.ReadOnlyRootFilesystem == nil || !*ic.SecurityContext.ReadOnlyRootFilesystem {
		t.Fatalf("expected readOnlyRootFilesystem=true on initContainer, got %+v", ic.SecurityContext)
	}
	tokenEnv, ok := findEnvVar(ic.Env, "MCP_SANDBOX_TOKEN")
	if !ok || tokenEnv.ValueFrom == nil || tokenEnv.ValueFrom.SecretKeyRef == nil || tokenEnv.ValueFrom.SecretKeyRef.Name != testCustomSandboxSecret {
		t.Fatalf("unexpected MCP_SANDBOX_TOKEN on initContainer: %+v", tokenEnv)
	}
	approvalEnv, ok := findEnvVar(ic.Env, "FLEET_APPROVAL_SECRET")
	if !ok || approvalEnv.ValueFrom == nil || approvalEnv.ValueFrom.SecretKeyRef == nil || approvalEnv.ValueFrom.SecretKeyRef.Name != "fleet-approval" {
		t.Fatalf("unexpected FLEET_APPROVAL_SECRET on initContainer: %+v", approvalEnv)
	}
	nodeIDEnv, ok := findEnvVar(ic.Env, "MCP_SANDBOX_NODE_ID")
	if !ok || nodeIDEnv.Value != "demo-mcp-sandbox" {
		t.Fatalf("unexpected MCP_SANDBOX_NODE_ID on initContainer: %+v", nodeIDEnv)
	}
	mcpURLEnv, ok := findEnvVar(ic.Env, "MCP_SANDBOX_URL")
	wantMCPURL := "http://demo-mcp-sandbox.trussium-system.svc.cluster.local:8088/v1/mcp"
	if !ok || mcpURLEnv.Value != wantMCPURL {
		t.Fatalf("expected MCP_SANDBOX_URL=%q on initContainer, got %+v (ok=%t)", wantMCPURL, mcpURLEnv, ok)
	}
}
