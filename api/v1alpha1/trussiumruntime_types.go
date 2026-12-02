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

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ProviderType identifies a provider implementation supported by Trussium.
type ProviderType string

const (
	// ProviderTypeOpenAI selects the OpenAI provider adapter.
	ProviderTypeOpenAI ProviderType = "openai"

	// ProviderTypeOllama selects the Ollama provider adapter.
	ProviderTypeOllama ProviderType = "ollama"
)

// NamedReference identifies a namespaced Kubernetes object by name.
type NamedReference struct {
	// Name is the name of the referenced object in the TrussiumRuntime namespace.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	Name string `json:"name"`
}

// SecretKeyReference identifies a key in a namespaced Kubernetes Secret.
type SecretKeyReference struct {
	// Name is the Secret name in the TrussiumRuntime namespace.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	Name string `json:"name"`

	// Key is the key containing the credential value.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9._-]+$`
	Key string `json:"key"`
}

// +kubebuilder:validation:XValidation:rule="has(self.tag) != has(self.digest)",message="exactly one of tag or digest must be specified"

// RuntimeImageSpec defines the Trussium runtime container image.
type RuntimeImageSpec struct {
	// Repository is the container image repository without a tag or digest.
	//
	// Example: ghcr.io/trussiumhq/trussium
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`
	Repository string `json:"repository"`

	// Tag is an immutable or versioned image tag.
	//
	// Exactly one of tag or digest must be supplied.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`
	Tag *string `json:"tag,omitempty"`

	// Digest is a SHA-256 OCI image digest.
	//
	// Exactly one of tag or digest must be supplied.
	// +optional
	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	Digest *string `json:"digest,omitempty"`

	// PullPolicy controls when Kubernetes pulls the runtime image.
	// +optional
	// +kubebuilder:default=IfNotPresent
	// +kubebuilder:validation:Enum=Always;IfNotPresent;Never
	PullPolicy corev1.PullPolicy `json:"pullPolicy,omitempty"`
}

// ProviderSpec defines the AI provider used by the runtime.
type ProviderSpec struct {
	// Type selects the provider adapter.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=openai;ollama
	Type ProviderType `json:"type"`

	// Model identifies the model requested from the provider.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	Model string `json:"model"`

	// BaseURL overrides the provider API endpoint.
	//
	// It is commonly used for Ollama and OpenAI-compatible private endpoints.
	// +optional
	// +kubebuilder:validation:Format=uri
	// +kubebuilder:validation:MaxLength=2048
	BaseURL *string `json:"baseURL,omitempty"`

	// CredentialsSecretRef references the Secret key containing provider
	// credentials.
	//
	// Credential values must never be embedded in the custom resource.
	// +optional
	CredentialsSecretRef *SecretKeyReference `json:"credentialsSecretRef,omitempty"`
}

// RuntimeSettingsSpec defines optional Trussium runtime overrides.
//
// Omitted fields use the defaults owned by the selected Trussium runtime
// release.
type RuntimeSettingsSpec struct {
	// ProviderRequestTimeoutSeconds limits a complete provider request.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=3600
	ProviderRequestTimeoutSeconds *int32 `json:"providerRequestTimeoutSeconds,omitempty"`

	// StreamIdleTimeoutSeconds limits the wait between provider stream events.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=3600
	StreamIdleTimeoutSeconds *int32 `json:"streamIdleTimeoutSeconds,omitempty"`

	// ShutdownDrainTimeoutSeconds limits active-workload draining during
	// graceful shutdown.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=3600
	ShutdownDrainTimeoutSeconds *int32 `json:"shutdownDrainTimeoutSeconds,omitempty"`
}

// RuntimeServiceSpec defines the Kubernetes Service exposed for a runtime.
type RuntimeServiceSpec struct {
	// Type is the Kubernetes Service type.
	// +optional
	// +kubebuilder:default=ClusterIP
	// +kubebuilder:validation:Enum=ClusterIP;NodePort;LoadBalancer
	Type corev1.ServiceType `json:"type,omitempty"`

	// Port is the Service port used to expose the Trussium HTTP API.
	// +optional
	// +kubebuilder:default=9000
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port,omitempty"`
}

