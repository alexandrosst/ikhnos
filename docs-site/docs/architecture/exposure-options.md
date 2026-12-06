---
id: exposure-options
title: Exposing the agent port
description: LoadBalancer, NodePort, or Gateway API TLSRoute — ways to get real traffic to the agent port.
---

# Exposing the agent port

<Figure name="ExposureOptions" caption="All three preserve one thing: the TLS handshake reaches the pod unbroken. The admin port, below, is the opposite case — it wants TLS terminated in front of it." />

The agent port speaks mutual TLS gRPC, and the handshake — client certificate, server certificate, the works — has to arrive at the server pod exactly as the agent sent it. Anything that terminates TLS in front of it (an HTTP-aware ingress controller in its default mode, an ALB doing HTTPS-to-HTTP, a service mesh sidecar rewriting the connection) breaks the handshake, usually with an error that doesn't obviously point back at "TLS was terminated somewhere." That one rule is why this port is exposed differently from the UI.

## LoadBalancer (`agent.service.type=LoadBalancer`, the default)

The chart asks your cloud for an external IP or hostname automatically. This is the right default for a managed cluster — EKS, GKE, AKS and similar all provision one without extra setup. If `EXTERNAL-IP` stays `<pending>` after a couple of minutes, there's no load-balancer controller available (common on a bare-metal or fully self-managed cluster); switch to NodePort, or install something like MetalLB to get LoadBalancer support anyway.

## NodePort (`agent.service.type=NodePort`)

Kubernetes opens the chosen port on each node. This works in local clusters such as k3s, kind or minikube, which is why the [Quickstart](../getting-started/quickstart.md) uses it. The chart defaults `externalTrafficPolicy` to `Local` to preserve the connecting address; with that setting, a node only forwards traffic when the server pod is running on that node. Set `agent.service.externalTrafficPolicy=Cluster` to let any node forward traffic to the pod, as the quickstart does. That can replace the original client address with a node address. Agents outside the cluster also need network access to the selected node port. For a longer-running setup, a load balancer or Gateway is usually easier to address reliably.

## Gateway API TLSRoute (`agent.tlsRoute`)

Lets the agent port share the same `:443` a Gateway already uses, routed by SNI hostname rather than terminated: a `TLSRoute` attached to a `Gateway` listener configured with `protocol: TLS` and `tls.mode: Passthrough`. It needs the Gateway API CRDs and a Gateway already running in the cluster — if you don't have either yet, LoadBalancer or NodePort are the simpler starting points. The Gateway becomes the only front door for the agent port, so `agent.service.type` also switches to `ClusterIP` — the chart refuses to install or upgrade with `agent.tlsRoute.enabled=true` and a `LoadBalancer` or `NodePort` still sitting next to it, since that would quietly leave a second, unintended way in (and, on a cloud LoadBalancer, a second bill for it).

```bash
helm upgrade ikhnos-server oci://ghcr.io/alexandrosst/ikhnos-server \
  --namespace ikhnos --reset-then-reuse-values \
  --set agent.service.type=ClusterIP \
  --set agent.tlsRoute.enabled=true \
  --set-json agent.tlsRoute.parentRefs='[{"name":"shared-gateway","namespace":"gateways","sectionName":"agents-tls"}]' \
  --set-json agent.tlsRoute.hostnames='["ikhnos.example.com"]'
```

Skip the Passthrough mode on the Gateway's listener and nothing errors loudly — it just quietly terminates TLS anyway, and the agent's handshake fails in a way that looks like a networking problem rather than a one-line misconfiguration. This is the most capable option (no extra load balancer, shares infrastructure you already run) and also the easiest to get subtly wrong, which is why it's marked advanced rather than default.

The chart uses `gateway.networking.k8s.io/v1alpha2` by default. If your Gateway controller serves a different TLSRoute API version, set `agent.tlsRoute.apiVersion` to match it.

