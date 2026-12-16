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
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const (
	testRuntimeKind           = "TrussiumRuntime"
	testGPUResourceName       = "vendor.example/gpu"
	testServingGPUProfileA100 = "gpu-a100"
	testServingGPUProfile     = "gpu"
	testServingCPUProfile     = testNodeSelectorValue
	testServingTPUProfile     = "tpu"
	testServingImage          = "example/server:v1"
	testApplicationLabel      = "app"
)

func TestBuildModelServingDeploymentPreservesProfileScheduling(t *testing.T) {
	t.Parallel()

	tolerations := []corev1.Toleration{{
		Key: "accelerator", Operator: corev1.TolerationOpEqual,
		Value: "dedicated", Effect: corev1.TaintEffectNoSchedule,
	}}
	topology := []corev1.TopologySpreadConstraint{{
		MaxSkew: 1, TopologyKey: "topology.kubernetes.io/zone",
		WhenUnsatisfiable: corev1.DoNotSchedule,
		LabelSelector:     &metav1.LabelSelector{MatchLabels: map[string]string{testApplicationLabel: "model"}},
	}}
	resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			"nvidia.com/gpu": resource.MustParse("1"), corev1.ResourceCPU: resource.MustParse("4"),
		},
		Limits: corev1.ResourceList{"nvidia.com/gpu": resource.MustParse("1")},
	}
	runtimeResource := newTestRuntime()
	profile := runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingGPUProfileA100, Kind: runtimev1alpha1.ServingProfileGPU, Port: 8088,
		PodLabels:      map[string]string{"user.example/team": "serving", modelServingProfileLabel: "spoofed"},
		PodAnnotations: map[string]string{"model.example/config": "v1"},
		NodeSelector:   map[string]string{"accelerator.example/type": "a100"},
		Tolerations:    tolerations, TopologySpreadConstraints: topology,
		Container: corev1.Container{Name: "vllm", Image: "vllm/vllm-openai:stable", Resources: resources, ReadinessProbe: servingReadinessProbe()},
	}

	deployment := buildModelServingDeployment(runtimeResource, profile, 1)
	podSpec := deployment.Spec.Template.Spec
	if deployment.Name != "production-serve-gpu-a100" {
		t.Fatalf("unexpected profile Deployment name %q", deployment.Name)
	}
	if got := podSpec.Containers[0].Resources; !reflect.DeepEqual(got, resources) {
		t.Fatalf("device request was not preserved: got %#v, want %#v", got, resources)
	}
	if got := podSpec.NodeSelector["accelerator.example/type"]; got != "a100" {
		t.Fatalf("node selector = %q, want a100", got)
	}
	if !reflect.DeepEqual(podSpec.Tolerations, tolerations) {
		t.Fatalf("tolerations were not preserved: got %#v", podSpec.Tolerations)
	}
	wantTopology := append([]corev1.TopologySpreadConstraint(nil), topology...)
	wantTopology[0].LabelSelector = mergeServingTopologySelector(topology[0].LabelSelector, modelServingProfileSelector(runtimeResource, profile.Name))
	if !reflect.DeepEqual(podSpec.TopologySpreadConstraints, wantTopology) {
		t.Fatalf("topology constraints were not preserved: got %#v", podSpec.TopologySpreadConstraints)
	}
	if got := deployment.Spec.Template.Labels[modelServingProfileLabel]; got != testServingGPUProfileA100 {
		t.Fatalf("operator profile identity label = %q, want gpu-a100", got)
	}
	if got := deployment.Spec.Template.Labels["user.example/team"]; got != "serving" {
		t.Fatalf("user pod label was lost, got %q", got)
	}
	if got := deployment.Spec.Template.Annotations["model.example/config"]; got != "v1" {
		t.Fatalf("user pod annotation was lost, got %q", got)
	}
	if got := podSpec.Containers[0].Ports; len(got) != 1 || got[0].ContainerPort != 8088 {
		t.Fatalf("serving port was not defaulted into the container: %#v", got)
	}
	if deployment.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatalf("accelerator rollout strategy = %q, want Recreate", deployment.Spec.Strategy.Type)
	}
}

