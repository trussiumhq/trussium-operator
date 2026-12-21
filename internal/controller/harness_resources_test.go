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

const testHarnessName = "demo-harness"

func findEnvVar(env []corev1.EnvVar, name string) (corev1.EnvVar, bool) {
	for _, e := range env {
		if e.Name == name {
			return e, true
		}
	}
	return corev1.EnvVar{}, false
}

func TestBuildHarnessResources(t *testing.T) {
	rt := &runtimev1alpha1.TrussiumRuntime{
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
					Name: "custom-sandbox-secret",
					Key:  "api-token",
				},
			},
		},
	}

	dep := buildHarnessDeployment(rt)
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
	if c.SecurityContext == nil ||
		c.SecurityContext.AllowPrivilegeEscalation == nil || *c.SecurityContext.AllowPrivilegeEscalation ||
		c.SecurityContext.ReadOnlyRootFilesystem == nil || !*c.SecurityContext.ReadOnlyRootFilesystem {
		t.Fatalf("expected allowPrivilegeEscalation=false and readOnlyRootFilesystem=true, got %+v", c.SecurityContext)
	}
	if c.SecurityContext.Capabilities == nil || len(c.SecurityContext.Capabilities.Drop) != 1 || c.SecurityContext.Capabilities.Drop[0] != "ALL" {
		t.Fatalf("expected capabilities.drop=[ALL], got %+v", c.SecurityContext.Capabilities)
	}

	if c.LivenessProbe == nil || c.LivenessProbe.HTTPGet == nil || c.LivenessProbe.HTTPGet.Path != harnessHealthPath || c.LivenessProbe.HTTPGet.Port.IntVal != harnessHTTPPort {
		t.Fatalf("unexpected liveness probe: %+v", c.LivenessProbe)
	}
	if c.ReadinessProbe == nil || c.ReadinessProbe.HTTPGet == nil || c.ReadinessProbe.HTTPGet.Path != harnessHealthPath || c.ReadinessProbe.HTTPGet.Port.IntVal != harnessHTTPPort {
		t.Fatalf("unexpected readiness probe: %+v", c.ReadinessProbe)
	}

	mountPaths := make(map[string]bool)
	for _, m := range c.VolumeMounts {
		mountPaths[m.MountPath] = true
	}
	if !mountPaths[harnessDataMount] || !mountPaths[harnessTmpMount] {
		t.Fatalf("expected mounts at %s and %s, got %+v", harnessDataMount, harnessTmpMount, c.VolumeMounts)
	}

	if env, ok := findEnvVar(c.Env, "TRUSSIUM_URL"); !ok || env.Value != "http://demo.trussium-system.svc.cluster.local:9000" {
		t.Fatalf("unexpected TRUSSIUM_URL env: %+v (ok=%t)", env, ok)
	}
	if env, ok := findEnvVar(c.Env, "TRUSSIUM_HARNESS_DB"); !ok || env.Value != harnessDBPath {
		t.Fatalf("unexpected TRUSSIUM_HARNESS_DB env: %+v (ok=%t)", env, ok)
	}
	if env, ok := findEnvVar(c.Env, "TRUSSIUM_CODING_MODEL"); !ok || env.Value != "qwen2.5-coder:32b" {
		t.Fatalf("unexpected TRUSSIUM_CODING_MODEL env: %+v (ok=%t)", env, ok)
	}
	if env, ok := findEnvVar(c.Env, "TRUSSIUM_VISION_MODEL"); !ok || env.Value != "llama3.2-vision:11b" {
		t.Fatalf("unexpected TRUSSIUM_VISION_MODEL env: %+v (ok=%t)", env, ok)
	}
	if env, ok := findEnvVar(c.Env, "MCP_SANDBOX_URL"); !ok || env.Value != "http://demo-mcp-sandbox.trussium-system.svc.cluster.local:8088" {
		t.Fatalf("unexpected MCP_SANDBOX_URL env: %+v (ok=%t)", env, ok)
	}
	if env, ok := findEnvVar(c.Env, "MCP_SANDBOX_TOKEN"); !ok || env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil ||
		env.ValueFrom.SecretKeyRef.Name != "custom-sandbox-secret" || env.ValueFrom.SecretKeyRef.Key != "api-token" {
		t.Fatalf("unexpected MCP_SANDBOX_TOKEN env: %+v (ok=%t)", env, ok)
	}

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
