---
id: observability-intent
title: Observability intent
description: The settings that control what discovery agents and telemetry collectors may observe, and where telemetry goes.
---

# Observability intent

**Observability intent** is the set of choices that controls what ikhnos components may observe. It covers discovery agents and telemetry collectors. It also says where collected telemetry may go.

<Figure name="ObservabilityPlanes" caption="The intent goes down from the server to the agents. Telemetry goes up to FUSION." />

<Figure name="TrustChain" caption="Each part applies its limit itself first. Where the server can check the result, it checks it again." />

## One rule

The permissions installed in a cluster set the maximum the agent can read. The interface can narrow what it reports, but cannot grant extra Kubernetes permissions. Widening the report requires an administrator; increasing the installed permissions requires an update in the cluster.

The discovery agent and telemetry collectors do not change application workloads. An optional controller can manage ikhnos's own agent resources when you install and configure it. It is off by default. See [Access and connection notes](../architecture/trust-model.md) for a short overview.

## Who watches what

| Part | What you decide | Where you decide it |
|---|---|---|
| **Discovery agent** | How much of the cluster it reads, which optional collectors run, which namespaces it leaves out | Connect a cluster, then the agent's panel |
| **Local operator** | Which signals it collects (metrics, logs, traces), for which namespaces, and where it sends them | Pipeline, Set up telemetry |
| **Regional operator** | Which clusters it accepts data from, and where it passes it on | Pipeline, New operator |

## The discovery agent

Three limits work together. The agent reports only what all three allow.

**Access tier** is how much of the cluster the agent reads at all.

| Tier | Name | The agent reads |
|---|---|---|
| 0 | Registered only | The identifier needed to distinguish this cluster; no workloads |
| 1 | Infrastructure | Nodes, storage classes, ingress classes |
| 2 | Services | Namespaces and workloads, and what they depend on |

Tiers 3 and 4 are reserved. The ceiling is set when the agent is installed, the approved tier is what you pick in the interface, and the effective tier is what the agent is doing right now.

**Paused collectors.** Node details, traffic between services and path measurements are three optional collectors. You can pause each one without touching the tier.

**Excluded namespaces.** Namespaces the agent leaves out, on top of whatever its install already leaves out. The system namespaces can never be excluded.

The agent applies all three limits. The server also checks reports before storing them.

## Local operators and their signals

Telemetry is separate from discovery, so it has its own settings. Choose signals such as resource usage, Kubernetes events, or application logs. Each choice explains what it reads and what permission it needs. Collection stays off until you enable it.

Two things are always on: a memory limiter, and redaction. Permissions only ever add, one read-only rule per signal.

Telemetry goes from the cluster to the destination you choose. The server does not carry the telemetry stream. If you choose FUSION, the data is stored alongside the server and can be read through the FUSION API. Usually you apply telemetry changes by running the generated command in the cluster; the optional controller can apply some agent settings when enabled.

## Regional operators

A regional operator gathers telemetry sent by selected clusters and forwards it. It accepts data from the clusters named for it and has no access to the Kubernetes API.

## What stays true

Narrowing in the interface limits what the agent reports, not what its Kubernetes credentials could read. Those permissions are set when it is installed. To reduce them, change `access.tier` in the agent's Helm settings and apply the update in the cluster. See the [permissions reference](../architecture/permissions-reference.md) for the exact access rules.

## Read on

How each limit is enforced is in [Observability intent, in depth](../architecture/observability-intent.md). The signals, scopes and destinations behind local operators are in [Telemetry internals](../architecture/telemetry-intent.md). To set it all up, follow [Telemetry and FUSION](../user-guide/telemetry-and-fusion.md).
