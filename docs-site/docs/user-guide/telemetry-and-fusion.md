---
id: telemetry-and-fusion
title: Telemetry and FUSION
description: Enable optional telemetry storage, choose what a cluster sends, and view the data in Grafana.
---

# Telemetry and FUSION

Telemetry is optional. You choose which metrics, logs, or traces to collect, which namespaces to include, and where to send the data. Discovery works without telemetry. Read [Observability intent](../learn/observability-intent.md) for how these choices relate to agent permissions.

## 1. Turn on FUSION

FUSION is an optional set of storage services for metrics, logs, and traces. Grafana provides dashboards for the data FUSION receives.

<Video src="fusion" label="Turning FUSION on, then its overview, data, access and settings pages" caption="FUSION starts its stores one by one. When every part is healthy, the overview says so." />

Open **FUSION** in the sidebar and choose **Turn on FUSION**. The page shows when its services are ready. **Data** lists what has arrived, **Metrics** is the catalogue of every metric the telemetry can send (what each is, what turns it on, and which arrive), **Access** shows how other tools can read it, and **Settings** controls retention.

## 2. Choose what a cluster reports

<Video src="telemetry" label="The Set up telemetry wizard, from choosing signals to running the commands, then the cluster's local operator on Pipeline showing data arriving" caption="Pick a starting point, check each signal, choose where it goes, then run the commands in that cluster. The video ends on the local operator they set up: what it reads, the collectors, and where each kind of data goes." />

On **Pipeline**, choose **Set up telemetry**. Select the data to collect, choose where it should go, and create the install commands. FUSION is the default destination. Run the commands in the cluster you are setting up. Pipeline then shows whether each part is working and data is arriving.

## 3. Add a regional operator, if you need one

A regional operator gathers telemetry sent by several clusters and forwards it. It can be useful when several sites should send data through one address.

<Video src="new-operator" label="Creating a regional operator from the Pipeline page" caption="Name it, choose where it sends and how clusters reach it, then run the generated commands." />

Choose **New operator** on Pipeline and follow the steps. It appears on Pipeline when created; its status updates after it reports in.

## 4. Read it in Grafana

<Video src="grafana" label="Open Grafana from FUSION, then three of its dashboards" caption="The server signs you in, so there is no address and no login. The dashboards here run on sample data." />

On the FUSION page, choose **Open Grafana**. The dashboards include views for clusters, nodes, workloads, and ikhnos health. Some dashboards use sample data until telemetry arrives.

## Go deeper

How a signal, a scope and a destination fit together is in [Telemetry internals](../architecture/telemetry-intent.md). Operators are covered in [Regional operators](../architecture/regional-operators.md), and FUSION and Grafana in [FUSION and Grafana](../architecture/fusion-grafana.md).
