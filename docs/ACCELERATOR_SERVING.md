# Hardware-aware self-hosted model serving

## External and operator-managed serving

`TrussiumRuntime.spec.provider.baseURL` can point to an independently operated
OpenAI-compatible or Ollama endpoint, including a Kubernetes Service. The
operator can set resource requests/limits and Pod scheduling constraints for
the **Trussium Runtime container**; those fields do not configure an external
model-server Pod. For external serving, the serving controller owns model
lifecycle and device allocation. A configured URL alone does not prove a model
is loaded or an accelerator is being used.

For operator-managed serving, `spec.modelServing` defines independent CPU, GPU,
and TPU profiles. The operator renders each profile as a separate Deployment
and exposes one stable ClusterIP Service URL to the Runtime. A profile retains
its device requests, node selectors, tolerations, affinity, topology spread,
RuntimeClass, volumes, image pull secrets, and DRA ResourceClaims. Kubernetes
and the installed device integration perform actual allocation. The operator
does not install drivers, device plugins, DRA drivers, KServe, or model-serving
software, and it does not infer model/device compatibility.

The managed endpoint uses Kubernetes Service DNS within the same cluster and
targets the OpenAI-compatible `/v1` API path for both supported provider
adapters. Pin the model-server image and verify that its API protocol matches
the Runtime adapter. For cross-cluster model servers, use
`spec.provider.baseURL` with an externally reachable address instead of
operator-managed profiles. Resources with colliding names that are not owned
by the `TrussiumRuntime` are reported as ownership conflicts and are preserved.

CPU is the default mode. `accelerator` pins a named GPU/TPU profile. `auto`
selects the first non-CPU profile in the configured `profiles` list; it does not
discover available hardware or choose a profile based on device presence. The
Kubernetes scheduler and installed device integration decide whether that
profile can be placed. If the selected profile is unavailable, the operator can
route to a separately scheduled CPU profile only when `fallbackEnabled` is
true. The CPU server must be able to load the same model. A profile is routed
only after its Deployment has observed the current generation and all replicas
are updated and ready. Its readiness probe must report model-loaded readiness,
not merely an open HTTP socket. Per-profile status reports scheduling/readiness
and failure reasons; `ModelServingReady` reports whether the stable endpoint has
an active profile.

Example profile configuration:

```yaml
spec:
  provider:
    type: openai
  modelServing:
    mode: auto
    fallbackEnabled: true
    profiles:
      - name: gpu
        kind: gpu
        container:
          name: vllm
          image: vllm/vllm-openai:stable
          args: ["--model", "org/model"]
          ports:
            - name: http
              containerPort: 8000
          resources:
            limits:
              nvidia.com/gpu: "1"
          readinessProbe:
            httpGet:
              path: /health
              port: http
            periodSeconds: 10
        nodeSelector:
          accelerator.example/type: gpu
        tolerations:
          - key: accelerator
            operator: Exists
            effect: NoSchedule
      - name: cpu
        kind: cpu
        container:
          name: vllm
          image: vllm/vllm-openai-cpu:stable
          args: ["--model", "org/model"]
          resources:
            requests:
              cpu: "4"
              memory: 16Gi
          readinessProbe:
            httpGet:
              path: /health
              port: 8000
            periodSeconds: 10
```

This is illustrative: image names, model arguments, readiness paths, resource
names, node labels, taints, DRA claims, and topology are backend/cluster-specific.
`nvidia.com/gpu` is one device-plugin example, not a portable GPU resource name.
Omit accelerator profiles for CPU-only deployments. Do not configure both the
operator and another controller to manage the same model-server workload.

## Scheduling and interoperability

- Kubernetes schedules CPU and device-plugin extended resources using ordinary
  Pod requests/limits, node selectors, tolerations, affinity, and topology
  constraints. Hardware resource names and labels come from the installed
  device integration.
- Dynamic Resource Allocation (DRA) is optional and depends on the Kubernetes
  version, drivers, and model-serving backend. DRA availability alone does not
  establish model/device compatibility.
- Gateway API Inference Extension is an optional integration for inference-pool
  and model-aware routing; CPU-only clusters do not require it.
- Trussium Runtime keeps one stable provider URL. Profile changes affect new
  requests; the Runtime does not replay an active stream.

## Observability contract

Keep model-serving health, accelerator allocation, hardware utilization, and
token accounting as separate signals. The operator records per-profile
scheduling/readiness and fallback selection in `TrussiumRuntime` status. It also
exports the bounded
`trussium_operator_model_serving_profile_transitions_total` Prometheus counter
when a profile changes between unready, ready, active, or removed states; see
the [controller metrics contract](METRICS.md). This is a transition counter,
not a gauge of current profile state, scheduler placement, inference health, or
device utilization. The operator does not currently export correlated
OpenTelemetry serving spans. Prometheus/device exporters and serving runtimes
supply utilization and request telemetry. Token usage belongs to the inference
runtime/provider response; Kubernetes scheduling cannot observe token counts:

- Future operator observability work may add bounded metrics or structured
  status/events for profile selection, readiness, model-load duration, and
  fallback reason. Request latency, queue time, errors, and active requests
  should come from the serving runtime unless the operator has a trustworthy
  source for them.
- Continue OpenTelemetry traces through W3C Trace Context when the backend
  supports it. Add profile-selection, fallback, model-load, and serving-failure
  events without recording prompts, responses, credentials, or raw tenant IDs.
- Report GPU/TPU utilization only when an appropriate exporter supplies it;
  node/device presence is not a utilization measurement.
- Preserve token usage provenance: provider-reported, estimated, or unknown.
  Do not derive token counts from hardware utilization or present self-hosted
  utilization as an exact monetary cost without an explicit cost model.

## Validation levels

