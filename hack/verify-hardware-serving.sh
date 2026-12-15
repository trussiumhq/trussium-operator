#!/usr/bin/env bash
set -Eeuo pipefail

required=(EXPECTED_CONTEXT NAMESPACE RUNTIME_NAME PROFILE_NAME EXPECTED_ACCELERATOR DEVICE_CHECK_COMMAND INFERENCE_CHECK_COMMAND MANIFEST)
for name in "${required[@]}"; do
  if [[ -z "${!name:-}" ]]; then
    echo "required environment variable is missing: ${name}" >&2
    exit 2
  fi
done

command -v kubectl >/dev/null || { echo "kubectl is required" >&2; exit 2; }
command -v jq >/dev/null || { echo "jq is required" >&2; exit 2; }
[[ -f "$MANIFEST" ]] || { echo "runtime manifest does not exist: $MANIFEST" >&2; exit 2; }

context="$(kubectl config current-context)"
if [[ "$context" != "$EXPECTED_CONTEXT" || "$context" != trussium-hw-* ]]; then
  echo "refusing to touch Kubernetes context '$context'; expected dedicated validation context '$EXPECTED_CONTEXT'" >&2
  exit 2
fi

runtime_json="$(kubectl create --dry-run=client -f "$MANIFEST" -o json)"
[[ "$(jq -r '.kind' <<<"$runtime_json")" == "TrussiumRuntime" ]] || { echo "manifest must contain one TrussiumRuntime" >&2; exit 2; }
[[ "$(jq -r '.metadata.name' <<<"$runtime_json")" == "$RUNTIME_NAME" ]] || { echo "RUNTIME_NAME does not match manifest metadata.name" >&2; exit 2; }
[[ "$(jq -r '.metadata.namespace // empty' <<<"$runtime_json")" == "$NAMESPACE" ]] || { echo "NAMESPACE must match manifest metadata.namespace" >&2; exit 2; }
profile_json="$(jq -ce --arg name "$PROFILE_NAME" '.spec.modelServing.profiles[] | select(.name == $name)' <<<"$runtime_json")" || { echo "PROFILE_NAME was not found in manifest" >&2; exit 2; }
profile_kind="$(jq -r '.kind' <<<"$profile_json")"
[[ "$profile_kind" == "gpu" || "$profile_kind" == "tpu" ]] || { echo "selected profile must have kind gpu or tpu" >&2; exit 2; }
[[ "$profile_kind" == "$EXPECTED_ACCELERATOR" ]] || { echo "selected profile kind '${profile_kind}' does not match requested '${EXPECTED_ACCELERATOR}' validation" >&2; exit 2; }
serving_mode="$(jq -r '.spec.modelServing.mode' <<<"$runtime_json")"
case "$serving_mode" in
  accelerator)
    [[ "$(jq -r '.spec.modelServing.profile' <<<"$runtime_json")" == "$PROFILE_NAME" ]] || { echo "selected profile does not match modelServing.profile" >&2; exit 2; }
    ;;
  auto)
    first_accelerator="$(jq -r '[.spec.modelServing.profiles[] | select(.kind != "cpu")][0].name' <<<"$runtime_json")"
    [[ "$first_accelerator" == "$PROFILE_NAME" ]] || { echo "auto mode selects '${first_accelerator}' before '${PROFILE_NAME}'; reorder profiles or pin the accelerator profile" >&2; exit 2; }
    ;;
  *)
    echo "hardware validation requires modelServing.mode=accelerator or auto" >&2
    exit 2
    ;;
esac

runtime_labels="app.kubernetes.io/name=trussium,app.kubernetes.io/instance=${RUNTIME_NAME},model-serving=server,runtime.trussium.io/serving-profile=${PROFILE_NAME}"
timeout_seconds="${WAIT_TIMEOUT_SECONDS:-900}"
deadline=$((SECONDS + timeout_seconds))

diagnostics() {
  set +e
  echo "--- TrussiumRuntime status ---"
  kubectl get trussiumruntime "$RUNTIME_NAME" -n "$NAMESPACE" -o yaml
  echo "--- Profile pods ---"
  kubectl get pods -n "$NAMESPACE" -l "$runtime_labels" -o wide
  echo "--- Namespaced events ---"
  kubectl get events -n "$NAMESPACE" --sort-by=.lastTimestamp
  echo "--- Selected profile deployment ---"
  kubectl describe deployment -n "$NAMESPACE" -l "$runtime_labels"
  set -e
}
trap 'status=$?; if (( status != 0 )); then diagnostics; fi; exit "$status"' EXIT

