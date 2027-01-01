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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const (
	testMCPSandboxName        = "demo-mcp-sandbox"
	testTrussiumRuntimeName   = "demo"
	testDefaultNamespace      = "default"
	testTrussiumNamespace     = "trussium-system"
	testNodeApprovalSecretRef = "node-approval"
	testSecretKey             = "secret"
	testApprovalSecretEnvName = "SANDBOX_FLEET_APPROVAL_SECRET"
)

func TestBuildMCPSandboxResources(t *testing.T) {
	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testTrussiumNamespace},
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
	for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
		if e.Name == "SANDBOX_APPROVAL_STATE_PATH" || e.Name == testApprovalSecretEnvName {
			t.Fatalf("approval state must be absent by default, found env %q", e.Name)
		}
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

func TestBuildMCPSandboxTLSUsesSecretAndHTTPSURL(t *testing.T) {
	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testTrussiumNamespace},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{
			Enabled: true,
			TLS: &runtimev1alpha1.MCPSandboxTLSSpec{
				ServerSecretRef: runtimev1alpha1.NamedReference{Name: testSandboxServerTLSSecretName},
			},
		}},
	}
	dep := buildMCPSandboxDeployment(rt)
	container := dep.Spec.Template.Spec.Containers[0]
	if !hasVolumeMount(container.VolumeMounts, mcpSandboxTLSSecretVolume, mcpSandboxTLSMount) {
		t.Fatalf("expected TLS Secret mount at %s, got %+v", mcpSandboxTLSMount, container.VolumeMounts)
	}
	var certSecretFound bool
	for _, volume := range dep.Spec.Template.Spec.Volumes {
		if volume.Name == mcpSandboxTLSSecretVolume && volume.Secret != nil && volume.Secret.SecretName == testSandboxServerTLSSecretName {
			certSecretFound = len(volume.Secret.Items) == 2 && volume.Secret.Items[0].Key == tlsCertSecretKey && volume.Secret.Items[1].Key == tlsKeySecretKey
		}
	}
	if !certSecretFound {
		t.Fatal("expected tls.crt and tls.key to be mounted from the configured Secret")
	}
	if cert, ok := findEnvVar(container.Env, "SANDBOX_TLS_CERTFILE"); !ok || cert.Value != mcpSandboxTLSMount+"/"+tlsCertSecretKey {
		t.Fatalf("unexpected SANDBOX_TLS_CERTFILE: %+v", cert)
	}
	if key, ok := findEnvVar(container.Env, "SANDBOX_TLS_KEYFILE"); !ok || key.Value != mcpSandboxTLSMount+"/"+tlsKeySecretKey {
		t.Fatalf("unexpected SANDBOX_TLS_KEYFILE: %+v", key)
	}
	if probe := container.ReadinessProbe; probe == nil || probe.HTTPGet == nil || probe.HTTPGet.Scheme != corev1.URISchemeHTTPS {
		t.Fatalf("expected HTTPS readiness probe, got %+v", probe)
	}
	if got := mcpSandboxServiceURL(rt); got != "https://demo-mcp-sandbox.trussium-system.svc.cluster.local:8080/v1/mcp" {
		t.Fatalf("expected HTTPS service URL, got %q", got)
	}
}

func TestBuildMCPSandboxApprovalSecretFromHarnessFleet(t *testing.T) {
	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testTrussiumNamespace},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{
			Harness: &runtimev1alpha1.HarnessSpec{
				Enabled: true,
				Fleet: &runtimev1alpha1.HarnessFleetSpec{
					Enabled: true,
					ApprovalSecretRef: &runtimev1alpha1.SecretKeyReference{
						Name: testNodeApprovalSecretRef,
						Key:  testSecretKey,
					},
				},
			},
			MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{
				Enabled: true,
			},
		},
	}

	dep := buildMCPSandboxDeployment(rt)
	env := dep.Spec.Template.Spec.Containers[0].Env
	var count int
	for _, e := range env {
		if e.Name == testApprovalSecretEnvName {
			count++
			if e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil ||
				e.ValueFrom.SecretKeyRef.Name != testNodeApprovalSecretRef ||
				e.ValueFrom.SecretKeyRef.Key != testSecretKey {
				t.Fatalf("unexpected SANDBOX_FLEET_APPROVAL_SECRET env: %+v", e)
			}
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 SANDBOX_FLEET_APPROVAL_SECRET env var, got %d", count)
	}
}

