# Trussium Operator

<p align="center">
  <img src=".github/assets/trussium-logo.svg" alt="Trussium logo" width="144">
</p>

The Trussium Operator is the Kubernetes-native lifecycle manager for
[Trussium](https://github.com/trussiumhq/trussium) runtime instances.

It provides a declarative Kubernetes API for deploying, configuring, upgrading,
and observing released Trussium runtime containers.

> **Project status:** Production workload hardening is implemented, including health probes,
> non-root execution, secure container defaults, graceful termination,
> zero-unavailable rolling updates, topology spreading, PodDisruptionBudget
> management, and constrained scheduling customization.

## Architecture

    TrussiumRuntime custom resource
                 │
                 ▼
          Trussium Operator
                 │
                 ├── validates referenced Secrets
                 ├── reconciles ConfigMap
                 ├── reconciles ServiceAccount
                 ├── reconciles Service
                 ├── reconciles Deployment
                 ├── updates runtime status
                 └── emits Kubernetes Events
                             │
                             ▼
           ghcr.io/trussiumhq/trussium:<version>

The operator does not contain or compile the Trussium Python runtime. It
consumes released runtime container images and manages their Kubernetes
deployment lifecycle.

## Installation

Install a released operator version with its CRDs and controller deployment:

```bash
kubectl apply -f https://github.com/trussiumhq/trussium-operator/releases/download/v1.0.3/install.yaml
```

The example uses the current v1.0.3 release. For another version, select its
`install.yaml` from the [operator releases](https://github.com/trussiumhq/trussium-operator/releases).
The release bundle pins the controller image to that same version.

### Helm

The operator also has its own Helm chart. It installs the operator CRD and
controller; it does not install a Trussium runtime workload:

Install the runtime chart separately, then use `TrussiumRuntime` resources for
operator-managed runtime instances. See
[the chart documentation](charts/trussium-operator/README.md) for values and
local installation.

To limit reconciliation to a single tenant namespace, set the manager's
`watchNamespace` Helm value. Leave it empty to watch all namespaces.

For Prometheus Operator installations, the Helm chart can optionally create a
ServiceMonitor for the authenticated HTTPS metrics endpoint. See the chart
documentation for its TLS configuration requirements.

## Custom Resource

The initial API is:

    Group:   runtime.trussium.io
    Version: v1alpha1
    Kind:    TrussiumRuntime
    Scope:   Namespaced

Example:

    apiVersion: runtime.trussium.io/v1alpha1
    kind: TrussiumRuntime
    metadata:
      name: private-ai
      namespace: trussium
    spec:
      image:
        repository: ghcr.io/trussiumhq/trussium
        tag: v1.22.0

      provider:
        type: ollama
        model: llama3.2
        baseURL: http://ollama.ollama.svc.cluster.local:11434/v1

See [docs/CUSTOM_RESOURCE.md](docs/CUSTOM_RESOURCE.md) for the complete API
contract.

Optional CPU/GPU/TPU model-server profiles, scheduling, readiness-based routing,
and CPU fallback are described in
[docs/ACCELERATOR_SERVING.md](docs/ACCELERATOR_SERVING.md). A full example is in
[`config/samples/runtime_v1alpha1_trussiumruntime_model_serving.yaml`](config/samples/runtime_v1alpha1_trussiumruntime_model_serving.yaml).

## Core Reconciliation

For every `TrussiumRuntime`, the operator manages:

- ConfigMap
- ServiceAccount
- Service
- Deployment
- PodDisruptionBudget
- Optional NetworkPolicy
- Optional CPU-based HorizontalPodAutoscaler

The controller uses stable labels, controller owner references, deterministic
resource names, and create-or-update reconciliation.

It recreates deleted managed resources and corrects configuration drift.

NetworkPolicy reconciliation is opt-in. When enabled for a runtime, the
operator restricts ingress to explicit client selectors on the runtime Service
port while leaving egress unrestricted for DNS and provider connectivity. See
[docs/CUSTOM_RESOURCE.md](docs/CUSTOM_RESOURCE.md#specnetworkpolicy) for the
full contract and CNI prerequisite.

CPU autoscaling is also opt-in. It requires a resource metrics provider and a
CPU request for the runtime container; while enabled, the HPA controls the
Deployment replica count. See
[docs/CUSTOM_RESOURCE.md](docs/CUSTOM_RESOURCE.md#specautoscaling).

See [docs/RECONCILIATION.md](docs/RECONCILIATION.md) for the reconciliation
contract.

## Runtime Status

The operator reports:

- Observed generation
- Ready replicas
- Available replicas
- Current runtime image
- Internal Service endpoint
- Configuration validity
- Deployment progress
- Runtime availability
- Runtime readiness
- Degraded state

Referenced provider and image-pull Secrets are checked for existence without
reading their values.

The operator emits transition-based `events.k8s.io/v1` Events for readiness,
progress, recovery, configuration failures, degraded state, and reconciliation
failures.

See [docs/STATUS_AND_EVENTS.md](docs/STATUS_AND_EVENTS.md).

## High Availability

The Helm chart enables controller leader election by default. Set
`replicaCount` above one only with `leaderElection.enabled=true`, which ensures
one active manager reconciles runtime resources at a time. See the
[chart configuration](charts/trussium-operator/README.md#leader-election).

## Repository Responsibilities

This repository owns:

- Kubernetes custom resource definitions
- Kubernetes controllers
- Runtime deployment reconciliation
- Runtime configuration projection
- Kubernetes status reporting
- Kubernetes lifecycle Events
- Operator packaging and installation
- Runtime and operator compatibility documentation

The public [`trussium`](https://github.com/trussiumhq/trussium) repository owns:

- Runtime APIs
- Provider adapters
- AI execution behaviour
- Runtime configuration semantics
- Runtime container images
- Runtime package and container releases

## Production Workload Contract

Managed runtime Pods include:

- Startup, liveness, and readiness probes
- Numeric non-root execution
- RuntimeDefault seccomp
- Read-only root filesystem
- Disabled privilege escalation
- Dropped Linux capabilities
- Graceful Kubernetes termination
- Zero-unavailable rolling updates
- Topology spreading
- PodDisruptionBudget protection

Supported Pod customization includes:

- Additional metadata
- Node selectors
- Tolerations
- Affinity

See [docs/PRODUCTION_RUNTIME.md](docs/PRODUCTION_RUNTIME.md).

## Technology

- Go
- Kubebuilder
- controller-runtime
- controller-tools
- Kustomize
- envtest
- Kind
- Helm in a later milestone

## Development

See [DEVELOPMENT.md](DEVELOPMENT.md) for local setup and validation.

Run:

    make generate
    make manifests
    make fmt
    make vet
    make test
    make lint
    make test-e2e

## Runtime Upgrades

The operator observes runtime image transitions through Kubernetes Deployment
status.

Upgrade status reports:

- Desired runtime image
- Deployment-configured runtime image
- Last successfully rolled-out image
- Upgrade progress
- Upgrade completion
- Upgrade failure

Runtime configuration changes also trigger Deployment revisions through a
deterministic Pod-template checksum.

The operator does not automatically roll back failed upgrades and does not
require Pod or ReplicaSet permissions.

See:

- [docs/UPGRADES.md](docs/UPGRADES.md)
- [docs/COMPATIBILITY.md](docs/COMPATIBILITY.md)

## Hosted sandbox repository review

The Cloud API can enable uncommitted changes review for new repository backed
`TrussiumSandbox` resources. It sets the
`runtime.trussium.io/workspace-review: "true"` annotation and creates the
`<sandbox-name>-review-token` Secret in the sandbox namespace. The operator
injects its required `token` key into the Sandbox container as
`SANDBOX_REVIEW_TOKEN`.

Deploy an operator and Sandbox image that support workspace review before
setting `SANDBOX_WORKSPACE_REVIEW_ENABLED=true` on the Cloud API. The clone
container and Sandbox use the same nonroot user on review workspaces.
Custom `SANDBOX_GIT_IMAGE` images must support running as UID and GID 10001.
Existing sandbox pods retain their workspace. Save any uncommitted edits
before moving to a new sandbox with review enabled.

## Optional MCP Sandbox

Set `spec.mcpSandbox.enabled: true` on a `TrussiumRuntime` to reconcile a
companion `<name>-mcp-sandbox` `Deployment`, `ClusterIP` `Service` (default port
`8080`), and `NetworkPolicy` (allowing ingress only from runtime pods):

- `spec.mcpSandbox.image`: optional override (defaults to `ghcr.io/trussiumhq/trussium-mcp-sandbox:v0.1.1`).
- `spec.mcpSandbox.secretRef`: Secret reference for `MCP_SANDBOX_TOKEN` (defaults to `trussium-mcp-sandbox` / `token`).
- `spec.mcpSandbox.tls`: optional HTTPS server configuration. The referenced
  Secret must contain `tls.crt` and `tls.key`; the certificate must have the
  generated Service DNS name (`<name>-mcp-sandbox.<namespace>.svc.cluster.local`)
  in its SAN. The Harness uses the HTTPS URL and adds `caSecretRef` to its
  existing public trust roots. `spec.harness.additionalCASecretRef` can add
  another private CA without replacing public roots.
- `spec.mcpSandbox.allowInsecureHTTP`: explicit acknowledgement for plaintext
  Harness-to-Sandbox traffic when TLS is not configured. It defaults to false.
  Plain HTTP remains available for local clusters, but the Harness will not
  silently acknowledge or use it as trusted transport.
- `spec.mcpSandbox.screenshotMaxDim`: optional `SCREENSHOT_MAX_DIM` downscaling cap.
- `spec.mcpSandbox.networkPolicy.enabled`: defaults to `true`.

Durable one-time approval replay protection is opt-in. It requires a Sandbox
image that supports `SANDBOX_FLEET_APPROVAL_SECRET` and
`SANDBOX_APPROVAL_STATE_PATH`; the default `v0.1.1` image does not include this
feature. Sandbox `v0.8.1` provides the required support. Configure a unique
Secret per node and a PVC-backed ledger:

```yaml
spec:
  mcpSandbox:
    enabled: true
    image:
      repository: ghcr.io/trussiumhq/trussium-mcp-sandbox
      tag: v0.8.1
    approvalState:
      enabled: true
      secretRef:
        name: node-approval
        key: secret
      size: 1Gi
      # storageClassName: fast-ssd
      # existingClaim: precreated-approval-ledger
```

When enabled, the operator mounts the secret through a Kubernetes secret
reference (the value is never copied into the TrussiumRuntime or returned by
the operator API) and mounts the state database at
`/var/lib/trussium-mcp-sandbox/approval-nonces.sqlite3`. Generated PVCs use
`ReadWriteOnce`, are not garbage-collected with the TrussiumRuntime, and are
retained when this feature is disabled so replay protection is not silently
reset. Plan and perform PVC cleanup explicitly after retiring a node. PVC
storage settings are applied at creation; use a pre-created claim when storage
needs cluster-specific provisioning. A pre-created claim must use only
`ReadWriteOnce` and be dedicated to this Sandbox node; do not share it between
runtimes or nodes. The operator rejects broader or mixed access modes, but
Kubernetes cannot detect whether another workload also mounts that claim. This
configures durable Sandbox permit
replay state only; it does not provision fleet enrollment, remote access, or
node-discovery services.

Example TLS configuration for the managed Sandbox and co-deployed Harness:

```yaml
spec:
  harness:
    enabled: true
    fleet:
      enabled: true
      autoRegisterMCPSandbox: true
  mcpSandbox:
    enabled: true
    tls:
      serverSecretRef:
        name: demo-mcp-sandbox-tls
      caSecretRef:
        name: internal-ca
        key: ca.crt
```

The server certificate Secret must have standard `tls.crt` and `tls.key` keys.
The CA Secret key must contain PEM-encoded CA certificates. The operator mounts
the server key only into the Sandbox and projects CA material into a Harness
init container that builds an additive trust bundle from the image's public
roots plus the configured private CAs. Secret values are never copied into the
custom resource. For a standalone `TrussiumSandbox`, configure `spec.tls` and
`spec.harnessRef`; its auto-registration URL becomes HTTPS. The Harness still
needs to trust the issuer, configured on that Harness through
`spec.harness.additionalCASecretRef`. `HarnessRef` currently resolves only to a
Harness Service in the same namespace; external or cross-namespace Harness
registration is not supported by this controller. If TLS is absent,
`spec.allowInsecureHTTP: true` on `TrussiumSandbox` is required to explicitly
acknowledge plaintext registration.

## Self-hosted model serving

`TrussiumRuntime.spec.provider.baseURL` can target an externally managed
serving endpoint; in that mode, the external serving controller owns model
lifecycle and accelerator allocation. For operator-managed serving,
`spec.modelServing` supports CPU, GPU, and TPU profiles, with CPU as the default
and optional fallback to a separately configured CPU profile. Kubernetes and
the installed device integration perform accelerator allocation; the operator
does not install drivers or device plugins, or infer model/device compatibility.
Real GPU/TPU allocation still requires validation on a cluster with the
corresponding hardware and device integration. See the
[accelerator serving guide](docs/ACCELERATOR_SERVING.md) for configuration,
ownership boundaries, and validation levels.

## Roadmap

The public operator roadmap is maintained in [ROADMAP.md](ROADMAP.md).

The next milestone hardens the managed Trussium runtime workload for
production Kubernetes operation.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a change.

## Security

Do not report suspected vulnerabilities through public issues. Follow
[SECURITY.md](SECURITY.md).

## Licence

Trussium Operator is licensed under the Apache License 2.0.
