package fusionapi

// The measures of a fused read (include=measures): the figures the shipped Grafana dashboards show about the pods, workloads,
// nodes and clusters a trace ran on and the links between its clusters, each the dashboard's own PromQL read for those
// places. A raw series often says little on its own (a CPU in cores, a counter of bytes); the same series as the dashboards
// put it (a share of the node, a rate, a ratio of retransmits to segments) says what a person would look at.
//
// The list is fixed here and kept in line with the dashboards by a test (TestEveryMeasureReadsWhatItsDashboardPanelReads):
// each measure that names a panel reads the metrics that panel reads.

import (
	"slices"
	"strings"
)

// The groups of measures, by what they are about (measures=).
const (
	MeasurePod      = "pod"
	MeasureWorkload = "workload"
	MeasureNode     = "node"
	MeasureCluster  = "cluster"
	MeasureLinks    = "links"
)

// MeasureGroups is every group, in the order the answer gives them (MeasureService: fuse_service_measures.go).
var MeasureGroups = []string{MeasurePod, MeasureWorkload, MeasureNode, MeasureCluster, MeasureLinks, MeasureService, MeasureAvailability}

// The units of the measures: what a value of each is in.
const (
	unitCores       = "cores"
	unitBytes       = "bytes"
	unitPercent     = "percent" // 0 to 100
	unitRatio       = "ratio"   // 0 to 1
	unitBytesPerSec = "bytes/s"
	unitPerSec      = "per second"
	unitCount       = "count"
	unitSeconds     = "seconds"
	unitBitsPerSec  = "bits/s"
	unitState       = "state" // 1 or 0, or a code the label explains
)

// What telemetry each measure needs, in the agent chart's words, for the answer to say what would give a measure that
// came back empty.
const (
	needUsage        = "the agent's telemetry.resourceUsage (or nodeRuntime) metrics: the kubelet's figures"
	needState        = "the agent's telemetry.kubernetesState metrics: the cluster's object states"
	needUsageState   = needUsage + ", and " + needState
	needPressure     = needState + ", from an agent of this release or later (it reports the nodes' pressure conditions)"
	needTermination  = needState + ", from an agent of this release or later (it puts why each container's last run ended on its series; a cluster none of whose containers has restarted since it started has none to put)"
	needThrottling   = "the agent's telemetry.resourceUsage with cpuThrottling (the CFS counters of the kubelet's cAdvisor endpoint), for containers that set a CPU limit"
	needVolumes      = "the agent's telemetry.nodeRuntime metrics (the kubelet's volume figures), with the pods' metadata that names the claim"
	needFlows        = "the agent's telemetry.clusterLinks metrics (with flowObserver), and the pair turned on in ikhnos"
	needProbe        = "the agent's telemetry.clusterLinks.probe, and the pair turned on in ikhnos"
	needProbeTraffic = "the agent's telemetry.clusterLinks.probe, the pair turned on in ikhnos, and an agent of this release or later that has seen the pair's traffic (it then knows the addresses the traffic uses)"
	needCapacity     = "the agent's telemetry.clusterLinks.probe.capacity (throughput tests), and the pair asking for them in ikhnos"
)

// The labels the measures are read by.
const (
	lblLinkCluster = "cluster"
	lblLinkPeer    = "peer"
)

// measureDef is one measure: its PromQL, with {SEL} for the matchers of the places it is read for, {RATE} for the window of
// its rates (as Grafana's $__rate_interval) and, for a workload, {W} for the label that names a workload of its kind and
// {M:a|b|c} for the metric of the kind (Deployment a, StatefulSet b, DaemonSet c; "-" where the kind has none).
type measureDef struct {
	id, label, unit, group string
	// dashboard is the panel it is taken from, as "<dashboard> › <panel>"; empty for a measure no panel shows as such (a
	// share of the pod's limits, network errors).
	dashboard string
	needs     string
	expr      string
}

// measureBasis are, for the measures whose empty answer can be an answer, a selector of the series that show their
// telemetry is sent in the places' clusters ({SEL}: their cluster). With some of those, an empty measure is "none" (no
// container here stopped, no workload below its replicas), not "not reported".
var measureBasis = map[string]string{
	"pod.last_termination":              basisTermination,
	"workload.oom_killed":               basisTermination,
	"cluster.restarts_by_workload":      `k8s_container_restarts{SEL}`,
	"cluster.workloads_below_desired":   `k8s_deployment_desired{SEL}`,
	"cluster.pods_not_running_by_pod":   `k8s_pod_phase{SEL}`,
	"cluster.deployments_below_desired": `k8s_deployment_desired{SEL}`,
}

