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
	"errors"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
	policyv1 "k8s.io/api/policy/v1"
)

// TrussiumRuntimeReconciler reconciles a TrussiumRuntime resource.
type TrussiumRuntimeReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder
}

// +kubebuilder:rbac:groups=runtime.trussium.io,resources=trussiumruntimes,verbs=get;list;watch
// +kubebuilder:rbac:groups=runtime.trussium.io,resources=trussiumruntimes/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=configmaps;serviceaccounts;services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=autoscaling,resources=horizontalpodautoscalers,verbs=get;list;watch;create;update;patch;delete

// Reconcile ensures that the Kubernetes resources and observed status owned by
// a TrussiumRuntime match the custom-resource specification.
func (r *TrussiumRuntimeReconciler) Reconcile(
	ctx context.Context,
	req ctrl.Request,
) (result ctrl.Result, reconcileErr error) {
	startedAt := time.Now()

	defer func() {
		metricResult := "success"
		if reconcileErr != nil {
			metricResult = "error"
		}

		runtimeReconciliationsTotal.WithLabelValues(metricResult).Inc()
		runtimeReconciliationDurationSeconds.WithLabelValues(metricResult).Observe(time.Since(startedAt).Seconds())
	}()

	logger := log.FromContext(ctx)

	var runtimeResource runtimev1alpha1.TrussiumRuntime
	if err := r.Get(ctx, req.NamespacedName, &runtimeResource); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !runtimeResource.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	previousStatus := copyRuntimeStatus(runtimeResource.Status)

	validation := r.validateSecretReferences(
		ctx,
		&runtimeResource,
	)

	if validation.Err != nil {
		return r.handleReconciliationFailure(
			ctx,
			&runtimeResource,
			previousStatus,
			validation.Err,
		)
	}

	if !validation.Valid {
		return r.reconcileInvalidConfiguration(
			ctx,
			&runtimeResource,
			previousStatus,
			validation,
		)
	}

	if err := validateModelServingProfiles(runtimeResource.Spec.ModelServing); err != nil {
		return r.reconcileInvalidConfiguration(
			ctx,
			&runtimeResource,
			previousStatus,
			referenceValidationResult{
				Valid:   false,
				Reason:  "ModelServingProfileInvalid",
				Message: err.Error(),
			},
		)
	}

	servingObservation, err := r.reconcileModelServingResources(ctx, &runtimeResource)
	if err != nil {
		return r.handleReconciliationFailure(ctx, &runtimeResource, previousStatus, err)
	}

	if err := r.reconcileCoreResources(
		ctx,
		&runtimeResource,
	); err != nil {
		return r.handleReconciliationFailure(
			ctx,
			&runtimeResource,
			previousStatus,
			err,
		)
	}

	observation, err := r.loadRuntimeObservation(
		ctx,
		&runtimeResource,
	)
	if err != nil {
		return r.handleReconciliationFailure(
			ctx,
			&runtimeResource,
			previousStatus,
			err,
		)
	}

	desiredStatus := buildRuntimeStatus(
		&runtimeResource,
		observation,
		validation,
	)
	desiredStatus.ModelServing = servingObservation.status
	applyModelServingReadyCondition(
		&desiredStatus,
		runtimeResource.Generation,
		servingObservation.status,
	)

	statusUpdated, err := r.updateRuntimeStatus(
		ctx,
		&runtimeResource,
		desiredStatus,
	)
	if err != nil {
		r.recordReconciliationFailure(
			&runtimeResource,
			err,
		)

		return ctrl.Result{}, err
	}

	if statusUpdated {
		recordModelServingProfileTransitions(previousStatus.ModelServing, runtimeResource.Status.ModelServing)
		r.recordStatusTransitionEvents(
			&runtimeResource,
			previousStatus,
			runtimeResource.Status,
		)
	}

	logger.Info(
		"reconciled TrussiumRuntime resources and status",
		"name",
		runtimeResource.Name,
		"namespace",
		runtimeResource.Namespace,
		"statusUpdated",
		statusUpdated,
	)

	return ctrl.Result{}, nil
}

