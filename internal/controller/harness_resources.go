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
	harnessDefaultRepo     = "ghcr.io/trussiumhq/trussium-agent-harness"
	harnessDefaultTag      = "v0.48.0"
	harnessContainerName   = "harness"
	harnessHTTPPort        = int32(8787)
	harnessDataVolumeName  = "data"
	harnessTmpVolumeName   = "tmp"
	harnessDataMount       = "/var/lib/trussium-harness"
	harnessDBPath          = harnessDataMount + "/harness.db"
	harnessFleetFilePath   = harnessDataMount + "/fleet_nodes.json"
	harnessTmpMount        = "/tmp"
	mcpSandboxTokenEnvName = "MCP_SANDBOX_TOKEN"
	harnessSeedScript      = `import json, os, tempfile
path = os.environ["TRUSSIUM_HARNESS_FLEET_FILE"]
node_id = os.environ["MCP_SANDBOX_NODE_ID"]
data = {}
if os.path.exists(path):
    with open(path, "r", encoding="utf-8") as f:
        data = json.load(f)
data[node_id] = {
    "node_id": node_id,
    "mcp_url": os.environ["MCP_SANDBOX_URL"],
    "mcp_token": os.environ["MCP_SANDBOX_TOKEN"],
    "approval_secret": os.environ.get("FLEET_APPROVAL_SECRET", ""),
    "tags": ["kubernetes"],
    "policy": "ask-first",
    "online": False,
    "last_seen": None,
    "capabilities": [],
}
os.makedirs(os.path.dirname(path), exist_ok=True)
fd, tmp = tempfile.mkstemp(dir=os.path.dirname(path))
try:
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        json.dump(data, f, indent=2)
    os.chmod(tmp, 0o600)
    os.replace(tmp, path)
except Exception:
    if os.path.exists(tmp):
        os.unlink(tmp)
    raise
`
)

const harnessAppName = "trussium-agent-harness"

func harnessName(runtimeResource *runtimev1alpha1.TrussiumRuntime) string {
	return fmt.Sprintf("%s-harness", runtimeResource.Name)
}

func harnessSelectorLabels(runtimeResource *runtimev1alpha1.TrussiumRuntime) map[string]string {
	return map[string]string{
		labelAppName:     harnessAppName,
		labelAppInstance: runtimeResource.Name,
	}
}

func harnessLabels(runtimeResource *runtimev1alpha1.TrussiumRuntime) map[string]string {
	return map[string]string{
		labelAppName:      harnessAppName,
		labelAppInstance:  runtimeResource.Name,
		labelAppComponent: "harness",
		labelAppManagedBy: managedByOperator,
	}
}

func desiredHarnessPort(spec *runtimev1alpha1.HarnessSpec) int32 {
	if spec != nil && spec.Port != nil {
		return *spec.Port
	}
	return harnessHTTPPort
}

func desiredHarnessImage(spec *runtimev1alpha1.HarnessSpec) (string, corev1.PullPolicy) {
	if spec != nil && spec.Image != nil {
		policy := spec.Image.PullPolicy
		if policy == "" {
			policy = corev1.PullIfNotPresent
		}
		return runtimeImage(*spec.Image), policy
	}
	return harnessDefaultRepo + ":" + harnessDefaultTag, corev1.PullIfNotPresent
}

func harnessNetworkPolicyEnabled(spec *runtimev1alpha1.HarnessSpec) bool {
	if spec != nil && spec.NetworkPolicy != nil && spec.NetworkPolicy.Enabled != nil {
		return *spec.NetworkPolicy.Enabled
	}
	return true
}

func harnessDataClaimName(runtimeResource *runtimev1alpha1.TrussiumRuntime) string {
	return harnessName(runtimeResource) + "-data"
}

func buildHarnessDataPVC(runtimeResource *runtimev1alpha1.TrussiumRuntime) (*corev1.PersistentVolumeClaim, error) {
	persistence := runtimeResource.Spec.Harness.Persistence
	size := persistence.Size
	if size == "" {
		size = "1Gi"
	}
	quantity, err := resource.ParseQuantity(size)
	if err != nil {
		return nil, fmt.Errorf("invalid harness persistence storage size %q: %w", size, err)
	}
	claim := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      harnessDataClaimName(runtimeResource),
			Namespace: runtimeResource.Namespace,
			Labels:    harnessLabels(runtimeResource),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: quantity}},
		},
	}
	if persistence.StorageClassName != nil && *persistence.StorageClassName != "" {
		claim.Spec.StorageClassName = persistence.StorageClassName
	}
	return claim, nil
}

