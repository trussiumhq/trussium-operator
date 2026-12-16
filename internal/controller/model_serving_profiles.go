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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const (
	modelServingComponentLabel = "model-serving"
	modelServingProfileLabel   = "runtime.trussium.io/serving-profile"
	modelServingPortName       = "http"
	modelServingServerValue    = "server"
	defaultModelServingPort    = int32(8000)
)

type modelServingObservation struct {
	status *runtimev1alpha1.ModelServingStatus
}

func (r *TrussiumRuntimeReconciler) reconcileModelServingResources(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) (modelServingObservation, error) {
	spec := runtimeResource.Spec.ModelServing
	if spec == nil {
		return modelServingObservation{}, r.deleteModelServingResources(ctx, runtimeResource)
	}
	if err := validateModelServingProfiles(spec); err != nil {
		return modelServingObservation{}, err
	}
	if runtimeResource.Spec.Provider.Type != runtimev1alpha1.ProviderTypeOpenAI && runtimeResource.Spec.Provider.Type != runtimev1alpha1.ProviderTypeOllama {
		return modelServingObservation{}, fmt.Errorf("modelServing requires an OpenAI-compatible or Ollama provider adapter")
	}

	primaryProfile := selectedModelServingProfile(spec)
	cpuProfile := cpuFallbackProfile(spec)

	desiredNames := make(map[string]struct{}, len(spec.Profiles))
	profileStatuses := make([]runtimev1alpha1.ModelServingProfileStatus, 0, len(spec.Profiles))
	readyByName := make(map[string]bool, len(spec.Profiles))
	for _, profile := range spec.Profiles {
		if len(profile.Name) > 40 || len(validation.IsDNS1123Label(profile.Name)) > 0 {
			return modelServingObservation{}, fmt.Errorf("modelServing profile name %q must be a DNS label of at most 40 characters", profile.Name)
		}
		desiredNames[profile.Name] = struct{}{}
		desiredReplicas := int32(0)
		if profile.Name == primaryProfile || (spec.FallbackEnabled && profile.Name == cpuProfile) {
			desiredReplicas = 1
		}
		deployment := buildModelServingDeployment(runtimeResource, profile, desiredReplicas)
		current := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
			Name: deployment.Name, Namespace: deployment.Namespace,
		}}
		if err := r.ensureModelServingOwner(ctx, runtimeResource, current); err != nil {
			profileStatuses = append(profileStatuses, runtimev1alpha1.ModelServingProfileStatus{
				Name: profile.Name, Kind: profile.Kind, Reason: "ResourceOwnershipConflict", Message: err.Error(),
			})
			continue
		}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, current, func() error {
			current.Labels = deployment.Labels
			current.Spec = deployment.Spec
			return controllerutil.SetControllerReference(runtimeResource, current, r.Scheme)
		}); err != nil {
			profileStatuses = append(profileStatuses, runtimev1alpha1.ModelServingProfileStatus{
				Name: profile.Name, Kind: profile.Kind, Reason: "DeploymentReconciliationFailed",
				Message: fmt.Sprintf("reconcile serving profile Deployment %s/%s: %v", deployment.Namespace, deployment.Name, err),
			})
			continue
		}

		profileStatus := observeModelServingProfile(ctx, r.Client, runtimeResource, profile, current, desiredReplicas > 0)
		profileStatuses = append(profileStatuses, profileStatus)
		readyByName[profile.Name] = profileStatus.Ready
	}

	if err := r.deleteRemovedModelServingProfiles(ctx, runtimeResource, desiredNames); err != nil {
		return modelServingObservation{}, err
	}

	activeProfile := ""
	fallbackReason := ""
	if readyByName[primaryProfile] {
		activeProfile = primaryProfile
	} else if spec.FallbackEnabled && cpuProfile != "" && readyByName[cpuProfile] {
		activeProfile = cpuProfile
		fallbackReason = profileUnavailableMessage(profileStatuses, primaryProfile)
	}

	desiredService := buildModelServingService(runtimeResource, activeProfile)
	currentService := &corev1.Service{ObjectMeta: metav1.ObjectMeta{
		Name: desiredService.Name, Namespace: desiredService.Namespace,
	}}
	if err := r.ensureModelServingOwner(ctx, runtimeResource, currentService); err != nil {
		return modelServingObservation{}, err
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, currentService, func() error {
		currentService.Labels = desiredService.Labels
		currentService.Spec.Type = desiredService.Spec.Type
		currentService.Spec.Selector = desiredService.Spec.Selector
		currentService.Spec.Ports = desiredService.Spec.Ports
		return controllerutil.SetControllerReference(runtimeResource, currentService, r.Scheme)
	}); err != nil {
		return modelServingObservation{}, fmt.Errorf("reconcile model-serving Service %s/%s: %w", desiredService.Namespace, desiredService.Name, err)
	}

	return modelServingObservation{status: &runtimev1alpha1.ModelServingStatus{
		Endpoint:       modelServingServiceEndpoint(runtimeResource),
		ActiveProfile:  activeProfile,
		FallbackReason: fallbackReason,
		Profiles:       profileStatuses,
	}}, nil
}