kubectl create namespace "$NAMESPACE"
if [[ -n "${NAMESPACE_CREATED_MARKER:-}" ]]; then
  touch "$NAMESPACE_CREATED_MARKER"
fi
kubectl apply -f "$MANIFEST"

while (( SECONDS < deadline )); do
  observed="$(kubectl get trussiumruntime "$RUNTIME_NAME" -n "$NAMESPACE" -o json 2>/dev/null || true)"
  if [[ -n "$observed" ]]; then
    active="$(jq -r '.status.modelServing.activeProfile // empty' <<<"$observed")"
    prof="$(jq -c --arg name "$PROFILE_NAME" '.status.modelServing.profiles[]? | select(.name == $name)' <<<"$observed" | head -n 1)"
    profile_ready=false
    if [[ -n "$prof" ]]; then
      profile_ready="$(jq -r '.ready // false' <<<"$prof")"
    fi
    if [[ "$profile_ready" == "true" && "$active" == "$PROFILE_NAME" ]]; then
      break
    fi
  fi
  sleep 10
done

if (( SECONDS >= deadline )); then
  observed="$(kubectl get trussiumruntime "$RUNTIME_NAME" -n "$NAMESPACE" -o json)"
  active="$(jq -r '.status.modelServing.activeProfile // empty' <<<"$observed")"
  reason="$(jq -r '.status.modelServing.fallbackReason // empty' <<<"$observed")"
  active_kind="$(jq -r --arg name "$active" '.status.modelServing.profiles[]? | select(.name == $name) | .kind' <<<"$observed")"
  failed_profile="$(jq -c --arg name "$PROFILE_NAME" '.status.modelServing.profiles[]? | select(.name == $name)' <<<"$observed")"
  failed_profile="${failed_profile:-null}"
  failed_reason="$(jq -r '.reason // "Unknown"' <<<"$failed_profile")"
  failed_message="$(jq -r '.message // "No profile status was reported before the readiness deadline."' <<<"$failed_profile")"
  echo "Accelerator profile '${PROFILE_NAME}' did not become active and ready: ${failed_reason}: ${failed_message}" >&2
  {
    echo "## Accelerator hardware validation: profile not ready"
    echo
    echo "- Requested profile: \`${PROFILE_NAME}\` (${profile_kind})"
    echo "- Profile status: `${failed_reason}` — ${failed_message}"
    echo "- Active profile at deadline: `${active:-none}`${active_kind:+ (${active_kind})}"
    [[ -z "$reason" ]] || echo "- Fallback reason: ${reason}"
  } >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
  if [[ "$active_kind" == "cpu" ]]; then
    cpu_pods="$(kubectl get pods -n "$NAMESPACE" -l "app.kubernetes.io/instance=${RUNTIME_NAME},model-serving=server,runtime.trussium.io/serving-profile=${active}" -o json)"
    cpu_pod="$(jq -cer '[.items[] | select(.status.phase == "Running") | select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))] | first' <<<"$cpu_pods" 2>/dev/null || true)"
    if [[ -n "$cpu_pod" ]]; then
      service="$(kubectl get services -n "$NAMESPACE" -l "app.kubernetes.io/name=trussium,app.kubernetes.io/instance=${RUNTIME_NAME},model-serving=server" -o json | jq -cer '.items[0]')"
      service_profile="$(jq -r '.spec.selector["runtime.trussium.io/serving-profile"] // empty' <<<"$service")"
      if [[ "$service_profile" == "$active" ]]; then
        cpu_container="$(jq -r --arg name "$active" '.spec.modelServing.profiles[] | select(.name == $name) | .container.name' <<<"$runtime_json")"
        service_name="$(jq -r '.metadata.name' <<<"$service")"
        service_port="$(jq -r '.spec.ports[0].port' <<<"$service")"
        service_url="http://${service_name}.${NAMESPACE}.svc:${service_port}"
        cpu_pod_name="$(jq -r '.metadata.name' <<<"$cpu_pod")"
        echo "CPU fallback is active and ready; the stable Service selects '${active}'. Checking inference through that Service. Hardware allocation is NOT verified." >&2
        kubectl exec -n "$NAMESPACE" "$cpu_pod_name" -c "$cpu_container" -- sh -ec "SERVING_URL='${service_url}' ${INFERENCE_CHECK_COMMAND}"
      else
        echo "CPU profile is ready but stable Service selects '${service_profile}', expected '${active}'." >&2
        exit 1
      fi
      [[ -z "$reason" ]] || echo "Fallback reason: $reason" >&2
      {
        echo "- CPU fallback Service inference: passed"
        echo "- Hardware allocation: **not verified**"
      } >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
    fi
  fi
  echo "timed out waiting for accelerator profile '${PROFILE_NAME}' to be active and ready" >&2
  exit 1
