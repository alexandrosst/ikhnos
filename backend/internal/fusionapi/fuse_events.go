package fusionapi

// The Kubernetes events of a fused read (include=k8s_events), and the kernel lines of its nodes (with system_logs).
//
// The agent stores each Event the cluster records as a log line (telemetry.kubernetesEvents, ikhnos.source k8s-events), with
// the pod, node or workload it is about on its resource. Read here for the places the trace ran on, apart from the
// applications' own lines, they say what Kubernetes did around the trace: a pod evicted, a container backed off, a node not
// ready, the kubelet's "System OOM encountered" on the node. The kernel's own lines (the OOM killer's "Killed process ...")
// are in the node's journal (telemetry.systemLogs with journaling), and the system lines of a fused read carry them.

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// SourceK8sEvents is the key of Fused.Sources (and Joins) for the Kubernetes events.
const SourceK8sEvents = "k8sEvents"

// JoinEventsWindow: what Kubernetes recorded about the trace's pods, their workloads and nodes, from changes_before before
// the trace to pad after it (include=k8s_events).
const JoinEventsWindow = "events_window"

// K8sEvent is one event Kubernetes recorded about a place the trace ran on.
type K8sEvent struct {
	// Time is when it was last seen (a repeating event is recorded again, with its count, each time it recurs).
	Time    time.Time `json:"time"`
	Type    string    `json:"type,omitempty"` // Normal or Warning
	Reason  string    `json:"reason,omitempty"`
	Message string    `json:"message,omitempty"`
	// Kind, Name and Namespace are what it is about: a Pod, a Node, a Deployment, a ReplicaSet ...
	Kind      string `json:"kind,omitempty"`
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	// Count is how many times it happened, as Kubernetes counts it; Reporter the component that recorded it (kubelet,
	// default-scheduler, ...).
	Count    int    `json:"count,omitempty"`
	Reporter string `json:"reporter,omitempty"`
	// Resources are the keys of the trace's resources it is about (their pod, node or workload), or, for an event about an
	// object of the system namespaces on a node they ran on (OnNode), the resources on that node.
	Resources []string `json:"resources"`
	// OnNode is set on an event about an object of the system or infrastructure namespaces (a CoreDNS pod killed, a CNI
	// agent backing off) that is on a node the trace's resources ran on: what was happening beside them, not to them.
	OnNode string `json:"onNode,omitempty"`
}

// K8sEvents are the events of a fused read, oldest first. When there were more than max_k8s_events, those kept are the
// ones inside the trace's own time first, then warnings before normal events, then the newest (Truncated, with how many
// were left out in Dropped).
type K8sEvents struct {
	Entries   []K8sEvent `json:"entries"`
	Truncated bool       `json:"truncated,omitempty"`
	Dropped   int        `json:"dropped,omitempty"`
	// Scope is what was looked at, so that no events can be told from events not read.
	Scope EventScope `json:"scope"`
}

// EventScope is what the events were read for: the time, and the places (the namespaces of the trace's pods and
// workloads, its nodes, its clusters). ReadFrom is set when the store had more records than the read could take: the
// events before it were not read.
type EventScope struct {
	From       time.Time  `json:"from"`
	To         time.Time  `json:"to"`
	Namespaces []string   `json:"namespaces"`
	Nodes      []string   `json:"nodes"`
	Clusters   []string   `json:"clusters"`
	ReadFrom   *time.Time `json:"readFrom,omitempty"`
}

