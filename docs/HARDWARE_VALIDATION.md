# Accelerator validation record

This record distinguishes controller and simulator checks from validation on
real devices. The repository's automated CPU tests and simulated cluster tests
validate API handling, rendered configuration, readiness, routing, fallback, and
safety guards. They do not prove GPU/TPU allocation, visibility to a model
server, or inference on accelerator hardware.

## Current status

As of 2026-12-16, the protected workflow and verifier tests exist, but this
repository has no recorded live GPU or TPU run. Do not describe either profile
as hardware-verified until the relevant row below has a passing workflow run
and the evidence has been reviewed.

| Profile | Cluster/provider | Kubernetes | Device integration | Run | Status |
| --- | --- | --- | --- | --- | --- |
| GPU | Not run | — | — | — | Not verified on hardware |
| TPU | Not run | — | — | — | Not verified on hardware |

## Run procedure

Follow the protected workflow instructions in
[Hardware-aware self-hosted model serving](ACCELERATOR_SERVING.md#running-opt-in-hardware-validation).
Run GPU and TPU as separate dispatches against dedicated disposable clusters.
Do not reuse production or shared clusters: the workflow installs cluster-wide
CRDs and removes the operator and test namespace during cleanup.

Before dispatch, verify that the matching protected GitHub Environment has
reviewers configured and its kubeconfig, expected context, and API server point
to the disposable cluster. Commit and review the provider-specific manifest in
`test/hardware/manifests/`. Keep cloud credentials out of the manifest and
repository. Limit cluster lifetime and accelerator count, set a provider budget
alert, and confirm teardown after each run.

A passing run must demonstrate all of the following for the selected GPU or TPU
profile:

- The profile is scheduled, active, and ready on a node meeting its placement
  rules.
- The selected node advertises the requested device resource, or the DRA claim
  is allocated according to the configured driver.
- A device visibility check succeeds inside the serving container.
- A real generation request through the stable Service returns generated
  content from the loaded model.
- The workflow's protected-cluster identity check passes before setup,
  diagnostics, and cleanup.
- Cleanup removes only resources created by that run.

CPU fallback may provide diagnostic output after an accelerator failure, but it
does not count as an accelerator pass. Resource requests, a Ready Pod,
`/v1/models`, or simulated verifier tests alone are also insufficient.

## Evidence to retain

For each hardware/backend combination, record a run in the table above and
include:

```text
Workflow run URL:
Commit SHA:
Profile kind/name:
Cluster provider and region:
Kubernetes version:
Device integration (device plugin or DRA driver/version):
Device resource or claim:
Node type and selected node:
Model-server image digest and model:
Readiness result:
Device visibility command/result:
Inference command/result (do not include prompts or API keys):
CPU fallback outcome, if any:
Protected identity check:
Cleanup result:
Estimated cluster/runtime cost and teardown time:
Reviewer:
```

Do not paste kubeconfig contents, access tokens, model credentials, prompts, or
customer data into the record. A passing result applies only to the recorded
cluster, device integration, Kubernetes version, model-server image, and model.
It does not establish universal support for all Kubernetes providers or
accelerator types. See [issue #258](https://github.com/trussiumhq/trussium-operator/issues/258)
for the outstanding live GPU and TPU validation runs.