func (r *TrussiumRuntimeReconciler) reconcileInvalidConfiguration(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	previousStatus runtimev1alpha1.TrussiumRuntimeStatus,
	validation referenceValidationResult,
) (ctrl.Result, error) {
	observation, err := r.loadRuntimeObservation(
		ctx,
		runtimeResource,
	)
	if err != nil {
		return r.handleReconciliationFailure(
			ctx,
			runtimeResource,
			previousStatus,
			err,
		)
	}

	desiredStatus := buildRuntimeStatus(
		runtimeResource,
		observation,
		validation,
	)

	statusUpdated, err := r.updateRuntimeStatus(
		ctx,
		runtimeResource,
		desiredStatus,
	)
	if err != nil {
		r.recordReconciliationFailure(
			runtimeResource,
			err,
		)

		return ctrl.Result{}, err
	}

	if statusUpdated {
		r.recordStatusTransitionEvents(
			runtimeResource,
			previousStatus,
			runtimeResource.Status,
		)
	}

	return ctrl.Result{}, nil
}

func (r *TrussiumRuntimeReconciler) reconcileCoreResources(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	if err := r.reconcileConfigMap(ctx, runtimeResource); err != nil {
		return fmt.Errorf(
			"reconcile ConfigMap %s/%s: %w",
			runtimeResource.Namespace,
			runtimeResource.Name,
			err,
		)
	}

	if err := r.reconcileServiceAccount(
		ctx,
		runtimeResource,
	); err != nil {
		return fmt.Errorf(
			"reconcile ServiceAccount %s/%s: %w",
			runtimeResource.Namespace,
			runtimeResource.Name,
			err,
		)
	}

	if err := r.reconcileService(ctx, runtimeResource); err != nil {
		return fmt.Errorf(
			"reconcile Service %s/%s: %w",
			runtimeResource.Namespace,
			runtimeResource.Name,
			err,
		)
	}

	if err := r.reconcileDeployment(
		ctx,
		runtimeResource,
	); err != nil {
		return fmt.Errorf(
			"reconcile Deployment %s/%s: %w",
			runtimeResource.Namespace,
			runtimeResource.Name,
			err,
		)
	}

	if err := r.reconcilePodDisruptionBudget(
		ctx,
		runtimeResource,
	); err != nil {
		return fmt.Errorf(
			"reconcile PodDisruptionBudget %s/%s: %w",
			runtimeResource.Namespace,
			runtimeResource.Name,
			err,
		)
	}

	if err := r.reconcileNetworkPolicy(ctx, runtimeResource); err != nil {
		return fmt.Errorf(
			"reconcile NetworkPolicy %s/%s: %w",
			runtimeResource.Namespace,
			runtimeResource.Name,
			err,
		)
	}

	if err := r.reconcileHorizontalPodAutoscaler(ctx, runtimeResource); err != nil {
		return fmt.Errorf("reconcile HorizontalPodAutoscaler %s/%s: %w", runtimeResource.Namespace, runtimeResource.Name, err)
	}

	if err := r.reconcileMCPSandbox(ctx, runtimeResource); err != nil {
		return fmt.Errorf("reconcile MCPSandbox %s/%s: %w", runtimeResource.Namespace, runtimeResource.Name, err)
	}

	if err := r.reconcileHarness(ctx, runtimeResource); err != nil {
		return fmt.Errorf("reconcile Harness %s/%s: %w", runtimeResource.Namespace, runtimeResource.Name, err)
	}

	return nil
}

func (r *TrussiumRuntimeReconciler) handleReconciliationFailure(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	previousStatus runtimev1alpha1.TrussiumRuntimeStatus,
	reconciliationError error,
) (ctrl.Result, error) {
	observation, observationError := r.loadRuntimeObservation(
		ctx,
		runtimeResource,
	)
	if observationError != nil {
		reconciliationError = errors.Join(
			reconciliationError,
			observationError,
		)
	}

	desiredStatus := buildReconciliationFailureStatus(
		runtimeResource,
		observation,
		reconciliationError,
	)

	statusUpdated, statusError := r.updateRuntimeStatus(
		ctx,
		runtimeResource,
		desiredStatus,
	)
	if statusError != nil {
		reconciliationError = errors.Join(
			reconciliationError,
			statusError,
		)
	}

	if statusUpdated {
		r.recordStatusTransitionEvents(
			runtimeResource,
			previousStatus,
			runtimeResource.Status,
		)
	}

	r.recordReconciliationFailure(
		runtimeResource,
		reconciliationError,
	)

	return ctrl.Result{}, reconciliationError
}

