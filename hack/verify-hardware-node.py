#!/usr/bin/env python3
"""Verify that a scheduled serving Pod's node satisfies its placement policy.

The hardware validation workflow already checks that the operator rendered the
profile's PodSpec. This check validates the *observed* node against required
node affinity and topology, and confirms hard node taints are tolerated.
"""

from __future__ import annotations

import json
import sys
from typing import Any


def _matches_requirement(requirement: dict[str, Any], values: dict[str, str]) -> bool:
    key = requirement.get("key", "")
    operator = requirement.get("operator", "")
    expected = [str(value) for value in requirement.get("values", [])]
    exists = key in values
    actual = values.get(key, "")

    if operator == "In":
        return exists and actual in expected
    if operator == "NotIn":
        return not exists or actual not in expected
    if operator == "Exists":
        return exists
    if operator == "DoesNotExist":
        return not exists
    if operator in {"Gt", "Lt"}:
        if not exists or len(expected) != 1:
            return False
        try:
            actual_number, expected_number = int(actual), int(expected[0])
        except ValueError:
            return False
        return actual_number > expected_number if operator == "Gt" else actual_number < expected_number
    return False


def _matches_selector(selector: dict[str, Any], values: dict[str, str]) -> bool:
    return all(
        values.get(key) == value
        for key, value in selector.get("matchLabels", {}).items()
    ) and all(
        _matches_requirement(requirement, values)
        for requirement in selector.get("matchExpressions", [])
    )


def _matches_required_affinity(affinity: dict[str, Any], node: dict[str, Any]) -> bool:
    node_affinity = affinity.get("nodeAffinity") or {}
    required = node_affinity.get("requiredDuringSchedulingIgnoredDuringExecution")
    if not required:
        return True

    labels = node.get("metadata", {}).get("labels") or {}
    fields = {"metadata.name": node.get("metadata", {}).get("name", "")}
    terms = required.get("nodeSelectorTerms", [])
    # Kubernetes treats an empty required node selector as matching no nodes.
    if not terms:
        return False

    for term in terms:
        expressions_match = all(
            _matches_requirement(requirement, labels)
            for requirement in term.get("matchExpressions", [])
        )
        fields_match = all(
            _matches_requirement(requirement, fields)
            for requirement in term.get("matchFields", [])
        )
        if expressions_match and fields_match:
            return True
    return False


def _tolerates(taint: dict[str, Any], tolerations: list[dict[str, Any]]) -> bool:
    for toleration in tolerations:
        effect = toleration.get("effect", "")
        if effect and effect != taint.get("effect", ""):
            continue
        operator = toleration.get("operator", "Equal")
        key = toleration.get("key", "")
        if operator == "Exists":
            if not key or key == taint.get("key"):
                return True
        elif (
            operator == "Equal"
            and key == taint.get("key")
            and toleration.get("value", "") == taint.get("value", "")
        ):
            return True
    return False


def validate(observed: dict[str, Any]) -> list[str]:
    pod = observed["pod"]
    node = observed["node"]
    pod_spec = pod.get("spec", {})
    node_metadata = node.get("metadata", {})
    labels = node_metadata.get("labels") or {}
    errors: list[str] = []

    for key, value in (pod_spec.get("nodeSelector") or {}).items():
        if labels.get(key) != value:
            errors.append(f"scheduled node is missing nodeSelector {key}={value}")

    if not _matches_required_affinity(pod_spec.get("affinity") or {}, node):
        errors.append("scheduled node does not satisfy required node affinity")

    for constraint in pod_spec.get("topologySpreadConstraints") or []:
        key = constraint.get("topologyKey", "")
        if key and key not in labels:
            errors.append(f"scheduled node is missing topology label {key}")

    tolerations = pod_spec.get("tolerations") or []
    for taint in node_metadata.get("taints") or []:
        if taint.get("effect") in {"NoSchedule", "NoExecute"} and not _tolerates(taint, tolerations):
            errors.append(
                "scheduled node has an untolerated hard taint "
                f"{taint.get('key')}={taint.get('value', '')}:{taint.get('effect')}"
            )
    return errors


def main() -> int:
    try:
        observed = json.load(sys.stdin)
        errors = validate(observed)
    except (KeyError, TypeError, json.JSONDecodeError) as error:
        print(f"invalid node validation input: {error}", file=sys.stderr)
        return 2
    if errors:
        for error in errors:
            print(error, file=sys.stderr)
        return 1
    print("scheduled node satisfies nodeSelector, required affinity, topology labels, and hard-taint tolerations")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
