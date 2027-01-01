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
	"fmt"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	runtimev1alpha1 "github.com/trussiumhq/trussium-operator/api/v1alpha1"
)

const (
	mcpSandboxDefaultRepo       = "ghcr.io/trussiumhq/trussium-mcp-sandbox"
	mcpSandboxDefaultTag        = "v0.21.2"
	mcpSandboxContainerName     = "mcp-sandbox"
	mcpSandboxHTTPPort          = int32(8080)
	mcpSandboxDefaultSecretName = "trussium-mcp-sandbox"
	mcpSandboxDefaultSecretKey  = "token"
	mcpSandboxWorkspaceMount    = "/workspace"
	mcpSandboxTLSSecretVolume   = "mcp-sandbox-tls"
	mcpSandboxTLSMount          = "/etc/trussium/mcp-sandbox/tls"
	tlsCertSecretKey            = "tls.crt"
	tlsKeySecretKey             = "tls.key"
	mcpSandboxStateMount        = "/var/lib/trussium-mcp-sandbox"
	mcpSandboxStatePath         = mcpSandboxStateMount + "/approval-nonces.sqlite3"
)

func mcpSandboxName(runtimeResource *runtimev1alpha1.TrussiumRuntime) string {
	return fmt.Sprintf("%s-mcp-sandbox", runtimeResource.Name)
}

func mcpSandboxSelectorLabels(runtimeResource *runtimev1alpha1.TrussiumRuntime) map[string]string {
	return map[string]string{
		labelAppName:     "trussium-mcp-sandbox",
		labelAppInstance: runtimeResource.Name,
	}
}

func mcpSandboxLabels(runtimeResource *runtimev1alpha1.TrussiumRuntime) map[string]string {
	return map[string]string{
		labelAppName:      "trussium-mcp-sandbox",
		labelAppInstance:  runtimeResource.Name,
		labelAppComponent: "mcp-sandbox",
		labelAppManagedBy: managedByOperator,
	}
}

func desiredMCPSandboxPort(spec *runtimev1alpha1.MCPSandboxSpec) int32 {
	if spec != nil && spec.Port != nil {
		return *spec.Port
	}
	return mcpSandboxHTTPPort
}

func desiredMCPSandboxImage(spec *runtimev1alpha1.MCPSandboxSpec) (string, corev1.PullPolicy) {
	if spec != nil && spec.Image != nil {
		policy := spec.Image.PullPolicy
		if policy == "" {
			policy = corev1.PullIfNotPresent
		}
		return runtimeImage(*spec.Image), policy
	}
	return mcpSandboxDefaultRepo + ":" + mcpSandboxDefaultTag, corev1.PullIfNotPresent
}

func desiredMCPSandboxSecretRef(spec *runtimev1alpha1.MCPSandboxSpec) (string, string) {
	if spec != nil && spec.SecretRef != nil {
		return spec.SecretRef.Name, spec.SecretRef.Key
	}
	return mcpSandboxDefaultSecretName, mcpSandboxDefaultSecretKey
}

func mcpSandboxUsesTLS(spec *runtimev1alpha1.MCPSandboxSpec) bool {
	return spec != nil && spec.TLS != nil
}

func mcpSandboxScheme(spec *runtimev1alpha1.MCPSandboxSpec) string {
	if mcpSandboxUsesTLS(spec) {
		return "https"
	}
	return "http"
}

func mcpSandboxServiceURL(runtimeResource *runtimev1alpha1.TrussiumRuntime) string {
	spec := runtimeResource.Spec.MCPSandbox
	return fmt.Sprintf("%s://%s.%s.svc.cluster.local:%d/v1/mcp", mcpSandboxScheme(spec), mcpSandboxName(runtimeResource), runtimeResource.Namespace, desiredMCPSandboxPort(spec))
}

func mcpSandboxNetworkPolicyEnabled(spec *runtimev1alpha1.MCPSandboxSpec) bool {
	if spec != nil && spec.NetworkPolicy != nil && spec.NetworkPolicy.Enabled != nil {
		return *spec.NetworkPolicy.Enabled
	}
	return true
}