// listMeasures are the measures that are lists of what is wrong, by name: empty for a place where nothing is, which is an
// answer (given as the measure with no series) when what they are made of is sent.
var listMeasures = map[string]bool{"cluster.restarts_by_workload": true, "cluster.workloads_below_desired": true,
	"cluster.pods_not_running_by_pod": true}

// restartsOver is, for each container, how many times it restarted over rng (a PromQL range, or WINDOW for the availability
// window), as the sum of the steps up its restart count. The count is not read with increase(): the agent puts why the
// container last stopped on the count's series as a label, so the restart that changes it (the first, an OOM kill after a
// crash) starts a new series one higher, which increase() never sees go up; nor as its highest less its lowest, which
// counts a pod made again under the same name (a StatefulSet's) with its predecessor's restarts. The series of one container
// are taken together (the highest at each moment), and a fall (a new pod of that name) is no step.
func restartsOver(rng string) string {
	count := "max without (" + lblLastTerminated + ") (k8s_container_restarts{SEL})"
	before := "max without (" + lblLastTerminated + ") (k8s_container_restarts{SEL} offset 30s)"
	return "sum_over_time((clamp_min(" + count + " - " + before + ", 0))[" + rng + ":30s])"
}

// basisTermination: the cluster's agent puts why containers' last runs ended on their series.
const basisTermination = `k8s_container_restarts{SEL, k8s_container_status_last_terminated_reason!=""}`