func selectedModelServingProfile(spec *runtimev1alpha1.ModelServingSpec) string {
	if spec == nil {
		return ""
	}
	switch effectiveServingMode(spec) {
	case runtimev1alpha1.ServingModeCPU:
		return cpuFallbackProfile(spec)
	case runtimev1alpha1.ServingModeAccelerator:
		return spec.Profile
	case runtimev1alpha1.ServingModeAuto:
		for _, profile := range spec.Profiles {
			if profile.Kind != runtimev1alpha1.ServingProfileCPU {
				return profile.Name
			}
		}
	}
	return ""
}

func effectiveServingMode(spec *runtimev1alpha1.ModelServingSpec) runtimev1alpha1.ServingMode {
	if spec != nil && spec.Mode == "" {
		return runtimev1alpha1.ServingModeCPU
	}
	if spec == nil {
		return ""
	}
	return spec.Mode
}

func cpuFallbackProfile(spec *runtimev1alpha1.ModelServingSpec) string {
	if spec == nil {
		return ""
	}
	for _, profile := range spec.Profiles {
		if profile.Kind == runtimev1alpha1.ServingProfileCPU {
			return profile.Name
		}
	}
	return ""
}

func observeModelServingProfile(
	ctx context.Context,
	reader client.Reader,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	profile runtimev1alpha1.ModelServingProfileSpec,
	deployment *appsv1.Deployment,
	selected bool,
) runtimev1alpha1.ModelServingProfileStatus {
	status := runtimev1alpha1.ModelServingProfileStatus{
		Name:    profile.Name,
		Kind:    profile.Kind,
		Ready:   modelServingDeploymentReady(deployment),
		Reason:  "ProfileNotReady",
		Message: "The serving profile has no ready replicas.",
	}
	if !selected {
		status.Reason = "Inactive"
		status.Message = "The profile is not selected for scheduling."
		return status
	}
	if status.Ready {
		status.Reason = "Ready"
		status.Message = "The model-serving Deployment has ready replicas."
		status.Scheduled = true
		return status
	}

	pods := &corev1.PodList{}
	err := reader.List(ctx, pods,
		client.InNamespace(runtimeResource.Namespace),
		client.MatchingLabels(modelServingProfileSelector(runtimeResource, profile.Name)),
	)
	if err != nil {
		status.Reason = "ObservationFailed"
		status.Message = "Unable to inspect model-serving Pod scheduling and readiness."
		return status
	}
	for _, pod := range pods.Items {
		if pod.Spec.NodeName != "" {
			status.Scheduled = true
		}
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
				status.Reason = condition.Reason
				status.Message = condition.Message
				return status
			}
			if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionTrue {
				status.Scheduled = true
			}
			if condition.Type == corev1.ContainersReady && condition.Status == corev1.ConditionFalse && condition.Message != "" {
				status.Reason = "ModelNotReady"
				status.Message = condition.Message
			}
		}
		for _, containerStatus := range pod.Status.ContainerStatuses {
			if waiting := containerStatus.State.Waiting; waiting != nil {
				status.Reason = waiting.Reason
				if waiting.Message != "" {
					status.Message = waiting.Message
				} else {
					status.Message = waiting.Reason
				}
				return status
			}
			if terminated := containerStatus.LastTerminationState.Terminated; terminated != nil {
				status.Reason = terminated.Reason
				if terminated.Message != "" {
					status.Message = terminated.Message
				}
				return status
			}
		}
	}
	for _, condition := range deployment.Status.Conditions {
		if condition.Status == corev1.ConditionFalse {
			status.Reason = condition.Reason
			if condition.Message != "" {
				status.Message = condition.Message
			}
			return status
		}
	}
	return status
}