func harnessFleetApprovalSecretRef(runtimeResource *runtimev1alpha1.TrussiumRuntime) *runtimev1alpha1.SecretKeyReference {
	if runtimeResource.Spec.Harness != nil && runtimeResource.Spec.Harness.Fleet != nil && runtimeResource.Spec.Harness.Fleet.ApprovalSecretRef != nil {
		return runtimeResource.Spec.Harness.Fleet.ApprovalSecretRef
	}
	if runtimeResource.Spec.MCPSandbox != nil && runtimeResource.Spec.MCPSandbox.ApprovalState != nil && runtimeResource.Spec.MCPSandbox.ApprovalState.SecretRef != nil {
		return runtimeResource.Spec.MCPSandbox.ApprovalState.SecretRef
	}
	return nil
}

func buildHarnessDeployment(runtimeResource *runtimev1alpha1.TrussiumRuntime) *appsv1.Deployment {
	spec := runtimeResource.Spec.Harness
	name := harnessName(runtimeResource)
	labels := harnessLabels(runtimeResource)
	selector := harnessSelectorLabels(runtimeResource)
	image, pullPolicy := desiredHarnessImage(spec)

	env := []corev1.EnvVar{
		{
			Name:  "TRUSSIUM_URL",
			Value: fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", runtimeResource.Name, runtimeResource.Namespace, desiredServicePort(runtimeResource)),
		},
		{
			Name:  "TRUSSIUM_HARNESS_DB",
			Value: harnessDBPath,
		},
		{
			Name:  "TRUSSIUM_HARNESS_FLEET_FILE",
			Value: harnessFleetFilePath,
		},
	}
	if spec != nil && spec.CodingModel != "" {
		env = append(env, corev1.EnvVar{
			Name:  "TRUSSIUM_CODING_MODEL",
			Value: spec.CodingModel,
		})
	}
	if spec != nil && spec.VisionModel != "" {
		env = append(env, corev1.EnvVar{
			Name:  "TRUSSIUM_VISION_MODEL",
			Value: spec.VisionModel,
		})
	}
	if sandbox := runtimeResource.Spec.MCPSandbox; sandbox != nil && sandbox.Enabled {
		secretName, secretKey := desiredMCPSandboxSecretRef(sandbox)
		env = append(env,
			corev1.EnvVar{
				Name:  "MCP_SANDBOX_URL",
				Value: fmt.Sprintf("http://%s.%s.svc.cluster.local:%d/v1/mcp", mcpSandboxName(runtimeResource), runtimeResource.Namespace, desiredMCPSandboxPort(sandbox)),
			},
			corev1.EnvVar{
				Name: mcpSandboxTokenEnvName,
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
						Key:                  secretKey,
					},
				},
			},
		)
	}

	var resources corev1.ResourceRequirements
	if spec != nil {
		resources = spec.Resources
	}

	probe := &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			HTTPGet: &corev1.HTTPGetAction{
				Path: healthLivePath,
				Port: intstr.FromInt32(harnessHTTPPort),
			},
		},
		PeriodSeconds:    10,
		TimeoutSeconds:   2,
		FailureThreshold: 3,
	}

	dataVolume := corev1.Volume{
		Name:         harnessDataVolumeName,
		VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
	}
	var strategy appsv1.DeploymentStrategy
	if spec != nil && spec.Persistence != nil && spec.Persistence.Enabled {
		claimName := spec.Persistence.ExistingClaim
		if claimName == "" {
			claimName = harnessDataClaimName(runtimeResource)
		}
		dataVolume.VolumeSource = corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: claimName,
			},
		}
		strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	}

	var initContainers []corev1.Container
	if spec != nil && spec.Fleet != nil && spec.Fleet.Enabled &&
		runtimeResource.Spec.MCPSandbox != nil && runtimeResource.Spec.MCPSandbox.Enabled &&
		(spec.Fleet.AutoRegisterMCPSandbox == nil || *spec.Fleet.AutoRegisterMCPSandbox) {
		sandbox := runtimeResource.Spec.MCPSandbox
		secretName, secretKey := desiredMCPSandboxSecretRef(sandbox)
		initEnv := []corev1.EnvVar{
			{Name: "TRUSSIUM_HARNESS_FLEET_FILE", Value: harnessFleetFilePath},
			{Name: "MCP_SANDBOX_NODE_ID", Value: mcpSandboxName(runtimeResource)},
			{
				Name:  "MCP_SANDBOX_URL",
				Value: fmt.Sprintf("http://%s.%s.svc.cluster.local:%d/v1/mcp", mcpSandboxName(runtimeResource), runtimeResource.Namespace, desiredMCPSandboxPort(sandbox)),
			},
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
		if approvalRef := harnessFleetApprovalSecretRef(runtimeResource); approvalRef != nil {
			initEnv = append(initEnv, corev1.EnvVar{
				Name: "FLEET_APPROVAL_SECRET",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: approvalRef.Name},
						Key:                  approvalRef.Key,
					},
				},
			})
		}
		initContainers = append(initContainers, corev1.Container{
			Name:            "seed-fleet-nodes",
			Image:           image,
			ImagePullPolicy: pullPolicy,
			Command:         []string{"python", "-c", harnessSeedScript},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				Capabilities: &corev1.Capabilities{
					Drop: []corev1.Capability{capabilityAll},
				},
			},
			Env: initEnv,
			VolumeMounts: []corev1.VolumeMount{
				{Name: harnessDataVolumeName, MountPath: harnessDataMount},
				{Name: harnessTmpVolumeName, MountPath: harnessTmpMount},
			},
		})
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
					InitContainers: initContainers,
					Containers: []corev1.Container{
						{
							Name:            harnessContainerName,
							Image:           image,
							ImagePullPolicy: pullPolicy,
							SecurityContext: &corev1.SecurityContext{
								AllowPrivilegeEscalation: ptr.To(false),
								ReadOnlyRootFilesystem:   ptr.To(true),
								Capabilities: &corev1.Capabilities{
									Drop: []corev1.Capability{capabilityAll},
								},
							},
							Ports: []corev1.ContainerPort{
								{
									Name:          runtimeHTTPPortName,
									ContainerPort: harnessHTTPPort,
									Protocol:      corev1.ProtocolTCP,
								},
							},
							Env:            env,
							LivenessProbe:  probe,
							ReadinessProbe: probe,
							Resources:      resources,
							VolumeMounts: []corev1.VolumeMount{
								{Name: harnessDataVolumeName, MountPath: harnessDataMount},
								{Name: harnessTmpVolumeName, MountPath: harnessTmpMount},
							},
						},
					},
					Volumes: []corev1.Volume{
						dataVolume,
						{Name: harnessTmpVolumeName, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
					},
				},
			},
		},
	}
}

