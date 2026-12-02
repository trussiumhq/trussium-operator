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

const testMCPSandboxName = "demo-mcp-sandbox"

func TestBuildMCPSandboxResources(t *testing.T) {
	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "trussium-system"},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{
			MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{
				Enabled:          true,
				Port:             ptr.To(int32(8088)),
				ScreenshotMaxDim: ptr.To(int32(1024)),
			},
		},
	}

	dep := buildMCPSandboxDeployment(rt)
	if dep.Name != testMCPSandboxName {
		t.Fatalf("expected %s deployment, got %q", testMCPSandboxName, dep.Name)
	}
	var sawMaxDim bool
	for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
		if e.Name == "SCREENSHOT_MAX_DIM" && e.Value == "1024" {
			sawMaxDim = true
		}
	}
	if !sawMaxDim {
		t.Fatal("expected SCREENSHOT_MAX_DIM=1024 env var")
	}

	svc := buildMCPSandboxService(rt)
	if svc.Spec.Ports[0].Port != 8088 {
		t.Fatalf("expected service port 8088, got %d", svc.Spec.Ports[0].Port)
	}

	np := buildMCPSandboxNetworkPolicy(rt)
	if np.Name != testMCPSandboxName || len(np.Spec.Ingress) != 1 || len(np.Spec.Egress) != 2 {
		t.Fatalf("unexpected NetworkPolicy spec: %+v", np.Spec)
	}
}

func TestReconcileMCPSandboxLifecycle(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = runtimev1alpha1.AddToScheme(scheme)

	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{
			MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{Enabled: true},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rt).Build()
	r := &TrussiumRuntimeReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()

	if err := r.reconcileMCPSandbox(ctx, rt); err != nil {
		t.Fatalf("reconcileMCPSandbox create failed: %v", err)
	}

	key := types.NamespacedName{Name: testMCPSandboxName, Namespace: "default"}
	if err := c.Get(ctx, key, &appsv1.Deployment{}); err != nil {
		t.Fatalf("expected Deployment to exist: %v", err)
	}
	if err := c.Get(ctx, key, &corev1.Service{}); err != nil {
		t.Fatalf("expected Service to exist: %v", err)
	}
	if err := c.Get(ctx, key, &networkingv1.NetworkPolicy{}); err != nil {
		t.Fatalf("expected NetworkPolicy to exist: %v", err)
	}

	rt.Spec.MCPSandbox.Enabled = false
	if err := r.reconcileMCPSandbox(ctx, rt); err != nil {
		t.Fatalf("reconcileMCPSandbox cleanup failed: %v", err)
	}
	if err := c.Get(ctx, key, &appsv1.Deployment{}); err == nil {
		t.Fatal("expected Deployment to be deleted when disabled")
	}
}