// modelServingDeploymentReady requires the latest desired generation and all
// requested replicas to be updated and ready. Stale ready replicas from an
// earlier spec must never receive provider traffic.
func modelServingDeploymentReady(deployment *appsv1.Deployment) bool {
	if deployment == nil || deployment.Spec.Replicas == nil || *deployment.Spec.Replicas < 1 {
		return false
	}
	wanted := *deployment.Spec.Replicas
	return deployment.Status.ObservedGeneration >= deployment.Generation &&
		deployment.Status.UpdatedReplicas >= wanted &&
		deployment.Status.ReadyReplicas >= wanted &&
		deployment.Status.AvailableReplicas >= wanted
}

func profileUnavailableMessage(statuses []runtimev1alpha1.ModelServingProfileStatus, profileName string) string {
	for _, status := range statuses {
		if status.Name == profileName {
			return fmt.Sprintf("profile %q is not ready (%s): %s", status.Name, status.Reason, status.Message)
		}
	}
	return fmt.Sprintf("profile %q is not ready", profileName)
}

func modelServingServiceEndpoint(runtimeResource *runtimev1alpha1.TrussiumRuntime) string {
	service := modelServingServiceName(runtimeResource)
	port := defaultModelServingPort
	if runtimeResource.Spec.ModelServing != nil && len(runtimeResource.Spec.ModelServing.Profiles) > 0 {
		port = modelServingProfilePort(runtimeResource.Spec.ModelServing.Profiles[0])
	}
	return fmt.Sprintf("http://%s.%s.svc:%d/v1", service, runtimeResource.Namespace, port)
}

func (r *TrussiumRuntimeReconciler) ensureModelServingOwner(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	object client.Object,
) error {
	key := client.ObjectKeyFromObject(object)
	if err := r.Get(ctx, key, object); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("check model-serving resource ownership for %s/%s: %w", key.Namespace, key.Name, err)
	}
	for _, owner := range object.GetOwnerReferences() {
		if owner.Controller != nil && *owner.Controller && owner.UID == runtimeResource.UID &&
			owner.APIVersion == runtimev1alpha1.GroupVersion.String() && owner.Kind == "TrussiumRuntime" {
			return nil
		}
	}
	return fmt.Errorf("model-serving resource %s/%s already exists and is not controlled by TrussiumRuntime %s/%s", key.Namespace, key.Name, runtimeResource.Namespace, runtimeResource.Name)
}

func (r *TrussiumRuntimeReconciler) deleteRemovedModelServingProfiles(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	desiredNames map[string]struct{},
) error {
	deployments := &appsv1.DeploymentList{}
	if err := r.List(ctx, deployments,
		client.InNamespace(runtimeResource.Namespace),
		client.MatchingLabels{labelAppInstance: runtimeResource.Name, modelServingComponentLabel: modelServingServerValue},
	); err != nil {
		return fmt.Errorf("list model-serving Deployments: %w", err)
	}
	for index := range deployments.Items {
		deployment := &deployments.Items[index]
		if !controlledByRuntime(deployment, runtimeResource) {
			continue
		}
		profileName := deployment.Labels[modelServingProfileLabel]
		if _, ok := desiredNames[profileName]; ok {
			continue
		}
		if err := r.Delete(ctx, deployment); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete obsolete model-serving Deployment %s/%s: %w", deployment.Namespace, deployment.Name, err)
		}
	}
	return nil
}

func controlledByRuntime(object metav1.Object, runtimeResource *runtimev1alpha1.TrussiumRuntime) bool {
	for _, owner := range object.GetOwnerReferences() {
		if owner.Controller != nil && *owner.Controller && owner.UID == runtimeResource.UID &&
			owner.APIVersion == runtimev1alpha1.GroupVersion.String() && owner.Kind == "TrussiumRuntime" {
			return true
		}
	}
	return false
}

