---
id: quickstart
title: Quickstart
description: Install the ikhnos server on a Kubernetes cluster and open the web interface.
---

# Quickstart

This guide installs the ikhnos server in a Kubernetes cluster and opens its web interface. For a first try, you can use k3s, kind, or minikube. The chart and images are published to GitHub Container Registry; you do not need to build them.

You need `kubectl` connected to the cluster and Helm 3.8 or newer. Kubernetes 1.25 or newer is required. Later upgrade commands and the optional controller path need Helm 3.14 or newer. You will also need an IP address that the agent can use to reach the server; for a local trial, a node's internal IP is enough.

## 1. Find an address for your nodes

```bash
kubectl get nodes -o wide
```

For a first try where the agent runs in the same cluster, use a node's `INTERNAL-IP`. For agents in other clusters, use an address they can reach. This is `NODE_IP` below.

## 2. Install the server

Replace `NODE_IP` with the address from the previous step:

```bash
helm install ikhnos-server oci://ghcr.io/alexandrosst/ikhnos-server \
  --namespace ikhnos --create-namespace \
  --set agent.service.type=NodePort \
  --set agent.service.externalTrafficPolicy=Cluster \
  --set agent.publicAddress=NODE_IP:30443
```

This trial setting lets traffic to any node reach the server pod. For a longer-running setup, see the note about NodePort routing in [Exposing the agent port](../architecture/exposure-options.md#nodeport-agentservicetypenodeport).

### Keep the sealing key

The chart creates a key that protects sensitive values stored by the server, including account and mail settings. The install notes show how to copy this key out of the cluster. Keep that copy separate from the cluster; you need it to recover the protected values from a backup. For a disposable trial, you can disable this with `--set sealing.disabled=true`.

`agent.publicAddress` is the address agents will use to reach the server. It is included in the server's certificate, so choose the address you intend to use.

The chart also creates a self-signed certificate for the web interface. In this trial setup, `kubectl port-forward` lets you open it from your computer. For a shared or long-running setup, use a DNS name and follow the [installation guide](../installation/index.md).

:::tip[On a cloud cluster with a load balancer?]
The address may not be available until after installation. The [longer-running setup guide](../installation/production-cluster.md#the-two-step-address-problem) shows how to install with a temporary address, then update it when the load balancer is ready.
:::

:::tip[Pinning a version]
Leaving out `--version` always installs the newest release, which is right for a first trial. For a reproducible deploy later, add `--version X.Y.Z` — see the [Releases page](https://github.com/alexandrosst/ikhnos/releases) for available versions.
:::

## 3. Wait for it to come up

```bash
kubectl get pods -n ikhnos -w
```

Wait for the `ikhnos-server` pod to show `Running` and `1/1`, then press Ctrl+C. A Neo4j pod and one node-probe pod per node are also expected.

## 4. Get the first admin password

Generated once and printed to the log the first time the server starts on an empty database:

```bash
kubectl -n ikhnos logs deployment/ikhnos-server | grep -A2 'First start'
```

## 5. Open the UI

The web interface is not exposed outside the cluster in this setup. Forward a port to it:

```bash
kubectl -n ikhnos port-forward service/ikhnos-server 8080:8080
```

Open `https://localhost:8080`. Your browser will show a warning because the certificate is self-signed. Sign in as `admin` with the password from step 4, then choose a new password.

## You're running

The server is ready for you to sign in and explore. To connect a cluster, open **Agents → Connect a cluster**. The wizard creates an install command with the chart address and a one-time token. You will also approve the agent using a code from its pod log. Follow [Connecting a cluster](../installation/connecting-a-cluster.md) for the full steps.

:::tip
This NodePort setup is for a first trial. Before using it across networks, give the server a DNS name and configure a load balancer or Gateway. See [Longer-running setup](../installation/production-cluster.md) and [Exposing the agent port](../architecture/exposure-options.md).
:::
