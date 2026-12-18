package controller

import (
	"context"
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

func TestTrussiumSandboxReconcilerCreatesPodServiceAndNetworkPolicy(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = runtimev1alpha1.AddToScheme(scheme)

	sbx := &runtimev1alpha1.TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "sbx-test",
			Namespace:         "trussium-system",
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
		NamespacedName: types.NamespacedName{Name: "sbx-test", Namespace: "trussium-system"},
	})
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var pod corev1.Pod
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "sbx-test", Namespace: "trussium-system"}, &pod); err != nil {
		t.Fatalf("expected pod: %v", err)
	}
	var svc corev1.Service
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "sbx-test", Namespace: "trussium-system"}, &svc); err != nil {
		t.Fatalf("expected service: %v", err)
	}
	var np networkingv1.NetworkPolicy
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "sbx-test", Namespace: "trussium-system"}, &np); err != nil {
		t.Fatalf("expected networkpolicy: %v", err)
	}
}
