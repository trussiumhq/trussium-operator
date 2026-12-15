# Hardware validation manifests

Add reviewed, cluster-specific `TrussiumRuntime` manifests here before running
the opt-in [accelerator hardware validation workflow](../../../.github/workflows/accelerator-hardware-validation.yml).

Do not commit provider credentials, private registry credentials, or other
secrets. Use secret references supported by the deployment environment. Each
manifest must use a fresh namespace, a model and server image accessible to the
validation cluster, an explicit accelerator resource request or DRA claim, and
a model-loaded readiness probe. Include node placement, tolerations, affinity,
topology constraints, and a CPU fallback profile when the selected model can
run on CPU.

The workflow installs the operator revision being tested and deletes its
CRDs afterward. These manifests and environments must only be used with
disposable, dedicated clusters.
