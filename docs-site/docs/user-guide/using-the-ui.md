---
id: using-the-ui
title: Using the interface
description: "A tour of the main interface pages: topology, agents, telemetry, lists, team access, and history."
---

# Using the interface

This guide assumes a server is running and a cluster is connected. If you have not tried ikhnos yet, start with [Your first hour](../journey/index.md). Each section introduces a page and links to a more detailed guide where available.

<Video src="tour" label="A pointer moves through the topology, infrastructure and map views, then the clusters and services tables, agents, history and search" caption="A minute in the interface, on the built-in sample landscape (Berlin, Athens and Paris)." />

## Topology

<Video src="topology" label="The topology: clusters in Berlin, Athens and Paris, a service's details, the machines, the map with its traffic, and the filter" caption="The same landscape as a graph, as machines and on a map. Click anything to see its details." />

Topology shows one model in four views:

- **Application** shows your services grouped by the cluster they run in, with their dependencies as lines. Devices sit below the clusters they connect to.
- **Infrastructure** shows the machines underneath: virtual machines, bare metal and edge devices.
- **Map** shows where your sites are. Moving dashes are traffic between sites, faster when it is busier.
- **Telemetry** shows what each cluster reports.

Click a service, node, or cluster to focus on it. Hover over a line to see available details such as protocol, traffic, and latency. Use **Filter** to show selected clusters or applications. Services with no pod in a cluster are always hidden and show up on their own once they have a pod ([why](./namespaces-and-services.md#services-with-no-pods-are-hidden)). **Options → Show → Platform** adds the telemetry path to the graph.

## Agents

Open **Manage → Agents** to connect and manage clusters. Choose **Connect a cluster** to start the wizard.

Expand a row to see the agent's status and what it is allowed to report. An editor or administrator can narrow its reports by pausing a collector or excluding namespaces. Reporting more may require an administrator's approval; increasing the agent's Kubernetes permissions requires an update in the cluster. The [observability intent](../learn/observability-intent.md) guide explains these settings.

An administrator can revoke an agent from its panel. The interface shows what remains in the cluster and how to remove it. Information it reported can remain in the topology until its retention period ends ([details](../architecture/lifecycle.md)).

The **Suggestions** tab lists possible application groupings and other findings for you to review. Accept, edit, or dismiss them. **Seen and gone** lists agents that have disconnected or been removed.

## Telemetry: Pipeline and FUSION

**Pipeline** shows the route telemetry takes through the collectors and into its destination. It also shows which parts need attention. Use **Set up telemetry** to choose what a cluster sends, or **New operator** to add an optional regional collector.

**FUSION** stores and provides access to telemetry. Its tabs are **Overview**, **Data**, **Metrics** (the catalogue of every metric the telemetry can send, and which arrive), **Access**, and **Settings**. Choose **Open Grafana** to view dashboards.

The step-by-step is in [Telemetry and FUSION](./telemetry-and-fusion.md). **System health** shows the server and each agent as they are right now.

## Lists and their panels

Clusters, Nodes, Namespaces, Services, Devices, Applications and Sites each have a table with the same filters and column picker. Click a row to open its panel.

A **lock** beside a value means an agent reported it; a **pencil** means a person entered it. Choose **Override** to replace a reported value. Your change remains after rediscovery. Choose **Reset** to use the latest reported value again. Labels, sensitivity, and a device's application, site, and node are entered by a person.

Namespaces come from the cluster and cannot be edited in ikhnos. See [Namespaces and services](./namespaces-and-services.md) for how they are filtered and grouped.

<details>
<summary>How ikhnos guesses cluster tiers and machine types</summary>

Each cluster gets a suggested tier (cloud, edge, or far edge). Each node gets a suggested type and role. These are estimates based on information the agent reports. A dot marks a low-confidence estimate; the interface shows the reason. You can change a suggested value with **Override**, and your choice is kept when the cluster is rediscovered.

The rules, in order:

- **Cloud.** A node whose provider ID names a public cloud (AWS, Google Cloud, Azure, DigitalOcean, Linode, Scaleway, OVHcloud or Hetzner Cloud) puts the cluster in the cloud tier. Hetzner's dedicated servers (Robot), VMware vSphere and OpenStack are your own or rented hardware in a place you chose, so they count as edge.
- **Cloud, guessed from a region name.** With no provider ID (k3s installed by hand on a cloud machine, for example), a region or zone label that follows a big cloud's naming, such as `us-east-1`, `europe-west4`, `eastus` or `fsn1`, makes the cluster cloud with low confidence. It is a guess from the name alone. Whether the agent connects from a public or a private address is mentioned, but never decides.
- **Far edge.** Most or all nodes are edge devices. A node is an edge device only on positive evidence: a Raspberry Pi or Jetson kernel, a board named in the device tree, a battery, or a laptop or mini-PC case. A small ARM machine is not an edge device on its memory alone, because a small ARM cloud machine looks the same. A machine with a public-cloud provider ID is never an edge device.
- **Nodes nobody could identify** (no node probe and nothing in Kubernetes to go on) are left out of the far-edge count instead of counting against it. The tier's confidence is never higher than that of the node kinds it rests on.
- **Edge** is everything else: on-prem and edge share this default. If the cluster is in a data center, set its tier.

A node is marked **control plane** when it has the matching Kubernetes label or taint. The cluster panel may say its control plane is managed by AWS, Google Cloud, or Azure when that is indicated by the cluster information.

</details>

## Approvals

There are two approval actions. Approving a **new agent** confirms its identity using a code from its log. Approving a change to **report more information** needs an administrator. Both actions are recorded. See [Approvals in depth](./approvals-in-depth.md).

## Team and roles

Each organisation has its own topology and members. The four roles are:

| Role | Can |
|---|---|
| **owner** | Everything |
| **admin** | Connect and approve clusters, manage tokens, invitations and members, and widen what an agent shares |
| **editor** | Change the topology, and narrow what an agent shares |
| **viewer** | Read |

Invite people from **Members & access**. Each invitation link works once and expires after seven days. People can turn on two-factor sign-in in **Settings → Account**, using an authenticator app, an email code, or a passkey.

FUSION API tokens belong to the organisation. An administrator can limit a token to selected applications. Read the [FUSION API guide](../architecture/fusion-api.md) before sharing a token with another tool.

## History

**History** lists observations and people's changes, newest first. Use the time control to look at an earlier point, then open a cluster, node, or service to see its recorded changes. Past landscape views require Neo4j. Without it, the event list is still available, but you cannot view the whole landscape as it looked at an earlier time.

**Definition changed** is a workload rolled out with a new pod template, and says what changed in it: its CPU and memory requests and limits (summed over its containers), its other containers' images, its node selector and tolerations, and, without naming any of them, whether its environment variables were added, removed or given other values (a value changed under the same name included), whether it reads other ConfigMaps or Secrets, whether a pod-template annotation changed (Helm changes one when a config file changes), and whether anything else in the template did (a command, a probe, a volume). A new first image is its own event, **Image changed**. It says the pods were replaced by `kubectl rollout restart` only on that command's evidence: the time it writes on the template moved later and nothing else in the template changed. Kubernetes keeps earlier templates, and one brought back (a rollback, or the same change applied again) brings its own restart time, earlier than the one it replaces or none: that is said as going back to an earlier pod template, with what changed. When two readings cannot be compared (the agent restarted after renewing its key, or the server restarted and its own record keeps no details), it says that what changed cannot be told rather than guess. Scaling, to zero included, is **Service scaled**, not a definition change. Editing the contents of a ConfigMap or Secret is not a new revision, so it is not seen, unless a tool changes an annotation of the template for it.

**Recent by people** shows administrator activity. You can filter it and export it as a CSV file; the record cannot be edited.

## Settings

**Settings** has three parts: **Account** (you, your password, two-step sign-in and API tokens), **Server** (the address agents dial, the agent image and outgoing email) and **Data** (export, import or clear your topology, and load the sample).