// measureDefs are the measures, by group, in the order the answer gives them.
var measureDefs = []measureDef{
	// What the pod each resource ran in did.
	{"pod.cpu", "CPU in use", unitCores, MeasurePod, "Namespaces and workloads › CPU by pod", needUsage,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_cpu_usage{SEL})`},
	{"pod.cpu_of_request", "CPU in use, share of what it requests: its busiest container's against its own request (containers that set none left out; the pod's against its containers' requests when usage is not reported per container, without telemetry.resourceUsage)", unitPercent, MeasurePod, "", needUsageState,
		`100 * max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (container_cpu_usage{SEL}) / max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (k8s_container_cpu_request{SEL})) or 100 * sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_cpu_usage{SEL}) / sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (k8s_container_cpu_request{SEL}))`},
	{"pod.cpu_of_limit", "CPU in use, share of its limit: its busiest container's against its own limit, near 100% throttled (containers that set none left out; the pod's against its containers' limits when usage is not reported per container, without telemetry.resourceUsage)", unitPercent, MeasurePod, "Namespaces and workloads › CPU, share of its limit, by pod", needUsageState,
		`100 * max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (container_cpu_usage{SEL}) / max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (k8s_container_cpu_limit{SEL})) or 100 * sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_cpu_usage{SEL}) / sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (k8s_container_cpu_limit{SEL}))`},
	{"pod.cpu_throttled", "CPU throttling: the share of the CFS periods (100 ms by default) its most-throttled container ran in that it ran out of its CPU limit and had to wait. A container at a modest share of its limit can still be throttled in many periods when its use comes in bursts, which slows its requests without failing them; one without a limit is never throttled", unitPercent, MeasurePod, "Namespaces and workloads › CPU throttling, share of periods, by pod", needThrottling,
		`100 * max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (rate(container_cpu_cfs_throttled_periods_total{SEL}[RATE])) / (sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (rate(container_cpu_cfs_periods_total{SEL}[RATE])) > 0))`},
	{"pod.memory", "Memory in use (working set)", unitBytes, MeasurePod, "Namespaces and workloads › Memory by pod", needUsage,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_memory_working_set_bytes{SEL})`},
	{"pod.memory_of_limit", "Memory in use, share of its limit: its fullest container's working set against its own limit, past 100% OOM-killed (containers that set none left out; the pod's against its containers' limits when usage is not reported per container, without telemetry.resourceUsage)", unitPercent, MeasurePod, "Namespaces and workloads › Memory, share of its limit, by pod", needUsageState,
		`100 * max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (container_memory_working_set_bytes{SEL}) / max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (k8s_container_memory_limit_bytes{SEL})) or 100 * sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_memory_working_set_bytes{SEL}) / sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name) (k8s_container_memory_limit_bytes{SEL}))`},
	{"pod.network", "Network traffic, by direction", unitBytesPerSec, MeasurePod, "Namespaces and workloads › Network by pod", needUsage,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, direction) (rate(k8s_pod_network_io_bytes_total{SEL}[RATE]))`},
	{"pod.network_errors", "Network errors, by direction", unitPerSec, MeasurePod, "", needUsage,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, direction) (rate(k8s_pod_network_errors_total{SEL}[RATE]))`},
	{"pod.restarts_window", "Container restarts since the start of the window read (the trace padded by pad): last is the whole window", unitCount, MeasurePod, "", needState,
		`clamp_min(sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (max without (` + lblLastTerminated + `) (k8s_container_restarts{SEL})) - ` +
			`sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (max without (` + lblLastTerminated + `) (k8s_container_restarts{SEL} @ START)), 0)`},
	{"pod.restarts", "Container restarts in the last hour", unitCount, MeasurePod, "Namespaces and workloads › Restarts in the last hour", needState,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (` + restartsOver("1h") + `)`},
	{"pod.last_termination", "Container restarts, by container and why its last run ended (OOMKilled, Error, Completed ...)", unitCount, MeasurePod, "", needTermination,
		`max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_container_name, k8s_container_status_last_terminated_reason) (k8s_container_restarts{SEL, k8s_container_status_last_terminated_reason!=""})`},
	{"pod.phase", "Phase: 1 pending, 2 running, 3 succeeded, 4 failed, 5 unknown", unitState, MeasurePod, "Clusters and nodes › Pods by phase", needState,
		`max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_phase{SEL})`},
	{"pod.containers_not_ready", "Containers not ready", unitCount, MeasurePod, "", needState,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (1 - k8s_container_ready{SEL})`},
	{"pod.ephemeral_storage", "Ephemeral storage in use: its containers' writable layers, their logs and its emptyDir volumes, on its node's disk (what the kubelet evicts it for when that disk runs short, past its ephemeral-storage limit)", unitBytes, MeasurePod, "", needUsage,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_filesystem_usage_bytes{SEL})`},
	{"pod.volume_used", "Volume space used, share of capacity, by PersistentVolumeClaim", unitPercent, MeasurePod, "", needVolumes,
		`100 * (1 - max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_persistentvolumeclaim_name) (k8s_volume_available_bytes{SEL, k8s_persistentvolumeclaim_name!=""}) / max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name, k8s_persistentvolumeclaim_name) (k8s_volume_capacity_bytes{SEL, k8s_persistentvolumeclaim_name!=""}))`},

	// The workload (Deployment, StatefulSet or DaemonSet) the pod belongs to, all of its pods.
	{"workload.available", "Replicas available", unitCount, MeasureWorkload, "Namespaces and workloads › Replicas: available and desired", needState,
		`max by (ikhnos_cluster_id, k8s_namespace_name, {W}) ({M:k8s_deployment_available|k8s_statefulset_ready_pods|k8s_daemonset_ready_nodes}{SEL})`},
	{"workload.desired", "Replicas desired", unitCount, MeasureWorkload, "Namespaces and workloads › Replicas: available and desired", needState,
		`max by (ikhnos_cluster_id, k8s_namespace_name, {W}) ({M:k8s_deployment_desired|k8s_statefulset_desired_pods|k8s_daemonset_desired_scheduled_nodes}{SEL})`},
	{"workload.pods_running", "Pods running", unitCount, MeasureWorkload, "Namespaces and workloads › Pods running", needState,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, {W}) (k8s_pod_phase{SEL} == bool 2)`},
	{"workload.pods_not_running", "Pods pending, failed or unknown", unitCount, MeasureWorkload, "Namespaces and workloads › Pods not running", needState,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, {W}) ((k8s_pod_phase{SEL} == bool 1) + (k8s_pod_phase{SEL} == bool 4) + (k8s_pod_phase{SEL} == bool 5))`},
	{"workload.pods_by_phase", "Pods not running, by phase: pending (not yet scheduled or started), failed (dead and kept until deleted: evicted ones among them, so a count that stays up after the workload is healthy again is these) and unknown (its node stopped reporting)", unitCount, MeasureWorkload, "", needState,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, {W}, phase) (label_replace(k8s_pod_phase{SEL} == bool 1, "phase", "pending", "", "") or label_replace(k8s_pod_phase{SEL} == bool 4, "phase", "failed", "", "") or label_replace(k8s_pod_phase{SEL} == bool 5, "phase", "unknown", "", ""))`},
	{"workload.cpu", "CPU in use, all its pods", unitCores, MeasureWorkload, "Namespaces and workloads › CPU in use (cores)", needUsage,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, {W}) (k8s_pod_cpu_usage{SEL})`},
	{"workload.memory", "Memory in use, all its pods", unitBytes, MeasureWorkload, "Namespaces and workloads › Memory in use", needUsage,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, {W}) (k8s_pod_memory_working_set_bytes{SEL})`},
	{"workload.oom_killed", "Containers whose last run ended in an OOM kill, all its pods", unitCount, MeasureWorkload, "", needTermination,
		`count by (ikhnos_cluster_id, k8s_namespace_name, {W}) (k8s_container_restarts{SEL, k8s_container_status_last_terminated_reason="OOMKilled"}) or 0 * count by (ikhnos_cluster_id, k8s_namespace_name, {W}) (k8s_container_restarts{SEL, k8s_container_status_last_terminated_reason!=""})`},
	{"workload.restarts", "Container restarts in the last hour, all its pods", unitCount, MeasureWorkload, "Namespaces and workloads › Restarts in the last hour", needState,
		`sum by (ikhnos_cluster_id, k8s_namespace_name, {W}) (` + restartsOver("1h") + `)`},

	// The nodes the trace's pods ran on.
	{"node.ready", "Ready (1) or not (0)", unitState, MeasureNode, "Clusters and nodes › Nodes ready", needState,
		`max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_condition_ready{SEL})`},
	{"node.memory_pressure", "Memory pressure, as the kubelet set it: 1 under pressure (it evicts pods to free memory), 0 not, -1 unknown", unitState, MeasureNode, "", needPressure,
		`max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_condition_memory_pressure{SEL})`},
	{"node.disk_pressure", "Disk pressure, as the kubelet set it: 1 under pressure (it evicts pods to free their ephemeral storage and removes unused images), 0 not, -1 unknown", unitState, MeasureNode, "", needPressure,
		`max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_condition_disk_pressure{SEL})`},
	{"node.pid_pressure", "Process-ID pressure, as the kubelet set it: 1 under pressure (it evicts pods to free process IDs), 0 not, -1 unknown", unitState, MeasureNode, "", needPressure,
		`max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_condition_pid_pressure{SEL})`},
	{"node.cpu", "CPU in use", unitCores, MeasureNode, "Clusters and nodes › Node CPU use", needUsage,
		`max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_cpu_usage{SEL})`},
	{"node.cpu_of_allocatable", "CPU in use, share of allocatable", unitPercent, MeasureNode, "Clusters and nodes › Node CPU, share of allocatable", needUsageState,
		`100 * max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_cpu_usage{SEL}) / on (ikhnos_cluster_id, k8s_node_name) max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_allocatable_cpu{SEL})`},
	{"node.memory", "Memory in use (working set)", unitBytes, MeasureNode, "Clusters and nodes › Node memory in use", needUsage,
		`max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_memory_working_set_bytes{SEL})`},
	{"node.memory_of_allocatable", "Memory in use, share of allocatable", unitPercent, MeasureNode, "Clusters and nodes › Node memory, share of allocatable", needUsageState,
		`100 * max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_memory_working_set_bytes{SEL}) / on (ikhnos_cluster_id, k8s_node_name) max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_allocatable_memory_bytes{SEL})`},
	{"node.disk_used", "Disk used, share of capacity", unitPercent, MeasureNode, "Clusters and nodes › Node disk used", needUsage,
		`100 * max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_filesystem_usage_bytes{SEL}) / on (ikhnos_cluster_id, k8s_node_name) max by (ikhnos_cluster_id, k8s_node_name) (k8s_node_filesystem_capacity_bytes{SEL})`},
	{"node.disk_by_pod", "Who uses its disk: the pods on it with the most ephemeral storage (writable layers, logs, emptyDir volumes), at most 5", unitBytes, MeasureNode, "", needUsage,
		`topk(5, sum by (ikhnos_cluster_id, k8s_node_name, k8s_namespace_name, k8s_pod_name) (k8s_pod_filesystem_usage_bytes{SEL}))`},
	{"node.network", "Network traffic, by direction", unitBytesPerSec, MeasureNode, "Clusters and nodes › Node network", needUsage,
		`sum by (ikhnos_cluster_id, k8s_node_name, direction) (rate(k8s_node_network_io_bytes_total{SEL}[RATE]))`},
	{"node.network_errors", "Network errors, by direction", unitPerSec, MeasureNode, "", needUsage,
		`sum by (ikhnos_cluster_id, k8s_node_name, direction) (rate(k8s_node_network_errors_total{SEL}[RATE]))`},

	// The clusters the trace ran in, as a whole.
	{"cluster.nodes", "Nodes", unitCount, MeasureCluster, "Clusters and nodes › Nodes ready", needState,
		`count by (ikhnos_cluster_id) (k8s_node_condition_ready{SEL})`},
	{"cluster.nodes_not_ready", "Nodes not ready", unitCount, MeasureCluster, "Clusters and nodes › Nodes not ready", needState,
		`sum by (ikhnos_cluster_id) (k8s_node_condition_ready{SEL} != bool 1)`},
	{"cluster.pods_running", "Pods running", unitCount, MeasureCluster, "Clusters and nodes › Pods running", needState,
		`sum by (ikhnos_cluster_id) (k8s_pod_phase{SEL} == bool 2)`},
	{"cluster.pods_not_running", "Pods pending, failed or unknown", unitCount, MeasureCluster, "Clusters and nodes › Pods not running", needState,
		`sum by (ikhnos_cluster_id) ((k8s_pod_phase{SEL} == bool 1) + (k8s_pod_phase{SEL} == bool 4) + (k8s_pod_phase{SEL} == bool 5))`},
	{"cluster.restarts", "Container restarts in the last hour", unitCount, MeasureCluster, "Clusters and nodes › Restarts in the last hour", needState,
		`sum by (ikhnos_cluster_id) (` + restartsOver("1h") + `)`},
	{"cluster.busiest_node_cpu", "CPU of its busiest node, share of allocatable", unitPercent, MeasureCluster, "Fleet overview › Busiest node CPU in each cluster", needUsageState,
		`max by (ikhnos_cluster_id) (100 * k8s_node_cpu_usage{SEL} / on (ikhnos_cluster_id, k8s_node_name) k8s_node_allocatable_cpu{SEL})`},
	{"cluster.busiest_node_memory", "Memory of its busiest node, share of allocatable", unitPercent, MeasureCluster, "Fleet overview › Busiest node memory in each cluster", needUsageState,
		`max by (ikhnos_cluster_id) (100 * k8s_node_memory_working_set_bytes{SEL} / on (ikhnos_cluster_id, k8s_node_name) k8s_node_allocatable_memory_bytes{SEL})`},
	{"cluster.deployments_below_desired", "Deployments below their desired replicas", unitCount, MeasureCluster, "Clusters and nodes › Deployments below their desired replicas", needState,
		`sum by (ikhnos_cluster_id) (k8s_deployment_available{SEL} < bool on (ikhnos_cluster_id, k8s_namespace_name, k8s_deployment_name) k8s_deployment_desired{SEL})`},
	// Which ones: the counts above name no workload, so these say which (at most 10 of each, by their figure).
	{"cluster.restarts_by_workload", "Container restarts in the last hour, by workload: those that restarted (at most 10, the most first)", unitCount, MeasureCluster, "", needState,
		`topk(10, sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_deployment_name, k8s_statefulset_name, k8s_daemonset_name) (` + restartsOver("1h") + `) > 0)`},
	{"cluster.workloads_below_desired", "Replicas missing, by workload: the Deployments and StatefulSets below their desired replicas (at most 10, the most first)", unitCount, MeasureCluster, "", needState,
		`topk(10, (max by (ikhnos_cluster_id, k8s_namespace_name, k8s_deployment_name) (k8s_deployment_desired{SEL}) - max by (ikhnos_cluster_id, k8s_namespace_name, k8s_deployment_name) (k8s_deployment_available{SEL})) > 0 or (max by (ikhnos_cluster_id, k8s_namespace_name, k8s_statefulset_name) (k8s_statefulset_desired_pods{SEL}) - max by (ikhnos_cluster_id, k8s_namespace_name, k8s_statefulset_name) (k8s_statefulset_ready_pods{SEL})) > 0)`},
	{"cluster.pods_not_running_by_pod", "Pods pending or unknown, by pod: its phase (1 pending, 5 unknown; at most 10). Failed pods, dead and kept until deleted (evicted ones among them), are not listed: they are counted in cluster.pods_by_phase", unitState, MeasureCluster, "", needState,
		`topk(10, max by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_phase{SEL}) != 2 != 3 != 4)`},
	{"cluster.pods_by_phase", "Pods not running, by phase: pending, failed (dead and kept until deleted: evicted ones among them) and unknown", unitCount, MeasureCluster, "", needState,
		`sum by (ikhnos_cluster_id, phase) (label_replace(k8s_pod_phase{SEL} == bool 1, "phase", "pending", "", "") or label_replace(k8s_pod_phase{SEL} == bool 4, "phase", "failed", "", "") or label_replace(k8s_pod_phase{SEL} == bool 5, "phase", "unknown", "", ""))`},

	// The links between two clusters a call of the trace crossed: what each cluster measured towards the other, so most
	// come in both directions (cluster, peer, and direction where the series has one).
	{"link.probe_up", "Probe run completing (1) or failing (0), by direction", unitState, MeasureLinks, "Cluster links › Probe state", needProbe,
		`max by (cluster, peer, direction) (ikhnos_link_probe_up{SEL})`},
	{"link.probe_age", "Since the probe last completed, by direction: how old its latest run's figures are, and how long it has failed when probe_up is 0", unitSeconds, MeasureLinks, "", needProbe,
		`time() - max by (cluster, peer, direction) (ikhnos_link_probe_last_success_timestamp_seconds{SEL})`},
	{"link.probe_on_traffic_path", "Probe run went to an address the cluster's real traffic to the peer is seen using (1), or had to fall back to another address of the peer (0) and measured another path than the services' one, by direction", unitState, MeasureLinks, "", needProbeTraffic,
		`max by (cluster, peer, direction) (ikhnos_link_probe_on_traffic_path{SEL})`},
	{"link.loss", "Probe loss, latest run, by direction", unitRatio, MeasureLinks, "Cluster links › Probe loss, latest run", needProbe,
		`max by (cluster, peer, direction) (ikhnos_link_probe_loss_ratio{SEL})`},
	{"link.loss_window", "Probe loss over the rate window, by direction", unitRatio, MeasureLinks, "Cluster links › Probe loss, over the window", needProbe,
		`sum by (cluster, peer, direction) (rate(ikhnos_link_probe_packets_lost_total{SEL}[RATE])) / sum by (cluster, peer, direction) (rate(ikhnos_link_probe_packets_sent_total{SEL}[RATE]))`},
	{"link.one_way_delay", "One-way delay, median of the latest run, by direction (only with synchronised clocks)", unitSeconds, MeasureLinks, "Cluster links › One-way delay (clocks synchronised)", needProbe,
		`max by (cluster, peer, direction) (ikhnos_link_probe_one_way_delay_seconds{SEL, stat="median"})`},
	{"link.delay_variation", "Delay variation, median of the latest run, by direction", unitSeconds, MeasureLinks, "Cluster links › Delay variation", needProbe,
		`max by (cluster, peer, direction) (ikhnos_link_probe_delay_variation_seconds{SEL, stat="median"})`},
	{"link.connect_time", "TCP connect time, mean", unitSeconds, MeasureLinks, "Cluster links › TCP connect time, mean", needProbe,
		`sum by (cluster, peer) (rate(ikhnos_link_tcp_connect_seconds_sum{SEL}[RATE])) / sum by (cluster, peer) (rate(ikhnos_link_tcp_connect_seconds_count{SEL}[RATE]))`},
	{"link.connect_time_p50", "TCP connect time, median", unitSeconds, MeasureLinks, "Cluster links › TCP connect time, p50 / p95 / p99", needProbe,
		`histogram_quantile(0.5, sum by (cluster, peer, le) (rate(ikhnos_link_tcp_connect_seconds_bucket{SEL}[RATE])))`},
	{"link.connect_time_p95", "TCP connect time, 95th percentile", unitSeconds, MeasureLinks, "Cluster links › TCP connect time, p50 / p95 / p99", needProbe,
		`histogram_quantile(0.95, sum by (cluster, peer, le) (rate(ikhnos_link_tcp_connect_seconds_bucket{SEL}[RATE])))`},
	{"link.connect_failure_ratio", "TCP connect failures, share of attempts", unitRatio, MeasureLinks, "Cluster links › TCP connect failure ratio", needProbe,
		`sum by (cluster, peer) (rate(ikhnos_link_tcp_connect_failures_total{SEL}[RATE])) / (sum by (cluster, peer) (rate(ikhnos_link_tcp_connect_failures_total{SEL}[RATE])) + sum by (cluster, peer) (rate(ikhnos_link_tcp_connect_seconds_count{SEL}[RATE])))`},
	{"link.rtt_p50", "Round trip of real connections, median", unitSeconds, MeasureLinks, "Cluster links › Round trip of real connections, p50 / p95", needFlows,
		`histogram_quantile(0.5, sum by (cluster, peer, le) (rate(ikhnos_link_rtt_seconds_bucket{SEL}[RATE])))`},
	{"link.rtt_p95", "Round trip of real connections, 95th percentile", unitSeconds, MeasureLinks, "Cluster links › Round trip of real connections, p50 / p95", needFlows,
		`histogram_quantile(0.95, sum by (cluster, peer, le) (rate(ikhnos_link_rtt_seconds_bucket{SEL}[RATE])))`},
	{"link.sent", "Bytes sent to the peer", unitBytesPerSec, MeasureLinks, "Cluster links › Bytes per second, sent and received", needFlows,
		`sum by (cluster, peer) (rate(ikhnos_link_sent_bytes_total{SEL}[RATE]))`},
	{"link.received", "Bytes received from the peer", unitBytesPerSec, MeasureLinks, "Cluster links › Bytes per second, sent and received", needFlows,
		`sum by (cluster, peer) (rate(ikhnos_link_received_bytes_total{SEL}[RATE]))`},
	{"link.connections", "New connections", unitPerSec, MeasureLinks, "Cluster links › New connections per second", needFlows,
		`sum by (cluster, peer) (rate(ikhnos_link_connections_total{SEL}[RATE]))`},
	{"link.retransmit_ratio", "Retransmits, share of segments sent", unitRatio, MeasureLinks, "Cluster links › Retransmit ratio", needFlows,
		`sum by (cluster, peer) (rate(ikhnos_link_retransmits_total{SEL}[RATE])) / sum by (cluster, peer) (rate(ikhnos_link_segments_sent_total{SEL}[RATE]))`},
	{"link.connection_failures", "Failed connections of real traffic in the rate window, by reason", unitCount, MeasureLinks, "Cluster links › Connection failures by reason", needFlows,
		`sum by (cluster, peer, reason) (increase(ikhnos_link_connection_failures_total{SEL}[RATE]))`},
	{"link.receive_drops", "Receive-side drops", unitPerSec, MeasureLinks, "Cluster links › Receive-side drops per second", needFlows,
		`sum by (cluster, peer) (rate(ikhnos_link_receive_drops_total{SEL}[RATE]))`},
	{"link.path_mtu", "Path MTU", unitBytes, MeasureLinks, "Cluster links › Path MTU", needProbe,
		`min by (cluster, peer) (ikhnos_link_path_mtu_bytes{SEL})`},
	{"link.mtu_blackhole", "MTU black hole (1) or none (0)", unitState, MeasureLinks, "Cluster links › MTU black hole", needProbe,
		`max by (cluster, peer) (ikhnos_link_path_mtu_blackhole{SEL})`},
	{"link.path_age", "Since the route trace (path MTU, black hole) last completed; its figures are withdrawn while it fails", unitSeconds, MeasureLinks, "", needProbe,
		`time() - max by (cluster, peer) (ikhnos_link_path_last_success_timestamp_seconds{SEL})`},
	{"link.path_hops", "Routers crossed by the probe packets, by direction", unitCount, MeasureLinks, "Cluster links › Routers crossed by the probe packets", needProbe,
		`max by (cluster, peer, direction) (ikhnos_link_probe_path_hops{SEL})`},
	{"link.path_changes", "Route changes in the rate window", unitCount, MeasureLinks, "Cluster links › Route changes and failed traces", needProbe,
		`sum by (cluster, peer) (increase(ikhnos_link_path_changes_total{SEL}[RATE]))`},
	{"link.throughput", "Latest TCP throughput (tests of the last 8 days), by direction", unitBitsPerSec, MeasureLinks, "Cluster links › Latest TCP throughput (last 8 days)", needCapacity,
		`max by (cluster, peer, direction) (last_over_time(ikhnos_link_throughput_bits_per_second{SEL, protocol="tcp", dscp="0"}[8d]))`},
	{"link.throughput_age", "Since the latest throughput test finished: how old link.throughput and link.udp_clean are", unitSeconds, MeasureLinks, "", needCapacity,
		`time() - max by (cluster, peer) (last_over_time(ikhnos_link_throughput_last_success_timestamp_seconds{SEL}[8d]))`},
	{"link.throughput_of_best", "Latest TCP reading, share of the best of the last 7 days, by direction", unitRatio, MeasureLinks, "Cluster links › Latest TCP reading against the best of the last 7 days", needCapacity,
		`max by (cluster, peer, direction) (ikhnos_link_throughput_bits_per_second{SEL, protocol="tcp", dscp="0"}) / max by (cluster, peer, direction) (max_over_time(ikhnos_link_throughput_bits_per_second{SEL, protocol="tcp", dscp="0"}[7d]))`},
	{"link.udp_clean", "UDP: highest rate with no loss, by direction", unitBitsPerSec, MeasureLinks, "Cluster links › UDP: highest clean rate", needCapacity,
		`max by (cluster, peer, direction, dscp) (ikhnos_link_throughput_udp_clean_bits_per_second{SEL})`},
}