func buildHarnessService(runtimeResource *runtimev1alpha1.TrussiumRuntime) *corev1.Service {
	port := desiredHarnessPort(runtimeResource.Spec.Harness)
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      harnessName(runtimeResource),
			Namespace: runtimeResource.Namespace,
			Labels:    harnessLabels(runtimeResource),
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: harnessSelectorLabels(runtimeResource),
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

func buildHarnessNetworkPolicy(runtimeResource *runtimev1alpha1.TrussiumRuntime) *networkingv1.NetworkPolicy {
	tcp := corev1.ProtocolTCP
	udp := corev1.ProtocolUDP
	harnessPort := intstr.FromInt32(harnessHTTPPort)
	runtimePort := intstr.FromInt32(desiredServicePort(runtimeResource))
	sandboxPort := intstr.FromInt32(desiredMCPSandboxPort(runtimeResource.Spec.MCPSandbox))
	dnsPort := intstr.FromInt32(53)

	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      harnessName(runtimeResource),
			Namespace: runtimeResource.Namespace,
			Labels:    harnessLabels(runtimeResource),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: harnessSelectorLabels(runtimeResource),
			},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &harnessPort},
					},
				},
			},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{
						{
							PodSelector: &metav1.LabelSelector{
								MatchLabels: runtimeSelectorLabels(runtimeResource),
							},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &runtimePort},
					},
				},
				{
					To: []networkingv1.NetworkPolicyPeer{
						{
							PodSelector: &metav1.LabelSelector{
								MatchLabels: mcpSandboxSelectorLabels(runtimeResource),
							},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &sandboxPort},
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
