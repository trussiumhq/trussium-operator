/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0
*/

package controller

import (
	"github.com/prometheus/client_golang/prometheus"
	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

const operatorMetricsNamespace = "trussium_operator"

func recordModelServingProfileTransitions(previous, current *runtimev1alpha1.ModelServingStatus) {
	previousStates := modelServingProfileStates(previous)
	currentStates := modelServingProfileStates(current)
	for key, state := range currentStates {
		if previousStates[key] != state {
			modelServingProfileTransitionsTotal.WithLabelValues(key.kind, state).Inc()
		}
	}
	for key, state := range previousStates {
		if _, exists := currentStates[key]; !exists {
			modelServingProfileTransitionsTotal.WithLabelValues(key.kind, "removed_"+state).Inc()
		}
	}
}

type servingProfileMetricKey struct {
	kind string
	name string
}

func modelServingProfileStates(status *runtimev1alpha1.ModelServingStatus) map[servingProfileMetricKey]string {
	states := make(map[servingProfileMetricKey]string)
	if status == nil {
		return states
	}
	for _, profile := range status.Profiles {
		state := "unready"
		if profile.Ready {
			state = "ready"
		}
		if profile.Name == status.ActiveProfile {
			state = "active"
		}
		states[servingProfileMetricKey{kind: servingProfileMetricKind(profile.Kind), name: profile.Name}] = state
	}
	return states
}

// servingProfileMetricKind bounds the metric label even if a status value was
// written by an older controller or an external actor.
func servingProfileMetricKind(kind runtimev1alpha1.ServingProfileKind) string {
	switch kind {
	case runtimev1alpha1.ServingProfileCPU, runtimev1alpha1.ServingProfileGPU, runtimev1alpha1.ServingProfileTPU:
		return string(kind)
	default:
		return "unknown"
	}
}

var (
	runtimeReconciliationsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: operatorMetricsNamespace,
			Name:      "runtime_reconciliations_total",
			Help:      "Total TrussiumRuntime reconciliation attempts by result.",
		},
		[]string{"result"},
	)
	runtimeReconciliationDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: operatorMetricsNamespace,
			Name:      "runtime_reconciliation_duration_seconds",
			Help:      "TrussiumRuntime reconciliation duration in seconds by result.",
		},
		[]string{"result"},
	)
	modelServingProfileTransitionsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: operatorMetricsNamespace,
			Name:      "model_serving_profile_transitions_total",
			Help:      "Observed model-serving profile readiness and selection transitions.",
		},
		[]string{"kind", "state"},
	)
)

func init() {
	ctrlmetrics.Registry.MustRegister(
		runtimeReconciliationsTotal,
		runtimeReconciliationDurationSeconds,
		modelServingProfileTransitionsTotal,
	)
}