// measureKeys are, per group, the labels that say which place a series of the group is about: a series' other labels
// (direction, dscp) tell apart the series of one measure for one place.
var measureKeys = map[string][]string{
	MeasurePod:      {lblCluster, lblNamespace, lblPod},
	MeasureWorkload: {lblCluster, lblNamespace, "{W}"}, // the label of the workload's kind
	MeasureNode:     {lblCluster, lblNode},
	MeasureCluster:  {lblCluster},
	MeasureLinks:    {lblLinkCluster, lblLinkPeer},
}

// workloadKinds are the kinds of workload the measures are read for, with the label each is named by; the index is the
// kind's place in a measure's {M:...}.
var workloadKinds = []struct{ attr, label string }{
	{"k8s.deployment.name", vocDeployment.Name()},
	{"k8s.statefulset.name", vocStatefulSet.Name()},
	{"k8s.daemonset.name", vocDaemonSet.Name()},
}

// measureWorkload is the workload a resource's pod belongs to, among the kinds the measures read: the label that names it
// and its name, or ok false.
func measureWorkload(r *Resource) (kind int, name string, ok bool) {
	for i, k := range workloadKinds {
		if v := strAttr(r.Attributes, k.attr); v != "" {
			return i, v, true
		}
	}
	return 0, "", false
}

