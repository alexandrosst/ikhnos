---
id: index
title: Your first hour
description: A guided path from an empty cluster to a connected, approved cluster you can explore, in six steps, with what you should see after each one.
slug: /journey/
---

# Your first hour

This is a guided path for someone who has never used ikhnos. By the end you will have a server running, one cluster connected and approved, and a look at what ikhnos can tell you about it. Allow about an hour, most of it waiting for pods to start.

Each step says what to do, what you should see when it worked, and what to try if it did not. If something is unclear, the step before it is where to look.

<Figure name="OnboardingJourney" caption="Six steps, from preparing a cluster to reviewing what the agent reports." />

## What you need

| You need | Why | If you do not have it |
|---|---|---|
| A Kubernetes cluster, version 1.25 or newer | The server runs in one. For a first try, the same cluster can also be the one you connect. | [Step 1](./prepare.md) shows how to make a local one with k3s, kind or minikube in a few minutes. |
| `kubectl`, pointed at it | To check on pods and read two logs. | [Install kubectl](https://kubernetes.io/docs/tasks/tools/). |
| `helm`, version 3.8 or newer | ikhnos is installed with two Helm charts. | [Install Helm](https://helm.sh/docs/intro/install/). |
| `openssl` | To make one key. | It is on almost every machine. |
| A web browser | ikhnos is a web interface. | |

You do **not** need to build anything, run a database, hand over a kubeconfig, or open an inbound port on any cluster.

## The six steps

<Cards>
  <Card to="/docs/journey/prepare" kicker="Step 1" title="Prepare">A cluster, two tools, and an address.</Card>
  <Card to="/docs/journey/install-server" kicker="Step 2" title="Install the server">One secret and one Helm command.</Card>
  <Card to="/docs/journey/sign-in" kicker="Step 3" title="Sign in">The first password, and choosing your own.</Card>
  <Card to="/docs/journey/connect-a-cluster" kicker="Step 4" title="Connect a cluster">The wizard prints one command. You run it.</Card>
  <Card to="/docs/journey/approve" kicker="Step 5" title="Approve it">Confirm it is the agent you meant.</Card>
  <Card to="/docs/journey/explore" kicker="Step 6" title="Explore">Topology, Clusters, Agents and History.</Card>
</Cards>

## In a hurry

If you already use Kubernetes and Helm, the [Quickstart](../getting-started/quickstart.md) gives you the install steps with less explanation.

## One idea before you start

The agent connects **out** to the server. You do not need to open a port into the cluster, and the server does not hold a kubeconfig for it. The server needs an address the agents can reach, and someone with access to each cluster runs its install command. See [How ikhnos works](../learn/how-it-works.md) for a diagram.