func TestBuildModelServingDeploymentPreservesDRAClaim(t *testing.T) {
	t.Parallel()

	profile := runtimev1alpha1.ModelServingProfileSpec{
		Name: "tpu-v6e", Kind: runtimev1alpha1.ServingProfileTPU,
		ResourceClaims: []corev1.PodResourceClaim{{Name: testServingTPUProfile, ResourceClaimName: ptr.To("tpu-claim")}},
		Container:      corev1.Container{Name: modelServingServerValue, Image: "example/model-server:v1", ReadinessProbe: servingReadinessProbe()},
	}
	deployment := buildModelServingDeployment(newTestRuntime(), profile, 0)
	if !reflect.DeepEqual(deployment.Spec.Template.Spec.ResourceClaims, profile.ResourceClaims) {
		t.Fatalf("DRA ResourceClaims were not preserved: %#v", deployment.Spec.Template.Spec.ResourceClaims)
	}
	if deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != 0 {
		t.Fatalf("replicas = %v, want zero while inactive", deployment.Spec.Replicas)
	}
}

func TestBuildModelServingDeploymentPreservesTPUScheduling(t *testing.T) {
	t.Parallel()

	tolerations := []corev1.Toleration{{
		Key: "cloud.google.com/gke-tpu", Operator: corev1.TolerationOpExists,
		Effect: corev1.TaintEffectNoSchedule,
	}}
	topology := []corev1.TopologySpreadConstraint{{
		MaxSkew: 1, TopologyKey: "topology.kubernetes.io/zone",
		WhenUnsatisfiable: corev1.DoNotSchedule,
		LabelSelector:     &metav1.LabelSelector{MatchLabels: map[string]string{testApplicationLabel: "model"}},
	}}
	resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{"google.com/tpu": resource.MustParse("1"), corev1.ResourceCPU: resource.MustParse("4")},
		Limits:   corev1.ResourceList{"google.com/tpu": resource.MustParse("1")},
	}
	affinity := &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
			MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "cloud.google.com/gke-tpu-topology", Operator: corev1.NodeSelectorOpIn, Values: []string{"2x2"}}},
		}}},
	}}
	runtimeResource := newTestRuntime()
	profile := runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingTPUProfile, Kind: runtimev1alpha1.ServingProfileTPU,
		Container:    corev1.Container{Name: "vllm-tpu", Image: "example/tpu-server:v1", Resources: resources, ReadinessProbe: servingReadinessProbe()},
		NodeSelector: map[string]string{"cloud.google.com/gke-tpu-topology": "2x2"},
		Tolerations:  tolerations, Affinity: affinity, TopologySpreadConstraints: topology,
	}

	deployment := buildModelServingDeployment(runtimeResource, profile, 1)
	podSpec := deployment.Spec.Template.Spec
	if !reflect.DeepEqual(podSpec.Containers[0].Resources, resources) {
		t.Fatalf("TPU resource request was not preserved: got %#v, want %#v", podSpec.Containers[0].Resources, resources)
	}
	if !reflect.DeepEqual(podSpec.NodeSelector, profile.NodeSelector) {
		t.Fatalf("TPU node selector was not preserved: got %#v, want %#v", podSpec.NodeSelector, profile.NodeSelector)
	}
	if !reflect.DeepEqual(podSpec.Tolerations, tolerations) {
		t.Fatalf("TPU tolerations were not preserved: got %#v, want %#v", podSpec.Tolerations, tolerations)
	}
	if !reflect.DeepEqual(podSpec.Affinity, affinity) {
		t.Fatalf("TPU affinity was not preserved: got %#v, want %#v", podSpec.Affinity, affinity)
	}
	wantTopology := append([]corev1.TopologySpreadConstraint(nil), topology...)
	wantTopology[0].LabelSelector = mergeServingTopologySelector(topology[0].LabelSelector, modelServingProfileSelector(runtimeResource, profile.Name))
	if !reflect.DeepEqual(podSpec.TopologySpreadConstraints, wantTopology) {
		t.Fatalf("TPU topology constraints were not preserved: got %#v, want %#v", podSpec.TopologySpreadConstraints, wantTopology)
	}
}