// measureTimes are what a measure's PromQL says of time: the window of its rates ({RATE}, such as 120s) and the start of the
// window read, in unix seconds ({START}, for a figure counted from then).
type measureTimes struct{ rate, start string }

// exprFor is a measure's PromQL for one kind of workload (kind is ignored outside the workload group), with sel as its
// matchers and t its times. ok is false where the kind has no metric for the measure.
func (d measureDef) exprFor(kind int, sel string, t measureTimes) (string, bool) {
	e := d.expr
	for i := strings.Index(e, "{M:"); i >= 0; i = strings.Index(e, "{M:") { // (each metric of the kind's, where there are several)
		j := strings.IndexByte(e[i:], '}') + i
		alts := strings.Split(e[i+3:j], "|")
		if kind >= len(alts) || alts[kind] == "-" {
			return "", false
		}
		e = e[:i] + alts[kind] + e[j+1:]
	}
	if d.group == MeasureWorkload {
		e = strings.ReplaceAll(e, "{W}", workloadKinds[kind].label)
	}
	e = strings.ReplaceAll(e, "[RATE]", "["+t.rate+"]")
	e = strings.ReplaceAll(e, "@ START", "@ "+t.start)
	// A selector of its own ({SEL}) or one with matchers of the measure's own after it ({SEL, stat="median"}).
	e = strings.ReplaceAll(e, "{SEL, ", "{"+sel+", ")
	e = strings.ReplaceAll(e, "{SEL}", "{"+sel+"}")
	return e, true
}