func (r *TrussiumRuntimeReconciler) reconcileConfigMap(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	desired := buildConfigMap(runtimeResource)

	current := &corev1.ConfigMap{
		Name:      desired.Name,
		Namespace: desired.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(
		ctx,
		r.Client,
		current,
		func() error {
			current.Labels = desired.Labels
			current.Data = desired.Data

			return controllerutil.SetControllerReference(
				runtimeResource,
				current,
				r.Scheme,
			)
		},
	)

	return err
}

func (r *TrussiumRuntimeReconciler) reconcileServiceAccount(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	desired := buildServiceAccount(runtimeResource)

	current := &corev1.ServiceAccount{
		Name:      desired.Name,
		Namespace: desired.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(
		ctx,
		r.Client,
		current,
		func() error {
			current.Labels = desired.Labels
			current.AutomountServiceAccountToken =
				desired.AutomountServiceAccountToken
			current.ImagePullSecrets = desired.ImagePullSecrets

			return controllerutil.SetControllerReference(
				runtimeResource,
				current,
				r.Scheme,
			)
		},
	)

	return err
}

func (r *TrussiumRuntimeReconciler) reconcileService(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	desired := buildService(runtimeResource)

	current := &corev1.Service{
		Name:      desired.Name,
		Namespace: desired.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(
		ctx,
		r.Client,
		current,
		func() error {
			current.Labels = desired.Labels
			current.Spec.Type = desired.Spec.Type
			current.Spec.Selector = desired.Spec.Selector
			current.Spec.Ports = desired.Spec.Ports

			return controllerutil.SetControllerReference(
				runtimeResource,
				current,
				r.Scheme,
			)
		},
	)

	return err
}

func (r *TrussiumRuntimeReconciler) reconcileDeployment(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	desired := buildDeployment(runtimeResource)

	current := &appsv1.Deployment{
		Name:      desired.Name,
		Namespace: desired.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(
		ctx,
		r.Client,
		current,
		func() error {
			currentReplicas := current.Spec.Replicas
			current.Labels = desired.Labels
			current.Spec = desired.Spec
			if autoscalingEnabled(runtimeResource) && currentReplicas != nil {
				current.Spec.Replicas = currentReplicas
			}

			return controllerutil.SetControllerReference(
				runtimeResource,
				current,
				r.Scheme,
			)
		},
	)

	return err
}

func (r *TrussiumRuntimeReconciler) mapSecretToRuntimes(
	ctx context.Context,
	object client.Object,
) []reconcile.Request {
	var runtimeList runtimev1alpha1.TrussiumRuntimeList

	if err := r.List(
		ctx,
		&runtimeList,
		client.InNamespace(object.GetNamespace()),
	); err != nil {
		log.FromContext(ctx).Error(
			err,
			"unable to list TrussiumRuntime resources for Secret",
			"secret",
			object.GetName(),
			"namespace",
			object.GetNamespace(),
		)

		return nil
	}

	requests := make([]reconcile.Request, 0)

	for index := range runtimeList.Items {
		runtimeResource := &runtimeList.Items[index]

		if !runtimeReferencesSecret(
			runtimeResource,
			object.GetName(),
		) {
			continue
		}

		requests = append(
			requests,
			reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(
					runtimeResource,
				),
			},
		)
	}

	return requests
}

func (r *TrussiumRuntimeReconciler) mapServingPodToRuntime(
	_ context.Context,
	object client.Object,
) []reconcile.Request {
	labels := object.GetLabels()
	if labels[modelServingComponentLabel] != modelServingServerValue {
		return nil
	}
	runtimeName := labels[labelAppInstance]
	if runtimeName == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{
		Namespace: object.GetNamespace(),
		Name:      runtimeName,
	}}}
}

// SetupWithManager configures watches for TrussiumRuntime, owned Kubernetes
// resources, and referenced Secrets.
func (r *TrussiumRuntimeReconciler) SetupWithManager(
	mgr ctrl.Manager,
) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(
			&runtimev1alpha1.TrussiumRuntime{},
			builder.WithPredicates(
				predicate.GenerationChangedPredicate{},
			),
		).
		Owns(&corev1.ConfigMap{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&corev1.Service{}).
		Owns(&appsv1.Deployment{}).
		Owns(&policyv1.PodDisruptionBudget{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Owns(&autoscalingv2.HorizontalPodAutoscaler{}).
		Watches(
			&corev1.Pod{},
			handler.EnqueueRequestsFromMapFunc(r.mapServingPodToRuntime),
			builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
				return object.GetLabels()[modelServingComponentLabel] == modelServingServerValue
			})),
		).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(
				r.mapSecretToRuntimes,
			),
		).
		Named("trussiumruntime").
		Complete(r)
}