func (r *TrussiumRuntimeReconciler) deleteModelServingResources(
	ctx context.Context,
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
) error {
	if err := r.deleteRemovedModelServingProfiles(ctx, runtimeResource, map[string]struct{}{}); err != nil {
		return err
	}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{
		Name: modelServingServiceName(runtimeResource), Namespace: runtimeResource.Namespace,
	}}
	if err := r.Get(ctx, client.ObjectKeyFromObject(service), service); err == nil && !controlledByRuntime(service, runtimeResource) {
		return fmt.Errorf("refusing to delete model-serving Service %s/%s because it is not controlled by TrussiumRuntime %s/%s", service.Namespace, service.Name, runtimeResource.Namespace, runtimeResource.Name)
	} else if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("check model-serving Service ownership %s/%s: %w", service.Namespace, service.Name, err)
	}
	if err := r.Delete(ctx, service); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete model-serving Service %s/%s: %w", service.Namespace, service.Name, err)
	}
	return nil
}

// modelServingDeploymentName returns the independently scheduled workload name
// for a profile. The longer DNS subdomain limit permits runtime names plus the
// fixed serving suffix and the profile identifier.
func modelServingDeploymentName(
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	profile runtimev1alpha1.ModelServingProfileSpec,
) string {
	return shortenServingResourceName(runtimeResource.Name + "-serve-" + profile.Name)
}

func modelServingServiceName(runtimeResource *runtimev1alpha1.TrussiumRuntime) string {
	return shortenServingResourceName(runtimeResource.Name + "-model-serving")
}

func shortenServingResourceName(name string) string {
	const maxDNSLabelLength = 63
	if len(name) <= maxDNSLabelLength {
		return name
	}
	digest := sha256.Sum256([]byte(name))
	suffix := hex.EncodeToString(digest[:4])
	return strings.TrimRight(name[:maxDNSLabelLength-len(suffix)-1], "-") + "-" + suffix
}

func modelServingProfileSelector(
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	profileName string,
) map[string]string {
	return map[string]string{
		labelAppName:               runtimeContainerName,
		labelAppInstance:           runtimeResource.Name,
		modelServingComponentLabel: modelServingServerValue,
		modelServingProfileLabel:   profileName,
	}
}

// buildModelServingDeployment renders a profile into a separate Deployment.
// The user's PodSpec is preserved (including device requests, ResourceClaims,
// placement, tolerations and topology); only selector identity labels and
// default replica/rollout behavior are owned by the operator.
func buildModelServingDeployment(
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	profile runtimev1alpha1.ModelServingProfileSpec,
	replicas int32,
) *appsv1.Deployment {
	selector := modelServingProfileSelector(runtimeResource, profile.Name)
	labels := mergeServingLabels(profile.PodLabels, selector)
	container := profile.Container.DeepCopy()
	if container.Name == "" {
		container.Name = "model-server"
	}

	profilePort := modelServingProfilePort(profile)
	if len(container.Ports) == 0 {
		container.Ports = []corev1.ContainerPort{{
			Name:          modelServingPortName,
			ContainerPort: profilePort,
			Protocol:      corev1.ProtocolTCP,
		}}
	}
	podSpec := corev1.PodSpec{
		Containers:                   []corev1.Container{*container},
		NodeSelector:                 maps.Clone(profile.NodeSelector),
		Tolerations:                  append([]corev1.Toleration(nil), profile.Tolerations...),
		Affinity:                     profile.Affinity.DeepCopy(),
		TopologySpreadConstraints:    append([]corev1.TopologySpreadConstraint(nil), profile.TopologySpreadConstraints...),
		ResourceClaims:               append([]corev1.PodResourceClaim(nil), profile.ResourceClaims...),
		Volumes:                      append([]corev1.Volume(nil), profile.Volumes...),
		ImagePullSecrets:             append([]corev1.LocalObjectReference(nil), profile.ImagePullSecrets...),
		AutomountServiceAccountToken: ptr.To(false),
	}
	if profile.RuntimeClassName != "" {
		podSpec.RuntimeClassName = ptr.To(profile.RuntimeClassName)
	}
	template := corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels:      labels,
			Annotations: maps.Clone(profile.PodAnnotations),
		},
		Spec: podSpec,
	}
	for index := range template.Spec.TopologySpreadConstraints {
		template.Spec.TopologySpreadConstraints[index].LabelSelector = mergeServingTopologySelector(
			template.Spec.TopologySpreadConstraints[index].LabelSelector,
			selector,
		)
	}

	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      modelServingDeploymentName(runtimeResource, profile),
			Namespace: runtimeResource.Namespace,
			Labels: map[string]string{
				labelAppName:               runtimeContainerName,
				labelAppInstance:           runtimeResource.Name,
				modelServingComponentLabel: modelServingServerValue,
				modelServingProfileLabel:   profile.Name,
			},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(replicas),
			Selector: &metav1.LabelSelector{MatchLabels: selector},
			Strategy: appsv1.DeploymentStrategy{
				// Accelerator devices are often exclusive. Avoid surge replicas
				// requesting a second device during profile rollout.
				Type: appsv1.RecreateDeploymentStrategyType,
			},
			Template: template,
		},
	}
}

