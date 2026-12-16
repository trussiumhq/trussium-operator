#!/usr/bin/env bash
set -euo pipefail

namespace=trussium-cpu-smoke
model=llama3.2:1b
ollama_image=ollama/ollama:0.13.5
cleanup() {
  kubectl delete namespace "$namespace" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl delete namespace ollama --ignore-not-found --wait=false >/dev/null 2>&1 || true
}
trap cleanup EXIT

kubectl create namespace ollama
kubectl apply -n ollama -f - <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: {name: ollama}
spec:
  replicas: 1
  selector: {matchLabels: {app: ollama}}
  template:
    metadata: {labels: {app: ollama}}
    spec:
      containers:
        - name: ollama
          image: ${ollama_image}
          ports: [{name: http, containerPort: 11434}]
          resources:
            requests: {cpu: "2", memory: 3Gi}
            limits: {cpu: "4", memory: 5Gi}
          readinessProbe:
            httpGet: {path: /api/tags, port: http}
            initialDelaySeconds: 5
            periodSeconds: 5
            failureThreshold: 120
---
apiVersion: v1
kind: Service
metadata: {name: ollama}
spec:
  selector: {app: ollama}
  ports: [{name: http, port: 11434, targetPort: http}]
YAML
kubectl rollout status deployment/ollama -n ollama --timeout=10m
kubectl run model-pull -n ollama --restart=Never --image=curlimages/curl:8.12.1 \
  --command -- sh -ec "curl --fail --silent --show-error --retry 60 --retry-connrefused --retry-delay 2 http://ollama:11434/api/pull -d '{\"name\":\"${model}\",\"stream\":false}'"
kubectl wait -n ollama --for=jsonpath='{.status.phase}'=Succeeded pod/model-pull --timeout=12m

kubectl create namespace "$namespace"
kubectl apply -n "$namespace" -f - <<YAML
apiVersion: runtime.trussium.io/v1alpha1
kind: TrussiumRuntime
metadata: {name: llama-smoke}
spec:
  image: {repository: ghcr.io/trussiumhq/trussium, tag: "1.41.0", pullPolicy: IfNotPresent}
  replicas: 1
  provider:
    type: ollama
    model: ${model}
    baseURL: http://ollama.ollama.svc.cluster.local:11434/v1
  service: {type: ClusterIP, port: 9000}
YAML
kubectl wait -n "$namespace" --for=condition=Ready trussiumruntime/llama-smoke --timeout=10m
kubectl rollout status -n "$namespace" deployment/llama-smoke --timeout=10m
kubectl port-forward -n "$namespace" service/llama-smoke 19000:9000 >"$RUNNER_TEMP/trussium-port-forward.log" 2>&1 &
pf_pid=$!
trap 'kill "$pf_pid" 2>/dev/null || true; cleanup' EXIT
ready=false
for _ in $(seq 1 60); do
  if curl --fail --silent --max-time 3 http://127.0.0.1:19000/health/ready >/dev/null; then ready=true; break; fi
  sleep 2
done
if [[ "$ready" != true ]]; then
  echo "Trussium Runtime readiness endpoint did not become ready within 2 minutes" >&2
  exit 1
fi
response_file="$RUNNER_TEMP/trussium-chat-response.json"
status=$(curl --silent --show-error --output "$response_file" --write-out '%{http_code}' \
  http://127.0.0.1:19000/v1/chat/completions \
  -H 'content-type: application/json' \
  --max-time 180 \
  -d "{\"model\":\"${model}\",\"messages\":[{\"role\":\"user\",\"content\":\"Say hello in one short sentence.\"}]}")
if [[ ! "$status" =~ ^2[0-9][0-9]$ ]]; then
  echo "Trussium Runtime chat completion returned HTTP $status" >&2
  cat "$response_file" >&2
  exit 1
fi
response=$(cat "$response_file")
python3 -c 'import json,sys; x=json.load(sys.stdin); text=x["choices"][0]["message"]["content"].strip(); assert len(text) >= 2, "assistant response was empty or too short"; print("CPU model inference passed:", text)' <<<"$response"