func (r *TrussiumRuntimeReconciler) reconcileHorizontalPodAutoscaler(ctx context.Context, runtimeResource *runtimev1alpha1.TrussiumRuntime) error {
	if !autoscalingEnabled(runtimeResource) {
		return client.IgnoreNotFound(r.Delete(ctx, &autoscalingv2.HorizontalPodAutoscaler{Name: runtimeResource.Name, Namespace: runtimeResource.Namespace}))
	}

	desired := buildHorizontalPodAutoscaler(runtimeResource)
	current := &autoscalingv2.HorizontalPodAutoscaler{Name: desired.Name, Namespace: desired.Namespace}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, current, func() error {
		current.Labels = desired.Labels
		current.Spec = desired.Spec
		return controllerutil.SetControllerReference(runtimeResource, current, r.Scheme)
	})
	return err
}

func (r *TrussiumRuntimeReconciler) reconcileNetworkPolicy(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	if runtimeResource.Spec.NetworkPolicy == nil ||
		!runtimeResource.Spec.NetworkPolicy.Enabled {
		return client.IgnoreNotFound(r.Delete(
			ctx,
			&networkingv1.NetworkPolicy{
				Name:      runtimeResource.Name,
				Namespace: runtimeResource.Namespace,
			},
		))
	}

	desired := buildNetworkPolicy(runtimeResource)
	current := &networkingv1.NetworkPolicy{
		Name:      desired.Name,
		Namespace: desired.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(
		ctx,
		r.Client,
		current,
		func() error {
			current.Labels = desired.Labels
			current.Spec = desired.Spec

			return controllerutil.SetControllerReference(
				runtimeResource,
				current,
				r.Scheme,
			)
		},
	)

	return err
}

func (r *TrussiumRuntimeReconciler) reconcilePodDisruptionBudget(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	desired := buildPodDisruptionBudget(runtimeResource)

	current := &policyv1.PodDisruptionBudget{
		Name:      desired.Name,
		Namespace: desired.Namespace,
	}

	_, err := controllerutil.CreateOrUpdate(
		ctx,
		r.Client,
		current,
		func() error {
			current.Labels = desired.Labels
			current.Spec = desired.Spec

			return controllerutil.SetControllerReference(
				runtimeResource,
				current,
				r.Scheme,
			)
		},
	)

	return err
}

func (r *TrussiumRuntimeReconciler) reconcileMCPSandbox(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	name := mcpSandboxName(runtimeResource)
	ns := runtimeResource.Namespace

	if runtimeResource.Spec.MCPSandbox == nil || !runtimeResource.Spec.MCPSandbox.Enabled {
		if err := client.IgnoreNotFound(r.Delete(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}})); err != nil {
			return err
		}
		if err := client.IgnoreNotFound(r.Delete(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}})); err != nil {
			return err
		}
		return client.IgnoreNotFound(r.Delete(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}))
	}
	if state := runtimeResource.Spec.MCPSandbox.ApprovalState; state != nil && state.Enabled {
		if state.SecretRef == nil {
			return fmt.Errorf("mcpSandbox.approvalState.secretRef is required when approval-state persistence is enabled")
		}
		if spec := runtimeResource.Spec.MCPSandbox; spec.Image == nil || runtimeImage(*spec.Image) == mcpSandboxDefaultRepo+":"+mcpSandboxDefaultTag {
			return fmt.Errorf("mcpSandbox.image must select a Sandbox release with durable approval-state support; the default %s image does not support it", mcpSandboxDefaultRepo+":"+mcpSandboxDefaultTag)
		}
		if state.ExistingClaim == "" {
			claim, err := buildMCPSandboxApprovalStatePVC(runtimeResource)
			if err != nil {
				return err
			}
			currentClaim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: claim.Name, Namespace: claim.Namespace}}
			err = r.Get(ctx, client.ObjectKeyFromObject(currentClaim), currentClaim)
			if apierrors.IsNotFound(err) {
				if err := r.Create(ctx, claim); err != nil {
					if !apierrors.IsAlreadyExists(err) {
						return fmt.Errorf("create MCP sandbox approval-state PVC: %w", err)
					}
				}
			} else if err != nil {
				return fmt.Errorf("get MCP sandbox approval-state PVC: %w", err)
			}
		} else {
			claim := &corev1.PersistentVolumeClaim{}
			if err := r.Get(ctx, types.NamespacedName{Name: state.ExistingClaim, Namespace: ns}, claim); err != nil {
				return fmt.Errorf("MCP sandbox approval-state PVC %q is unavailable: %w", state.ExistingClaim, err)
			}
			if len(claim.Spec.AccessModes) != 1 || claim.Spec.AccessModes[0] != corev1.ReadWriteOnce {
				return fmt.Errorf("MCP sandbox approval-state PVC %q must use only ReadWriteOnce access mode", state.ExistingClaim)
			}
		}
	}

	desiredDep := buildMCPSandboxDeployment(runtimeResource)
	currentDep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: desiredDep.Name, Namespace: desiredDep.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, currentDep, func() error {
		currentDep.Labels = desiredDep.Labels
		currentDep.Spec = desiredDep.Spec
		return controllerutil.SetControllerReference(runtimeResource, currentDep, r.Scheme)
	}); err != nil {
		return err
	}

	desiredSvc := buildMCPSandboxService(runtimeResource)
	currentSvc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: desiredSvc.Name, Namespace: desiredSvc.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, currentSvc, func() error {
		currentSvc.Labels = desiredSvc.Labels
		currentSvc.Spec.Type = desiredSvc.Spec.Type
		currentSvc.Spec.Selector = desiredSvc.Spec.Selector
		currentSvc.Spec.Ports = desiredSvc.Spec.Ports
		return controllerutil.SetControllerReference(runtimeResource, currentSvc, r.Scheme)
	}); err != nil {
		return err
	}

	if !mcpSandboxNetworkPolicyEnabled(runtimeResource.Spec.MCPSandbox) {
		return client.IgnoreNotFound(r.Delete(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}))
	}

	desiredNP := buildMCPSandboxNetworkPolicy(runtimeResource)
	currentNP := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: desiredNP.Name, Namespace: desiredNP.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, currentNP, func() error {
		currentNP.Labels = desiredNP.Labels
		currentNP.Spec = desiredNP.Spec
		return controllerutil.SetControllerReference(runtimeResource, currentNP, r.Scheme)
	})
	return err
}