// mergeServingTopologySelector preserves user topology selectors while adding
// profile identity requirements, so a profile spread constraint cannot count
// Pods from another server or profile.
func mergeServingTopologySelector(existing *metav1.LabelSelector, identity map[string]string) *metav1.LabelSelector {
	selector := &metav1.LabelSelector{}
	if existing != nil {
		selector = existing.DeepCopy()
	}
	for key, value := range identity {
		if current, ok := selector.MatchLabels[key]; ok && current != value {
			selector.MatchExpressions = append(selector.MatchExpressions, metav1.LabelSelectorRequirement{
				Key: key, Operator: metav1.LabelSelectorOpIn, Values: []string{value},
			})
			continue
		}
		if selector.MatchLabels == nil {
			selector.MatchLabels = make(map[string]string)
		}
		selector.MatchLabels[key] = value
	}
	return selector
}

// buildModelServingService provides a stable endpoint whose selector can be
// moved to a ready profile without changing the Trussium provider URL.
func buildModelServingService(
	runtimeResource *runtimev1alpha1.TrussiumRuntime,
	activeProfile string,
) *corev1.Service {
	port := defaultModelServingPort
	if runtimeResource.Spec.ModelServing != nil {
		for _, profile := range runtimeResource.Spec.ModelServing.Profiles {
			if activeProfile == "" || profile.Name == activeProfile {
				port = modelServingProfilePort(profile)
				break
			}
		}
	}

	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      modelServingServiceName(runtimeResource),
			Namespace: runtimeResource.Namespace,
			Labels: map[string]string{
				labelAppName:               runtimeContainerName,
				labelAppInstance:           runtimeResource.Name,
				modelServingComponentLabel: modelServingServerValue,
			},
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: modelServingProfileSelector(runtimeResource, activeProfile),
			Ports: []corev1.ServicePort{{
				Name:       modelServingPortName,
				Port:       port,
				TargetPort: intstr.FromInt32(port),
				Protocol:   corev1.ProtocolTCP,
			}},
		},
	}
}

func modelServingProfilePort(profile runtimev1alpha1.ModelServingProfileSpec) int32 {
	if profile.Port > 0 {
		return profile.Port
	}

	return defaultModelServingPort
}

func mergeServingLabels(existing, identity map[string]string) map[string]string {
	result := make(map[string]string, len(existing)+len(identity))
	maps.Copy(result, existing)
	maps.Copy(result, identity)

	return result
}

// validateModelServingProfiles checks the constraints needed to render and
// schedule each configured profile. Device names are deliberately not
// enumerated: device-plugin resource names and DRA claim classes belong to the
// cluster/backend configuration.
func validateModelServingProfiles(spec *runtimev1alpha1.ModelServingSpec) error {
	if spec == nil {
		return nil
	}
	if len(spec.Profiles) == 0 {
		return fmt.Errorf("modelServing.profiles must contain at least one profile")
	}

	seen := make(map[string]struct{}, len(spec.Profiles))
	var hasCPU, hasAccelerator bool
	var commonPort int32
	for _, profile := range spec.Profiles {
		if _, ok := seen[profile.Name]; ok {
			return fmt.Errorf("modelServing profile name %q is duplicated", profile.Name)
		}
		seen[profile.Name] = struct{}{}

		port := modelServingProfilePort(profile)
		if commonPort == 0 {
			commonPort = port
		} else if port != commonPort {
			return fmt.Errorf("modelServing profile %q uses port %d; all profiles must use port %d", profile.Name, port, commonPort)
		}
		if err := validateModelServingProfile(profile); err != nil {
			return err
		}
		hasCPU = hasCPU || profile.Kind == runtimev1alpha1.ServingProfileCPU
		hasAccelerator = hasAccelerator || profile.Kind == runtimev1alpha1.ServingProfileGPU || profile.Kind == runtimev1alpha1.ServingProfileTPU
	}
	return validateModelServingMode(spec, seen, hasCPU, hasAccelerator)
}

