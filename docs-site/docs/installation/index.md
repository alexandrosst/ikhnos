---
id: index
title: Installation overview
description: Which installation path fits your situation.
---

# Installation overview

The project publishes one Helm chart for the server ([`ikhnos-server`](../reference/server-helm-values.md)) and one for the agent ([`ikhnos-agent`](../reference/agent-helm-values.md)). You do not need to build them.

If you followed the [Quickstart](../getting-started/quickstart.md), you have a trial server. Use this section to connect a cluster or make the server reachable from other networks.

| I want to... | Go to |
|---|---|
| Get a server running as fast as possible, anywhere | [Quickstart](../getting-started/quickstart.md) |
| Give the server a DNS name and accept connections from other networks | [Longer-running setup](./production-cluster.md) |
| I already run my own reverse proxy (nginx, Traefik, Caddy...) | [Already run your own reverse proxy?](../architecture/exposure-options.md#already-run-your-own-reverse-proxy) |
| Install the agent in a cluster and see it appear in the UI | [Connecting a cluster](./connecting-a-cluster.md) |
| Understand *why* the agent port needs special treatment | [Exposing the agent port](../architecture/exposure-options.md) |

The server uses two network ports. Agents use `:8443`; the secure connection must pass through a load balancer or Gateway without ending TLS there. The web interface and JSON API use `:8080`; put this port behind HTTPS for access from other networks. See [Exposing the agent port](../architecture/exposure-options.md) for the options and [System overview](../architecture/overview.md) for the full picture.
