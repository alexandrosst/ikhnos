---
id: agent-trust-model
title: Agent connection details
description: A short technical overview of agent enrollment, certificates and revocation.
---

# Agent connection details

This page adds a little technical context to the steps in [Connecting a cluster](../installation/connecting-a-cluster.md). You can skip it if you only need to install an agent.

<Figure name="EnrollmentSequence" caption="The agent starts the connection to the server. It does not need an inbound firewall rule on the cluster side." />

## Enrollment

1. An administrator starts the connection flow in the interface. The server creates a one-time enrollment token and a Helm command that includes the server's certificate fingerprint (CA pin).
2. The administrator runs the command in the cluster. The agent checks the CA pin before it trusts the server.
3. The agent prints an approval code in its pod log. An administrator reads that code from the cluster and enters it in the interface.
4. After approval, the server issues the agent a certificate. Later connections use mutual TLS: the agent and server both present certificates to identify themselves.

The enrollment token can be used once and expires after one hour. The approval code is separate from the token, so approving an agent requires access to the agent's pod log as well as the install command.

## Certificates and revocation

Agent certificates last 24 hours and renew automatically at about halfway through that period. If a certificate has expired for less than 60 days, the agent can reconnect without a new token. After that, it must be enrolled again.

Revoking an agent ends its current connection and prevents it from reconnecting with that identity. To add it again, create a new install command and repeat enrollment. The pod may continue restarting until its installation is updated or removed.

## Access is a separate setting

Enrollment identifies an agent; it does not decide what the agent may read. The chart's installed access tier sets the maximum Kubernetes access. The approved tier and discovery settings can narrow what the agent reports. See [Observability settings](../learn/observability-intent.md) for the controls and [Permissions reference](./permissions-reference.md) for the exact permissions.