1. Unit and reconciliation tests cover API validation, profile compatibility,
   rendered scheduling, readiness observation, fallback selection, status, and
   failure reasons.
2. GitHub CI and simulated Kind tests cover controller behavior and device
   request configuration. Simulated resources verify only configuration and
   controller behavior, not physical allocation, model performance, or hardware
   metrics.
3. Opt-in GPU and TPU cluster tests must separately verify actual device
   allocation, model loading, inference, topology, fallback, and exporter-based
   hardware metrics before those profiles are described as hardware-verified.

### Running opt-in hardware validation

`.github/workflows/accelerator-hardware-validation.yml` provides a manual
GitHub Actions path for a dedicated GPU or TPU validation cluster. It builds
the selected operator revision, installs its CRDs and controller, applies a
cluster-specific `TrussiumRuntime`, and checks the profile's active/readiness
status, scheduled node, rendered device resources, node selector, required node
affinity, tolerations against the selected node's hard taints, and topology
labels/constraints. For device-plugin profiles, it also confirms the selected
node advertises enough allocatable units for the requested resource. It then
runs a device-visibility command and a model inference smoke command in the
serving container. A Running, Ready Pod plus successful device visibility is
the evidence of allocation; configured requests alone are not. For DRA
profiles, a device-specific command in the serving container is required to
prove the allocated device is visible to the process. The profile container's
readiness probe must still represent model-loaded readiness.

The workflow is intentionally opt-in: generic GitHub-hosted runners do not
provide arbitrary GPU/TPU devices, labels, drivers, DRA drivers, or model-server
images. Configure protected GitHub Actions environments named
`hardware-gpu-validation` and `hardware-tpu-validation`; each environment must
contain the `KUBECONFIG_B64` secret and the `EXPECTED_KUBE_CONTEXT` and
`EXPECTED_KUBE_API_SERVER` variables for its dedicated disposable cluster, and
require reviewer approval. Before it installs the operator, reads diagnostics,
or cleans up resources, the workflow compares the active context and API server
against those protected environment values. It fails closed when either value
is missing or differs. The context must also start with `trussium-hw-`; that
prefix is an extra check, not cluster identity. The workflow tears down the
test namespace, operator, and CRDs, so never point it at a production or shared
cluster. Give the kubeconfig only the permissions required on that disposable
cluster.

Only trusted maintainers should be allowed to dispatch this workflow: its
device-visibility and inference command inputs run inside the serving container.

Before dispatching, commit a reviewed manifest under
`test/hardware/manifests/` containing one `TrussiumRuntime` with an explicit
namespace and the provider-specific model-server image, model arguments,
device-plugin resource or DRA claim, node selector, tolerations, affinity,
topology, readiness probe, and an optional CPU fallback profile. Hardware
resource names and node configuration are not portable, so the repository does
not ship a fabricated universal GPU or TPU manifest. Dispatch the workflow with
the exact manifest and runtime/profile names, an in-container device visibility
command (for example `nvidia-smi -L` for a compatible NVIDIA image), and an
inference command that sends a real generation request to the loaded model
through `$SERVING_URL` and fails unless the response contains generated
content. A `/v1/models` request only proves model discovery and is not an
inference check. Ensure the command's API path matches the selected server
image and pinned version. The context name and API server are read from the
protected GitHub Environment, not selected in the dispatch form.
The test namespace must not already exist; the workflow creates it and only
deletes it if that run created it.

The workflow passes only when the selected accelerator profile is scheduled,
active, ready, the selected node satisfies the declared placement constraints,
the device visibility command succeeds, and inference succeeds. If the
accelerator stays pending or fails to load and the controller selects a ready
CPU profile, the workflow logs the observed scheduling/readiness reason and
checks inference through the stable Service routed to that separately
scheduled CPU Deployment. The hardware verification still fails: CPU fallback
confirms availability, not GPU/TPU allocation. Review the job summary and
workflow logs before calling a backend/hardware combination verified. Record
successful live runs using the [accelerator validation record](HARDWARE_VALIDATION.md).
GPU and TPU checks are run as separate workflow dispatches against their
matching hardware environments.

### CPU open model inference smoke

`.github/workflows/cpu-model-inference.yml` runs for pull requests that change the
serving workflow, smoke script, operator API/controllers/configuration, or chart.
It also runs manually and weekly on a GitHub-hosted Ubuntu runner. Each run
creates a disposable Kind cluster, installs the operator chart, deploys CPU-only
Ollama, pulls `llama3.2:1b`, and creates a
`TrussiumRuntime` configured for that Ollama endpoint. It waits for the
operator-managed runtime to become Ready, posts a short chat prompt through the
runtime Service, and fails if the assistant response is empty. It uses no
provider API credentials and does not require GPU/TPU resources. The job has a
30-minute overall limit to bound model-download and inference time.

This smoke test downloads roughly 1.3 GB of model data per run, so it is
deliberately not part of every pull request. Maintainers can dispatch it from
Actions for a change that affects CPU model serving. The model is Meta Llama
3.2 1B Instruct distributed through Ollama; users must comply with Meta's
applicable [Llama 3.2 license](https://www.llama.com/llama3_2/license/).
Passing proves one CPU model can generate a response through this operator,
runtime image, Ollama version, and Kind configuration. It does not establish
performance, all-model compatibility, or provider-neutral accelerator support.

See [Kubernetes DRA](https://kubernetes.io/docs/concepts/scheduling-eviction/dynamic-resource-allocation/),
[Gateway API Inference Extension](https://github.com/kubernetes-sigs/gateway-api-inference-extension),
and the CNCF article [The platform under the model](https://www.cncf.io/blog/2026/03/26/the-platform-under-the-model-how-cloud-native-powers-ai-engineering-in-production/)
for upstream scheduling, routing, and observability context.
