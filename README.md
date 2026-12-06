<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="public/brand/primary/ikhnos-dark.svg">
    <img alt="ikhnos" src="public/brand/primary/ikhnos.svg" height="64">
  </picture>
</p>

<h3 align="center">Topology and telemetry across the cloud–edge continuum</h3>

<p align="center"><i>See everything, touch nothing.</i></p>

<p align="center">See where services run, how clusters connect, and what they report. An agent in each cluster sends its observations to one ikhnos server.</p>

<p align="center">
  <a href="https://github.com/alexandrosst/ikhnos/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/alexandrosst/ikhnos/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://alexandrosst.github.io/ikhnos/"><img alt="Documentation" src="https://img.shields.io/badge/docs-alexandrosst.github.io%2Fikhnos-f68330"></a>
  <a href="LICENSE"><img alt="License: Apache 2.0" src="https://img.shields.io/badge/license-Apache%202.0-blue.svg"></a>
  <a href="backend/go.mod"><img alt="Go 1.26" src="https://img.shields.io/badge/backend-Go%201.26-00ADD8?logo=go&logoColor=white"></a>
  <a href="https://github.com/alexandrosst/ikhnos/actions/workflows/docs.yml"><img alt="Docs build" src="https://github.com/alexandrosst/ikhnos/actions/workflows/docs.yml/badge.svg?branch=main"></a>
  <img alt="Kubernetes 1.25+" src="https://img.shields.io/badge/kubernetes-1.25%2B-326CE5?logo=kubernetes&logoColor=white">
  <img alt="Helm 3.8+" src="https://img.shields.io/badge/helm-3.8%2B-0F1689?logo=helm&logoColor=white">
  <img alt="Status: pre-1.0" src="https://img.shields.io/badge/status-pre--1.0-lightgrey">
</p>

<p align="center">
  <a href="https://alexandrosst.github.io/ikhnos/docs/learn/what-is-ikhnos"><b>What is ikhnos?</b></a> ·
  <a href="https://alexandrosst.github.io/ikhnos/docs/journey/">First hour</a> ·
  <a href="https://alexandrosst.github.io/ikhnos/docs/getting-started/quickstart">Quickstart</a> ·
  <a href="https://alexandrosst.github.io/ikhnos/docs/project/status-and-limits">Status and limits</a>
</p>

<p align="center">
  <sub>Developed at</sub><br>
  <a href="https://www.netmode.ntua.gr/">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="docs-site/static/img/readme/netmode-dark.svg">
      <img alt="NETMODE, NTUA" src="docs-site/static/img/readme/netmode-light.svg" height="36">
    </picture>
  </a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs-site/static/img/readme/topology-loop-dark.webp">
    <img alt="Sample clusters in Berlin, Paris and Athens, shown on a map with traffic between them" src="docs-site/static/img/readme/topology-loop-light.webp" width="920">
  </picture>
  <br>
  <sub>A sample landscape shown in ikhnos. The clusters and locations are made up.</sub>
</p>

ikhnos (ἴχνος, Greek for "trace" or "footprint") is a research project for seeing Kubernetes systems spread across cloud regions and edge sites. It brings cluster observations into one place, so you can explore services, machines, sites, and the links between them. Optional telemetry adds metrics, logs, and traces.

## Design principles

- **Read-only by default.** The agent reads the Kubernetes API and writes only its own identity, certificates and status. ikhnos does not deploy or move your workloads; an optional in-cluster controller that manages ikhnos's own agent is off until you turn it on.
- **Outbound only.** The agent opens every connection to the server, over mutual TLS. The server needs no route into a cluster and never holds a kubeconfig.
- **Narrow, never widen.** The observability intent sets what each part may observe, per cluster and per signal. Each layer can narrow it; widening it needs a person's approval.
- **Scoped reads.** The FUSION API is read-only, and a token can be limited to signals, namespaces, clusters or applications.
- **Honest data.** What was seen is shown as seen, what was declared as declared, and a guess as a guess. Missing data is named, not filled in.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs-site/static/img/readme/observability-intent-dark.svg">
    <img alt="The ikhnos server holds the observability intent and keeps the topology and its history. Discovery agents in cloud, edge and far-edge clusters report the topology. Local operators send telemetry, directly or through regional operators, to FUSION, which keeps metrics, logs and traces behind one API" src="docs-site/static/img/readme/observability-intent-light.svg" width="900">
  </picture>
</p>

ikhnos has two planes. The **control plane** is the server: it holds the observability intent and keeps the topology and its history. The **data plane** carries telemetry only: a local operator in each cluster collects the signals you chose and sends them to FUSION, directly or through a regional operator that gathers several clusters.

You run an ikhnos server and install a small **agent** in each cluster you want to observe. The agent starts the connection to the server; the server does not connect into your cluster or receive a kubeconfig. You approve each new agent before it joins.

The agent reads the Kubernetes information allowed by its installed access tier and updates its own identity Secret. Optional telemetry collectors and the controller need additional permissions. See the [permissions reference](docs-site/docs/architecture/permissions-reference.md) for details.

