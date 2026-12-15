# Hardware-aware self-hosted model serving

## Current support

`TrussiumRuntime.spec.provider.baseURL` can point to an independently operated
OpenAI-compatible or Ollama endpoint, including a Kubernetes Service. The
operator can set resource requests/limits and Pod scheduling constraints for
the **Trussium Runtime container**. For example, a user can request a device
plugin extended resource for that Pod; the Kubernetes scheduler and installed
device integration perform the allocation. Those fields do not configure an
external model-server Pod. The operator does not deploy model servers, discover
model/device compatibility, create DRA ResourceClaims, or switch traffic
between serving profiles. A configured URL proves only that an endpoint was
configured; it does not prove that a model is loaded or that an accelerator is
being used.

## Intended architecture

The Trussium Runtime remains the stable application integration boundary. Model
serving is an optional concern behind that boundary:

```text
Trussium Runtime -> stable serving URL -> ready inference pool -> model server
                                             |
                                  KServe / Gateway API Inference Extension
                                             |
                                Kubernetes scheduler + device integration
```

The design should reuse the cluster's serving and accelerator integrations
instead of encoding vendor-specific device logic in the Runtime API:

- Kubernetes schedules CPU and device-plugin extended resources using normal
  Pod resource requests, node selectors, tolerations, and topology constraints.
  Existing `spec.resources` and `spec.scheduling` fields configure the Trussium
  Runtime Pod only; model-server workloads need equivalent configuration in
  their serving controller or chart.
- Dynamic Resource Allocation (DRA) is an optional allocation path where the
  cluster version, drivers, and serving backend support it. DRA availability
  alone does not establish that a device can serve a particular model.
- A serving controller such as KServe owns model-server lifecycle, loading,
  readiness, and hardware-specific workload configuration.
- Gateway API Inference Extension is an optional routing integration for
  inference pools and model-aware endpoint selection. It is not required for
  CPU-only installations.
- Trussium Runtime sends requests to a stable provider URL. It should not replay
  an active stream when a serving profile changes.

CPU should remain the no-accelerator path. GPU and TPU profiles must be explicit
and configurable; vendor resource names, DeviceClasses, topology labels,
tolerations, and backend-specific model settings belong in those profiles or
serving integrations. Automatic selection must consider backend compatibility
and a serving instance that has scheduled, loaded the model, and passed
readiness checks. Node labels or advertised devices by themselves are not
readiness evidence.

Fallback to CPU is opt-in per model/backend and only valid when configured CPU
memory and performance requirements are met. When a preferred profile cannot
schedule or load the model, expose a reason and keep the stable endpoint on the
last ready compatible profile. Profile changes affect new requests; in-flight
streams must finish or fail according to their existing request lifecycle.

## Observability contract

Keep model-serving health, accelerator allocation, hardware utilization, and
token accounting as separate signals:

- Report profile selection, readiness, model-load duration, fallback reason,
  request latency, queue time, errors, and active requests through bounded
  Prometheus metrics and structured status/events.
- Continue OpenTelemetry traces through W3C Trace Context when the backend
  supports it. Add profile-selection, fallback, model-load, and serving-failure
  events without recording prompts, responses, credentials, or raw tenant IDs.
- Report GPU/TPU utilization only when an appropriate exporter supplies it;
  node/device presence is not a utilization measurement.
- Preserve the source of token usage: provider-reported, estimated, or unknown.
  Do not derive token counts from hardware utilization or present self-hosted
  utilization as an exact monetary cost without an explicit cost model.

## Validation levels

1. Unit and reconciliation tests cover API validation, profile compatibility,
   scheduling summaries, readiness, fallback/cooldown, status, and events.
2. Helm rendering and Kind tests cover CPU defaults, external serving, optional
   integrations, and simulated device resources. Simulated resources verify
   configuration and controller behavior only; they do not validate physical
   allocation, model performance, or hardware metrics.
3. Opt-in GPU and TPU cluster tests must separately verify device allocation,
   model loading, inference, topology, fallback, and exporter-provided hardware
   metrics before those profiles are described as hardware-verified.

See [Kubernetes DRA](https://kubernetes.io/docs/concepts/scheduling-eviction/dynamic-resource-allocation/),
[Gateway API Inference Extension](https://github.com/kubernetes-sigs/gateway-api-inference-extension),
and the CNCF article [The platform under the model](https://www.cncf.io/blog/2026/03/26/the-platform-under-the-model-how-cloud-native-powers-ai-engineering-in-production/)
for the upstream scheduling, routing, and observability context.
