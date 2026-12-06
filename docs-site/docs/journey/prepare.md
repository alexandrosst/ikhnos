---
id: prepare
title: "1. Prepare"
description: What to have ready before installing ikhnos, how to make a local cluster for a first try, and how to find the address agents will use.
---

<StepBar n={1} of={6} title="Prepare" />

# Prepare

You will need a cluster to install the server in, two command-line tools, and one address. This step gets all three, and checks them before anything is installed.

## A cluster

ikhnos requires Kubernetes 1.25 or newer. k3s has been tested end to end on a live cluster. Other platforms listed in [Status and limits](../project/status-and-limits.md) are expected to work but have not all been tested. If you already have a cluster and `kubectl` can reach it, skip to the check below.

If you do not, make a local one. Pick whichever you already have a tool for.

```bash title="k3s (Linux; installs a single-node cluster)"
curl -sfL https://get.k3s.io | sh -
mkdir -p ~/.kube && sudo cat /etc/rancher/k3s/k3s.yaml > ~/.kube/config
```

```bash title="kind (inside Docker; works on any OS with Docker)"
kind create cluster --name ikhnos
```

```bash title="minikube"
minikube start
```

:::tip[Your first cluster can be the one you connect]
For a first try, you can connect the same cluster the server runs in. You can connect another one later.
:::

## The check

Run these two commands.

```bash
kubectl get nodes
helm version --short
```

<See>
A list with at least one node whose status is `Ready`, and a Helm version of `v3.8` or newer. Some later upgrade commands need Helm 3.14 or newer; the setup guide calls this out where it matters.
</See>

If `kubectl` cannot connect, the problem is between your machine and the cluster, and nothing in ikhnos can fix it yet. Fix that first.

## An address your agents can reach

An agent finds the server by an address that you give the server at install time. It has to be reachable **from wherever the agent runs**, not just from your own machine. The server bakes this address into its own certificate, so it must be right the first time.

For a first try on a single cluster, any node address will do. Ask Kubernetes for them:

```bash
kubectl get nodes -o wide
```

For a first try where the agent runs in the same cluster, copy a node's `INTERNAL-IP`. For agents in other clusters, use an address they can reach. Call it `NODE_IP`; you will use it in the next step.

:::note[Why this is not a hostname]
A node address and fixed port are enough for this first try. If agents need to connect from other networks, use a stable DNS name with a load balancer or Gateway. See [Longer-running setup](../installation/production-cluster.md) when you are ready to configure that.
:::

## Ready?

You should now have a working `kubectl`, a working `helm`, and a `NODE_IP` written down.

[Next: install the server →](./install-server.md)
