/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0
*/

package controller

import (
	"context"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestReconcileRecordsSuccessMetric(t *testing.T) {
	before := testutil.ToFloat64(runtimeReconciliationsTotal.WithLabelValues("success"))
	reconciler := TrussiumRuntimeReconciler{Client: fake.NewClientBuilder().WithScheme(newTestScheme(t)).Build(), Scheme: newTestScheme(t)}
	if _, err := reconciler.Reconcile(context.Background(), ctrl.Request{}); err != nil {
		t.Fatalf("reconcile missing resource: %v", err)
	}
	after := testutil.ToFloat64(runtimeReconciliationsTotal.WithLabelValues("success"))
	if after != before+1 {
		t.Fatalf("expected success metric increment, before=%v after=%v", before, after)
	}
}

func TestModelServingProfileTransitionsUseBoundedLabels(t *testing.T) {
	modelServingProfileTransitionsTotal.Reset()
	defer modelServingProfileTransitionsTotal.Reset()

	kind := runtimev1alpha1.ServingProfileGPU
	profileName := "gpu-a"
	unready := &runtimev1alpha1.ModelServingStatus{Profiles: []runtimev1alpha1.ModelServingProfileStatus{{Name: profileName, Kind: kind}}}
	ready := &runtimev1alpha1.ModelServingStatus{ActiveProfile: profileName, Profiles: []runtimev1alpha1.ModelServingProfileStatus{{Name: profileName, Kind: kind, Ready: true}}}
	recordModelServingProfileTransitions(nil, unready)
	recordModelServingProfileTransitions(unready, ready)
	recordModelServingProfileTransitions(ready, ready)
	recordModelServingProfileTransitions(ready, nil)

	if got := testutil.ToFloat64(modelServingProfileTransitionsTotal.WithLabelValues("gpu", "unready")); got != 1 {
		t.Fatalf("unready transition count = %v, want 1", got)
	}
	if got := testutil.ToFloat64(modelServingProfileTransitionsTotal.WithLabelValues("gpu", "active")); got != 1 {
		t.Fatalf("active transition count = %v, want 1", got)
	}
	if got := testutil.ToFloat64(modelServingProfileTransitionsTotal.WithLabelValues("gpu", "removed_active")); got != 1 {
		t.Fatalf("removal transition count = %v, want 1", got)
	}

	unknownKind := &runtimev1alpha1.ModelServingStatus{Profiles: []runtimev1alpha1.ModelServingProfileStatus{{Name: "custom", Kind: "custom"}}}
	recordModelServingProfileTransitions(nil, unknownKind)
	if got := testutil.ToFloat64(modelServingProfileTransitionsTotal.WithLabelValues("unknown", "unready")); got != 1 {
		t.Fatalf("unknown kind transition count = %v, want 1", got)
	}
}