func TestReconcileMCPSandboxLifecycle(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = runtimev1alpha1.AddToScheme(scheme)

	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testDefaultNamespace},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{
			MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{Enabled: true,
				Image: &runtimev1alpha1.RuntimeImageSpec{Repository: mcpSandboxDefaultRepo, Tag: ptr.To("v0.8.1")},
				ApprovalState: &runtimev1alpha1.MCPSandboxApprovalStateSpec{
					Enabled: true, SecretRef: &runtimev1alpha1.SecretKeyReference{Name: testNodeApprovalSecretRef, Key: testSecretKey}, Size: "2Gi",
				}},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rt).Build()
	r := &TrussiumRuntimeReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()

	if err := r.reconcileMCPSandbox(ctx, rt); err != nil {
		t.Fatalf("reconcileMCPSandbox create failed: %v", err)
	}

	key := types.NamespacedName{Name: testMCPSandboxName, Namespace: testDefaultNamespace}
	if err := c.Get(ctx, key, &appsv1.Deployment{}); err != nil {
		t.Fatalf("expected Deployment to exist: %v", err)
	}
	if err := c.Get(ctx, key, &corev1.Service{}); err != nil {
		t.Fatalf("expected Service to exist: %v", err)
	}
	if err := c.Get(ctx, key, &networkingv1.NetworkPolicy{}); err != nil {
		t.Fatalf("expected NetworkPolicy to exist: %v", err)
	}
	dep := &appsv1.Deployment{}
	if err := c.Get(ctx, key, dep); err != nil {
		t.Fatal(err)
	}
	if dep.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatalf("persistent state requires recreate deployment strategy, got %q", dep.Spec.Strategy.Type)
	}
	var sawApprovalSecret, sawStatePath bool
	for _, env := range dep.Spec.Template.Spec.Containers[0].Env {
		if env.Name == testApprovalSecretEnvName && env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil && env.ValueFrom.SecretKeyRef.Name == testNodeApprovalSecretRef {
			sawApprovalSecret = true
		}
		if env.Name == "SANDBOX_APPROVAL_STATE_PATH" && env.Value == mcpSandboxStatePath {
			sawStatePath = true
		}
	}
	if !sawApprovalSecret || !sawStatePath {
		t.Fatalf("approval state configuration missing: secret=%t path=%t", sawApprovalSecret, sawStatePath)
	}
	claim := &corev1.PersistentVolumeClaim{}
	claimKey := types.NamespacedName{Name: mcpSandboxApprovalStateClaimName(rt), Namespace: testDefaultNamespace}
	if err := c.Get(ctx, claimKey, claim); err != nil {
		t.Fatalf("expected persistent approval state PVC: %v", err)
	}
	requestedStorage := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if got := requestedStorage.String(); got != "2Gi" {
		t.Fatalf("expected 2Gi claim, got %s", got)
	}

	rt.Spec.MCPSandbox.Enabled = false
	if err := r.reconcileMCPSandbox(ctx, rt); err != nil {
		t.Fatalf("reconcileMCPSandbox cleanup failed: %v", err)
	}
	if err := c.Get(ctx, key, &appsv1.Deployment{}); err == nil {
		t.Fatal("expected Deployment to be deleted when disabled")
	}
	if err := c.Get(ctx, claimKey, &corev1.PersistentVolumeClaim{}); err != nil {
		t.Fatalf("approval-state PVC must be retained to avoid silently resetting replay protection: %v", err)
	}
}

