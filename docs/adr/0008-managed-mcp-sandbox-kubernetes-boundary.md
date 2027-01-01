# ADR 0008: Keep managed MCP Sandbox traffic inside Kubernetes

- **Status:** Accepted
- **Date:** 2026-12-23

## Context

The Operator can deploy an MCP Sandbox for a TrussiumRuntime and can register
standalone TrussiumSandbox resources with a Harness. These workloads run inside
Kubernetes and should use stable cluster networking and Kubernetes-managed
credentials. Link-local mDNS is unsuitable for pods: it may not cross CNI
boundaries and would duplicate Kubernetes service discovery.

Credentials and tool traffic must use TLS by default. Clusters may use
organization-managed private CAs; the Operator should reference existing
Secrets rather than mint or expose certificate material. Plain HTTP remains
available only as an explicit acknowledgement for isolated test environments.

## Decision

- Address managed workers through their stable Kubernetes Service DNS name.
- Disable mDNS advertising for pod workers.
- Configure worker HTTPS from a pre-created TLS Secret and configure Harness
  trust from an explicitly referenced CA Secret.
- Require the service DNS name in the server certificate SAN.
- Keep node and approval credentials in Kubernetes Secrets and inject them by
  Secret reference; never write values into CR status or Helm values.
- Restrict worker ingress with a NetworkPolicy to the managed Harness/runtime
  peers where the selected deployment enables that policy.
- Keep HTTP registration opt-in and marked unencrypted. Do not use it as the
  default for a production worker.
- Update workers by changing the desired image reference through Helm or the
  Operator and let Kubernetes roll the workload. LAN relay updates do not
  apply to pod-managed workers.

## Consequences

This path works on Kubernetes clusters that provide ordinary Service DNS,
Secrets, persistent storage when approval replay persistence is enabled, and
the configured NetworkPolicy enforcement. It does not depend on mDNS or an
internet gateway. Cross-cluster access requires an explicitly routed private
endpoint and certificate SAN/trust configuration; it is not automatic
discovery.

Kubernetes controls rollout and pod health. A single-replica worker can be
temporarily unavailable during a restart; zero-downtime behavior requires
multiple replicas and a compatible durable approval-state design.

## Validation

Validate rendered chart and Operator resources, a Kind lifecycle, service DNS,
TLS configuration, Harness CA trust, NetworkPolicy behavior, and a real MCP
request before claiming the managed Kubernetes path works. Tests that use
HTTP must explicitly set the insecure-HTTP acknowledgement.
