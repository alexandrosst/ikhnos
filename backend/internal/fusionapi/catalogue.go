package fusionapi

import (
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
)

// The metric catalogue: every metric family ikhnos knows its telemetry to send, what each metric in it is, what turns the family on,
// and which of them are arriving. The descriptions are the senders' own: the collector receivers' metadata at the release the agent
// chart pins (catalogue/collectors.json, see TestCollectorCatalogue) and the link meter's HELP text (catalogue/links.json, see the link
// package's TestMetricFamiliesAreWhatTheMeterExports), so they cannot drift from what is sent. Families whose metrics ikhnos does not
// make (energy, accelerators, the collectors' own) are described as a family; their arriving metrics are listed by name. Anything else
// that arrives is an application's own and is listed under its category.

//go:embed catalogue/collectors.json
var collectorCatalogueJSON []byte

//go:embed catalogue/links.json
var linkCatalogueJSON []byte

// CatalogueMetric is one metric of the catalogue. Name is its Prometheus name; OTel the name its sender gave it, where that is
// different; Type is counter, gauge or histogram; Unit the sender's unit (UCUM: By, s, 1, {cpu}). Known says the catalogue describes
// it (an arriving metric it does not know has its name alone), Arriving that it has series in the range read.
type CatalogueMetric struct {
	Name        string `json:"name"`
	OTel        string `json:"otel,omitempty"`
	Type        string `json:"type,omitempty"`
	Unit        string `json:"unit,omitempty"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
	Known       bool   `json:"known"`
	Arriving    bool   `json:"arriving"`
}

// CatalogueFamily is a group of metrics about one thing (a host's CPU, pods, cluster links), in one category. Source says what sends
// it and Enable what turns it on, in the words of the telemetry settings; Arriving counts its metrics that have series in the range.
type CatalogueFamily struct {
	ID          string            `json:"id"`
	Label       string            `json:"label"`
	Category    string            `json:"category"`
	Description string            `json:"description"`
	Source      string            `json:"source,omitempty"`
	Enable      string            `json:"enable,omitempty"`
	Arriving    int               `json:"arriving"`
	Metrics     []CatalogueMetric `json:"metrics"`
}

type collectorCatalogue struct {
	Collector string            `json:"collector"`
	Metrics   []CatalogueMetric `json:"metrics"`
}

// family is how a family is told: the name prefixes (or whole names) of its metrics, the first family that matches a name taking it.
type family struct {
	CatalogueFamily
	prefixes []string
}

// families, in the order the catalogue lists them: by category, then from the machine up.
var families = []family{
	{CatalogueFamily{ID: "host-cpu", Label: "Host CPU", Description: "Time each node's CPUs spent in each state, and how many there are.", Source: "The host collector (hostmetrics), on every node.", Enable: "Resource usage, in the telemetry settings."}, []string{"system_cpu_"}},
	{CatalogueFamily{ID: "host-memory", Label: "Host memory", Description: "Memory of each node by state (used, free, cached, buffered...).", Source: "The host collector (hostmetrics), on every node.", Enable: "Resource usage, in the telemetry settings."}, []string{"system_memory_"}},
	{CatalogueFamily{ID: "host-filesystem", Label: "Host filesystems", Description: "Space and inodes of each node's filesystems (the container runtimes' and the kubelet's own mounts left out).", Source: "The host collector (hostmetrics), on every node.", Enable: "Resource usage with the hosts' filesystems, in the telemetry settings."}, []string{"system_filesystem_"}},
	{CatalogueFamily{ID: "host-other", Label: "Other host metrics", Description: "Other readings of a machine, from an exporter a workload runs (a node exporter, a process's own runtime metrics)."}, []string{"system_", "node_", "process_"}},
	{CatalogueFamily{ID: "energy", Label: "Energy", Description: "Power and energy drawn by nodes, pods and containers, estimated by Kepler from the hardware's counters.", Source: "Kepler, bundled with the agent or one already in the cluster.", Enable: "Energy, in the telemetry settings (its pod needs privileges)."}, []string{"kepler_"}},
	{CatalogueFamily{ID: "accelerators", Label: "Accelerators (GPU)", Description: "Use, memory, temperature and power of NVIDIA GPUs.", Source: "NVIDIA's DCGM exporter, bundled with the agent or one already in the cluster.", Enable: "Accelerators, in the telemetry settings."}, []string{"DCGM_", "dcgm_"}},
	{CatalogueFamily{ID: "cluster-links", Label: "Cluster links", Description: "The network between paired clusters: the traffic seen on it, loss and delay in each direction, round trip, path MTU and route, and throughput.", Source: "The agent's link hub (traffic) and the link prober (active measurements).", Enable: "Cluster links, in the telemetry settings, and a pair of clusters on the Sites screen; probing and throughput tests for the active measurements."}, []string{"ikhnos_link_"}},
	{CatalogueFamily{ID: "pipeline", Label: "Telemetry pipeline", Description: "The collectors' own health: what they received, sent, refused and queued, and whether scrape targets answer.", Source: "The agent's collectors and FUSION's central gateway, about themselves."}, []string{"otelcol_", "scrape_", "up", "target_info"}},
	{CatalogueFamily{ID: "ikhnos-self", Label: "ikhnos itself", Description: "What the ikhnos server and agents cost to run (CPU, memory, goroutines, traffic).", Source: "The ikhnos server."}, []string{"ikhnos_self_", "ikhnos_agent_self_"}},
	{CatalogueFamily{ID: "k8s-nodes", Label: "Nodes", Description: "Each node as the kubelet sees it: CPU, memory, filesystem and network, and its conditions and allocatable resources.", Source: "The kubelet (kubelet_stats), and the cluster state (k8s_cluster) for conditions and allocatable resources.", Enable: "Resource usage or Node runtime, in the telemetry settings."}, []string{"k8s_node_"}},
	{CatalogueFamily{ID: "k8s-pods", Label: "Pods", Description: "Each pod's CPU, memory, filesystem and network, its use against requests and limits, and its phase.", Source: "The kubelet (kubelet_stats), and the cluster state (k8s_cluster) for phase and status.", Enable: "Resource usage, in the telemetry settings (phase and status: Kubernetes state)."}, []string{"k8s_pod_"}},
	{CatalogueFamily{ID: "k8s-containers", Label: "Containers", Description: "Each container's CPU, memory and filesystem, its CPU throttling, its requests and limits, restarts and readiness.", Source: "The kubelet (kubelet_stats; its cAdvisor endpoint for throttling), and the cluster state (k8s_cluster) for requests, limits, restarts and readiness.", Enable: "Resource usage (use and throttling) and Kubernetes state (the rest), in the telemetry settings."}, []string{"container_", "k8s_container_"}},
	{CatalogueFamily{ID: "k8s-volumes", Label: "Volumes", Description: "Space and inodes of the volumes pods mount, and the claims and volumes the cluster holds.", Source: "The kubelet (kubelet_stats), and the cluster state (k8s_cluster) for claims and persistent volumes.", Enable: "Node runtime (volume use) and Kubernetes state (claims), in the telemetry settings."}, []string{"k8s_volume_", "k8s_persistentvolume_", "k8s_persistentvolumeclaim_"}},
	{CatalogueFamily{ID: "k8s-workloads", Label: "Workloads and objects", Description: "Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs, CronJobs and autoscalers (desired against available), namespaces, quotas and Services.", Source: "The cluster state (k8s_cluster).", Enable: "Kubernetes state, in the telemetry settings."}, []string{"k8s_deployment_", "k8s_statefulset_", "k8s_daemonset_", "k8s_replicaset_", "k8s_replication_controller_", "k8s_job_", "k8s_cronjob_", "k8s_hpa_", "k8s_namespace_", "k8s_resource_quota_", "k8s_service_"}},
	{CatalogueFamily{ID: "k8s-other", Label: "Other Kubernetes metrics", Description: "Other readings of the cluster's objects, from an exporter a workload runs (kube-state-metrics, say)."}, []string{"k8s_", "kube_"}},
	{CatalogueFamily{ID: "ikhnos-reference", Label: "ikhnos reference series", Description: "Series the ikhnos server writes so queries and dashboards can show names and group by application: one per cluster (ikhnos_cluster_info) and one per application member (ikhnos_application_info). Not telemetry.", Source: "The ikhnos server, every minute while FUSION runs."}, []string{"ikhnos_cluster_info", "ikhnos_application_info"}},
	{CatalogueFamily{ID: "application", Label: "Applications' own metrics", Description: "What your applications report about themselves (OTLP, or scraped): their names are theirs, so they are listed as they arrive."}, nil},
}

// extraCatalogue are metrics the collectors make from their configuration rather than declare: the node conditions and the allocatable
// resources the agent chart asks the cluster-state receiver for (node_conditions_to_report defaults to Ready; allocatable_types_to_report
// is cpu and memory), and the CPU throttling counters the agent scrapes from each kubelet's cAdvisor endpoint (described in cAdvisor's
// own HELP words; the scrape keeps their names).
var extraCatalogue = []CatalogueMetric{
	{Name: "k8s_node_condition_ready", OTel: "k8s.node.condition_ready", Type: "gauge", Unit: "1", Description: "Whether the node's Ready condition is true (1), false (0) or unknown (-1).", Source: "k8s_cluster"},
	{Name: "k8s_node_allocatable_cpu", OTel: "k8s.node.allocatable_cpu", Type: "gauge", Unit: "{cpu}", Description: "CPU the node can give to pods (its capacity less what the system reserves).", Source: "k8s_cluster"},
	{Name: "k8s_node_allocatable_memory_bytes", OTel: "k8s.node.allocatable_memory", Type: "gauge", Unit: "By", Description: "Memory the node can give to pods (its capacity less what the system reserves).", Source: "k8s_cluster"},
	{Name: "container_cpu_cfs_periods_total", Type: "counter", Unit: "1", Description: "Number of elapsed enforcement period intervals (CFS periods, usually 100 ms) in which the container ran.", Source: "cadvisor"},
	{Name: "container_cpu_cfs_throttled_periods_total", Type: "counter", Unit: "1", Description: "Number of throttled period intervals: periods in which the container used up its CPU limit and had to wait.", Source: "cadvisor"},
	{Name: "container_cpu_cfs_throttled_seconds_total", Type: "counter", Unit: "s", Description: "Total time duration the container has been throttled.", Source: "cadvisor"},
}

// knownMetrics is every metric the catalogue describes, by name: the collectors', the link meter's and the extra ones.
func knownMetrics() ([]CatalogueMetric, error) {
	var c collectorCatalogue
	if err := json.Unmarshal(collectorCatalogueJSON, &c); err != nil {
		return nil, err
	}
	var links []CatalogueMetric
	if err := json.Unmarshal(linkCatalogueJSON, &links); err != nil {
		return nil, err
	}
	for i := range links {
		links[i].Source = "cluster-links"
	}
	out := slices.Concat(c.Metrics, links, extraCatalogue)
	for i := range out {
		out[i].Known = true
		if out[i].OTel == out[i].Name {
			out[i].OTel = ""
		}
	}
	return out, nil
}

// familyOf is the family a metric name belongs to: the first whose prefixes match it, else the catch-all of its category.
func familyOf(name string) int {
	for i, f := range families {
		for _, p := range f.prefixes {
			if name == p || (strings.HasSuffix(p, "_") && strings.HasPrefix(name, p)) {
				return i
			}
		}
	}
	switch MetricCategory(name) {
	case CategorySystem:
		return slices.IndexFunc(families, func(f family) bool { return f.ID == "host-other" })
	case CategoryKubernetes:
		return slices.IndexFunc(families, func(f family) bool { return f.ID == "k8s-other" })
	}
	return len(families) - 1
}

// Catalogue is the families with every metric the catalogue knows, and every name that arrives (arriving: the metric names with series
// in the range read, which the caller's Scope narrowed). A family is listed when it has a metric to show or something turns it on.
func Catalogue(arriving []string) ([]CatalogueFamily, error) {
	known, err := knownMetrics()
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, n := range arriving {
		in[n] = true
	}
	out := make([]CatalogueFamily, len(families))
	for i, f := range families {
		out[i] = f.CatalogueFamily
		out[i].Metrics = []CatalogueMetric{}
	}
	seen := map[string]bool{}
	add := func(m CatalogueMetric) {
		if seen[m.Name] {
			return
		}
		seen[m.Name] = true
		m.Arriving = in[m.Name]
		i := familyOf(m.Name)
		out[i].Metrics = append(out[i].Metrics, m)
		if m.Arriving {
			out[i].Arriving++
		}
	}
	for _, m := range known {
		add(m)
	}
	for _, n := range arriving {
		add(CatalogueMetric{Name: n})
	}
	var listed []CatalogueFamily
	for i := range out {
		f := &out[i]
		f.Category = MetricCategory(families[i].sample())
		slices.SortFunc(f.Metrics, func(a, b CatalogueMetric) int { return strings.Compare(a.Name, b.Name) })
		if len(f.Metrics) > 0 || f.Enable != "" {
			listed = append(listed, *f)
		}
	}
	slices.SortStableFunc(listed, func(a, b CatalogueFamily) int {
		return slices.Index(Categories, a.Category) - slices.Index(Categories, b.Category)
	})
	return listed, nil
}

// sample is a name of the family, for its category: the category rule reads names, and a family is in one category.
func (f family) sample() string {
	if len(f.prefixes) == 0 {
		return "an_application_metric"
	}
	return f.prefixes[0] + "x"
}

// MetricCatalogue reads the names that arrive in the range (inside the Scope), at most limit of them, and puts them in the catalogue.
func (c *Client) MetricCatalogue(ctx context.Context, s Scope, tr TimeRange, limit int) ([]CatalogueFamily, bool, error) {
	names, truncated, err := c.MetricNames(ctx, s, MetricFilter{}, tr, limit)
	if err != nil {
		return nil, false, err
	}
	fams, err := Catalogue(names)
	return fams, truncated, err
}
