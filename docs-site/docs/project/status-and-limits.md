---
id: status-and-limits
title: Status and limits
description: What ikhnos does today, how it was tested, what has never been run for real, and what is not built.
---

# Status and limits

ikhnos is an early research project and is **pre-1.0**. The main workflow today is discovery and viewing. The agent does not change application workloads; it has narrow permissions for its own identity and related resources. Reserved access tiers 3 and 4 are refused. An optional controller is also in the repository; it is off unless configured. This page lists what has been tested and where the testing stops.

## Where it stands

Implemented: account sign-in with optional two-factor, organisations and roles, agent approval, an audit trail, cluster discovery, topology history, path measurements, and optional telemetry through FUSION. These features have different levels of testing; implementation alone does not mean that each deployment has been validated. The limits below describe what has and has not been exercised.

The project is not currently focused on deploying workloads or moving them between clusters. See the [roadmap](./roadmap.md) for possible research directions; it is not a schedule or a promise.

## How it was tested

So far, testing has covered:

- Go unit and integration tests. Some run with Go's `-race` option, which checks for certain concurrency problems.
- Server and agent integration against a single-node k3s API in a test sandbox.
- The traffic observer's eBPF program against loopback traffic (network traffic on the same machine).

The test environment cannot run the project's pods on real cluster nodes. The checks above therefore do not replace testing the full setup on other clusters and networks.

## What has not been run for real

- **A production cluster or DaemonSet.** A DaemonSet runs a pod on each selected node. The node probe and traffic observer have been checked as programs and in tests, not as pods on real nodes.
- **A second live cluster.** Cross-cluster resolution is covered by tests that feed two clusters' facts, not by two live clusters.
- **A running service mesh.** Mesh *detection* is tested against the Kubernetes objects a mesh creates (Istio, Linkerd, Cilium), never against a running proxy. Pod Security enforcement is also untested.
- **Other platforms.** The arm64 build has not been run. IPv6 code exists but has not been tested in an IPv6 environment. The eBPF collector has not been tested across Linux distributions and kernels; it needs Linux 5.9 or newer with BTF, while older kernels use a conntrack fallback. kube-proxy setups are also untested.
- **Scale and network conditions.** Measurements so far are TCP connection times on local addresses. Wide-area networks, ICMP-only networks, and hosts that block TCP have not been tested. A test created a view with 60,000 workloads; no cluster of that size was used.
- **The Grafana dashboards** are checked by tests for valid JSON, consistent identifiers and links between them, and a bounded size. They have not been rendered against a live Grafana in every deployment shape.

## What is not built

- OIDC and SSO: local accounts only (with TOTP, email codes and passkeys as second factors).
- Ambient-mesh traffic attribution: HBONE hides the workload-to-workload hop from the observer.
- Cilium mesh detection, and Consul or Kuma control-plane recognition (their sidecars are recognised, their control planes are not).
- Authorization policies and `DestinationRule` or `Server` TLS settings: only `PeerAuthentication` is read.
- A Neo4j *import* mode.
- A hard multi-tenant boundary in Neo4j Community: tenants are separated by query, not by database. Run one Neo4j per tenant, or Enterprise composite databases, if you need that.

## History caveat

A past view in History shows what agents discovered back then, with today's names, sites and policy, because only discovery is recorded.

## Supported clusters

The agent chart's own table is the source of truth: k3s is tested end to end on a live cluster; kubeadm, kind and minikube are expected to work but were not yet run live; EKS, GKE and AKS with Standard nodes are expected to work and untested; OpenShift, GKE Autopilot, EKS Fargate, IPv6-only and SELinux-enforcing setups are not supported by the telemetry pods. See the [agent Helm values](../reference/agent-helm-values.md) and the chart's README.
