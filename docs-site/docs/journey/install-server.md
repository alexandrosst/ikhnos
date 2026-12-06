---
id: install-server
title: "2. Install the server"
description: One secret and one Helm command start the ikhnos server on your cluster. What each line does, and how to know it worked.
---

<StepBar n={2} of={6} title="Install the server" />

# Install the server

The install includes the server, its history database, and a small node probe on each node. The chart and images are published to this project's container registry, so there is nothing to build or add by hand.

## The commands

Replace `NODE_IP` with the address from the previous step.

```bash
helm install ikhnos-server oci://ghcr.io/alexandrosst/ikhnos-server \
  --namespace ikhnos --create-namespace \
  --set agent.service.type=NodePort \
  --set agent.service.externalTrafficPolicy=Cluster \
  --set agent.publicAddress=NODE_IP:30443
```

## What each part does

**The namespace** is where everything of the server lives, so removing ikhnos later is one deletion. `--create-namespace` makes it for you.

**The sealing key** encrypts the few things the server must be able to read back: people's second-factor secrets, the mail password if you configure mail, and the secret of a decider. You do not have to make it: the chart creates it the first time it installs, keeps it across upgrades, and keeps it even if you remove ikhnos, so a reinstall on the same volume still opens the database. When the install finishes, its notes say how to copy the key. Do that, and store the copy somewhere other than the cluster: if the key is lost, those few secrets cannot be recovered. (To bring your own key, or to turn sealing off for a throwaway trial, see [Sealing secrets at rest](https://github.com/alexandrosst/ikhnos/blob/main/deploy/README.md#sealing-secrets-at-rest).)

**`agent.service.type=NodePort`** opens the agent port, 8443 inside the pod, as port 30443 on each node. For this trial, `externalTrafficPolicy=Cluster` lets traffic to any node reach the server pod. On a managed cloud, a load balancer is usually more convenient.

**`agent.publicAddress`** is the one value the chart cannot guess. It is the address agents will dial, and it goes into the server's own certificate. If it is wrong, agents will fail their first handshake with an error that looks like a networking problem.

You did not set an image, a chart version, a storage class or a certificate. The defaults are the project's own published images, the newest release, the cluster's default storage and a self-signed certificate for the web interface.

## Wait for it

```bash
kubectl get pods -n ikhnos -w
```

Wait for the `ikhnos-server` pod to show `1/1` under READY and `Running` under STATUS, then press Ctrl+C. A Neo4j pod and one node-probe pod per node are also expected.

<See>
The `ikhnos-server` pod should show `1/1` and `Running`. Neo4j and node-probe pods are part of the default install. The first start can take a minute while images are pulled.
</See>

## If it did not work

| You see | Usually means | What to do |
|---|---|---|
| `ImagePullBackOff` | The node cannot reach `ghcr.io`, or a proxy is in the way. | Check the pod with `kubectl -n ikhnos describe pod`, and see [Common errors](../troubleshooting/common-errors.md). |
| `Pending` for a long time | The cluster has no default storage class, so one or more data volumes cannot be made. | `kubectl get storageclass`. On k3s and kind one exists by default. |
| `agent.publicAddress is required` | The helm command ran without that value. | Run it again with `--set agent.publicAddress=NODE_IP:30443`. Use `helm upgrade` if the release exists. |

[Common errors](../troubleshooting/common-errors.md) lists the rest, each with its exact fix.

[Next: sign in →](./sign-in.md)
