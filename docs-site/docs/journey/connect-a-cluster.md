---
id: connect-a-cluster
title: "4. Connect a cluster"
description: Use the wizard to choose what an agent reports, install it, and wait for it to connect.
---

<StepBar n={4} of={6} title="Connect a cluster" />

# Connect a cluster

To add a cluster, install an **agent** in it. The wizard prepares the command and fills in the server address and the one-time token.

<Video src="connect-a-cluster" label="The Connect a cluster wizard: name the cluster, choose what the agent may read, copy the install command, run it, and wait for the agent" caption="This example uses the optional controller tab. You can also install the agent directly with Helm, as described below." />

## Open the wizard

Choose **Connect a cluster** on the Topology or Agents page. Enter a name, such as `edge-lab`. You can change the name later.

<Shot src="journey/connect-name" alt="The Connect a cluster dialog with a cluster name field and settings for agent access and optional collectors" caption="Enter a name for the cluster." />

For a first try, the default choices are enough. The agent reports services and workloads, but does not read Secrets or ConfigMaps. Extra collectors are off. Choose **Create install command** to continue.

<details>
<summary>Change what the agent reports</summary>

<Shot src="journey/connect-options" alt="The wizard's access choices, optional collectors, and namespace limits" caption="Optional settings for agent access and collection." />

**Access** sets how much of the cluster the agent reads:

| Choice | Information |
|---|---|
| **Infrastructure** | Nodes, storage classes, and ingress classes |
| **Services** (default) | Infrastructure, namespaces, workloads, pods, services, and ingresses |

The choice you make at installation sets the agent's maximum access. Later, an administrator can ask the agent to report less. To increase its maximum, update the agent in the cluster.

**Collect more** turns on optional data collection. The options are off by default and can be set up later:

- **Node hardware and network:** adds details about node type, disks, and network interfaces. It runs one additional pod on each node. It needs access to some host information, so check the [permissions reference](../architecture/permissions-reference.md) before enabling it.
- **Traffic between services:** counts connections and bytes so ikhnos can show service relationships from observed traffic. It runs one additional pod on each node and requests extra Linux permissions. See the [permissions reference](../architecture/permissions-reference.md) for details.
- **Round-trip times:** measures TCP connection times to addresses you choose under **Sites**. It runs in the agent. If traffic collection is also enabled, ikhnos can suggest addresses based on observed connections.

The traffic and round-trip options require **Services** access.

**Limit what it reports** can leave out selected namespaces (groups of Kubernetes resources) or include only namespaces that match a label. This limits what the agent sends; it does not change Kubernetes permissions.

For more detail, see [Observability intent](../learn/observability-intent.md).
</details>

## Run the install command

Choose **Create install command**, then copy the command and run it with `kubectl` and Helm pointed at the cluster you want to add.

<Shot src="journey/connect-command" alt="The wizard showing the Helm install command for the agent, a note that the token works once, and the message Waiting for the agent to start and connect" caption="The command includes a one-time token. It is shown only in the wizard." />

The command looks like this; yours will contain real values:

```bash
helm install ikhnos-agent oci://ghcr.io/alexandrosst/ikhnos-agent \
  --namespace ikhnos-system --create-namespace \
  --set server.address=NODE_IP:30443 \
  --set enrollment.key=sha256/…=.ikh_…
```

The `enrollment.key` value contains two parts. The **CA pin** is a fingerprint the agent uses to check the server. The **one-time token** allows this agent to start the connection; it expires after an hour and can be used once.

The wizard also has an optional **kubectl (controller)** tab. It installs the controller, which can create and manage ikhnos agent resources in the cluster. The Helm command above installs the agent directly without the controller. The direct agent install works with Helm 3.8 or newer; the controller command needs Helm 3.14 or newer.

## Check that it connected

Helm should report `STATUS: deployed`. Check that the agent pod is running:

```bash
kubectl -n ikhnos-system get pods
```

The wizard shows its progress. It may take a short time for the agent to start and connect. If it is still waiting, open **Still waiting?** in the wizard for commands to check the pod and its log.

## If it did not work

| You see | What to check |
|---|---|
| The pod is `ImagePullBackOff` | Check whether the node can reach `ghcr.io`. See [Common errors](../troubleshooting/common-errors.md). |
| The pod runs but the wizard is still waiting | Check the agent log: `kubectl -n ikhnos-system logs deploy/ikhnos-agent`. It may not be able to reach the server address or the certificate pin may not match. |
| Helm says the token is invalid or used | Create a new install command. A token works once and expires after an hour. |

## Next: approve the agent

The agent has connected, but is not yet trusted. In the next step, you will read a code from its pod log and enter it in the interface.

[Next: approve it →](./approve.md)
