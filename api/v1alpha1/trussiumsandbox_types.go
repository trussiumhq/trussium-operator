package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TrussiumSandboxSpec defines the desired state of an isolated per-project sandbox.
type TrussiumSandboxSpec struct {
	// ProjectID links this sandbox to a Trussium project or session.
	ProjectID string `json:"projectId"`

	// OwnerUID identifies the tenant owning this sandbox.
	OwnerUID string `json:"ownerUid,omitempty"`

	// RepoURL is the Git repository cloned into WORKSPACE_ROOT on startup.
	RepoURL string `json:"repoUrl,omitempty"`

	// Branch is the Git branch checked out on startup (defaults to main).
	Branch string `json:"branch,omitempty"`

	// GitTokenSecretRef references the Secret key providing GIT_TOKEN for private repository clones.
	// +optional
	GitTokenSecretRef *SecretKeyReference `json:"gitTokenSecretRef,omitempty"`

	// IdleTimeoutSeconds controls automatic scale-to-zero / cleanup after inactivity.
	IdleTimeoutSeconds int32 `json:"idleTimeoutSeconds,omitempty"`

	// EnforceNetworkPolicy restricts cross-tenant lateral traffic.
	EnforceNetworkPolicy bool `json:"enforceNetworkPolicy,omitempty"`

	// HarnessRef references the Trussium Harness instance allowed to connect to this sandbox.
	// +optional
	HarnessRef *NamedReference `json:"harnessRef,omitempty"`

	// TokenSecretRef references the Secret key providing MCP_SANDBOX_TOKEN.
	// +optional
	TokenSecretRef *SecretKeyReference `json:"tokenSecretRef,omitempty"`

	// ApprovalSecretRef references the Secret key providing SANDBOX_FLEET_APPROVAL_SECRET.
	// +optional
	ApprovalSecretRef *SecretKeyReference `json:"approvalSecretRef,omitempty"`

	// TLS configures HTTPS on this Sandbox using the referenced server Secret.
	// The certificate SAN must include <sandbox-name>.<namespace>.svc.cluster.local.
	// +optional
	TLS *TrussiumSandboxTLSSpec `json:"tls,omitempty"`

	// AllowInsecureHTTP explicitly acknowledges plaintext Harness-to-Sandbox
	// traffic when this Sandbox is registered to a Harness without TLS.
	// Defaults to false.
	// +optional
	AllowInsecureHTTP bool `json:"allowInsecureHTTP,omitempty"`
}

// TrussiumSandboxTLSSpec configures the standalone Sandbox HTTPS listener.
// Trust for its certificate must be configured on the referenced Harness.
type TrussiumSandboxTLSSpec struct {
	// ServerSecretRef references a Secret with standard tls.crt and tls.key keys.
	// +kubebuilder:validation:Required
	ServerSecretRef NamedReference `json:"serverSecretRef"`
}

// TrussiumSandboxStatus defines the observed state of TrussiumSandbox.
type TrussiumSandboxStatus struct {
	// Phase reports Provisioning, Ready, Sleeping, or Terminated.
	Phase string `json:"phase,omitempty"`

	// EndpointURL is the internal MCP sandbox URL.
	EndpointURL string `json:"endpointUrl,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// TrussiumSandbox is the Schema for isolated per-project agent sandboxes.
type TrussiumSandbox struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TrussiumSandboxSpec   `json:"spec,omitempty"`
	Status TrussiumSandboxStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TrussiumSandboxList contains a list of TrussiumSandbox.
type TrussiumSandboxList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TrussiumSandbox `json:"items"`
}
