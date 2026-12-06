---
id: connecting-a-cluster
title: Connecting a cluster
description: Installing the agent and approving it, from the UI's Connect a cluster wizard through to a live cluster.
---

# Connecting a cluster

Once the server is running, sign in and open **Agents → Connect a cluster**. The wizard creates the Helm command and fills in the details the agent needs.

## What the wizard gives you

The command includes:

- The chart reference (this server's own GHCR namespace — nothing to fill in).
- A **CA pin**, which lets the agent check that it has reached this server. It is printed as `sha256/<base64>`.
- A **one-time enrollment token**. It expires after one hour and works once.

Before running the command, you can choose to leave out namespaces or turn on optional collectors for node details, service traffic, or measurements between clusters. These options are off by default. They limit what the agent reports; the Kubernetes permissions granted at installation are a separate limit. See [Observability intent](../learn/observability-intent.md) for details.

Run the command using the kubeconfig for the cluster you want to add. The agent starts a connection to the server. It does not need an inbound port on the cluster.

For the approval step, see [Approving the agent](../journey/approve.md). For a short explanation of certificates and revocation, see [Agent connection details](../architecture/agent-trust-model.md).

## The approval code

A token shows that an agent was allowed to try to connect. The approval code lets you check that the agent which arrived is the one you meant to add.

When the agent first contacts the server, it generates a short code and prints it **only in its own log**:

```bash
kubectl -n ikhnos-system logs deploy/ikhnos-agent | grep -i 'approval code' | grep -oE '[A-Z0-9]{4}-[A-Z0-9]{4}'
```

The command prints only the code, for example `K7QM-4TXD`. You can also use the copy button beside the command in the interface. Enter the code in the approval dialog; upper or lower case and spaces do not matter. Someone needs access to the cluster to read the agent's log and get this code.

Five incorrect codes reject the request. If that happens, create a new install command and try again. The dialog shows how many attempts remain.

## What happens after approval

After approval, the cluster's nodes, namespaces, and workloads should appear in the topology. ikhnos may suggest application groupings on the Agents page. Review each suggestion and accept, edit, or dismiss it.

From here, the [User guide](../user-guide/using-the-ui.md) covers the rest of the UI: what the Agents page shows you about each connected cluster, and how to widen or narrow what an agent shares later.
