---
id: approvals-in-depth
title: Approvals in depth
description: What approval means when adding an agent and when changing what an agent reports.
---

# Approvals in depth

There are two approval steps in ikhnos:

**Approving a new agent** confirms its identity. An administrator reads a short code from the agent's pod log and enters it in the interface. See [Connecting a cluster](../installation/connecting-a-cluster.md).

**Changing what an agent reports**: an editor can narrow what it shares, and an administrator can approve a request to report more—up to the permissions set when the agent was installed. To increase those permissions, someone must update the agent in the cluster. See [Observability intent](../learn/observability-intent.md).

These actions are recorded in the audit trail with the person and time. The History page can show changes at a past time when Neo4j history is enabled.