// RuntimeNetworkPolicyIngressRule defines an explicit source that may reach
// the runtime HTTP Service port.
type RuntimeNetworkPolicyIngressRule struct {
	// NamespaceSelector selects namespaces containing allowed clients.
	//
	// Use the immutable kubernetes.io/metadata.name namespace label when a
	// specific namespace should be allowed.
	NamespaceSelector metav1.LabelSelector `json:"namespaceSelector"`

	// PodSelector optionally narrows allowed clients within the selected
	// namespaces. When omitted, every Pod in a selected namespace is allowed.
	// +optional
	PodSelector *metav1.LabelSelector `json:"podSelector,omitempty"`
}

// RuntimeNetworkPolicySpec configures optional network isolation for runtime
// Pods. Egress remains unrestricted so runtime Pods can resolve DNS and reach
// their configured provider endpoints.
//
// +kubebuilder:validation:XValidation:rule="!self.enabled || size(self.ingress) > 0",message="at least one ingress rule is required when networkPolicy.enabled is true"
type RuntimeNetworkPolicySpec struct {
	// Enabled controls whether the operator reconciles a NetworkPolicy for this
	// runtime. It is disabled by default to preserve existing connectivity.
	// +optional
	// +kubebuilder:default=false
	Enabled bool `json:"enabled,omitempty"`

	// Ingress defines the explicit client sources allowed to reach the runtime
	// Service port when network policy is enabled.
	// +optional
	// +listType=atomic
	Ingress []RuntimeNetworkPolicyIngressRule `json:"ingress,omitempty"`
}

// RuntimeAutoscalingSpec configures optional CPU-based autoscaling for a
// runtime Deployment.
//
// +kubebuilder:validation:XValidation:rule="self.maxReplicas >= self.minReplicas",message="maxReplicas must be greater than or equal to minReplicas"
type RuntimeAutoscalingSpec struct {
	// Enabled controls whether the operator reconciles a HorizontalPodAutoscaler.
	// +optional
	// +kubebuilder:default=false
	Enabled bool `json:"enabled,omitempty"`

	// MinReplicas is the lower replica bound enforced by the autoscaler.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	MinReplicas int32 `json:"minReplicas,omitempty"`

	// MaxReplicas is the upper replica bound enforced by the autoscaler.
	// +optional
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	MaxReplicas int32 `json:"maxReplicas,omitempty"`

	// TargetCPUUtilizationPercentage is the average CPU utilization target.
	// +optional
	// +kubebuilder:default=80
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	TargetCPUUtilizationPercentage int32 `json:"targetCPUUtilizationPercentage,omitempty"`
}