func buildMCPSandboxDeployment(runtimeResource *runtimev1alpha1.TrussiumRuntime) *appsv1.Deployment {
	spec := runtimeResource.Spec.MCPSandbox
	name := mcpSandboxName(runtimeResource)
	labels := mcpSandboxLabels(runtimeResource)
	selector := mcpSandboxSelectorLabels(runtimeResource)
	image, pullPolicy := desiredMCPSandboxImage(spec)
	secretName, secretKey := desiredMCPSandboxSecretRef(spec)

	env := []corev1.EnvVar{
		{Name: "WORKSPACE_ROOT", Value: mcpSandboxWorkspaceMount},
		{Name: "SANDBOX_NODE_ID", Value: name},
		{
			Name: mcpSandboxTokenEnvName,
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
					Key:                  secretKey,
				},
			},
		},
	}
	if spec != nil && spec.ScreenshotMaxDim != nil {
		env = append(env, corev1.EnvVar{
			Name:  "SCREENSHOT_MAX_DIM",
			Value: strconv.FormatInt(int64(*spec.ScreenshotMaxDim), 10),
		})
	}
	volumes := []corev1.Volume{
		{Name: "workspace", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
	}
	volumeMounts := []corev1.VolumeMount{{Name: "workspace", MountPath: mcpSandboxWorkspaceMount}}
	if mcpSandboxUsesTLS(spec) {
		tls := spec.TLS
		env = append(env,
			corev1.EnvVar{Name: "SANDBOX_TLS_CERTFILE", Value: mcpSandboxTLSMount + "/" + tlsCertSecretKey},
			corev1.EnvVar{Name: "SANDBOX_TLS_KEYFILE", Value: mcpSandboxTLSMount + "/" + tlsKeySecretKey},
		)
		volumes = append(volumes, corev1.Volume{Name: mcpSandboxTLSSecretVolume, VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: tls.ServerSecretRef.Name,
				Items: []corev1.KeyToPath{
					{Key: tlsCertSecretKey, Path: tlsCertSecretKey},
					{Key: tlsKeySecretKey, Path: tlsKeySecretKey},
				},
				DefaultMode: ptr.To(int32(0440)),
			},
		}})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{Name: mcpSandboxTLSSecretVolume, MountPath: mcpSandboxTLSMount, ReadOnly: true})
	}
	var approvalSecretAdded bool
	if spec != nil && spec.ApprovalState != nil && spec.ApprovalState.Enabled {
		state := spec.ApprovalState
		if state.SecretRef != nil {
			env = append(env, corev1.EnvVar{
				Name: envSandboxFleetApprovalSecret,
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: state.SecretRef.Name}, Key: state.SecretRef.Key,
				}},
			})
			approvalSecretAdded = true
		}
		claimName := state.ExistingClaim
		if claimName == "" {
			claimName = mcpSandboxApprovalStateClaimName(runtimeResource)
		}
		env = append(env, corev1.EnvVar{Name: "SANDBOX_APPROVAL_STATE_PATH", Value: mcpSandboxStatePath})
		volumes = append(volumes, corev1.Volume{Name: "approval-state", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claimName},
		}})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{Name: "approval-state", MountPath: mcpSandboxStateMount})
	}
	if !approvalSecretAdded {
		if approvalRef := harnessFleetApprovalSecretRef(runtimeResource); approvalRef != nil {
			env = append(env, corev1.EnvVar{
				Name: envSandboxFleetApprovalSecret,
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: approvalRef.Name}, Key: approvalRef.Key,
				}},
			})
		}
	}

	var resources corev1.ResourceRequirements
	if spec != nil {
		resources = spec.Resources
	}
	strategy := appsv1.DeploymentStrategy{}
	if spec != nil && spec.ApprovalState != nil && spec.ApprovalState.Enabled {
		strategy.Type = appsv1.RecreateDeploymentStrategyType
	}

	probe := &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			HTTPGet: &corev1.HTTPGetAction{
				Path: healthLivePath,
				Port: intstr.FromString(runtimeHTTPPortName),
				Scheme: func() corev1.URIScheme {
					if mcpSandboxUsesTLS(spec) {
						return corev1.URISchemeHTTPS
					}
					return corev1.URISchemeHTTP
				}(),
			},
		},
		PeriodSeconds:    10,
		TimeoutSeconds:   2,
		FailureThreshold: 3,
	}

	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: runtimeResource.Namespace,
			Labels:    labels,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(int32(1)),
			Strategy: strategy,
			Selector: &metav1.LabelSelector{MatchLabels: selector},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: selector},
				Spec: corev1.PodSpec{
					AutomountServiceAccountToken: ptr.To(false),
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot: ptr.To(true),
						RunAsUser:    ptr.To(runtimeUserID),
						RunAsGroup:   ptr.To(runtimeGroupID),
						FSGroup:      ptr.To(runtimeGroupID),
						SeccompProfile: &corev1.SeccompProfile{
							Type: corev1.SeccompProfileTypeRuntimeDefault,
						},
					},
					Containers: []corev1.Container{
						{
							Name:            mcpSandboxContainerName,
							Image:           image,
							ImagePullPolicy: pullPolicy,
							SecurityContext: &corev1.SecurityContext{
								AllowPrivilegeEscalation: ptr.To(false),
								Capabilities: &corev1.Capabilities{
									Drop: []corev1.Capability{capabilityAll},
								},
							},
							Ports: []corev1.ContainerPort{
								{
									Name:          runtimeHTTPPortName,
									ContainerPort: mcpSandboxHTTPPort,
									Protocol:      corev1.ProtocolTCP,
								},
							},
							Env:            env,
							LivenessProbe:  probe,
							ReadinessProbe: probe,
							Resources:      resources,
							VolumeMounts:   volumeMounts,
						},
					},
					Volumes: volumes,
				},
			},
		},
	}
}

