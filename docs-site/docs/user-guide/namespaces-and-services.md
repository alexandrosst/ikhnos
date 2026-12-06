---
id: namespaces-and-services
title: Namespaces and services
description: Choose which namespaces the agent reports, understand service mesh information, and review how services are grouped into applications.
---

# Namespaces and services

This page explains which namespaces the agent reports and how ikhnos groups discovered services into applications. For a tour of the other views, see [Using the interface](./using-the-ui.md).

## Choose which namespaces to report

By default, the agent reports namespaces it discovers, apart from system namespaces described below. You can narrow the list in the agent settings. The agent applies this filter inside the cluster before it sends its report. The server receives a count of excluded namespaces, not their names.

This filter controls what the agent reports. It does not change the Kubernetes permissions granted when the agent was installed. To reduce those permissions, update the agent's Helm installation. See [Observability intent](../learn/observability-intent.md) for the difference.

A namespace can also opt out by using this label:

```yaml
metadata:
  labels:
    ikhnos.io/observe: "false"
```

The agent checks this label while it is running, so you do not need to reinstall the agent. This opt-out takes precedence over the namespace selection in the agent settings.

The agent reads `kube-system`, `kube-public`, and `kube-node-lease` for information it needs to recognize the cluster and detect supported service mesh configuration. They are not shown as user applications. A namespace used only by the ikhnos agent is also excluded from the topology.

## Services with no pods are hidden

The same workloads are often deployed to several clusters and left off in some of them, for example scaled to zero. Kubernetes still has the Deployment there, but it has no pod. ikhnos does not show such a workload as a service of that cluster, so a service that runs in one cluster does not appear in all of them.

A service is hidden in a cluster when it has no pod there: it wants no replicas (or is a DaemonSet that matches no node), or none of its pods exists. A service with at least one pod is shown, whatever the pod's state. A pod that is pending, crashing or failing its readiness probe keeps its unhealthy status, so an outage stays visible.

Such services are always hidden: there is no setting to show them. They are left out of the topology, the map, the **Services** table, service counts and search. The tables (**Services**, **Namespaces**, **Clusters**, **Applications**) say in a short note how many are hidden; the topology and the map do not. A service shows up on its own as soon as it has a pod in that cluster. A hidden service still opens from a direct link, and its details say that no pod of it runs in that cluster.

Suggestions do not propose a service as an application member in a cluster where it has no pod.

## How services are grouped

Every discovered workload is placed in an application group. ikhnos checks these labels and metadata in order:

1. `ikhnos.io/application` label
2. Argo CD application metadata
3. Helm release metadata
4. `app.kubernetes.io/part-of` label
5. The namespace name, if none of the above is present

The same application name is treated as the same application across clusters. This can be useful when one application runs in several places. It can also combine unrelated workloads if they share a generic name such as `default`.

ikhnos shows detected groupings as suggestions. Review them on **Agents → Suggestions**. You can accept, edit, or dismiss a suggestion. If an application with that name already exists, accepting the suggestion adds the newly grouped services to it.

## Service mesh information

When ikhnos recognizes Istio or Linkerd configuration, it can show what that configuration says about connections between services—for example, whether mutual TLS is required. The display is based on Kubernetes configuration the agent can read. ikhnos does not intercept or decrypt network traffic to produce this information.

Detection has limits: a configuration may be incomplete or may not reflect what a running proxy is doing. The [status page](../project/status-and-limits.md) lists what has and has not been tested.

:::info[Older workspaces]
Workspaces saved by earlier versions may contain multiple discovered applications with the same name. When such a workspace is next loaded or saved, ikhnos merges the discovered groups and keeps references to their services, namespaces, and devices. Applications created by a person are not merged. A note in the interface records what happened.
:::