// measuresOf is the measures of a group, in their order.
func measuresOf(group string) []measureDef {
	var out []measureDef
	for _, d := range measureDefs { // (PromQL; those counted from traces: traceMeasureDefs)
		if d.group == group {
			out = append(out, d)
		}
	}
	return out
}

// ParseMeasureGroups reads measures=: a comma-separated list of groups, or all.
func ParseMeasureGroups(v string) ([]string, error) {
	var out []string
	for _, g := range splitList(v) {
		if g == IncludeAll {
			return slices.Clone(MeasureGroups), nil
		}
		if !slices.Contains(MeasureGroups, g) {
			return nil, badRequest("measures takes %s or all", strings.Join(MeasureGroups, ", "))
		}
		out = append(out, g)
	}
	// In the order the answer gives them, whatever order they were asked in.
	slices.SortFunc(out, func(a, b string) int { return slices.Index(MeasureGroups, a) - slices.Index(MeasureGroups, b) })
	return out, nil
}

// MeasureInfo describes one measure, with its PromQL for an example place (each kind of workload a workload measure is read
// for gives one query).
type MeasureInfo struct {
	ID, Group, Label, Unit, Dashboard, Needs string
	// Store is the store the queries are for: prometheus (PromQL), or tempo (TraceQL metrics, the service group's).
	Store   string
	Queries []string
}