func mcpSandboxApprovalStateClaimName(runtimeResource *runtimev1alpha1.TrussiumRuntime) string {
	return mcpSandboxName(runtimeResource) + "-approval-state"
}

func buildMCPSandboxApprovalStatePVC(runtimeResource *runtimev1alpha1.TrussiumRuntime) (*corev1.PersistentVolumeClaim, error) {
	state := runtimeResource.Spec.MCPSandbox.ApprovalState
	size := state.Size
	if size == "" {
		size = "1Gi"
	}
	quantity, err := resource.ParseQuantity(size)
	if err != nil {
		return nil, fmt.Errorf("invalid MCP sandbox approval-state storage size %q: %w", size, err)
	}
	claim := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name: mcpSandboxApprovalStateClaimName(runtimeResource), Namespace: runtimeResource.Namespace,
			Labels:      mcpSandboxLabels(runtimeResource),
			Annotations: map[string]string{"runtime.trussium.io/retain-approval-state": "true"},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: quantity}},
		},
	}
	if state.StorageClassName != nil && *state.StorageClassName != "" {
		claim.Spec.StorageClassName = state.StorageClassName
	}
	return claim, nil
}

func buildMCPSandboxService(runtimeResource *runtimev1alpha1.TrussiumRuntime) *corev1.Service {
	port := desiredMCPSandboxPort(runtimeResource.Spec.MCPSandbox)
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      mcpSandboxName(runtimeResource),
			Namespace: runtimeResource.Namespace,
			Labels:    mcpSandboxLabels(runtimeResource),
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: mcpSandboxSelectorLabels(runtimeResource),
			Ports: []corev1.ServicePort{
				{
					Name:       runtimeHTTPPortName,
					Port:       port,
					TargetPort: intstr.FromString(runtimeHTTPPortName),
					Protocol:   corev1.ProtocolTCP,
				},
			},
		},
	}
}

func buildMCPSandboxNetworkPolicy(runtimeResource *runtimev1alpha1.TrussiumRuntime) *networkingv1.NetworkPolicy {
	tcp := corev1.ProtocolTCP
	udp := corev1.ProtocolUDP
	sandboxPort := intstr.FromInt32(mcpSandboxHTTPPort)
	httpPort := intstr.FromInt32(80)
	httpsPort := intstr.FromInt32(443)
	dnsPort := intstr.FromInt32(53)

	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      mcpSandboxName(runtimeResource),
			Namespace: runtimeResource.Namespace,
			Labels:    mcpSandboxLabels(runtimeResource),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: mcpSandboxSelectorLabels(runtimeResource),
			},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					From: []networkingv1.NetworkPolicyPeer{
						{
							PodSelector: &metav1.LabelSelector{
								MatchLabels: runtimeSelectorLabels(runtimeResource),
							},
						},
						{
							PodSelector: &metav1.LabelSelector{
								MatchLabels: harnessSelectorLabels(runtimeResource),
							},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &sandboxPort},
					},
				},
			},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{
						{
							IPBlock: &networkingv1.IPBlock{
								CIDR: "0.0.0.0/0",
								Except: []string{
									"169.254.169.254/32",
									"10.0.0.0/8",
									"172.16.0.0/12",
									"192.168.0.0/16",
								},
							},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &httpPort},
						{Protocol: &tcp, Port: &httpsPort},
					},
				},
				{
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &udp, Port: &dnsPort},
						{Protocol: &tcp, Port: &dnsPort},
					},
				},
			},
		},
	}
}
