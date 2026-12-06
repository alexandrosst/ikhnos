---
id: intro
slug: /
title: ikhnos documentation
description: A research project for exploring Kubernetes across cloud and edge sites.
---

# ikhnos

ikhnos helps you explore Kubernetes clusters that run in different places. It brings information about services, machines, sites, and connections into one web interface.

<Shot src="readme/topology-loop" ext="webp" alt="Sample clusters in Berlin, Paris and Athens shown on a map, with traffic between them" caption="A made-up sample landscape shown in ikhnos." />

An **agent** runs in each cluster and sends observations to an ikhnos **server**. The agent connects out to the server and does not change application workloads. You approve a new agent before it joins, and choose what it is allowed to report. Optional telemetry can add metrics, logs, and traces.

ikhnos is early research software. It has not been tested on a production cluster. The [status and limits page](project/status-and-limits.md) explains what has been tested and what remains untested.

## Choose a place to start

<Cards>
  <Card to="/docs/learn/what-is-ikhnos" kicker="First time here?" title="What is ikhnos?">The problem it explores, what it can show, and what it does not do.</Card>
  <Card to="/docs/journey/" kicker="Want to try it?" title="Your first hour">Set up the server, connect a cluster, and explore what appears.</Card>
  <Card to="/docs/getting-started/quickstart" kicker="Know Kubernetes and Helm?" title="Quickstart">The shorter install instructions.</Card>
  <Card to="/docs/user-guide/using-the-ui" kicker="Already running?" title="Using the interface">A tour of the main pages and their controls.</Card>
  <Card to="/docs/inside/" kicker="Working on the code?" title="Inside ikhnos">The server, agent, data model, and repository layout.</Card>
  <Card to="/docs/reference/" kicker="Looking for a setting?" title="Reference">Chart values, flags, and permissions.</Card>
</Cards>

## The short version

The server keeps a shared view of the clusters and their history. Each agent reports what it sees within the permissions set when it was installed. An administrator can narrow what it reports; making it report more requires a change in the cluster itself. Telemetry is a separate, optional setup.

For a fuller introduction, read [What is ikhnos?](learn/what-is-ikhnos.md) or [How it works](learn/how-it-works.md). To see the current scope before trying it, read [Status and limits](project/status-and-limits.md).
