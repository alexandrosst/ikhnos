---
id: trust-model
title: Access and connection notes
description: A short guide to what the default setup does and what to check before connecting a cluster.
---

# Access and connection notes

ikhnos is an early research project. These notes describe how the current code is intended to work; they are not a security audit or a promise that every setup has been tested. See [Status and limits](../project/status-and-limits.md) for what has been tested so far.

## Connecting an agent

An administrator starts enrollment in the web interface, installs the agent in a cluster, and approves it using a code printed in the agent's pod log. After approval, the agent and server identify each other with certificates. The agent starts the connection, so the cluster does not need to accept an inbound connection from the server.

You can revoke an agent in the interface. To connect it again after revocation, create a new install command and repeat the approval steps. See [Connecting a cluster](../installation/connecting-a-cluster.md) for the instructions and [Agent connection details](./agent-trust-model.md) for a brief technical account.

## What the agent can read

The agent's installed Kubernetes permissions set its maximum access. The discovery settings can narrow what it reports, but cannot grant extra Kubernetes access. The default discovery levels do not read Secrets or ConfigMaps. Optional node and traffic collectors need additional host permissions; review those before enabling them.

The optional controller is off by default. When enabled, it manages ikhnos agent resources in the cluster; it is not needed for the basic discovery setup. See [Observability settings](../learn/observability-intent.md) for the available controls and [Permissions reference](./permissions-reference.md) for the exact Kubernetes and host permissions.

## Optional telemetry

Telemetry is separate from topology discovery and is off until configured. If enabled, collectors send selected data to a destination you choose, directly or through a regional operator. FUSION is an optional destination. See [Telemetry and FUSION](../user-guide/telemetry-and-fusion.md) for setup details.

A regional operator receives telemetry that clusters send to it and forwards that data. It does not need Kubernetes API access to do this. Network policies can further limit its network access, but those policies are optional and depend on your cluster setup.

## Further reading

- [Agent connection details](./agent-trust-model.md): enrollment, certificates, revocation and renewal.
- [Permissions reference](./permissions-reference.md): the exact access requested by each component.
- [Status and limits](../project/status-and-limits.md): current implementation and testing limits.