fi

pods="$(kubectl get pods -n "$NAMESPACE" -l "$runtime_labels" -o json)"
pod="$(jq -cer '[.items[] | select(.spec.nodeName != "") | select(.status.phase == "Running") | select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))] | first' <<<"$pods")" || { echo "no scheduled, ready profile Pod found" >&2; exit 1; }
pod_name="$(jq -r '.metadata.name' <<<"$pod")"
node_name="$(jq -r '.spec.nodeName' <<<"$pod")"
container_name="$(jq -r --arg name "$PROFILE_NAME" '.spec.modelServing.profiles[] | select(.name == $name) | .container.name' <<<"$runtime_json")"

# Compare the critical scheduling fields with the declared profile. Topology
# selectors may gain the operator-owned profile labels, so compare constraints
# by their scheduling policy fields and require every requested label selector.
deployment_list="$(kubectl get deployments -n "$NAMESPACE" -l "$runtime_labels" -o json)"
deployment="$(jq -cer '.items[0]' <<<"$deployment_list")" || { echo "no serving Deployment found for selected profile" >&2; exit 1; }
service_list="$(kubectl get services -n "$NAMESPACE" -l "app.kubernetes.io/name=trussium,app.kubernetes.io/instance=${RUNTIME_NAME},model-serving=server" -o json)"
service="$(jq -cer '.items[0]' <<<"$service_list")" || { echo "no model-serving Service found" >&2; exit 1; }
[[ "$(jq -r '.spec.selector["runtime.trussium.io/serving-profile"] // empty' <<<"$service")" == "$PROFILE_NAME" ]] || { echo "stable Service does not select the active accelerator profile" >&2; exit 1; }
desired_node_selector="$(jq -S '.nodeSelector // {}' <<<"$profile_json")"
actual_node_selector="$(jq -S '.spec.template.spec.nodeSelector // {}' <<<"$deployment")"
[[ "$desired_node_selector" == "$actual_node_selector" ]] || { echo "rendered nodeSelector differs from profile" >&2; exit 1; }
jq -e --argjson desired "$(jq '.tolerations // []' <<<"$profile_json")" '(.spec.template.spec.tolerations // []) as $actual | all($desired[]; . as $d | any($actual[]; .key == $d.key and .operator == $d.operator and .value == $d.value and .effect == $d.effect))' <<<"$deployment" >/dev/null || { echo "rendered Pod does not preserve the configured tolerations" >&2; exit 1; }
jq -e --argjson desired "$(jq '.affinity // {}' <<<"$profile_json")" '(.spec.template.spec.affinity // {}) == $desired' <<<"$deployment" >/dev/null || { echo "rendered Pod affinity differs from profile" >&2; exit 1; }
jq -e --argjson desired "$(jq '.topologySpreadConstraints // []' <<<"$profile_json")" '(.spec.template.spec.topologySpreadConstraints // []) as $actual | all($desired[]; . as $d | any($actual[]; . as $c | $c.topologyKey == $d.topologyKey and $c.maxSkew == $d.maxSkew and $c.whenUnsatisfiable == $d.whenUnsatisfiable and all(($d.labelSelector.matchLabels // {}) | to_entries[]; . as $e | $c.labelSelector.matchLabels[$e.key] == $e.value) and all(($d.labelSelector.matchExpressions // [])[]; . as $e | any(($c.labelSelector.matchExpressions // [])[]; .key == $e.key and .operator == $e.operator and .values == $e.values))))' <<<"$deployment" >/dev/null || { echo "rendered Pod does not preserve configured topology constraints" >&2; exit 1; }

