---
id: what-is-ikhnos
title: What is ikhnos?
description: A plain-language introduction to the problem ikhnos explores, how it works, and its current limits.
---

# What is ikhnos?

ikhnos is a research project for viewing Kubernetes clusters that run in different places, from cloud regions to smaller edge sites. It gathers information from each cluster so you can explore where services run, how they depend on each other, and what machines they use.

If you want to try it, go to [Your first hour](../journey/index.md). This page explains the idea first.

## Why look across clusters?

Kubernetes gives you information about each cluster. When a system spans several clusters, it can take extra work to answer questions such as:

- Which services run in each place?
- Which services call one another?
- What machines and sites are involved?
- What information is observed, and what was entered by a person?

ikhnos brings some of that information into one view. It is designed with cloud and edge environments in mind, where clusters may have different sizes and network conditions.

## How it works

You run an ikhnos **server** and install an **agent** in each cluster you want to observe. The agent starts a connection to the server and reports information allowed by its Kubernetes permissions and the settings you choose. A new agent must be approved before it joins.

The server combines observations into a model you can explore in the web interface. For example, the interface has views for services and their dependencies, cluster infrastructure, and sites. People can also add or correct information that an agent cannot know, such as a site's name.

Optional telemetry collection can send selected metrics, logs, and traces to FUSION. You do not need telemetry to use the topology views.

## What it does not do

The discovery agent does not change application workloads. Its installed permissions limit what it can read; at the supported discovery levels, it does not read Kubernetes Secrets or ConfigMaps. The agent connects out to the server, which does not hold a kubeconfig for your cluster.

The default setup is for observation. The repository also contains an optional controller, which is off unless configured. See [Status and limits](../project/status-and-limits.md) and [Access and connection notes](../architecture/trust-model.md) for more context.

## Who might use it?

ikhnos may be useful to researchers and platform teams exploring systems that span multiple Kubernetes clusters, especially when they want one place to inspect topology and selected telemetry. It is an early project, so check the current support and testing notes before using it with important infrastructure.

## Where to go next

<Cards>
  <Card to="/docs/learn/how-it-works" kicker="Understand the parts" title="How it works">Follow an agent from installation to the information shown in the interface.</Card>
  <Card to="/docs/learn/concepts" kicker="Look up a term" title="Concepts in plain words">Short explanations of terms used by ikhnos.</Card>
  <Card to="/docs/journey/" kicker="Try it" title="Your first hour">Set up a server, connect a cluster, and explore the result.</Card>
  <Card to="/docs/project/status-and-limits" kicker="Check the current scope" title="Status and limits">What has been tested, what has not, and what is not built.</Card>
</Cards>