// exampleTimes are the times of MeasureCatalogue's queries.
var exampleTimes = measureTimes{rate: "2m", start: "1790000000"}

// MeasureCatalogue is every measure, in the answer's order, with its PromQL for an example place of its group.
func MeasureCatalogue() []MeasureInfo {
	example := map[string]string{
		MeasurePod:     `ikhnos_cluster_id="cl-1", k8s_namespace_name="shop", k8s_pod_name="cart-1"`,
		MeasureNode:    `ikhnos_cluster_id="cl-1", k8s_node_name="n1"`,
		MeasureCluster: `ikhnos_cluster_id="cl-1"`,
		MeasureLinks:   `cluster=~"cl-1|cl-2", peer=~"cl-1|cl-2"`,
	}
	var out []MeasureInfo
	for _, d := range measureDefs {
		mi := MeasureInfo{ID: d.id, Group: d.group, Label: d.label, Unit: d.unit, Dashboard: d.dashboard, Needs: d.needs, Store: "prometheus"}
		for kind, k := range workloadKinds {
			sel := example[d.group]
			if d.group == MeasureWorkload {
				sel = `ikhnos_cluster_id="cl-1", k8s_namespace_name="shop", ` + k.label + `="cart"`
			}
			if e, ok := d.exprFor(kind, sel, exampleTimes); ok {
				mi.Queries = append(mi.Queries, e)
			}
			if d.group != MeasureWorkload {
				break
			}
		}
		out = append(out, mi)
	}
	place := map[string]string{lblService: "cart", lblNamespace: "shop", lblCluster: "cl-1", lblPod: "cart-1"}
	for _, d := range traceMeasureDefs {
		cond := serverCond(place)
		switch {
		case d.expr == callersQuery:
			cond = calleeCond(place, nil)
		case d.group == MeasurePod:
			cond = podCond(place)
		}
		out = append(out, MeasureInfo{ID: d.id, Group: d.group, Label: d.label, Unit: d.unit, Dashboard: d.dashboard, Needs: d.needs, Store: "tempo",
			Queries: []string{strings.Replace(d.expr, "PLACE", cond, 1)}})
	}
	return out
}
