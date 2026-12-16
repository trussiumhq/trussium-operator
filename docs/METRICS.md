# Controller Metrics

The operator exposes authenticated HTTPS Prometheus metrics through its
controller metrics Service. Enable the chart's optional ServiceMonitor when
using Prometheus Operator.

## Reconciliation Metrics

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `trussium_operator_runtime_reconciliations_total` | Counter | `result` | Completed reconciliation attempts. |
| `trussium_operator_runtime_reconciliation_duration_seconds` | Histogram | `result` | Reconciliation duration. |

`result` is either `success` or `error`. Metrics intentionally exclude resource
name, namespace, image, Secret, and error-message labels to keep cardinality
bounded and avoid exposing sensitive operational details.

Model-serving profile scheduling/readiness and fallback selection are
currently available through `TrussiumRuntime` status, not Prometheus metrics.
The operator does not currently export model-load duration, request latency,
queue time, active serving requests, accelerator utilization, token usage, or
correlated serving traces. Collect serving and device metrics from the model
server/runtime and its device exporter. Do not interpret reconciliation
metrics as evidence of inference health or GPU/TPU utilization.