func TestReconcileMCPSandboxApprovalStateRequiresCompatibleImage(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = runtimev1alpha1.AddToScheme(scheme)
	rt := &runtimev1alpha1.TrussiumRuntime{
		ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testDefaultNamespace},
		Spec: runtimev1alpha1.TrussiumRuntimeSpec{MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{
			Enabled:   true,
			Image:     &runtimev1alpha1.RuntimeImageSpec{Repository: mcpSandboxDefaultRepo, Tag: ptr.To("v0.1.1")},
			SecretRef: &runtimev1alpha1.SecretKeyReference{Name: testSandboxTokenSecretName, Key: mcpSandboxDefaultSecretKey},
			ApprovalState: &runtimev1alpha1.MCPSandboxApprovalStateSpec{
				Enabled: true, SecretRef: &runtimev1alpha1.SecretKeyReference{Name: testNodeApprovalSecretRef, Key: testSecretKey},
			},
		}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rt).Build()
	r := &TrussiumRuntimeReconciler{Client: c, Scheme: scheme}
	if err := r.reconcileMCPSandbox(context.Background(), rt); err == nil || !strings.Contains(err.Error(), "v0.1.1") {
		t.Fatalf("expected legacy v0.1.1 image compatibility error, got %v", err)
	}

	rt.Spec.MCPSandbox.Image = nil
	if err := r.reconcileMCPSandbox(context.Background(), rt); err != nil {
		t.Fatalf("expected default %s image to support approval state, got %v", mcpSandboxDefaultTag, err)
	}
	dep := &appsv1.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: testMCPSandboxName, Namespace: testDefaultNamespace}, dep); err != nil {
		t.Fatalf("expected Deployment to exist: %v", err)
	}
	if got, want := dep.Spec.Template.Spec.Containers[0].Image, mcpSandboxDefaultRepo+":"+mcpSandboxDefaultTag; got != want {
		t.Fatalf("expected default sandbox image %q, got %q", want, got)
	}
}

func TestReconcileMCPSandboxApprovalStateExistingClaimMustBeReadWriteOnce(t *testing.T) {
	for _, tc := range []struct {
		name       string
		accessMode []corev1.PersistentVolumeAccessMode
		wantErr    string
	}{
		{name: "missing claim", wantErr: "is unavailable"},
		{name: "read write many", accessMode: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}, wantErr: "must use only ReadWriteOnce"},
		{name: "mixed modes", accessMode: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce, corev1.ReadWriteMany}, wantErr: "must use only ReadWriteOnce"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			_ = clientgoscheme.AddToScheme(scheme)
			_ = runtimev1alpha1.AddToScheme(scheme)
			rt := &runtimev1alpha1.TrussiumRuntime{
				ObjectMeta: metav1.ObjectMeta{Name: testTrussiumRuntimeName, Namespace: testDefaultNamespace},
				Spec: runtimev1alpha1.TrussiumRuntimeSpec{MCPSandbox: &runtimev1alpha1.MCPSandboxSpec{
					Enabled: true,
					Image:   &runtimev1alpha1.RuntimeImageSpec{Repository: mcpSandboxDefaultRepo, Tag: ptr.To("v0.8.1")},
					ApprovalState: &runtimev1alpha1.MCPSandboxApprovalStateSpec{
						Enabled: true, SecretRef: &runtimev1alpha1.SecretKeyReference{Name: testNodeApprovalSecretRef, Key: testSecretKey}, ExistingClaim: "ledger",
					},
				}},
			}
			objects := []client.Object{rt}
			if tc.accessMode != nil {
				objects = append(objects, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "ledger", Namespace: testDefaultNamespace}, Spec: corev1.PersistentVolumeClaimSpec{AccessModes: tc.accessMode}})
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
			r := &TrussiumRuntimeReconciler{Client: c, Scheme: scheme}
			err := r.reconcileMCPSandbox(context.Background(), rt)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}