func TestBuildModelServingServiceSelectsActiveProfile(t *testing.T) {
	t.Parallel()

	runtimeResource := newTestRuntime()
	runtimeResource.Spec.ModelServing = &runtimev1alpha1.ModelServingSpec{
		Mode: runtimev1alpha1.ServingModeAuto,
		Profiles: []runtimev1alpha1.ModelServingProfileSpec{{
			Name: testServingGPUProfileA100, Kind: runtimev1alpha1.ServingProfileGPU, Port: 8088,
			Container: corev1.Container{Image: testServingImage, ReadinessProbe: servingReadinessProbe()},
		}},
	}
	service := buildModelServingService(runtimeResource, testServingGPUProfileA100)
	if got := service.Spec.Selector[modelServingProfileLabel]; got != testServingGPUProfileA100 {
		t.Fatalf("Service profile selector = %q, want gpu-a100", got)
	}
	if got := service.Spec.Ports[0].Port; got != 8088 {
		t.Fatalf("Service port = %d, want 8088", got)
	}
}

func TestBuildModelServingServiceUsesConfiguredPortBeforeProfileReady(t *testing.T) {
	t.Parallel()
	runtimeResource := newTestRuntime()
	runtimeResource.Spec.ModelServing = &runtimev1alpha1.ModelServingSpec{
		Mode: runtimev1alpha1.ServingModeAuto,
		Profiles: []runtimev1alpha1.ModelServingProfileSpec{{
			Name: testServingGPUProfile, Kind: runtimev1alpha1.ServingProfileGPU, Port: 8088,
		}},
	}
	service := buildModelServingService(runtimeResource, "")
	if got := service.Spec.Ports[0].Port; got != 8088 {
		t.Fatalf("unready Service port = %d, want configured profile port 8088", got)
	}
}

func TestModelServingDeploymentReadyRequiresCurrentGeneration(t *testing.T) {
	t.Parallel()
	deployment := buildModelServingDeployment(newTestRuntime(), runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingCPUProfile, Kind: runtimev1alpha1.ServingProfileCPU,
	}, 1)
	markDeploymentReady(deployment)
	deployment.Generation = 2
	if modelServingDeploymentReady(deployment) {
		t.Fatal("stale Deployment generation must not be considered ready")
	}
}

func TestModelServingDeploymentReadyRequiresAvailableReplicas(t *testing.T) {
	t.Parallel()
	deployment := buildModelServingDeployment(newTestRuntime(), runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingCPUProfile, Kind: runtimev1alpha1.ServingProfileCPU,
	}, 1)
	markDeploymentReady(deployment)
	deployment.Status.AvailableReplicas = 0
	if modelServingDeploymentReady(deployment) {
		t.Fatal("Deployment with no available replicas must not be considered ready")
	}
}

func TestModelServingServiceEndpointUsesClusterDomainIndependentDNS(t *testing.T) {
	t.Parallel()
	for _, providerType := range []runtimev1alpha1.ProviderType{
		runtimev1alpha1.ProviderTypeOpenAI,
		runtimev1alpha1.ProviderTypeOllama,
	} {
		runtimeResource := newTestRuntime()
		runtimeResource.Spec.Provider.Type = providerType
		runtimeResource.Spec.ModelServing = &runtimev1alpha1.ModelServingSpec{Profiles: []runtimev1alpha1.ModelServingProfileSpec{{Port: 8123}}}
		got := modelServingServiceEndpoint(runtimeResource)
		want := "http://" + modelServingServiceName(runtimeResource) + "." + runtimeResource.Namespace + ".svc:8123/v1"
		if got != want {
			t.Errorf("endpoint for %s = %q, want %q", providerType, got, want)
		}
	}
}

