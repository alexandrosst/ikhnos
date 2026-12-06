---
id: concepts
title: Concepts in plain words
description: Short explanations of the main terms used in ikhnos, with links to the detailed guides.
---

# Concepts in plain words

You do not need to learn these terms before trying ikhnos. Use this page when you meet a word you want explained.

## The parts

| Term | Meaning | More detail |
|---|---|---|
| **Server** | The program that provides the web interface and keeps the shared model, accounts, and history. | [Inside the server](../inside/server.md) |
| **Agent** | A pod installed in a cluster. It reads permitted information and connects out to the server. | [Inside the agent](../inside/agent.md) |
| **Agent port** | Server port `8443`. Agents connect here using mutual TLS. A network gateway must pass this connection through without ending TLS. | [Exposing the agent port](../architecture/exposure-options.md) |
| **Admin port** | Server port `8080`. It serves the web interface and JSON API. For access from other networks, put it behind HTTPS. | [Longer-running setup](../installation/production-cluster.md) |
| **Local operator** | The telemetry collector installed in a cluster when you choose to collect signals there. | [Telemetry internals](../architecture/telemetry-intent.md) |
| **Regional operator** | An optional collector that gathers telemetry sent by several clusters and forwards it. | [Regional operators](../architecture/regional-operators.md) |
| **FUSION** | An optional set of services for storing and reading metrics, logs, and traces. It includes Grafana for dashboards. | [FUSION and Grafana](../architecture/fusion-grafana.md) |

## The landscape

| Term | Meaning | More detail |
|---|---|---|
| **Cluster** | A Kubernetes cluster connected through an agent. | [Using the interface](../user-guide/using-the-ui.md) |
| **Cluster tier** | A label for where a cluster sits: cloud, edge, or far edge. ikhnos can suggest a tier, and you can change it. It does not change agent permissions. | [System overview](../architecture/overview.md) |
| **Access tier** | A limit on what the agent may report: registered only, infrastructure, or services. Higher tiers include more information. | [Observability intent](./observability-intent.md) |
| **Site** | A place you name, such as a region, factory, or shop. Clusters and devices can be assigned to sites. | [Using the interface](../user-guide/using-the-ui.md) |
| **Device** | A non-Kubernetes item, such as a sensor or camera, that a service may use. | [Using the interface](../user-guide/using-the-ui.md) |
| **Application** | A group of services that belong together. ikhnos may suggest a group based on labels or traffic; a person can accept, edit, or dismiss it. | [Namespaces and services](../user-guide/namespaces-and-services.md) |
| **Suggestion** | A possible grouping or other finding that ikhnos leaves for a person to review. | [Using the interface](../user-guide/using-the-ui.md) |

## Trust and access

| Term | Meaning | More detail |
|---|---|---|
| **Enrollment token** | A one-use secret in the agent install command. It expires after one hour. | [Connecting a cluster](../installation/connecting-a-cluster.md) |
| **Approval code** | A short code printed in the new agent's pod log. Entering it confirms that someone with cluster access approved this agent. | [Agent connection details](../architecture/agent-trust-model.md) |
| **CA pin** | A fingerprint in the install command. The agent checks it to confirm it has reached the intended server. | [Agent connection details](../architecture/agent-trust-model.md) |
| **Mutual TLS** | A connection where both the agent and server present certificates to identify themselves. | [Agent connection details](../architecture/agent-trust-model.md) |
| **Observability intent** | The settings that say what discovery and telemetry components may observe. The settings can narrow what was allowed at installation. | [Observability intent](./observability-intent.md) |
| **Role** | A person's permissions: viewer, editor, admin, or owner. | [Approvals in depth](../user-guide/approvals-in-depth.md) |
| **Collector** | An optional part that gathers a particular kind of information, such as node details or traffic. | [Observability intent](./observability-intent.md) |

## Information and history

| Term | Meaning | More detail |
|---|---|---|
| **Observed** | Information reported by an agent. | [From facts to what you see](../inside/data-flow.md) |
| **Declared** | Information entered or corrected by a person. It is stored separately from observations. | [From facts to what you see](../inside/data-flow.md) |
| **Model** | The view ikhnos builds from observed and declared information. | [From facts to what you see](../inside/data-flow.md) |
| **Version** | A saved period describing what an item looked like. A change starts a new version. | [System memory](../architecture/system-memory.md) |
| **Event** | A record of a change and why it was made. | [System memory](../architecture/system-memory.md) |
| **Condition** | A status such as Connected. It can be true, false, or unknown when ikhnos lacks enough information. | [Config channel](../inside/config-channel.md) |

## Telemetry

| Term | Meaning | More detail |
|---|---|---|
| **Metric** | A number measured over time, such as memory use. | [Telemetry internals](../architecture/telemetry-intent.md) |
| **Log** | A timestamped message from a system or application. | [Telemetry and FUSION](../user-guide/telemetry-and-fusion.md) |
| **Trace** | A record of a request as it moves through services. | [FUSION API](../architecture/fusion-api.md) |
| **OTLP** | OpenTelemetry's protocol for sending metrics, logs, and traces. | [Telemetry internals](../architecture/telemetry-intent.md) |
| **Pipeline** | The route telemetry takes from a cluster to its destination. The Pipeline page shows the parts and their status. | [Using the interface](../user-guide/using-the-ui.md) |
| **Cluster link** | A connection between two selected clusters, measured for delay, loss, and jitter. | [Cluster links](../architecture/cluster-links.md) |
