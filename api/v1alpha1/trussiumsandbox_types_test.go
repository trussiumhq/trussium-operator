package v1alpha1

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestTrussiumSandboxSpec(t *testing.T) {
	sbx := TrussiumSandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "sbx-demo", Namespace: "trussium-system"},
		Spec: TrussiumSandboxSpec{
			ProjectID:            "proj-1",
			OwnerUID:             "tenant-a",
			RepoURL:              "https://github.com/trussiumhq/trussium",
			Branch:               "main",
			IdleTimeoutSeconds:   1800,
			EnforceNetworkPolicy: true,
		},
		Status: TrussiumSandboxStatus{
			Phase:       "Ready",
			EndpointURL: "http://sbx-demo.trussium-system.svc.cluster.local:8080/v1/mcp",
		},
	}
	if sbx.Spec.ProjectID != "proj-1" || !sbx.Spec.EnforceNetworkPolicy {
		t.Fatalf("unexpected sandbox spec: %+v", sbx.Spec)
	}
}