The admin/UI port has the same shape: `httproute` is the Gateway API `HTTPRoute` for the UI, covered in [Longer-running setup](../installation/production-cluster.md#expose-the-web-interface).

## Already run your own reverse proxy?

If nginx, Traefik, Caddy or similar already sits in front of your cluster, the two ports still want opposite treatment — your proxy fits naturally into one of them and not the other:

- **The admin port** is exactly what a reverse proxy is for: point it at the server's admin Service and terminate TLS there, then add `--set admin.behindTlsProxy=true` so the chart serves plain HTTP behind it instead of generating its own certificate. This is no different from putting any other web app behind a proxy.
- **The agent port cannot go behind that same proxy** — not because of a chart limitation, but because terminating TLS is the one thing a reverse proxy normally does, and that's exactly what breaks mutual TLS gRPC (see above). You have two ways to still use one entry point:
  1. **Simplest: let it bypass your proxy.** Point a LoadBalancer or NodePort straight at the agent port, on its own address or port, and leave your reverse proxy out of that path entirely. Agents dialing a different port than browsers do is normal, not a workaround.
  2. **One address for everything, still no termination:** if your proxy supports raw TCP/SNI passthrough (nginx's `stream` module, Traefik's TCP routers, Caddy's `layer4`), point that at the agent Service without touching TLS — the same idea as Gateway API TLSRoute above, just configured in your proxy instead of in-cluster. Gateway API TLSRoute is the better-tested path if you're open to running a Gateway controller; reserve your own proxy's TCP passthrough for when you'd rather not add one.

<details>
<summary>Example configurations for nginx, Traefik and Caddy</summary>

These examples are for setups that already use a proxy. The Gateway API option above is the simpler documented path if you are choosing how to expose the agent port.

### Configuring SNI passthrough in nginx, Traefik, and Caddy

Same idea as the TLSRoute example above — route on the SNI hostname from the client's TLS ClientHello, and hand the connection to the agent Service without touching TLS at all.

**nginx**, in the `stream` module (not `http`), with `ssl_preread on;` so nginx reads the SNI hostname before it has decided where to send the connection:

```nginx
stream {
    map $ssl_preread_server_name $agent_backend {
        ikhnos.example.com  ikhnos-agent.ikhnos.svc.cluster.local:8443;
        default                ikhnos-agent.ikhnos.svc.cluster.local:8443;
    }

    server {
        listen 443;
        ssl_preread on;
        proxy_pass $agent_backend;
        proxy_protocol on;  # see "Passthrough loses the client's own address" below
    }
}
```

**Traefik**, a TCP router matching on `HostSNI` with `tls.passthrough: true` so Traefik routes on SNI without terminating:

```yaml
tcp:
  routers:
    ikhnos-agent:
      rule: "HostSNI(`ikhnos.example.com`)"
      entryPoints:
        - agent-tls
      tls:
        passthrough: true
      service: ikhnos-agent

  services:
    ikhnos-agent:
      loadBalancer:
        proxyProtocol:
          transport: true  # see "Passthrough loses the client's own address" below
        servers:
          - address: ikhnos-agent.ikhnos.svc.cluster.local:8443
```

**Caddy**, via the third-party [`layer4`](https://github.com/mholt/caddy-l4) app (not the built-in `reverse_proxy` — it needs a custom build, e.g. with `xcaddy`), matching SNI with a named matcher and routing on it:

```caddyfile
{
    layer4 {
        :443 {
            @agent tls sni ikhnos.example.com
            route @agent {
                proxy_protocol  # see "Passthrough loses the client's own address" below
                proxy ikhnos-agent.ikhnos.svc.cluster.local:8443
            }
        }
    }
}
```

Whichever you pick, once the address is live, **Settings → Server** in the UI builds the `helm upgrade` command for your release (see [The two-step address setup](../installation/production-cluster.md#the-two-step-address-problem)).

</details>

<details>
<summary>Client address and location details</summary>

### Passthrough loses the client's own address unless the proxy sends it separately

A LoadBalancer or NodePort with nothing else in the path hands the server the agent's real source address, same as any direct TCP connection would. The moment something forwards the connection on your own infrastructure — your reverse proxy's TCP passthrough above, or occasionally a load balancer mode that source-NATs — that stops being true: the server sees the forwarder's address, not the agent's. That address is what powers the approval card's "from X.X.X.X" line, per-address rate limits, the audit trail, and the location an agent is suggested to be at, so losing it isn't cosmetic.

TLS is still what's passed through unbroken (nothing in this section terminates it), so there's no HTTP request to carry a header on the way in — the fix is [PROXY protocol](https://www.haproxy.org/download/2.8/doc/proxy-protocol.txt) instead, a short preamble (v1 text or v2 binary — either is fine, the server accepts both) most TCP/SNI-passthrough proxies can be configured to send ahead of the connection: `proxy_protocol on;` in nginx's `stream` module, `proxyProtocol.transport: true` on a Traefik TCP router, `proxy_protocol` in Caddy's `layer4`. Once your proxy sends it, pass `--set agent.behindProxy=true` (`IKHNOS_AGENT_BEHIND_PROXY=true`) so the server actually trusts it: with that set, every connection is required to carry a valid header — one that doesn't is refused outright, since accepting it without one would defeat the point of trusting the header at all. Leave it unset (the default) whenever nothing forwards the agent connection, which includes plain LoadBalancer, NodePort, and Gateway API TLSRoute — the common cases need nothing here.

None of this helps when there's no forwarder to fix in the first place — an agent and the server genuinely sharing one network (a home lab, a single on-prem site), where the connecting address is private because the traffic never leaves that network at all. There is no address to recover there, PROXY protocol or not. If you'd still like a location shown rather than none, `--geoip-public-ip-service` (needs `--geoip-db`) is a different, explicitly opt-in fallback: the server asks a public "what is my address" service (of your choosing) for its own public IP once in a while, and estimates that agent's location from it — correct exactly when the two share a network, which is the case this is for. Every result from it is marked `estimated` and never better than low confidence. See `geoip.publicIpService` in the [main project README](https://github.com/alexandrosst/ikhnos/blob/main/deploy/README.md#troubleshooting) for the full explanation.

Separately, `--geoip-asn-db` (also needs `--geoip-db`) adds which network a connecting address belongs to — its AS number and the organisation behind it — alongside wherever the location ended up, real or estimated. It reads a second, ASN-shaped offline database (GeoLite2-ASN, DB-IP ASN Lite), makes no network call of its own, and is often steadier than the place name: a VPN or a cloud provider's egress can move the city shown without changing whose network is actually carrying the traffic.

</details>

## Meanwhile, the admin port

The web interface uses a separate port, `:8080`. It serves HTTP inside the pod and should sit behind a Gateway (`httproute`) that provides HTTPS, or use its own TLS setting (`admin.tls`). If you do not configure either, the chart creates a self-signed certificate. See [Longer-running setup](../installation/production-cluster.md) for commands.
