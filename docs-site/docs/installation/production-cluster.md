---
id: production-cluster
title: Longer-running setup
description: Configure a DNS name, load balancer, TLS for the web interface, and backups for an ikhnos server.
---

# Longer-running setup

This guide builds on the [Quickstart](../getting-started/quickstart.md). It shows how to give agents a DNS name and load balancer, put the web interface behind HTTPS, and plan for backups.

These are deployment instructions, not a claim that ikhnos has been validated for production. The project is early and has not been run on a production cluster. Read [Status and limits](../project/status-and-limits.md) before relying on it.

The install itself works with Helm 3.8 or newer. The upgrade commands on this page use `--reset-then-reuse-values`, which requires Helm 3.14 or newer.

:::tip[Pinning a version]
The commands below install the newest release, as the Quickstart does. For a repeatable setup, add `--version X.Y.Z` to the install and upgrade commands. See the [Releases page](https://github.com/alexandrosst/ikhnos/releases) for available versions.
:::

## The two-step address problem

The server certificate includes `agent.publicAddress`, the address agents will use to connect. With a cloud load balancer, the external address is not known until after installation, so set it in two steps:

**First, install with a temporary address.** It only needs to look like `host:port`; it does not need to resolve yet:

```bash
helm install ikhnos-server oci://ghcr.io/alexandrosst/ikhnos-server \
  --namespace ikhnos --create-namespace \
  --set agent.publicAddress=pending.example.com:8443
```

The chart makes the key that encrypts people's second-factor secrets, the mail password and the decider secret in the database, as a Secret of its own, and keeps it across upgrades. Copy it out (the install notes show the command) and keep it apart from the cluster and its backups: a copy of the database is of no use for those secrets without it. If you render the chart with `helm template` (Argo CD, Flux), make that Secret yourself and name it with `sealing.keySecret.name`, because the chart cannot see what is in the cluster then.

:::info[Reaching the UI before the Gateway is set up]
The chart creates a self-signed certificate (`admin.tls.selfSigned`) for the web interface while no Gateway is set up. Use `kubectl port-forward` and open `https://localhost:8080`; your browser will show a certificate warning. This lets you use the interface while you set up the Gateway in [Expose the web interface](#expose-the-web-interface).

:::

`agent.service.type` defaults to `LoadBalancer`, so this already asked your cloud for one. **Watch for the address:**

```bash
kubectl -n ikhnos get service ikhnos-server-agent -w
```

Once `EXTERNAL-IP` is no longer `<pending>`, point your real DNS name at it (an `A`/`AAAA` record, or a `CNAME` if your cloud gave you a hostname instead of an IP).

**Upgrade with the real address:**

```bash
helm upgrade ikhnos-server oci://ghcr.io/alexandrosst/ikhnos-server \
  --namespace ikhnos --reset-then-reuse-values \
  --set agent.publicAddress=ikhnos.example.com:8443
```

Changing this makes the server issue a new certificate under the same CA, which existing agents already trust. It does not update the address stored in agents' own settings. Keep the old address reachable until you update those agents, or update each one from **Settings → Server**. If `EXTERNAL-IP` stays `<pending>` for more than a couple of minutes, your cluster has no load-balancer controller; use `agent.service.type=NodePort` instead (see the [Quickstart](../getting-started/quickstart.md)), or install one such as MetalLB.

:::tip[Skip reconstructing the command by hand]
Once the server is up — even with the placeholder address — **Settings → Server** in the UI shows the address it's currently using and how it's exposed, and fills in this exact `helm upgrade` command for you (release name and namespace included) once you paste in the real one. It's the same command either way; the UI just saves you the trip back to this page.
:::

## Expose the web interface

Instead of `port-forward`, put the admin port behind a Gateway that terminates TLS: an `HTTPRoute` attached to a `Gateway` that already has an HTTPS listener set up (its certificate is cert-manager's or however else you manage it — that's configured on the Gateway itself, not by this chart).

```bash
helm upgrade ikhnos-server oci://ghcr.io/alexandrosst/ikhnos-server \
  --namespace ikhnos --reset-then-reuse-values \
  --set httproute.enabled=true \
  --set-json httproute.parentRefs='[{"name":"shared-gateway","namespace":"gateways","sectionName":"https"}]' \
  --set-json httproute.hostnames='["ikhnos.example.com"]'
```

Once this is set, `admin.behindTlsProxy` switches on automatically (the server trusts `X-Forwarded-For`/`X-Forwarded-Proto` from whatever sits in front of it) — you don't need to set it yourself. This needs the Gateway API CRDs and a `Gateway` already running in the cluster; the agent port has the same requirement for [Gateway API TLSRoute](../architecture/exposure-options.md#gateway-api-tlsroute-agenttlsroute).

## Choose a history database

The chart always deploys some form of history store — there's no "off" — but it defaults to `bundled`, which is fine for getting started. Bundled Neo4j Community is a single instance with its own volume; it's what gives you the History page's time scrubber, the audit trail, and "what did this look like an hour ago." If you already run Neo4j elsewhere, point at it instead with `neo4j.mode=external` rather than running two. Either way this is a day-two decision, not something the initial install needs to get right — everything works with the default.

## Before you go further

A short checklist worth running through once the server is reachable the way you want:

- **Registration.** The default (`invite`) is right for anything not on a fully private network. Don't switch it to `open` unless you mean it.
- **Backups.** Everything — including the private key of the CA every agent trusts — lives on one PersistentVolumeClaim. Losing it means re-enrolling every agent. `backup.volumeSnapshot.enabled=true` gives you scheduled CSI snapshots if your cluster's storage supports them; either way, back up that volume on purpose.
- **The CA key passphrase.** `pki.encryptAtRest` defaults to on, and the chart manages the passphrase Secret itself. Back that Secret up separately from the data volume — without it, a backup of the CA key alone is useless.

None of this needs to happen before you connect your first cluster. When you're ready for that, go to [Connecting a cluster](./connecting-a-cluster.md).
