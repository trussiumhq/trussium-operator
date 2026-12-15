#!/usr/bin/env python3
"""Exercise the hardware verifier against a deterministic fake kubectl."""

from __future__ import annotations

import json
import os
from pathlib import Path
import subprocess
import tempfile
import textwrap
import unittest


ROOT = Path(__file__).resolve().parents[2]
VERIFIER = ROOT / "hack" / "verify-hardware-serving.sh"

MOCK_KUBECTL = r'''#!/usr/bin/env python3
import json
import os
import sys

args = sys.argv[1:]
scenario = json.loads(open(os.environ["SCENARIO"], encoding="utf-8").read())
with open(os.environ["KUBECTL_LOG"], "a", encoding="utf-8") as log:
    log.write(json.dumps(args) + "\n")

def emit(value):
    print(json.dumps(value))

if args[:3] == ["config", "current-context"]:
    print(scenario.get("context", "trussium-hw-simulated"))
elif args[:2] == ["create", "namespace"]:
    print("namespace created")
elif args[0] == "create" and "--dry-run=client" in args:
    emit(scenario["runtime"])
elif args[0] == "apply":
    print("applied")
elif args[0] == "get" and args[1] == "trussiumruntime":
    emit(scenario["observedRuntime"])
elif args[0] == "get" and args[1] == "pods":
    selector = args[args.index("-l") + 1]
    profile = selector.split("runtime.trussium.io/serving-profile=", 1)[1]
    emit({"items": scenario.get("pods", {}).get(profile, [])})
elif args[0] == "get" and args[1] == "deployments":
    selector = args[args.index("-l") + 1]
    profile = selector.split("runtime.trussium.io/serving-profile=", 1)[1]
    emit({"items": scenario.get("deployments", {}).get(profile, [])})
elif args[0] == "get" and args[1] == "services":
    emit({"items": [scenario["service"]]})
elif args[0] == "get" and args[1] == "node":
    emit(scenario["node"])
elif args[0] == "exec":
    command = args[-1]
    if scenario.get("failInference") and "SERVING_URL=" in command:
        print("simulated inference failure", file=sys.stderr)
        sys.exit(9)
    print("command passed")
elif args[0] == "describe":
    print("simulated deployment description")
elif args[0] == "get" and args[1] == "events":
    emit({"items": []})
elif args[0] == "get" and args[1] == "resourceclaims":
    emit({"items": []})
elif args[0] == "delete":
    print("deleted")
else:
    print("unexpected kubectl invocation: " + json.dumps(args), file=sys.stderr)
    sys.exit(2)
'''


def profile(name: str, kind: str) -> dict:
    item = {
        "name": name,
        "kind": kind,
        "port": 8000,
        "container": {
            "name": "server",
            "image": "example.invalid/model-server:test",
            "readinessProbe": {
                "httpGet": {"path": "/health", "port": 8000},
            },
            "resources": {"requests": {}, "limits": {}},
        },
        "nodeSelector": {},
        "tolerations": [],
        "affinity": None,
        "topologySpreadConstraints": [],
        "resourceClaims": [],
        "runtimeClassName": "",
    }
    if kind == "gpu":
        item["container"]["resources"] = {
            "requests": {"vendor.example/gpu": "1"},
            "limits": {"vendor.example/gpu": "1"},
        }
        item["nodeSelector"] = {"accelerator.example/class": "gpu-test"}
        item["tolerations"] = [{
            "key": "accelerator", "operator": "Exists", "value": "",
            "effect": "NoSchedule",
        }]
        item["topologySpreadConstraints"] = [{
            "maxSkew": 1,
            "topologyKey": "topology.kubernetes.io/zone",
            "whenUnsatisfiable": "DoNotSchedule",
            "labelSelector": {"matchLabels": {"workload": "model-server"}},
        }]
    if kind == "tpu":
        item["container"]["resources"] = {
            "requests": {"vendor.example/tpu": "1"},
            "limits": {"vendor.example/tpu": "1"},
        }
        item["nodeSelector"] = {"accelerator.example/class": "tpu-test"}
        item["affinity"] = {"nodeAffinity": {
            "requiredDuringSchedulingIgnoredDuringExecution": {
                "nodeSelectorTerms": [{"matchExpressions": [{
                    "key": "accelerator.example/topology",
                    "operator": "In",
                    "values": ["2x2"],
                }]}],
            },
        }}
        item["resourceClaims"] = [{
            "name": "device", "resourceClaimName": "tpu-test-claim",
        }]
    return item