func TestControlledByRuntimeRequiresMatchingUID(t *testing.T) {
	t.Parallel()
	runtimeResource := newTestRuntime()
	runtimeResource.UID = types.UID("runtime-uid")
	controller := true
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{{
		APIVersion: runtimev1alpha1.GroupVersion.String(), Kind: testRuntimeKind, Name: runtimeResource.Name,
		UID: types.UID("old-runtime-uid"), Controller: &controller,
	}}}}
	if controlledByRuntime(deployment, runtimeResource) {
		t.Fatal("resource owned by an older Runtime UID must not be treated as owned by this Runtime")
	}
}

func TestModelServingReadyConditionReportsCPUFallback(t *testing.T) {
	t.Parallel()
	status := &runtimev1alpha1.TrussiumRuntimeStatus{}
	applyModelServingReadyCondition(status, 3, &runtimev1alpha1.ModelServingStatus{
		ActiveProfile:  testServingCPUProfile,
		FallbackReason: `profile "` + testServingGPUProfile + `" is not ready (Unschedulable): no device`,
	})
	condition := runtimeCondition(*status, conditionTypeModelServingReady)
	if condition == nil || condition.Status != metav1.ConditionTrue || condition.Reason != "CPUFallbackActive" {
		t.Fatalf("ModelServingReady condition = %#v, want true CPUFallbackActive", condition)
	}
}

func TestValidateModelServingProfiles(t *testing.T) {
	t.Parallel()

	device := corev1.ResourceList{"example.com/accelerator": resource.MustParse("1")}
	cpu := runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingCPUProfile, Kind: runtimev1alpha1.ServingProfileCPU,
		Container: corev1.Container{Name: modelServingServerValue, Image: testServingImage, ReadinessProbe: servingReadinessProbe()},
	}
	gpu := runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingGPUProfile, Kind: runtimev1alpha1.ServingProfileGPU,
		Container: corev1.Container{
			Name: modelServingServerValue, Image: testServingImage,
			Resources:      corev1.ResourceRequirements{Limits: device},
			ReadinessProbe: servingReadinessProbe(),
		},
	}
	tpuDRA := runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingTPUProfile, Kind: runtimev1alpha1.ServingProfileTPU,
		ResourceClaims: []corev1.PodResourceClaim{{Name: testServingTPUProfile, ResourceClaimName: ptr.To("claim")}},
		Container:      corev1.Container{Name: modelServingServerValue, Image: testServingImage, ReadinessProbe: servingReadinessProbe()},
	}
	noDeviceGPU := runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingGPUProfile, Kind: runtimev1alpha1.ServingProfileGPU,
		Container: corev1.Container{Name: modelServingServerValue, Image: testServingImage, ReadinessProbe: servingReadinessProbe()},
	}

	tests := []struct {
		name string
		spec *runtimev1alpha1.ModelServingSpec
		want string
	}{
		{name: "CPU profile", spec: &runtimev1alpha1.ModelServingSpec{Mode: runtimev1alpha1.ServingModeCPU, Profiles: []runtimev1alpha1.ModelServingProfileSpec{cpu}}},
		{name: "GPU profile with CPU fallback", spec: &runtimev1alpha1.ModelServingSpec{Mode: runtimev1alpha1.ServingModeAuto, FallbackEnabled: true, Profiles: []runtimev1alpha1.ModelServingProfileSpec{gpu, cpu}}},
		{name: "TPU profile with DRA claim", spec: &runtimev1alpha1.ModelServingSpec{Mode: runtimev1alpha1.ServingModeAccelerator, Profile: testServingTPUProfile, Profiles: []runtimev1alpha1.ModelServingProfileSpec{tpuDRA}}},
		{name: "GPU requires device request", spec: &runtimev1alpha1.ModelServingSpec{Mode: runtimev1alpha1.ServingModeAuto, Profiles: []runtimev1alpha1.ModelServingProfileSpec{noDeviceGPU}}, want: "must request a device-plugin resource or DRA ResourceClaim"},
		{name: "fallback requires CPU", spec: &runtimev1alpha1.ModelServingSpec{Mode: runtimev1alpha1.ServingModeAuto, FallbackEnabled: true, Profiles: []runtimev1alpha1.ModelServingProfileSpec{gpu}}, want: "fallback requires a CPU profile"},
		{name: "profile ports match", spec: &runtimev1alpha1.ModelServingSpec{Mode: runtimev1alpha1.ServingModeAuto, Profiles: []runtimev1alpha1.ModelServingProfileSpec{gpu, {Name: "gpu-b", Kind: runtimev1alpha1.ServingProfileGPU, Port: 9000, Container: gpu.Container}}}, want: "all profiles must use port"},
		{name: "model readiness probe required", spec: &runtimev1alpha1.ModelServingSpec{Mode: runtimev1alpha1.ServingModeCPU, Profiles: []runtimev1alpha1.ModelServingProfileSpec{{Name: testServingCPUProfile, Kind: runtimev1alpha1.ServingProfileCPU, Container: corev1.Container{Name: modelServingServerValue, Image: testServingImage}}}}, want: "requires a readinessProbe"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateModelServingProfiles(test.spec)
			if test.want == "" && err != nil {
				t.Fatalf("unexpected profile validation error: %v", err)
			}
			if test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("validation error = %v, want it to contain %q", err, test.want)
			}
		})
	}
}