requested_resources="$(jq -S '.container.resources // {}' <<<"$profile_json")"
actual_resources="$(jq -S --arg name "$container_name" '.spec.template.spec.containers[] | select(.name == $name) | .resources // {}' <<<"$deployment")"
[[ "$requested_resources" == "$actual_resources" ]] || { echo "rendered device/resource requests differ from profile" >&2; exit 1; }
jq -e --argjson desired "$(jq '.resourceClaims // []' <<<"$profile_json")" '(.spec.template.spec.resourceClaims // []) == $desired' <<<"$deployment" >/dev/null || { echo "rendered Pod ResourceClaims differ from profile" >&2; exit 1; }
[[ "$(jq -r '.spec.template.spec.runtimeClassName // ""' <<<"$deployment")" == "$(jq -r '.runtimeClassName // ""' <<<"$profile_json")" ]] || { echo "rendered RuntimeClass differs from profile" >&2; exit 1; }
node_json="$(kubectl get node "$node_name" -o json)"
jq -e --argjson selector "$(jq '.nodeSelector // {}' <<<"$profile_json")" '. as $node | all($selector | to_entries[]; $node.metadata.labels[.key] == .value)' <<<"$node_json" >/dev/null || { echo "scheduled node does not satisfy the configured nodeSelector" >&2; exit 1; }
jq -n --argjson pod "$pod" --argjson node "$node_json" '{pod: $pod, node: $node}' \
  | python3 hack/verify-hardware-node.py
if [[ -n "${DEVICE_RESOURCE_NAME:-}" ]]; then
  requested_device="$(jq -r --arg resource "$DEVICE_RESOURCE_NAME" '.container.resources.limits[$resource] // .container.resources.requests[$resource] // "0"' <<<"$profile_json")"
  [[ "$requested_device" != "0" ]] || { echo "profile does not request device resource '${DEVICE_RESOURCE_NAME}'" >&2; exit 1; }
  allocatable_device="$(jq -r --arg resource "$DEVICE_RESOURCE_NAME" '.status.allocatable[$resource] // "0"' <<<"$node_json")"
  requested_count="$(awk -v value="$requested_device" 'BEGIN { if (value ~ /^[0-9]+$/) print value; else print 0 }')"
  allocatable_count="$(awk -v value="$allocatable_device" 'BEGIN { if (value ~ /^[0-9]+$/) print value; else print 0 }')"
  (( requested_count > 0 && allocatable_count >= requested_count )) || {
    echo "scheduled node allocatable ${DEVICE_RESOURCE_NAME}=${allocatable_device} does not satisfy requested ${requested_device}" >&2
    exit 1
  }
fi

echo "Profile '${PROFILE_NAME}' (${profile_kind}) scheduled on node '${node_name}' and reports ready/active."
if [[ "$(jq '.resourceClaims // [] | length' <<<"$profile_json")" -gt 0 ]]; then
  echo "DRA ResourceClaims configured: $(jq -c '.spec.resourceClaims' <<<"$pod")"
fi
kubectl exec -n "$NAMESPACE" "$pod_name" -c "$container_name" -- sh -ec "$DEVICE_CHECK_COMMAND"
service_name="$(jq -r '.metadata.name' <<<"$service")"
service_port="$(jq -r '.spec.ports[0].port' <<<"$service")"
service_url="http://${service_name}.${NAMESPACE}.svc:${service_port}"
kubectl exec -n "$NAMESPACE" "$pod_name" -c "$container_name" -- sh -ec "SERVING_URL='${service_url}' ${INFERENCE_CHECK_COMMAND}"
echo "Hardware-visible device check and model inference smoke command passed for ${profile_kind} profile '${PROFILE_NAME}'."
{
  echo "## Accelerator hardware validation passed"
  echo
  echo "- Profile: \`${PROFILE_NAME}\` (${profile_kind})"
  echo "- Pod: \`${pod_name}\`"
  echo "- Scheduled node: \`${node_name}\`"
  echo "- Device visibility and model inference commands: passed"
} >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