// eventScope is the places the events of the resources are read for: their own namespaces, and, on their nodes, the system
// namespaces (systemNS, those the caller may see).
func eventScope(resources []*Resource, w TimeRange, systemNS []string) EventScope {
	sc := EventScope{From: w.From, To: w.To, Namespaces: []string{}, Nodes: []string{}, Clusters: []string{}}
	for _, r := range resources {
		if r.Namespace != "" {
			sc.Namespaces = append(sc.Namespaces, r.Namespace)
		}
		if r.Node != "" {
			sc.Nodes = append(sc.Nodes, r.Node)
			sc.Namespaces = append(sc.Namespaces, systemNS...)
		}
		if r.Cluster != "" {
			sc.Clusters = append(sc.Clusters, r.Cluster)
		}
	}
	for _, l := range []*[]string{&sc.Namespaces, &sc.Nodes, &sc.Clusters} {
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
	return sc
}

// keepEvents keeps at most max of the events (newest first, as read): those inside the trace's own time [from, to] first,
// then warnings, then the newest. They are returned oldest first, with how many were left out.
func keepEvents(es []K8sEvent, max int, from, to time.Time) ([]K8sEvent, int) {
	dropped := 0
	if len(es) > max {
		in := func(e K8sEvent) int {
			if !e.Time.Before(from) && !e.Time.After(to) {
				return 1
			}
			return 0
		}
		warn := func(e K8sEvent) int {
			if e.Type == "Warning" {
				return 1
			}
			return 0
		}
		es = slices.Clone(es)
		slices.SortStableFunc(es, func(a, b K8sEvent) int {
			return cmp.Or(cmp.Compare(in(b), in(a)), cmp.Compare(warn(b), warn(a)), b.Time.Compare(a.Time))
		})
		dropped = len(es) - max
		es = es[:max]
	}
	slices.SortStableFunc(es, func(a, b K8sEvent) int { return a.Time.Compare(b.Time) })
	return es, dropped
}

// eventsPool is how many times max_k8s_events a read of the events asks for: events repeat (Kubernetes records one again,
// with its count, each time it recurs, and only the newest record of each is kept), and the cap is spent on the events
// that matter most among all of them.
const eventsPool = 5

// eventPlaces are what the events are read for: the looked-up resources' pods, nodes and workloads (and a Deployment's
// ReplicaSet), each name under the label the agent puts it on an event's resource.
func eventPlaces(resources []*Resource) (conds []string, err error) {
	var pods, nodes []string
	byLabel := map[string][]string{}
	for _, r := range resources {
		if r.Pod != "" {
			pods = append(pods, r.Pod)
		}
		if r.Node != "" {
			nodes = append(nodes, r.Node)
		}
		for _, a := range append(slices.Clone(workloadAttrs), "k8s.replicaset.name") {
			if v := strAttr(r.Attributes, a); v != "" {
				byLabel[strings.ReplaceAll(a, ".", "_")] = append(byLabel[strings.ReplaceAll(a, ".", "_")], v)
			}
		}
	}
	add := func(label, what string, vals []string) {
		if err != nil {
			return
		}
		var c string
		if c, err = labelAnyOf(label, what, vals); c != "" {
			conds = append(conds, c)
		}
	}
	add(lblPod, "pod", pods)
	add(lblNode, "node", nodes)
	for _, a := range append(slices.Clone(workloadAttrs), "k8s.replicaset.name") {
		l := strings.ReplaceAll(a, ".", "_")
		add(l, "workload", byLabel[l])
	}
	return conds, err
}

// k8sEvents reads the events about the looked-up resources' places (include=k8s_events).
func (r *fuseRun) k8sEvents() {
	if !r.allowed(r.opts.K8sEvents, SourceK8sEvents, SignalLogs) {
		return
	}
	if r.s.AppLimited {
		// A node's events, and a workload's, are about everything on it, not about an application's services.
		r.setSource(SourceK8sEvents, SourceNotAllowed)
		r.note("k8s_events: a token limited to ikhnos applications sees only its applications' own telemetry, and Kubernetes events are about pods, nodes and workloads, so they are not read")
		return
	}
	r.setSource(SourceK8sEvents, SourceOK)
	// From changes_before before the trace (an OOM kill or an eviction comes before the failures it causes) to pad after it.
	w := r.window
	if before := r.f.Start.Add(-r.opts.ChangesBefore); before.Before(w.From) {
		w.From = before
	}
	var systemNS []string
	for _, ns := range uniqueInOrder(append(slices.Clone(r.opts.SystemNamespaces), infraNamespaces...)) {
		if r.s.NamespaceVisible(ns) {
			systemNS = append(systemNS, ns)
		}
	}
	ev := &K8sEvents{Entries: []K8sEvent{}, Scope: eventScope(r.looked, TimeRange{From: w.From, To: r.c.readEnd(w)}, systemNS)}
	r.apply(func() { r.f.K8sEvents = ev })
	conds, err := eventPlaces(r.looked)
	if err != nil {
		r.warn(SourceK8sEvents, err)
		return
	}
	if len(conds) == 0 {
		r.note("k8s_events: no resource of the trace (of those looked up) names its pod, node or workload, so there are no events to read")
		return
	}
	f := LogFilter{source: "k8s-events", anyOf: conds, Contains: r.opts.LogContains, Backward: true}
	if cl := clustersOf(r.looked); len(cl) == 1 {
		f.Cluster = cl[0]
	}
	r.start(func() {
		release, err := acquire(r.ctx, r.sem)
		if err != nil {
			r.warn(SourceK8sEvents, err)
			return
		}
		lines, more, err := r.c.Logs(r.ctx, r.s, f, w, min(eventsPool*r.opts.MaxK8sEvents, lokiMaxEntries))
		release()
		if err != nil {
			r.warn(SourceK8sEvents, err)
			return
		}
		entries, dropped := keepEvents(eventsOf(lines, r.looked, systemNS), r.opts.MaxK8sEvents, r.f.Start, r.f.End)
		var readFrom *time.Time
		if more && len(lines) > 0 {
			t := lines[len(lines)-1].Time // (newest first: the oldest record read)
			readFrom = &t
		}
		r.apply(func() {
			ev.Entries, ev.Dropped, ev.Truncated, ev.Scope.ReadFrom = entries, dropped, dropped > 0, readFrom
		})
	})
}

// clustersOf is the clusters the resources name, once each; empty when one of them names none.
func clustersOf(resources []*Resource) []string {
	var out []string
	for _, r := range resources {
		if r.Cluster == "" {
			return nil
		}
		out = append(out, r.Cluster)
	}
	return uniqueInOrder(out)
}

// eventsOf reads events from their lines (newest first), keeping the newest record of each event and only those about one of
// the resources' places, by the place's whole identity: a pod of the same name in another namespace or cluster is not one.
// An event about an object of the system namespaces (systemNS) whose record says it is on a node of the resources is kept
// too (OnNode), tied to the resources on that node: the node read finds it, the system lines no longer carry it, and a
// CoreDNS pod killed or a CNI agent backing off beside the trace's pods is part of what happened to them.
func eventsOf(lines []LogEntry, resources []*Resource, systemNS []string) []K8sEvent {
	var out []K8sEvent
	seen := map[string]bool{}
	for _, l := range lines {
		var rec struct {
			Object struct {
				Metadata struct {
					Name, Namespace, UID string
				} `json:"metadata"`
				Type, Reason, Message string
				Count                 int
				Source                struct{ Component string }             `json:"source"`
				ReportingComponent    string                                 `json:"reportingComponent"`
				InvolvedObject        struct{ Kind, Name, Namespace string } `json:"involvedObject"`
			} `json:"object"`
		}
		if json.Unmarshal([]byte(l.Line), &rec) != nil || rec.Object.InvolvedObject.Kind == "" {
			continue
		}
		o := rec.Object
		cluster := l.Cluster
		id := cluster + "\x00" + o.Metadata.Namespace + "\x00" + o.Metadata.Name
		if o.Metadata.UID != "" {
			id = o.Metadata.UID
		}
		if seen[id] {
			continue // an older record of an event already kept
		}
		e := K8sEvent{Time: l.Time, Type: o.Type, Reason: o.Reason, Message: o.Message, Kind: o.InvolvedObject.Kind,
			Name: o.InvolvedObject.Name, Namespace: o.InvolvedObject.Namespace, Cluster: cluster, Count: o.Count,
			Reporter: firstNonEmpty(o.Source.Component, o.ReportingComponent), Resources: []string{}}
		for _, r := range resources {
			if eventAbout(e, r) {
				e.Resources = append(e.Resources, r.Key)
			}
		}
		if node := firstNonEmpty(l.Labels[lblNode], l.Metadata[lblNode]); len(e.Resources) == 0 && node != "" && e.Kind != "Node" &&
			slices.Contains(systemNS, e.Namespace) {
			for _, r := range resources {
				if r.Node == node && (cluster == "" || r.Cluster == "" || r.Cluster == cluster) {
					e.Resources = append(e.Resources, r.Key)
				}
			}
			if len(e.Resources) > 0 {
				e.OnNode = node
			}
		}
		if len(e.Resources) == 0 {
			continue
		}
		seen[id] = true
		out = append(out, e)
	}
	return out
}

// eventAbout says whether an event is about a resource's pod, node or workload.
func eventAbout(e K8sEvent, r *Resource) bool {
	if e.Cluster != "" && r.Cluster != "" && e.Cluster != r.Cluster {
		return false
	}
	inNS := e.Namespace == r.Namespace || r.Namespace == ""
	switch e.Kind {
	case "Pod":
		return r.Pod != "" && e.Name == r.Pod && inNS
	case "Node":
		return r.Node != "" && e.Name == r.Node
	case "ReplicaSet":
		return inNS && e.Name == strAttr(r.Attributes, "k8s.replicaset.name")
	}
	if a := workloadAttrOfKind[e.Kind]; a != "" {
		return inNS && e.Name == strAttr(r.Attributes, a)
	}
	return false
}

// workloadAttrOfKind is the resource attribute that names a workload of each kind.
var workloadAttrOfKind = map[string]string{"Deployment": "k8s.deployment.name", "StatefulSet": "k8s.statefulset.name",
	"DaemonSet": "k8s.daemonset.name", "Job": "k8s.job.name", "CronJob": "k8s.cronjob.name"}

// kernelLines reads the kernel's lines in the journal of the nodes (the OOM killer's "Killed process ...", a driver's
// errors), newest limit of them in all, oldest first. They are there when the agent reads the nodes' journals
// (telemetry.systemLogs with journaling); each line is the journal entry's MESSAGE.
func (c *Client) kernelLines(ctx context.Context, s Scope, nodes []sysLoc, opts FuseOptions, w TimeRange) ([]LogEntry, bool, error) {
	f, err := journalFilter(nodes, opts)
	if err != nil || f == nil {
		return nil, false, err
	}
	// Only the kernel's entries carry this transport.
	f.lineHas = `"_TRANSPORT":"kernel"`
	lines, truncated, err := c.Logs(ctx, s, *f, w, opts.MaxSystemLogs)
	if err != nil {
		return nil, false, err
	}
	journalMessages(lines)
	reverseLogs(lines)
	return lines, truncated, nil
}

// nodeServiceUnits are the systemd units of the nodes' Kubernetes services, as the common distributions name them: the
// kubelet and the container runtime, or the single service that runs both (k3s, rke2, MicroK8s).
const nodeServiceUnits = `"_SYSTEMD_UNIT":"(kubelet|containerd|crio|docker|cri-docker|k3s|k3s-agent|rke2-server|rke2-agent|` +
	`snap\.microk8s\.daemon-kubelite|snap\.microk8s\.daemon-containerd)\.service"`

// nodeServiceLines reads the lines of the nodes' Kubernetes services in their journals (the kubelet, the container runtime:
// a pod that cannot start, an image that cannot be pulled, a sandbox the runtime failed to make, the kubelet's evictions),
// from a pool of systemPool times max_system_logs that the cap is shared out of, by node and unit (fairShare). Each line is
// the entry's MESSAGE, its service the unit's name and its severity the entry's priority.
func (c *Client) nodeServiceLines(ctx context.Context, s Scope, nodes []sysLoc, opts FuseOptions, w TimeRange) ([]LogEntry, []LogSource, bool, error) {
	f, err := journalFilter(nodes, opts)
	if err != nil || f == nil {
		return nil, nil, false, err
	}
	f.lineMatches = nodeServiceUnits
	lines, full, err := c.Logs(ctx, s, *f, w, min(systemPool*opts.MaxSystemLogs, lokiMaxEntries))
	if err != nil {
		return nil, nil, false, err
	}
	journalMessages(lines)
	entries, sources := fairShare(lines, opts.MaxSystemLogs, c.readEnd(w), func(LogSource) bool { return full }, true)
	cut := false
	for _, src := range sources {
		cut = cut || src.More || src.Dropped > 0
	}
	return entries, sources, cut, nil
}

// journalFilter reads the journal entries of the nodes; nil when there are none to read.
func journalFilter(nodes []sysLoc, opts FuseOptions) (*LogFilter, error) {
	var names, clusters []string
	for _, l := range nodes {
		names = append(names, l.node)
		clusters = append(clusters, l.cluster)
	}
	cond, err := labelAnyOf(lblNode, "node", names)
	if err != nil || cond == "" {
		return nil, err
	}
	// The journal entry is stored as its JSON (the journald receiver's body is the entry's fields).
	f := LogFilter{source: "journald", anyOf: []string{cond}, Contains: opts.LogContains, Backward: true}
	if cl := uniqueInOrder(clusters); len(cl) == 1 && cl[0] != "" {
		f.Cluster = cl[0]
	}
	return &f, nil
}

// journalMessages makes each journal entry's line its MESSAGE; a unit's entry also gets the unit as its service, and its
// priority as its severity (0 to 2 critical, 3 error, 4 warning, 5 notice, 6 info, 7 debug).
func journalMessages(lines []LogEntry) {
	for i := range lines {
		var entry map[string]any
		if json.Unmarshal([]byte(lines[i].Line), &entry) != nil {
			continue
		}
		if m, ok := entry["MESSAGE"].(string); ok {
			lines[i].Line = m
		}
		if u, ok := entry["_SYSTEMD_UNIT"].(string); ok && u != "" {
			lines[i].Service = strings.TrimSuffix(u, ".service")
		}
		if !knownSeverity(lines[i].Severity) {
			p, _ := entry["PRIORITY"].(string)
			if sev, ok := journalPriority[p]; ok {
				lines[i].Severity = sev
			}
		}
	}
}

var journalPriority = map[string]string{"0": "fatal", "1": "fatal", "2": "critical", "3": "error", "4": "warning", "5": "notice",
	"6": "info", "7": "debug"}

// kernelNote is the warning a system_logs read gives a token whose namespaces leave the nodes' journals out.
const kernelNote = "system_logs: the nodes' kernel lines belong to no namespace, so a token limited to namespaces does not read them"