func (r *TrussiumRuntimeReconciler) reconcileHarness(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	name := harnessName(runtimeResource)
	ns := runtimeResource.Namespace

	if runtimeResource.Spec.Harness == nil || !runtimeResource.Spec.Harness.Enabled {
		if err := client.IgnoreNotFound(r.Delete(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}})); err != nil {
			return err
		}
		if err := client.IgnoreNotFound(r.Delete(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}})); err != nil {
			return err
		}
		return client.IgnoreNotFound(r.Delete(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}))
	}

	if p := runtimeResource.Spec.Harness.Persistence; p != nil && p.Enabled && p.ExistingClaim == "" {
		claim, err := buildHarnessDataPVC(runtimeResource)
		if err != nil {
			return err
		}
		currentClaim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: claim.Name, Namespace: claim.Namespace}}
		err = r.Get(ctx, client.ObjectKeyFromObject(currentClaim), currentClaim)
		if apierrors.IsNotFound(err) {
			if err := r.Create(ctx, claim); err != nil {
				if !apierrors.IsAlreadyExists(err) {
					return fmt.Errorf("create harness data PVC: %w", err)
				}
			}
		} else if err != nil {
			return fmt.Errorf("get harness data PVC: %w", err)
		}
	}

	desiredDep := buildHarnessDeployment(runtimeResource)
	currentDep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: desiredDep.Name, Namespace: desiredDep.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, currentDep, func() error {
		currentDep.Labels = desiredDep.Labels
		currentDep.Spec = desiredDep.Spec
		return controllerutil.SetControllerReference(runtimeResource, currentDep, r.Scheme)
	}); err != nil {
		return err
	}

	desiredSvc := buildHarnessService(runtimeResource)
	currentSvc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: desiredSvc.Name, Namespace: desiredSvc.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, currentSvc, func() error {
		currentSvc.Labels = desiredSvc.Labels
		currentSvc.Spec.Type = desiredSvc.Spec.Type
		currentSvc.Spec.Selector = desiredSvc.Spec.Selector
		currentSvc.Spec.Ports = desiredSvc.Spec.Ports
		return controllerutil.SetControllerReference(runtimeResource, currentSvc, r.Scheme)
	}); err != nil {
		return err
	}

	if !harnessNetworkPolicyEnabled(runtimeResource.Spec.Harness) {
		return client.IgnoreNotFound(r.Delete(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}))
	}

	desiredNP := buildHarnessNetworkPolicy(runtimeResource)
	currentNP := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: desiredNP.Name, Namespace: desiredNP.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, currentNP, func() error {
		currentNP.Labels = desiredNP.Labels
		currentNP.Spec = desiredNP.Spec
		return controllerutil.SetControllerReference(runtimeResource, currentNP, r.Scheme)
	})
	return err
}
