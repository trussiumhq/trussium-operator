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

CPU is the default mode. `accelerator` pins a named GPU/TPU profile. `auto`
selects the first accelerator profile and can use a separately scheduled CPU
profile only when `fallbackEnabled` is true. The CPU server must be able to load
the same model. A profile is routed only after its Deployment has observed the
current generation and all replicas are updated and ready. Its readiness probe
must report model-loaded readiness, not merely an open HTTP socket. Per-profile
status reports scheduling/readiness and failure reasons; `ModelServingReady`
reports whether the stable endpoint has an active profile.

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
token accounting as separate signals. The operator reports per-profile
scheduling/readiness and fallback selection. Prometheus/device exporters and
serving runtimes supply utilization and request telemetry. Token usage belongs
to the inference runtime/provider response; Kubernetes scheduling cannot
observe token counts:

- Report profile selection, readiness, model-load duration, fallback reason,
  request latency, queue time, errors, and active requests through bounded
  Prometheus metrics and structured status/events.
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

See [Kubernetes DRA](https://kubernetes.io/docs/concepts/scheduling-eviction/dynamic-resource-allocation/),
[Gateway API Inference Extension](https://github.com/kubernetes-sigs/gateway-api-inference-extension),
and the CNCF article [The platform under the model](https://www.cncf.io/blog/2026/03/26/the-platform-under-the-model-how-cloud-native-powers-ai-engineering-in-production/)
for upstream scheduling, routing, and observability context.