def make_scenario(kind: str = "gpu", *, fallback: bool = False) -> dict:
    selected = profile("accelerator", kind)
    profiles = [selected]
    if fallback:
        profiles.append(profile("cpu", "cpu"))
    runtime = {
        "apiVersion": "runtime.trussium.io/v1alpha1",
        "kind": "TrussiumRuntime",
        "metadata": {"name": "runtime", "namespace": "hw-test"},
        "spec": {
            "provider": {"type": "openai"},
            "modelServing": {
                "mode": "auto" if fallback else "accelerator",
                "profile": "accelerator" if not fallback else "",
                "fallbackEnabled": fallback,
                "profiles": profiles,
            },
        },
    }
    observed_active = "cpu" if fallback else "accelerator"
    observed = {
        "apiVersion": runtime["apiVersion"],
        "kind": runtime["kind"],
        "metadata": runtime["metadata"],
        "status": {"modelServing": {
            "activeProfile": observed_active,
            "fallbackReason": "Unschedulable: no matching accelerator capacity" if fallback else "",
            "profiles": [
                {
                    "name": selected["name"], "kind": kind, "ready": not fallback,
                    "reason": "Unschedulable" if fallback else "Ready",
                    "message": "no matching accelerator capacity" if fallback else "model loaded",
                },
                *([{"name": "cpu", "kind": "cpu", "ready": True}] if fallback else []),
            ],
        }},
    }
    def deployment_for(p: dict) -> dict:
        pod_spec = {
            "containers": [{
                "name": p["container"]["name"],
                "resources": p["container"].get("resources", {}),
            }],
            "nodeSelector": p.get("nodeSelector", {}),
            "tolerations": p.get("tolerations", []),
            "affinity": p.get("affinity"),
            "topologySpreadConstraints": [],
            "resourceClaims": p.get("resourceClaims", []),
            "runtimeClassName": p.get("runtimeClassName", ""),
        }
        for constraint in p.get("topologySpreadConstraints", []):
            rendered = dict(constraint)
            selector = dict(rendered.get("labelSelector", {}))
            labels = dict(selector.get("matchLabels", {}))
            labels.update({
                "app.kubernetes.io/name": "trussium",
                "app.kubernetes.io/instance": "runtime",
                "model-serving": "server",
                "runtime.trussium.io/serving-profile": p["name"],
            })
            selector["matchLabels"] = labels
            rendered["labelSelector"] = selector
            pod_spec["topologySpreadConstraints"].append(rendered)
        return {"metadata": {"name": "runtime-serve-" + p["name"]},
                "spec": {"template": {"spec": pod_spec}}}

    chosen = next(p for p in profiles if p["name"] == observed_active)
    chosen_deployment = deployment_for(chosen)
    pod = {
        "metadata": {"name": "runtime-serve-" + chosen["name"] + "-pod"},
        "spec": dict(chosen_deployment["spec"]["template"]["spec"], nodeName="node-test"),
        "status": {
            "phase": "Running",
            "conditions": [{"type": "Ready", "status": "True"}],
        },
    }
    node_labels = dict(chosen.get("nodeSelector", {}))
    for constraint in chosen.get("topologySpreadConstraints", []):
        node_labels.setdefault(constraint["topologyKey"], "zone-a")
    affinity = chosen.get("affinity") or {}
    required = affinity.get("nodeAffinity", {}).get(
        "requiredDuringSchedulingIgnoredDuringExecution", {}
    )
    for term in required.get("nodeSelectorTerms", []):
        for expression in term.get("matchExpressions", []):
            if expression.get("operator") == "In" and expression.get("values"):
                node_labels.setdefault(expression["key"], expression["values"][0])
    node_taints = ([{
        "key": "accelerator", "value": "gpu", "effect": "NoSchedule",
    }] if kind == "gpu" else [])
    return {
        "runtime": runtime,
        "observedRuntime": observed,
        "pods": {chosen["name"]: [pod]},
        "deployments": {chosen["name"]: [chosen_deployment]},
        "service": {"metadata": {"name": "runtime-model-serving"}, "spec": {
            "selector": {"runtime.trussium.io/serving-profile": observed_active},
            "ports": [{"port": 8000}],
        }},
        "node": {
            "metadata": {
                "name": "node-test", "labels": node_labels, "taints": node_taints,
            },
            "status": {"allocatable": {
                "vendor.example/gpu": "1", "vendor.example/tpu": "1",
            }},
        },
    }


