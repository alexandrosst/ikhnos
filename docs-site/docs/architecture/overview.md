---
id: overview
title: System overview
description: The server, the agent, and how they fit together across cloud, edge and far-edge clusters.
---

# System overview

<Figure name="SystemAtAGlance" caption="Every connection between a cluster and the server is opened by the agent, so nothing needs a firewall rule to let the server in." />

## The server

One replica, one PersistentVolumeClaim. It's deliberately not built to scale horizontally: it holds a SQLite database (accounts, sessions, the enrollment CA and its private key) that needs a single writer, plus the in-memory state of every connected agent's live stream. There are two listeners, and they have almost nothing in common:

- **`:8443`, the agent port.** gRPC over mutual TLS. Agents connect *out* to this — nothing ever connects in the other direction. The handshake must reach the pod byte-for-byte untouched, which is why this port can never sit behind something that terminates TLS. See [Exposing the agent port](./exposure-options.md).
- **`:8080`, the admin port.** The web UI and the JSON API it's built on. Plain HTTP inside the pod, meant to be put behind a Gateway that terminates TLS (or given its own certificate directly with `admin.tls`). If you don't provide one, the chart generates a self-signed certificate for it automatically rather than refusing to install — real HTTPS for a trial or LAN-reachable install with nothing else to set up.

Optionally, a Neo4j Community instance (bundled by the chart, or your own external one) holds topology history, change events and the audit trail as a temporal graph — every entity gets versions with a `validFrom`/`validTo`, so "what did this look like an hour ago" is one query away, and a `Dependents`/`Dependencies` walk can answer what would be affected by a change. Without it, the same things live in SQLite; the server keeps working exactly the same either way, and if Neo4j is briefly unreachable, events simply buffer in SQLite and drain in once it's back. [System memory](./system-memory.md) covers this in full.

The server **decides nothing on its own**. Nothing is ever deployed or moved without a person approving it.

## The agent

One small pod runs in each cluster. Its cluster-wide role is read-only and controls what it can discover. The agent also has narrow permissions for its own identity and related resources; it does not read Secrets or ConfigMaps at the supported discovery levels. It connects to the server with a short-lived certificate that renews automatically. See [Agent connection details](./agent-trust-model.md) for the enrollment and renewal steps.

Three tiers govern what actually gets reported, always checked in this order: the chart's own `access.tier` is the ceiling (only a `helm upgrade` on the cluster's side can raise it), an administrator's **approved** tier in the UI can only sit at or below that ceiling, and the agent's own **effective** reporting can only sit at or below what's approved. The server can narrow this at any time; it can never widen past the ceiling, and the agent checks that for itself rather than trusting the server to ask nicely. Tier is only one of three independent narrowings an administrator has, alongside pausing individual collectors and excluding namespaces — see [Observability intent](./observability-intent.md) for all three, and for how the server enforces them a second time itself.

## Clusters and tiers

Every connected cluster is labeled <span className="tier-chip tier-chip--cloud">cloud</span>, <span className="tier-chip tier-chip--edge">edge</span> or <span className="tier-chip tier-chip--far">far-edge</span> — this is what the topology views group by. There's nothing structurally different about how an agent behaves in each tier; the distinction is about the landscape you're modeling, not the software. The server proposes a tier from what the agent reports and a person can override it; [the user guide](../user-guide/using-the-ui.md) describes how the estimates are made.

## Images and charts

The chart's defaults already point at this project's own published images, so none of the install commands on this site — nor the one the server itself prints on the **Connect a cluster** screen — ever need `--set image.repository=...`.

## Where to go next

[Agent connection details](./agent-trust-model.md) gives a short explanation of enrollment, certificates and revocation. [Observability intent](./observability-intent.md) covers what an agent can see and report, and how that scope can be narrowed. [System memory](./system-memory.md) explains how changes are recorded and how to ask what depends on what. [Exposing the agent port](./exposure-options.md) covers the ways to connect to `:8443` and why the TLS connection must reach the agent without being terminated first.
