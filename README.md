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

ikhnos is a research project for seeing Kubernetes systems spread across cloud regions and edge sites. It brings cluster observations into one place, so you can explore services, machines, sites, and the links between them. Optional telemetry adds metrics, logs, and traces.

## How it works

You run an ikhnos server and install a small **agent** in each cluster you want to observe. The agent starts the connection to the server; the server does not connect into your cluster or receive a kubeconfig. You approve each new agent before it joins.

The default setup is for observing clusters, not changing application workloads. The agent reads the Kubernetes information allowed by its installed access tier and updates its own identity Secret. Optional telemetry collectors and the controller need additional permissions; the controller is off unless you configure it. See the [permissions reference](docs-site/docs/architecture/permissions-reference.md) for details.

**Observability intent** is the set of choices that says what each part may observe. It covers discovery and optional telemetry collection. You can start with discovery alone; metrics, logs, and traces stay off until enabled. [Read the plain-language explanation](https://alexandrosst.github.io/ikhnos/docs/learn/observability-intent).

## What you can explore

- **Topology:** services and their dependencies, cluster infrastructure, sites, and measured links between selected clusters.
- **History:** changes to the model over time, including who made a change and why.
- **Agent status:** check whether agents are connected and review diagnostic suggestions with commands to investigate them.
- **Telemetry (optional):** metrics, logs, and traces collected through local or regional operators and stored by FUSION, the optional bundled Prometheus, Loki and Tempo. Grafana and a token-protected API provide ways to read the data.
- **Team access:** accounts, roles, approval steps, and an audit trail.

These features are still being developed. The project is pre-1.0; see [what has been tested, what has not, and what is not built](https://alexandrosst.github.io/ikhnos/docs/project/status-and-limits) before relying on it.

## Try it

For a first run, follow [Your first hour](https://alexandrosst.github.io/ikhnos/docs/journey/). It covers the requirements, starting the server, connecting a cluster, and exploring the result.

If you already use Kubernetes and Helm, the [Quickstart](https://alexandrosst.github.io/ikhnos/docs/getting-started/quickstart) is the shorter route. It needs a Kubernetes cluster (1.25 or newer), `kubectl`, and Helm 3.8 or newer. The server chart is published to GitHub Container Registry, so you do not need to build it.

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

The project is licensed under the [Apache License 2.0](LICENSE). See the [security policy](SECURITY.md) for vulnerability reports.

For development commands and the repository map, see the [developer guide](https://alexandrosst.github.io/ikhnos/docs/contributing/developer-guide). FUSION API examples are in [`examples/fusion`](examples/fusion); the [API reference](https://alexandrosst.github.io/ikhnos/docs/architecture/fusion-api) describes the available requests.

<details>
<summary>Third-party software and data notes</summary>

The UI dependencies use MIT, ISC, BSD, or CC0 licenses, plus one OFL font. The Go modules built into the binaries use Apache-2.0, MIT, BSD, or ISC licenses, plus three MPL-2.0 modules. None of those Go modules is GPL or AGPL. This list was checked against package license files in November 2026; check it again before a release.

The eBPF program in `backend/internal/flow/ebpf/flow.c` is dual-licensed MIT or GPL-2.0 because the Linux kernel requires a GPL-compatible declaration for some helpers. This does not change the license of the rest of ikhnos. The nearby libbpf headers have their own license file.

Neo4j Community Edition is a separate graph database that ikhnos can run alongside the server; it is GPLv3. Grafana, Loki, and Tempo run only when you turn on FUSION; they are AGPLv3. These programs are not linked into ikhnos and retain their own licenses. See [`deploy/README.md`](deploy/README.md#neo4j) for using an external Neo4j instance.

The sample geography uses GeoNames `cities15000` city data (CC BY 4.0) and Natural Earth country outlines (public domain). Optional IP geolocation data is supplied by the operator: DB-IP.com data is CC BY 4.0, and MaxMind GeoLite2 has its own license.

</details>
