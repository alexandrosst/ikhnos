---
id: next-steps
title: What next
description: "Options to explore after your first cluster: connect more clusters, invite people, configure telemetry, and find help with errors."
---

# What next

You have a server, one connected cluster, and a first look around. Here are some things you can try next.

<Cards>
  <Card to="/docs/installation/connecting-a-cluster" kicker="More clusters" title="Connect another cluster">Use the same wizard and run the generated command in that cluster.</Card>
  <Card to="/docs/installation/production-cluster" kicker="Connect from other networks" title="Give the server a stable address">A DNS name, a load balancer or a Gateway, and HTTPS for the web interface.</Card>
  <Card to="/docs/user-guide/using-the-ui#team-and-roles" kicker="People" title="Invite your team">Roles, two-factor sign-in and the audit trail.</Card>
  <Card to="/docs/user-guide/telemetry-and-fusion" kicker="Optional" title="Try telemetry">Choose metrics, logs, or traces to collect, then view them in Grafana.</Card>
  <Card to="/docs/architecture/cluster-links" kicker="Measure" title="Pair clusters">Loss, delay and jitter between the clusters you choose.</Card>
  <Card to="/docs/troubleshooting/common-errors" kicker="Need help?" title="Common errors">Checks and possible fixes for problems during setup.</Card>
</Cards>

## Before you rely on it

Read [Status and limits](../project/status-and-limits.md). ikhnos is pre-1.0, and that page says plainly what has been tested, what has never been run for real, and what is not built.

Keep a copy of the sealing key somewhere other than the cluster. The install notes show how to read it; the Secret is named `ikhnos-server-sealing` in the `ikhnos` namespace. The server stores its own state and certificate authority on one volume. With the default bundled database, Neo4j history uses another. The [backup guide](https://github.com/alexandrosst/ikhnos/blob/main/deploy/BACKUP.md) explains what to copy and how to restore it.

## To see how it works inside

If you came to understand it rather than only to run it, [Inside ikhnos](../inside/index.md) is next. It draws the server's layers, the agent's stream, and how facts become the views, at the level of the code.