func servingReadinessProbe() *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
			Path: "/health/ready", Port: intstr.FromInt32(8000),
		}},
		PeriodSeconds: 5,
	}
}

func TestBuildModelServingDeploymentCopiesProfileMetadata(t *testing.T) {
	t.Parallel()
	profile := runtimev1alpha1.ModelServingProfileSpec{
		Name: testServingCPUProfile, Kind: runtimev1alpha1.ServingProfileCPU,
		PodAnnotations: map[string]string{"example.com/model": "loaded-probe"},
		Container:      corev1.Container{Name: modelServingServerValue, Image: testServingImage},
	}
	deployment := buildModelServingDeployment(newTestRuntime(), profile, 1)
	if got := deployment.Spec.Template.Annotations["example.com/model"]; got != "loaded-probe" {
		t.Fatalf("profile annotation = %q, want loaded-probe", got)
	}
}

func TestReconcileModelServingUsesReadyCPUWhenAcceleratorIsUnschedulable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newTestScheme(t)
	runtimeResource := newTestRuntime()
	runtimeResource.UID = types.UID("serving-runtime-uid")
	runtimeResource.Spec.ModelServing = &runtimev1alpha1.ModelServingSpec{
		Mode: runtimev1alpha1.ServingModeAuto, FallbackEnabled: true,
		Profiles: []runtimev1alpha1.ModelServingProfileSpec{
			{
				Name: testServingGPUProfile, Kind: runtimev1alpha1.ServingProfileGPU,
				Container: corev1.Container{
					Name: modelServingServerValue, Image: testServingImage,
					Resources:      corev1.ResourceRequirements{Limits: corev1.ResourceList{testGPUResourceName: resource.MustParse("1")}},
					ReadinessProbe: servingReadinessProbe(),
				},
			},
			{
				Name: testServingCPUProfile, Kind: runtimev1alpha1.ServingProfileCPU,
				Container: corev1.Container{Name: modelServingServerValue, Image: testServingImage, ReadinessProbe: servingReadinessProbe()},
			},
		},
	}
	gpuDeployment := buildModelServingDeployment(runtimeResource, runtimeResource.Spec.ModelServing.Profiles[0], 1)
	cpuDeployment := buildModelServingDeployment(runtimeResource, runtimeResource.Spec.ModelServing.Profiles[1], 1)
	setRuntimeOwner(gpuDeployment, runtimeResource)
	setRuntimeOwner(cpuDeployment, runtimeResource)
	markDeploymentReady(cpuDeployment)
	gpuPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "gpu-pending", Namespace: runtimeResource.Namespace,
		Labels: modelServingProfileSelector(runtimeResource, testServingGPUProfile),
	}, Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
		Reason: "Unschedulable", Message: "0/3 nodes have an available " + testGPUResourceName + " device",
	}}}}
	cpuPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "cpu-ready", Namespace: runtimeResource.Namespace,
		Labels: modelServingProfileSelector(runtimeResource, testServingCPUProfile),
	}, Spec: corev1.PodSpec{NodeName: "cpu-node"}}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&appsv1.Deployment{}).
		WithObjects(runtimeResource, gpuDeployment, cpuDeployment, gpuPod, cpuPod).
		Build()
	reconciler := TrussiumRuntimeReconciler{Client: fakeClient, Scheme: scheme}

	observation, err := reconciler.reconcileModelServingResources(ctx, runtimeResource)
	if err != nil {
		t.Fatalf("reconcile model-serving profiles: %v", err)
	}
	if observation.status == nil || observation.status.ActiveProfile != testServingCPUProfile {
		t.Fatalf("active profile = %#v, want CPU fallback", observation.status)
	}
	if !strings.Contains(observation.status.FallbackReason, "Unschedulable") || !strings.Contains(observation.status.FallbackReason, testGPUResourceName) {
		t.Fatalf("fallback reason did not report the scheduler failure: %q", observation.status.FallbackReason)
	}
	if observation.status.Profiles[0].Scheduled {
		t.Fatal("accelerator profile should report that its Pod is not scheduled")
	}
	if observation.status.Profiles[0].Reason != "Unschedulable" {
		t.Fatalf("accelerator reason = %q, want Unschedulable", observation.status.Profiles[0].Reason)
	}
	if !observation.status.Profiles[1].Ready {
		t.Fatal("CPU fallback profile should report ready")
	}

	service := &corev1.Service{}
	if err := fakeClient.Get(ctx, client.ObjectKey{Name: modelServingServiceName(runtimeResource), Namespace: runtimeResource.Namespace}, service); err != nil {
		t.Fatalf("get model-serving Service: %v", err)
	}
	if got := service.Spec.Selector[modelServingProfileLabel]; got != testServingCPUProfile {
		t.Fatalf("Service selected profile %q, want cpu", got)
	}

	var observedGPUDeployment appsv1.Deployment
	if err := fakeClient.Get(ctx, client.ObjectKey{Name: gpuDeployment.Name, Namespace: gpuDeployment.Namespace}, &observedGPUDeployment); err != nil {
		t.Fatalf("get accelerator Deployment: %v", err)
	}
	if observedGPUDeployment.Spec.Replicas == nil || *observedGPUDeployment.Spec.Replicas != 1 {
		t.Fatalf("accelerator replicas = %v, want 1 during fallback", observedGPUDeployment.Spec.Replicas)
	}
}