class HardwareVerifierTests(unittest.TestCase):
    def run_verifier(self, scenario: dict, *, kind: str = "gpu", expected_context: str = "trussium-hw-simulated", timeout: str = "10") -> tuple[subprocess.CompletedProcess[str], Path, Path]:
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        temp_path = Path(temp.name)
        mock_path = temp_path / "mock_kubectl.py"
        mock_path.write_text(MOCK_KUBECTL, encoding="utf-8")
        mock_path.chmod(0o755)
        kubectl_path = temp_path / "kubectl"
        kubectl_path.write_text(
            "#!/bin/sh\nexec python3 \"$MOCK_KUBECTL\" \"$@\"\n",
            encoding="utf-8",
        )
        kubectl_path.chmod(0o755)
        manifest_path = temp_path / "runtime.json"
        manifest_path.write_text(json.dumps(scenario["runtime"]), encoding="utf-8")
        scenario_path = temp_path / "scenario.json"
        scenario_path.write_text(json.dumps(scenario), encoding="utf-8")
        log_path = temp_path / "kubectl.log"
        marker_path = temp_path / "namespace-created"
        summary_path = temp_path / "summary.md"
        env = os.environ.copy()
        env.update({
            "PATH": str(temp_path) + os.pathsep + env.get("PATH", ""),
            "MOCK_KUBECTL": str(mock_path),
            "SCENARIO": str(scenario_path),
            "KUBECTL_LOG": str(log_path),
            "EXPECTED_CONTEXT": expected_context,
            "NAMESPACE": "hw-test",
            "RUNTIME_NAME": "runtime",
            "PROFILE_NAME": "accelerator",
            "EXPECTED_ACCELERATOR": kind,
            "DEVICE_CHECK_COMMAND": "check-accelerator-device",
            "DEVICE_RESOURCE_NAME": "vendor.example/gpu" if kind == "gpu" else "vendor.example/tpu",
            "INFERENCE_CHECK_COMMAND": 'curl --fail "$SERVING_URL/v1/models"',
            "MANIFEST": str(manifest_path),
            "WAIT_TIMEOUT_SECONDS": timeout,
            "NAMESPACE_CREATED_MARKER": str(marker_path),
            "GITHUB_STEP_SUMMARY": str(summary_path),
        })
        result = subprocess.run(
            ["bash", str(VERIFIER)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )
        return result, log_path, summary_path

    def test_gpu_profile_checks_device_resources_placement_and_inference(self) -> None:
        result, log_path, _ = self.run_verifier(make_scenario("gpu"), kind="gpu")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("scheduled on node 'node-test'", result.stdout)
        calls = log_path.read_text(encoding="utf-8")
        self.assertIn("check-accelerator-device", calls)
        self.assertIn("SERVING_URL=", calls)

    def test_tpu_dra_profile_checks_claim_and_affinity(self) -> None:
        result, log_path, _ = self.run_verifier(make_scenario("tpu"), kind="tpu")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("DRA ResourceClaims configured", result.stdout)
        self.assertIn("check-accelerator-device", log_path.read_text(encoding="utf-8"))

    def test_scheduled_node_must_satisfy_required_affinity(self) -> None:
        scenario = make_scenario("tpu")
        scenario["node"]["metadata"]["labels"].pop("accelerator.example/topology")
        result, log_path, _ = self.run_verifier(scenario, kind="tpu")
        self.assertEqual(result.returncode, 1)
        self.assertIn("does not satisfy required node affinity", result.stderr)
        self.assertNotIn("check-accelerator-device", log_path.read_text(encoding="utf-8"))

    def test_scheduled_node_must_have_topology_label(self) -> None:
        scenario = make_scenario("gpu")
        scenario["node"]["metadata"]["labels"].pop("topology.kubernetes.io/zone")
        result, _, _ = self.run_verifier(scenario, kind="gpu")
        self.assertEqual(result.returncode, 1)
        self.assertIn("missing topology label topology.kubernetes.io/zone", result.stderr)

    def test_scheduled_node_hard_taints_must_be_tolerated(self) -> None:
        scenario = make_scenario("gpu")
        scenario["node"]["metadata"]["taints"][0]["key"] = "unrelated"
        result, _, _ = self.run_verifier(scenario, kind="gpu")
        self.assertEqual(result.returncode, 1)
        self.assertIn("untolerated hard taint unrelated=gpu:NoSchedule", result.stderr)

    def test_scheduled_node_must_have_requested_device_capacity(self) -> None:
        scenario = make_scenario("gpu")
        scenario["node"]["status"]["allocatable"]["vendor.example/gpu"] = "0"
        result, log_path, _ = self.run_verifier(scenario, kind="gpu")
        self.assertEqual(result.returncode, 1)
        self.assertIn("allocatable vendor.example/gpu=0 does not satisfy requested 1", result.stderr)
        self.assertNotIn("check-accelerator-device", log_path.read_text(encoding="utf-8"))

    def test_unready_accelerator_reports_reason_and_exercises_cpu_fallback(self) -> None:
        result, log_path, summary_path = self.run_verifier(
            make_scenario("gpu", fallback=True), kind="gpu", timeout="0",
        )
        self.assertEqual(result.returncode, 1)
        self.assertIn("Unschedulable: no matching accelerator capacity", result.stderr)
        self.assertIn("CPU fallback Service inference: passed", summary_path.read_text(encoding="utf-8"))
        calls = log_path.read_text(encoding="utf-8")
        self.assertIn("runtime-serve-cpu-pod", calls)
        self.assertIn("SERVING_URL='http://runtime-model-serving.hw-test.svc:8000'", calls)

    def test_model_load_failure_is_reported_while_cpu_fallback_is_verified(self) -> None:
        scenario = make_scenario("gpu", fallback=True)
        profile_status = scenario["observedRuntime"]["status"]["modelServing"]["profiles"][0]
        profile_status.update({"reason": "ModelNotReady", "message": "weights exceeded GPU memory"})
        scenario["observedRuntime"]["status"]["modelServing"]["fallbackReason"] = (
            'profile "accelerator" is not ready (ModelNotReady): weights exceeded GPU memory'
        )
        result, _, summary = self.run_verifier(scenario, kind="gpu", timeout="0")
        self.assertEqual(result.returncode, 1)
        self.assertIn("ModelNotReady: weights exceeded GPU memory", result.stderr)
        self.assertIn("CPU fallback Service inference: passed", summary.read_text(encoding="utf-8"))

    def test_wrong_context_is_refused_before_creating_namespace(self) -> None:
        result, log_path, _ = self.run_verifier(
            make_scenario("gpu"), expected_context="production", kind="gpu",
        )
        self.assertEqual(result.returncode, 2)
        self.assertIn("refusing to touch Kubernetes context", result.stderr)
        calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines()]
        self.assertFalse(any(call[:2] == ["create", "namespace"] for call in calls))


if __name__ == "__main__":
    unittest.main(verbosity=2)