// PodMetadataSpec defines additional metadata applied to runtime Pods.
type PodMetadataSpec struct {
	// Labels are additional labels applied to the runtime Pod template.
	//
	// Operator-owned identity labels cannot be overridden.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// Annotations are additional annotations applied to the runtime Pod template.
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

// SchedulingSpec defines supported Kubernetes scheduling controls.
type SchedulingSpec struct {
	// NodeSelector constrains runtime Pods to nodes matching these labels.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// Tolerations configure Pod scheduling onto tainted nodes.
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// Affinity configures Pod affinity, anti-affinity, and node affinity.
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`
}

// MCPSandboxNetworkPolicySpec configures ingress/egress isolation for the MCP sandbox.
type MCPSandboxNetworkPolicySpec struct {
	// Enabled creates a NetworkPolicy isolating the MCP sandbox when true (default true).
	// +optional
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled,omitempty"`
}

// MCPSandboxSpec defines an optional containerized trussium-mcp-sandbox sidecar deployment.
type MCPSandboxSpec struct {
	// Enabled deploys trussium-mcp-sandbox alongside the Trussium runtime when true.
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// Image overrides the MCP sandbox container image (defaults to ghcr.io/trussiumhq/trussium-mcp-sandbox:v0.1.1).
	// +optional
	Image *RuntimeImageSpec `json:"image,omitempty"`

	// Port configures the ClusterIP Service port exposed for the MCP sandbox (default 8080).
	// +optional
	// +kubebuilder:default=8080
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port *int32 `json:"port,omitempty"`

	// SecretRef references the Secret key providing MCP_SANDBOX_TOKEN.
	// +optional
	SecretRef *SecretKeyReference `json:"secretRef,omitempty"`

	// ScreenshotMaxDim sets SCREENSHOT_MAX_DIM for downscaling high-DPI PNG screenshots.
	// +optional
	// +kubebuilder:validation:Minimum=64
	// +kubebuilder:validation:Maximum=8192
	ScreenshotMaxDim *int32 `json:"screenshotMaxDim,omitempty"`

	// Resources defines compute resource requirements for the MCP sandbox container.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// NetworkPolicy configures optional NetworkPolicy isolation for MCP sandbox Pods.
	// +optional
	NetworkPolicy *MCPSandboxNetworkPolicySpec `json:"networkPolicy,omitempty"`
}

// TrussiumRuntimeSpec defines the desired state of a Trussium runtime.
type TrussiumRuntimeSpec struct {
	// Image selects the released Trussium runtime container image.
	// +kubebuilder:validation:Required
	Image RuntimeImageSpec `json:"image"`

	// Replicas is the desired number of runtime pods.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	Replicas *int32 `json:"replicas,omitempty"`

	// ImagePullSecrets references Secrets used to pull runtime images.
	//
	// References are resolved in the TrussiumRuntime namespace.
	// +optional
	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=name
	ImagePullSecrets []NamedReference `json:"imagePullSecrets,omitempty"`

	// Provider selects the AI provider and model.
	// +kubebuilder:validation:Required
	Provider ProviderSpec `json:"provider"`

	// Runtime contains optional runtime configuration overrides.
	// +optional
	Runtime *RuntimeSettingsSpec `json:"runtime,omitempty"`

	// Service defines the Kubernetes Service exposed for the runtime.
	// +optional
	// +kubebuilder:default={}
	Service RuntimeServiceSpec `json:"service,omitempty"`

	// NetworkPolicy configures optional ingress isolation for runtime Pods.
	// +optional
	NetworkPolicy *RuntimeNetworkPolicySpec `json:"networkPolicy,omitempty"`

	// Autoscaling configures optional CPU-based autoscaling for the runtime.
	// +optional
	Autoscaling *RuntimeAutoscalingSpec `json:"autoscaling,omitempty"`

	// Resources defines runtime-container compute resource requirements.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// PodMetadata defines additional labels and annotations applied to runtime Pods.
	// +optional
	PodMetadata *PodMetadataSpec `json:"podMetadata,omitempty"`

	// Scheduling defines supported Kubernetes scheduling controls.
	// +optional
	Scheduling *SchedulingSpec `json:"scheduling,omitempty"`

	// MCPSandbox configures an optional containerized trussium-mcp-sandbox deployment.
	// +optional
	MCPSandbox *MCPSandboxSpec `json:"mcpSandbox,omitempty"`
}

// TrussiumRuntimeStatus defines the observed state of TrussiumRuntime.
type TrussiumRuntimeStatus struct {
	// ObservedGeneration is the most recent TrussiumRuntime generation
	// observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// ReadyReplicas is the number of ready runtime replicas.
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// AvailableReplicas is the number of available runtime replicas.
	// +optional
	AvailableReplicas int32 `json:"availableReplicas,omitempty"`

	// DesiredImage is the fully rendered runtime image requested by the
	// current TrussiumRuntime specification.
	// +optional
	DesiredImage string `json:"desiredImage,omitempty"`

	// CurrentImage is the runtime image currently configured on the managed
	// Deployment.
	// +optional
	CurrentImage string `json:"currentImage,omitempty"`

	// LastSuccessfulImage is the runtime image whose Deployment rollout most
	// recently completed successfully.
	// +optional
	LastSuccessfulImage string `json:"lastSuccessfulImage,omitempty"`

	// Endpoint is the internal Kubernetes Service endpoint for the runtime.
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// Conditions represent the latest available observations of the runtime.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=truntime
// +kubebuilder:printcolumn:name="Ready",type="integer",JSONPath=".status.readyReplicas"
// +kubebuilder:printcolumn:name="Desired",type="integer",JSONPath=".spec.replicas"
// +kubebuilder:printcolumn:name="Provider",type="string",JSONPath=".spec.provider.type"
// +kubebuilder:printcolumn:name="Model",type="string",JSONPath=".spec.provider.model"
// +kubebuilder:printcolumn:name="Version",type="string",JSONPath=".spec.image.tag"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// TrussiumRuntime declares a Trussium runtime instance.
type TrussiumRuntime struct {
	metav1.TypeMeta `json:",inline"`

	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec defines the desired runtime configuration.
	// +kubebuilder:validation:Required
	Spec TrussiumRuntimeSpec `json:"spec"`

	// Status reports the observed runtime state.
	// +optional
	Status TrussiumRuntimeStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TrussiumRuntimeList contains a list of TrussiumRuntime resources.
type TrussiumRuntimeList struct {
	metav1.TypeMeta `json:",inline"`

	metav1.ListMeta `json:"metadata,omitempty"`

	Items []TrussiumRuntime `json:"items"`
}