func TestReconcileModelServingSwitchesToReadyAccelerator(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := newTestScheme(t)
	runtimeResource := newTestRuntime()
	runtimeResource.UID = types.UID("serving-runtime-uid")
	runtimeResource.Spec.ModelServing = &runtimev1alpha1.ModelServingSpec{
		Mode: runtimev1alpha1.ServingModeAuto, FallbackEnabled: true,
		Profiles: []runtimev1alpha1.ModelServingProfileSpec{
			{
				Name: testServingGPUProfile, Kind: runtimev1alpha1.ServingProfileGPU,
				Container: corev1.Container{Name: modelServingServerValue, Image: testServingImage, ReadinessProbe: servingReadinessProbe(), Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{testGPUResourceName: resource.MustParse("1")}}},
			},
			{
				Name: testServingCPUProfile, Kind: runtimev1alpha1.ServingProfileCPU,
				Container: corev1.Container{Name: modelServingServerValue, Image: testServingImage, ReadinessProbe: servingReadinessProbe()},
			},
		},
	}
	gpuDeployment := buildModelServingDeployment(runtimeResource, runtimeResource.Spec.ModelServing.Profiles[0], 1)
	cpuDeployment := buildModelServingDeployment(runtimeResource, runtimeResource.Spec.ModelServing.Profiles[1], 1)
	setRuntimeOwner(gpuDeployment, runtimeResource)
	setRuntimeOwner(cpuDeployment, runtimeResource)
	markDeploymentReady(gpuDeployment)
	markDeploymentReady(cpuDeployment)
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&appsv1.Deployment{}).
		WithObjects(runtimeResource, gpuDeployment, cpuDeployment).
		Build()
	reconciler := TrussiumRuntimeReconciler{Client: fakeClient, Scheme: scheme}

	observation, err := reconciler.reconcileModelServingResources(ctx, runtimeResource)
	if err != nil {
		t.Fatalf("reconcile model-serving profiles: %v", err)
	}
	if observation.status == nil || observation.status.ActiveProfile != testServingGPUProfile {
		t.Fatalf("active profile = %#v, want ready GPU profile", observation.status)
	}
	if observation.status.FallbackReason != "" {
		t.Fatalf("unexpected fallback reason %q", observation.status.FallbackReason)
	}
}