**Observability intent** is the set of choices that says what each part may observe. It covers discovery and optional telemetry collection. You can start with discovery alone; metrics, logs, and traces stay off until enabled. [Read the plain-language explanation](https://alexandrosst.github.io/ikhnos/docs/learn/observability-intent).

## What you can explore

- **Topology:** services and their dependencies, cluster infrastructure, sites, and measured links between selected clusters.
- **History:** changes to the model over time, including who made a change and why.
- **Agent status:** check whether agents are connected and review diagnostic suggestions with commands to investigate them.
- **Telemetry (optional):** metrics, logs, and traces collected through local or regional operators and stored by FUSION, the optional bundled Prometheus, Loki and Tempo. Grafana and a token-protected API provide ways to read the data.
- **Team access:** accounts, roles, approval steps, and an audit trail.

## Status

ikhnos is **pre-1.0**. It has been tested end to end on k3s, with real eBPF programs against real loopback traffic, and its FUSION stores run together in an end-to-end test. It has **not** been run on a production cluster or against a running service mesh; EKS, GKE and AKS are expected to work but are untested. Read [what has been tested, what has not, and what is not built](https://alexandrosst.github.io/ikhnos/docs/project/status-and-limits) before relying on it.

## Try it

You need a Kubernetes cluster (1.25 or newer; k3s, kind and minikube are fine for a trial), `kubectl`, and Helm 3.8 or newer. The server chart is published to GitHub Container Registry, so there is nothing to build.

```bash
# 1. An address your agents can reach (a node's INTERNAL-IP is fine for a trial)
kubectl get nodes -o wide

# 2. Install the server (replace NODE_IP)
helm install ikhnos-server oci://ghcr.io/alexandrosst/ikhnos-server \
  --namespace ikhnos --create-namespace \
  --set agent.service.type=NodePort \
  --set agent.service.externalTrafficPolicy=Cluster \
  --set agent.publicAddress=NODE_IP:30443

# 3. Wait for the pod to be 1/1 Running (Ctrl+C), then read the first admin password
kubectl -n ikhnos get pods -w
kubectl -n ikhnos logs deployment/ikhnos-server | grep -A2 'First start'

# 4. Open the UI at https://localhost:8080
kubectl -n ikhnos port-forward service/ikhnos-server 8080:8080
```

Sign in as `admin`, choose a new password, then use **Connect a cluster**. The [Quickstart](https://alexandrosst.github.io/ikhnos/docs/getting-started/quickstart) explains each step, including the sealing key to keep, and [Your first hour](https://alexandrosst.github.io/ikhnos/docs/journey/) is a gentler walk-through.

To look at the interface without installing a server, run its sample mode:

```bash
git clone https://github.com/alexandrosst/ikhnos.git
cd ikhnos
npm install
npm run dev
```

Open the address printed by Vite (usually `http://localhost:5173`). This mode uses a made-up landscape; it does not connect to a Kubernetes cluster.

## Documentation

| If you want to... | Start here |
|---|---|
| Understand the project | [What is ikhnos?](https://alexandrosst.github.io/ikhnos/docs/learn/what-is-ikhnos) · [How it works](https://alexandrosst.github.io/ikhnos/docs/learn/how-it-works) |
| Install and try it | [Your first hour](https://alexandrosst.github.io/ikhnos/docs/journey/) · [Quickstart](https://alexandrosst.github.io/ikhnos/docs/getting-started/quickstart) |
| Use the interface or telemetry | [User guides](https://alexandrosst.github.io/ikhnos/docs/user-guide/using-the-ui) |
| Configure or troubleshoot it | [Installation guides](https://alexandrosst.github.io/ikhnos/docs/installation/) · [Troubleshooting](https://alexandrosst.github.io/ikhnos/docs/troubleshooting/common-errors) · [Reference](https://alexandrosst.github.io/ikhnos/docs/reference/) |
| Read or change the code | [Inside ikhnos](https://alexandrosst.github.io/ikhnos/docs/inside/) · [Developer guide](https://alexandrosst.github.io/ikhnos/docs/contributing/developer-guide) |
| See what comes next | [Roadmap](https://alexandrosst.github.io/ikhnos/docs/project/roadmap) |

## Project and contributions

ikhnos is developed at the [NETMODE lab, NTUA](https://www.netmode.ntua.gr/). The code is early and the documentation will change as the project develops. Questions, issues, and contributions are welcome; see [CONTRIBUTING.md](CONTRIBUTING.md).

The project is licensed under the [Apache License 2.0](LICENSE). Releases are signed with cosign. See the [security policy](SECURITY.md) for vulnerability reports.

For development commands and the repository map, see the [developer guide](https://alexandrosst.github.io/ikhnos/docs/contributing/developer-guide). FUSION API examples are in [`examples/fusion`](examples/fusion); the [API reference](https://alexandrosst.github.io/ikhnos/docs/architecture/fusion-api) describes the available requests.

<details>
<summary>Third-party software and data notes</summary>

The UI dependencies use MIT, ISC, BSD, or CC0 licenses, plus one OFL font. The Go modules built into the binaries use Apache-2.0, MIT, BSD, or ISC licenses, plus three MPL-2.0 modules. None of those Go modules is GPL or AGPL. This list was checked against package license files in November 2026; check it again before a release.

The eBPF program in `backend/internal/flow/ebpf/flow.c` is dual-licensed MIT or GPL-2.0 because the Linux kernel requires a GPL-compatible declaration for some helpers. This does not change the license of the rest of ikhnos. The nearby libbpf headers have their own license file.

Neo4j Community Edition is a separate graph database that ikhnos can run alongside the server; it is GPLv3. Grafana, Loki, and Tempo run only when you turn on FUSION; they are AGPLv3. These programs are not linked into ikhnos and retain their own licenses. See [`deploy/README.md`](deploy/README.md#neo4j) for using an external Neo4j instance.

The sample geography uses GeoNames `cities15000` city data (CC BY 4.0) and Natural Earth country outlines (public domain). Optional IP geolocation data is supplied by the operator: DB-IP.com data is CC BY 4.0, and MaxMind GeoLite2 has its own license.

</details>
