# Controller Metrics

The operator exposes authenticated HTTPS Prometheus metrics through its
controller metrics Service. Enable the chart's optional ServiceMonitor when
using Prometheus Operator.

## Reconciliation Metrics

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `trussium_operator_runtime_reconciliations_total` | Counter | `result` | Completed reconciliation attempts. |
| `trussium_operator_runtime_reconciliation_duration_seconds` | Histogram | `result` | Reconciliation duration. |
| `trussium_operator_model_serving_profile_transitions_total` | Counter | `kind`, `state` | Observed per-profile transitions between unready, ready, active, and removed states. |

`result` is either `success` or `error`. Metrics intentionally exclude resource
name, namespace, image, Secret, and error-message labels to keep cardinality
bounded and avoid exposing sensitive operational details.

For `trussium_operator_model_serving_profile_transitions_total`, `kind` is
`cpu`, `gpu`, `tpu`, or `unknown`; `state` is one of `unready`, `ready`,
`active`, `removed_unready`, `removed_ready`, or `removed_active`. The counter
increments when the controller persists a changed `TrussiumRuntime` model
serving status. It is an in-process counter and resets when the operator
restarts. Profile names are used only to compare successive status snapshots
inside the controller and are never exported as labels.

The profile's current scheduling/readiness and fallback selection remain
available through `TrussiumRuntime` status. The operator does not export
model-load duration, request latency, queue time, active serving requests,
accelerator utilization, token usage, or correlated serving traces. Collect
serving and device metrics from the model server/runtime and its device
exporter. Do not interpret operator reconciliation or profile-transition
metrics as evidence of inference health or GPU/TPU utilization.