func TestReconcileModelServingPreservesCPUFallbackOnUnownedAcceleratorCollision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scheme := newTestScheme(t)
	runtimeResource := newTestRuntime()
	runtimeResource.UID = types.UID("serving-runtime-uid")
	runtimeResource.Spec.ModelServing = &runtimev1alpha1.ModelServingSpec{
		Mode: runtimev1alpha1.ServingModeAuto, FallbackEnabled: true,
		Profiles: []runtimev1alpha1.ModelServingProfileSpec{
			{Name: testServingGPUProfile, Kind: runtimev1alpha1.ServingProfileGPU,
				Container: corev1.Container{Name: modelServingServerValue, Image: testServingImage, ReadinessProbe: servingReadinessProbe(),
					Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{testGPUResourceName: resource.MustParse("1")}}}},
			{Name: testServingCPUProfile, Kind: runtimev1alpha1.ServingProfileCPU,
				Container: corev1.Container{Name: modelServingServerValue, Image: testServingImage, ReadinessProbe: servingReadinessProbe()}},
		},
	}
	gpuDeployment := buildModelServingDeployment(runtimeResource, runtimeResource.Spec.ModelServing.Profiles[0], 1)
	cpuDeployment := buildModelServingDeployment(runtimeResource, runtimeResource.Spec.ModelServing.Profiles[1], 1)
	markDeploymentReady(cpuDeployment)
	setRuntimeOwner(cpuDeployment, runtimeResource)
	cpuPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "cpu-ready", Namespace: runtimeResource.Namespace,
		Labels: modelServingProfileSelector(runtimeResource, testServingCPUProfile),
	}, Spec: corev1.PodSpec{NodeName: "cpu-node"}}
	fakeClient := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&appsv1.Deployment{}).
		WithObjects(runtimeResource, gpuDeployment, cpuDeployment, cpuPod).Build()
	reconciler := TrussiumRuntimeReconciler{Client: fakeClient, Scheme: scheme}

	observation, err := reconciler.reconcileModelServingResources(ctx, runtimeResource)
	if err != nil {
		t.Fatalf("reconcile model-serving profiles: %v", err)
	}
	if observation.status.ActiveProfile != testServingCPUProfile {
		t.Fatalf("active profile = %q, want CPU fallback", observation.status.ActiveProfile)
	}
	if observation.status.Profiles[0].Reason != "ResourceOwnershipConflict" {
		t.Fatalf("GPU profile reason = %q, want ResourceOwnershipConflict", observation.status.Profiles[0].Reason)
	}
	var preserved appsv1.Deployment
	if err := fakeClient.Get(ctx, client.ObjectKeyFromObject(gpuDeployment), &preserved); err != nil {
		t.Fatalf("unowned colliding Deployment was removed: %v", err)
	}
}

func markDeploymentReady(deployment *appsv1.Deployment) {
	wanted := int32(1)
	deployment.Generation = 1
	deployment.Status.ObservedGeneration = 1
	deployment.Status.UpdatedReplicas = wanted
	deployment.Status.ReadyReplicas = wanted
	deployment.Status.AvailableReplicas = wanted
}

func setRuntimeOwner(object metav1.Object, runtimeResource *runtimev1alpha1.TrussiumRuntime) {
	controller := true
	object.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: runtimev1alpha1.GroupVersion.String(),
		Kind:       testRuntimeKind, Name: runtimeResource.Name, UID: runtimeResource.UID,
		Controller: &controller,
	}})
}
