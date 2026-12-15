#!/usr/bin/env bash
set -euo pipefail

expected=(EXPECTED_CONTEXT EXPECTED_KUBE_API_SERVER)
for name in "${expected[@]}"; do
  if [[ -z "${!name:-}" ]]; then
    echo "required protected environment variable is missing: ${name}" >&2
    exit 2
  fi
done

command -v kubectl >/dev/null || { echo "kubectl is required" >&2; exit 2; }

actual_context="$(kubectl config current-context)"
if [[ "$actual_context" != "$EXPECTED_CONTEXT" || "$actual_context" != trussium-hw-* ]]; then
  echo "refusing Kubernetes context '$actual_context'; expected dedicated validation context '$EXPECTED_CONTEXT'" >&2
  exit 2
fi

actual_server="$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')"
if [[ "$actual_server" != "$EXPECTED_KUBE_API_SERVER" ]]; then
  echo "refusing Kubernetes API server '$actual_server'; it does not match the protected environment's expected server" >&2
  exit 2
fi

echo "Verified dedicated hardware validation cluster identity: context '$actual_context'."
