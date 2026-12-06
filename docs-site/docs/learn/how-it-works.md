---
id: how-it-works
title: How ikhnos works
description: A short tour of the server, agents, approval, discovery settings, and optional telemetry.
---

# How ikhnos works

This page follows one cluster from installation to the information you see in ikhnos. You only need to know that Kubernetes runs workloads on machines called nodes. For a first introduction, see [What is ikhnos?](./what-is-ikhnos.md).

## The parts

<Figure name="SystemAtAGlance" caption="Agents connect to the server. Optional telemetry follows a separate path; the next figure shows that data flow in more detail." />

For basic topology discovery, there are three parts:

- **The server** runs the web interface and keeps the shared model and its history.
- **An agent** runs in each cluster you want to observe. It reads permitted information and connects out to the server.
- **You** use the web interface to approve agents, review what they report, and add information that is not available from Kubernetes.

Telemetry adds optional local or regional operators and a storage service called **FUSION**. You can learn about it later in [Telemetry and FUSION](../user-guide/telemetry-and-fusion.md).

For the code-level view, see [Inside ikhnos](../inside/index.md) and the [system overview](../architecture/overview.md).

## Connecting a cluster

<Figure name="EnrollmentSequence" caption="You run the install command, read the code from the agent's pod log, and enter it in the interface to approve that agent." />

From the interface, an administrator creates a one-time enrollment token and a Helm command for the cluster. You run that command in the cluster. The agent checks that it is connecting to the expected server, then displays an approval code in its own pod log. You enter that code in the interface to confirm the new agent.

After approval, the agent and server use certificates to identify each other. You can revoke an agent from the interface. See [Connecting a cluster](../installation/connecting-a-cluster.md) for the steps and [Agent connection details](../architecture/agent-trust-model.md) for a short technical explanation.

## What the agent can report

The agent's installed Kubernetes permissions set the maximum it can read. The server can ask it to report less, and the agent checks that request before applying it. Asking for more requires a change to the agent's installation in the cluster.

The available discovery levels are:

| Level | Information reported |
|---|---|
| 0 — Registered only | Enough to show that the cluster is connected |
| 1 — Infrastructure | Nodes and storage or ingress classes |
| 2 — Services | Namespaces, workloads, and service relationships |

Levels 3 and 4 are reserved. At the supported levels, the discovery agent does not read Secrets or ConfigMaps. Optional collectors can add node details, service traffic, or measurements between clusters. See [Observability intent](./observability-intent.md) for the settings and [Permissions reference](../architecture/permissions-reference.md) for the exact access.

## From observations to views

The agent sends observations to the server. ikhnos keeps observed information separate from details people enter, such as a site's name or a correction to an application grouping. The interface combines these sources when it builds a view and indicates where information came from.

The result can be explored as services and their dependencies, as infrastructure, or as a map of sites. History records changes to the model. Its point-in-time views depend on the configured graph database; see [Status and limits](../project/status-and-limits.md) and [System memory](../architecture/system-memory.md).

For the implementation details, see [From facts to what you see](../inside/data-flow.md).

## Optional telemetry

<Figure name="TelemetryFlow" caption="Telemetry goes from a cluster to the destination you choose. FUSION is optional; the server controls access to it but does not carry the telemetry stream." />

Telemetry is separate from topology discovery. If you enable it, local collectors send selected metrics, logs, or traces to a destination you choose. They can send directly to that destination or through a regional operator. FUSION is an optional destination that stores the data and provides Grafana and an API for reading it.

Telemetry is off until configured. Read [Telemetry and FUSION](../user-guide/telemetry-and-fusion.md) to set it up, or [Telemetry internals](../architecture/telemetry-intent.md) for the technical details.

## Continue

<Cards>
  <Card to="/docs/journey/" kicker="Try it" title="Your first hour">Set up a server and connect a cluster.</Card>
  <Card to="/docs/learn/concepts" kicker="Look up a term" title="Concepts in plain words">Short definitions for the terms used here.</Card>
  <Card to="/docs/inside/" kicker="Read the code view" title="Inside ikhnos">Packages, data flow, and implementation details.</Card>
</Cards>