func validateModelServingProfile(profile runtimev1alpha1.ModelServingProfileSpec) error {
	if profile.Container.Name == "" && profile.Container.Image == "" {
		return fmt.Errorf("modelServing profile %q requires a serving container", profile.Name)
	}
	if profile.Container.Image == "" {
		return fmt.Errorf("modelServing profile %q requires a serving container image", profile.Name)
	}
	if profile.Container.ReadinessProbe == nil {
		return fmt.Errorf("modelServing profile %q requires a readinessProbe that reflects model readiness", profile.Name)
	}
	switch profile.Kind {
	case runtimev1alpha1.ServingProfileCPU:
		if profileRequestsDevice(profile) {
			return fmt.Errorf("CPU profile %q must not request an accelerator resource or ResourceClaim", profile.Name)
		}
	case runtimev1alpha1.ServingProfileGPU, runtimev1alpha1.ServingProfileTPU:
		if !profileRequestsDevice(profile) {
			return fmt.Errorf("%s profile %q must request a device-plugin resource or DRA ResourceClaim", profile.Kind, profile.Name)
		}
	default:
		return fmt.Errorf("modelServing profile %q has unsupported kind %q", profile.Name, profile.Kind)
	}
	return nil
}

func validateModelServingMode(spec *runtimev1alpha1.ModelServingSpec, seen map[string]struct{}, hasCPU, hasAccelerator bool) error {
	if spec.FallbackEnabled && !hasCPU {
		return fmt.Errorf("modelServing fallback requires a CPU profile")
	}
	mode := effectiveServingMode(spec)
	if mode == runtimev1alpha1.ServingModeCPU && !hasCPU {
		return fmt.Errorf("modelServing mode cpu requires a CPU profile")
	}
	if mode == runtimev1alpha1.ServingModeAccelerator {
		if !hasAccelerator {
			return fmt.Errorf("modelServing mode accelerator requires a GPU or TPU profile")
		}
		_, ok := seen[spec.Profile]
		if !ok || spec.Profile == "" {
			return fmt.Errorf("modelServing mode accelerator requires profile to name a configured GPU or TPU profile")
		}
		if profile, ok := servingProfileByName(spec.Profiles, spec.Profile); ok && profile.Kind == runtimev1alpha1.ServingProfileCPU {
			return fmt.Errorf("modelServing profile %q must be a GPU or TPU profile when mode is accelerator", spec.Profile)
		}
	}
	if mode == runtimev1alpha1.ServingModeAuto && !hasAccelerator {
		return fmt.Errorf("modelServing mode auto requires a GPU or TPU profile")
	}
	if mode != runtimev1alpha1.ServingModeCPU && mode != runtimev1alpha1.ServingModeAccelerator && mode != runtimev1alpha1.ServingModeAuto {
		return fmt.Errorf("modelServing mode %q is unsupported", mode)
	}

	return nil
}

func servingProfileByName(profiles []runtimev1alpha1.ModelServingProfileSpec, name string) (runtimev1alpha1.ModelServingProfileSpec, bool) {
	for _, profile := range profiles {
		if profile.Name == name {
			return profile, true
		}
	}
	return runtimev1alpha1.ModelServingProfileSpec{}, false
}

func profileRequestsDevice(profile runtimev1alpha1.ModelServingProfileSpec) bool {
	if len(profile.ResourceClaims) > 0 {
		return true
	}
	for resourceName, quantity := range profile.Container.Resources.Requests {
		if isExtendedDeviceResource(resourceName) && quantity.Sign() > 0 {
			return true
		}
	}
	for resourceName, quantity := range profile.Container.Resources.Limits {
		if isExtendedDeviceResource(resourceName) && quantity.Sign() > 0 {
			return true
		}
	}

	return false
}

func isExtendedDeviceResource(name corev1.ResourceName) bool {
	value := string(name)
	return strings.Contains(value, "/") && !strings.HasPrefix(value, "kubernetes.io/")
}
