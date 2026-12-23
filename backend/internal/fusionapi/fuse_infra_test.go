package fusionapi

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/prometheus/promql/parser"
	"time"
)

// infraView is the boutique with a gateway checkoutservice goes through to emailservice, a node agent on the node
// checkoutservice ran on and one on another node.
func infraView() *TopologyView {
	v := depsView()
	v.Nodes = []TopoNode{{ID: "n-1", Name: "alex-nuc", Cluster: "cl-1"}, {ID: "n-2", Name: "other", Cluster: "cl-1"}}
	v.Services = append(v.Services,
		TopoService{ID: "gw", Name: "mail-gateway", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		TopoService{ID: "proxy", Name: "kube-proxy", Namespace: "kube-system", Cluster: "cl-1", Kind: "DaemonSet", NodeIDs: []string{"n-1", "n-2"}},
		TopoService{ID: "csi", Name: "csi-node", Namespace: "kube-system", Cluster: "cl-1", Kind: "DaemonSet", NodeIDs: []string{"n-2"}},
		TopoService{ID: "cni", Name: "calico-node", Namespace: "calico-system", Cluster: "cl-1", Kind: "DaemonSet", NodeIDs: []string{"n-1"}},
		TopoService{ID: "csi2", Name: "csi-plugin", Namespace: "kube-system", Cluster: "cl-1", Kind: "DaemonSet", NodeIDs: []string{"n-1"}},
	)
	v.Links = append(v.Links,
		TopoLink{From: "checkout", To: "gw", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 8025},
		TopoLink{From: "gw", To: "email", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 5000},
	)
	return v
}

// A call that failed or got no span back has what sits between its two ends joined, first of all: a service its caller
// was seen calling that was seen calling its callee. And the infrastructure the trace's pods depend on without calling it
// is joined too: the DNS they asked, and the node agents on their nodes (their pods there, not elsewhere).
func TestWhatSitsInAFailedCallAndTheNodesAgentsAreJoined(t *testing.T) {
	f := newFake(t)
	trace := boutiqueTrace()
	rs := trace["trace"].(map[string]any)["resourceSpans"].([]any)[0].(map[string]any)["resource"].(map[string]any)
	rs["attributes"] = append(rs["attributes"].([]any), kv("k8s.node.name", "alex-nuc"))
	var mu sync.Mutex
	var searched []string
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/api/search") {
			mu.Lock()
			searched = append(searched, r.Form.Get("q"))
			mu.Unlock()
			writeJSON(w, map[string]any{"traces": []any{}})
			return
		}
		writeJSON(w, trace)
	}
	pod := func(ds, name, node string) map[string]string {
		return map[string]string{"__name__": "k8s_pod_phase", "ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "kube-system",
			"k8s_daemonset_name": ds, "k8s_pod_name": name, "k8s_node_name": node}
	}
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/series") {
			cni := pod("calico-node", "calico-node-a", "alex-nuc")
			cni["k8s_namespace_name"] = "calico-system"
			writeJSON(w, map[string]any{"status": "success", "data": []any{pod("kube-proxy", "kube-proxy-a", "alex-nuc"),
				pod("kube-proxy", "kube-proxy-b", "other"), pod("csi-node", "csi-node-b", "other"), cni}})
			return
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	opts, err := ParseFuseOptions(map[string][]string{ParamInclude: {"dependencies,context_logs"}})
	if err != nil {
		t.Fatal(err)
	}
	opts.Extras = &fakeExtras{view: infraView()}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]TraceDependency{}
	var order []string
	for _, d := range got.Dependencies.Entries {
		byName[d.Service] = d
		order = append(order, d.Service+":"+d.Case)
	}
	if len(order) == 0 || order[0] != "mail-gateway:"+DepIntermediary {
		t.Fatalf("dependencies %v, warnings %v", order, got.Warnings)
	}
	keyOf := func(svc string) string {
		for _, r := range got.Resources {
			if r.Service == svc && r.Dependency == nil {
				return r.Key
			}
		}
		return ""
	}
	gw := byName["mail-gateway"]
	if !slices.Contains(gw.Between, TraceDependencyHop{Caller: keyOf("checkoutservice"), Callee: keyOf("emailservice")}) || gw.Strength != "medium" {
		t.Errorf("the gateway: %+v", gw)
	}
	for _, name := range []string{"coredns", "kube-proxy", "calico-node"} {
		if d, ok := byName[name]; !ok || d.Case != DepInfrastructure {
			t.Errorf("%s: %+v (all %v)", name, d, order)
		}
	}
	// A node agent on the trace's node whose pods there are not known is listed, and not joined (not as every pod of it).
	if d, ok := byName["csi-plugin"]; !ok || d.Resources == nil || len(d.Resources) != 0 ||
		!slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "kube-system/csi-plugin") }) {
		t.Errorf("csi-plugin: %+v, warnings %v", d, got.Warnings)
	}
	if _, ok := byName["csi-node"]; ok {
		t.Errorf("a node agent of another node: %v", order)
	}
	if slices.ContainsFunc(searched, func(q string) bool { return strings.Contains(q, "kube-proxy") || strings.Contains(q, "coredns") }) {
		t.Errorf("infrastructure was asked whether it sends traces: %v", searched)
	}
	// kube-proxy's pod on alex-nuc is a resource, and its pod on the other node is not.
	var proxyPods []string
	for _, r := range got.Resources {
		if r.Dependency != nil && r.Service == "kube-proxy" {
			proxyPods = append(proxyPods, r.Pod+"@"+r.Node)
			if r.Dependency.Case != DepInfrastructure || r.Looked == nil || !*r.Looked {
				t.Errorf("kube-proxy's resource: %+v", r)
			}
		}
	}
	if !slices.Equal(proxyPods, []string{"kube-proxy-a@alex-nuc"}) {
		t.Errorf("kube-proxy's pods: %v", proxyPods)
	}
	if v := byName["kube-proxy"].Via; len(v) != 1 || v[0].Direction != "sameNode" || v[0].Resource != keyOf("checkoutservice") {
		t.Errorf("kube-proxy's tie: %+v", v)
	}
}

// The journal lines of the nodes' Kubernetes services come with their unit as service and their priority as severity, and
// the cap is shared between them.
func TestTheNodesKubernetesServicesLinesAreRead(t *testing.T) {
	f := newFake(t)
	st := &lokiStore{}
	entry := func(unit, prio, msg string, sec int) storedLine {
		return storedLine{stream: map[string]string{"service_name": "journald", "ikhnos_cluster_id": "cl-1"},
			meta: map[string]string{"k8s_node_name": "n1", "ikhnos_source": "journald"}, at: at(sec),
			text: `{"MESSAGE":"` + msg + `","PRIORITY":"` + prio + `","_SYSTEMD_UNIT":"` + unit + `"}`}
	}
	for i := 0; i < 30; i++ {
		st.lines = append(st.lines, entry("containerd.service", "6", "pulling image "+word(i), 200-i))
	}
	st.lines = append(st.lines, entry("kubelet.service", "3", "Failed to start sandbox for pod checkout-1", 150))
	f.loki = st.handler(t)
	opts := FuseOptions{SystemLogs: true, MaxSystemLogs: 4}
	if err := opts.defaults(); err != nil {
		t.Fatal(err)
	}
	lines, sources, cut, err := f.client().nodeServiceLines(context.Background(), AllSignals(), []sysLoc{{"cl-1", "n1"}}, opts, rangeAll)
	if err != nil {
		t.Fatal(err)
	}
	var kubelet *LogEntry
	for i, l := range lines {
		if l.Service == "kubelet" {
			kubelet = &lines[i]
		}
	}
	if len(lines) != 4 || kubelet == nil || kubelet.Severity != "error" || kubelet.Line != "Failed to start sandbox for pod checkout-1" || !cut || len(sources) != 2 {
		t.Fatalf("lines %+v, sources %+v, cut %v", lines, sources, cut)
	}
	// The units are picked in the store, by a regular expression over the entry (Loki's is Go's): (the fake store does not
	// run line filters, so the expression is checked here.)
	if q := st.asked(); len(q) != 1 || !strings.Contains(q[0], ` |~ `) {
		t.Fatalf("query %v", q)
	}
	re := regexp.MustCompile(nodeServiceUnits)
	for unit, want := range map[string]bool{"kubelet.service": true, "k3s-agent.service": true, "snap.microk8s.daemon-kubelite.service": true,
		"containerd.service": true, "sshd.service": false, "kubelet-config.service": false, "snapXmicrok8s.daemon-kubelite.service": false} {
		if got := re.MatchString(`{"_SYSTEMD_UNIT":"` + unit + `","MESSAGE":"x"}`); got != want {
			t.Errorf("%s: %v", unit, got)
		}
	}
}

// The trace's own lines share max_logs between the pods that wrote them: one that logs a line per item of a loop does not
// hide the error another wrote, and each pod says what it lost.
func TestTheTracesOwnLinesShareTheirCapBetweenThePods(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tempoTrace()) }
	st := &lokiStore{}
	for i := 0; i < 40; i++ {
		st.lines = append(st.lines, storedLine{stream: map[string]string{"service_name": "cart", "k8s_namespace_name": "shop", "k8s_pod_name": "cart-1"},
			meta: map[string]string{"trace_id": traceHex}, at: at(300 - i), text: "item " + word(i)})
	}
	st.lines = append(st.lines, storedLine{stream: map[string]string{"service_name": "billing", "k8s_namespace_name": "pay", "k8s_pod_name": "billing-7"},
		meta: map[string]string{"trace_id": traceHex}, at: at(100), text: "card declined"})
	f.loki = st.handler(t)
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Logs: true, MaxLogs: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got.Logs.Total != 5 || !got.Logs.Truncated || len(got.Logs.Sources) != 2 {
		t.Fatalf("logs %+v", got.Logs)
	}
	var all []LogEntry
	all = append(all, got.Logs.Unmatched...)
	for _, sp := range got.Spans {
		all = append(all, sp.Logs...)
	}
	if !slices.ContainsFunc(all, func(l LogEntry) bool { return l.Line == "card declined" }) {
		t.Fatalf("billing's line was crowded out: %+v", all)
	}
	for _, s := range got.Logs.Sources {
		if s.Pod == "cart-1" && (s.Read != 20 || s.Shown != 4 || s.Dropped != 16 || !s.More || s.SilentSince != nil) {
			t.Fatalf("cart's source: %+v", s)
		}
	}
}

// A trace read a minute after it ran has a window that ends after now: its series, which go on to now, have not stopped,
// and a source quiet since the trace is not taken to have stopped for the part of the window still to come.
func TestAWindowThatEndsAfterNowIsReadUpToNow(t *testing.T) {
	now := at(600)
	c := &Client{Now: func() time.Time { return now }}
	w := TimeRange{From: at(300), To: at(720)} // pad past the trace, two minutes past now
	ms := MeasureSeries{Points: []Point{{float64(at(585).Unix()), 1}, {float64(at(600).Unix()), 1}, {float64(at(660).Unix()), 1}}}
	ms.endedEarly(TimeRange{From: w.From, To: c.readEnd(w)}, 15*time.Second)
	if ms.EndedAt != nil {
		t.Fatalf("a series that goes on to now ended at %v", *ms.EndedAt)
	}
	if end := c.readEnd(w); !end.Equal(now) {
		t.Fatalf("read end %v", end)
	}
	var steady []LogEntry
	for i := 0; i < 20; i++ {
		steady = append(steady, line("p", "", "x", 500+5*i))
	}
	if s := silentSince(steady, c.readEnd(w)); s != nil {
		t.Fatalf("stopped: %v", s)
	}
}

// An event about a system pod on a node the trace ran on is kept, tied to the resources on that node; one about another
// application's pod there, or about a system pod on another node, is not.
func TestAnEventAboutASystemPodBesideTheTraceIsKept(t *testing.T) {
	rec := func(ns, pod, node, reason string) LogEntry {
		return LogEntry{Time: at(100), Cluster: "cl-1", Labels: map[string]string{lblNode: node},
			Line: `{"object":{"metadata":{"name":"` + pod + `.1","namespace":"` + ns + `","uid":"` + pod + `"},"type":"Normal","reason":"` + reason +
				`","involvedObject":{"kind":"Pod","name":"` + pod + `","namespace":"` + ns + `"}}}`}
	}
	res := []*Resource{{Key: "r1", Service: "checkout", Namespace: "boutique", Pod: "checkout-1", Node: "n1", Cluster: "cl-1"}}
	evs := eventsOf([]LogEntry{rec("kube-system", "coredns-x", "n1", "Killing"), rec("other-app", "noisy-1", "n1", "Evicted"),
		rec("kube-system", "coredns-y", "n2", "Killing")}, res, []string{"kube-system"})
	if len(evs) != 1 || evs[0].Name != "coredns-x" || evs[0].OnNode != "n1" || !slices.Equal(evs[0].Resources, []string{"r1"}) {
		t.Fatalf("%+v", evs)
	}
	if evs := eventsOf([]LogEntry{rec("kube-system", "coredns-x", "n1", "Killing")}, res, nil); len(evs) != 0 {
		t.Fatalf("a caller who may not see the system namespaces: %+v", evs)
	}
}

// What a dependency forwards to is joined too: a proxy the trace's service was seen calling on a port, and the datastore
// the proxy was seen calling on that same port, right after it. What the proxy calls on another port is not.
func TestWhatAProxyForwardsToIsJoined(t *testing.T) {
	f := newFake(t)
	var searched []string
	var mu sync.Mutex
	f.tempo = depsTempo(&searched, &mu)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/series") {
			writeJSON(w, map[string]any{"status": "success", "data": []any{map[string]string{"__name__": "k8s_pod_phase",
				"ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "boutique", "k8s_statefulset_name": "redis-ha",
				"k8s_pod_name": "redis-ha-0", "k8s_node_name": "alex-nuc"}}})
			return
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	v := boutiqueView()
	v.Services = append(v.Services,
		TopoService{ID: "gw", Name: "redis-proxy", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		TopoService{ID: "rh", Name: "redis-ha", Namespace: "boutique", Cluster: "cl-1", Kind: "StatefulSet"},
		TopoService{ID: "metrics", Name: "stats", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		TopoService{ID: "adb", Name: "a-db", Namespace: "boutique", Cluster: "cl-1", Kind: "StatefulSet"},
	)
	v.Links = append(v.Links,
		TopoLink{From: "checkout", To: "gw", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 6379},
		TopoLink{From: "gw", To: "rh", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 6379},
		TopoLink{From: "gw", To: "metrics", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 9000},
		TopoLink{From: "catalog", To: "adb", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 5432},
	)
	opts, err := ParseFuseOptions(map[string][]string{ParamInclude: {"dependencies,context_logs,k8s_events"}})
	if err != nil {
		t.Fatal(err)
	}
	opts.Extras = &fakeExtras{view: v}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	byName := map[string]TraceDependency{}
	for _, d := range got.Dependencies.Entries {
		order = append(order, d.Service+":"+d.Case)
		byName[d.Service] = d
	}
	i := slices.Index(order, "redis-proxy:"+DepUntraced)
	if i < 0 || i+1 >= len(order) || order[i+1] != "redis-ha:"+DepBackend {
		t.Fatalf("dependencies %v", order)
	}
	if _, ok := byName["stats"]; ok {
		t.Errorf("what the proxy calls on another port: %v", order)
	}
	rh := byName["redis-ha"]
	if rh.Through != "boutique/redis-proxy" || rh.Strength != "weak" || len(rh.Via) != 1 || rh.Via[0].Direction != "callsThrough" || rh.Via[0].Port != 6379 {
		t.Errorf("redis-ha: %+v", rh)
	}
	// Its pod is a resource every join reaches.
	if !slices.ContainsFunc(got.Resources, func(r *Resource) bool {
		return r.Pod == "redis-ha-0" && r.Dependency != nil && r.Dependency.Case == DepBackend
	}) {
		t.Errorf("redis-ha's pod is not a resource: %+v", got.Resources)
	}
	// The dependencies of the service whose spans are in error (checkoutservice) come before the others of their case.
	// (a-db, of the healthy productcatalogservice, sorts first by name)
	if j := slices.Index(order, "a-db:"+DepUntraced); j < 0 || j < i {
		t.Errorf("a healthy service's dependency before the failing one's: %v", order)
	}
}

// A measure that comes back empty is "none" when what it is made of is sent from the places' clusters (no container here
// stopped since it started), and "not reported" when it is not (an older agent): an agent reading the answer can tell
// "nothing happened" from "nothing is known".
func TestAnEmptyMeasureSaysWhetherItIsNoneOrNotReported(t *testing.T) {
	for _, sent := range []bool{true, false} {
		f := newFake(t)
		f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tempoTrace()) }
		var bases []string
		var mu sync.Mutex
		f.prom = func(w http.ResponseWriter, r *http.Request) {
			q := r.Form.Get("query")
			res := []any{}
			if strings.HasPrefix(q, "count(last_over_time(") {
				mu.Lock()
				bases = append(bases, q)
				mu.Unlock()
				if _, err := parser.ParseExpr(q); err != nil {
					t.Errorf("%s: %v", q, err)
				}
				if sent && (strings.Contains(q, "last_terminated_reason") || strings.Contains(q, "(k8s_container_restarts{")) {
					res = append(res, map[string]any{"metric": map[string]string{}, "values": []any{[]any{float64(at(100).Unix()), "3"}}})
				}
			}
			writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": res}})
		}
		got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Measures: []string{MeasurePod, MeasureCluster}})
		if err != nil {
			t.Fatal(err)
		}
		why := map[string]string{}
		for _, m := range got.Measures.Missing {
			why[m.ID] = m.Reason
		}
		want := MissingNotReported
		if sent {
			want = MissingNone
		}
		if why["pod.last_termination"] != want || why["pod.cpu"] != MissingNotReported {
			t.Errorf("sent %v: %v (asked %v)", sent, why, bases)
		}
		// A list of what is wrong, by name, that is empty where what it is made of is sent is given empty, not as missing.
		listed := slices.ContainsFunc(got.Measures.Clusters, func(c ClusterMeasures) bool {
			return slices.ContainsFunc(c.Measures, func(m Measure) bool { return m.ID == "cluster.restarts_by_workload" && m.Series != nil && len(m.Series) == 0 })
		})
		if _, missing := why["cluster.restarts_by_workload"]; listed == missing || listed != sent {
			t.Errorf("sent %v: the empty list listed %v, missing %v (%v)", sent, listed, missing, why)
		}
		if !slices.ContainsFunc(bases, func(q string) bool {
			return strings.Contains(q, `ikhnos_cluster_id="cl-1"`) && strings.Contains(q, "last_terminated_reason!=")
		}) {
			t.Errorf("the question: %v", bases)
		}
	}
}

// ikhnos's topology leaves the system namespaces out, so in a real cluster CoreDNS and kube-proxy are not among its services:
// they are found from the cluster's object states instead, joined with their pods and their workloads' figures.
func TestTheSystemWorkloadsTheTopologyLeavesOutAreFoundFromTheirObjects(t *testing.T) {
	f := newFake(t)
	trace := boutiqueTrace()
	rs := trace["trace"].(map[string]any)["resourceSpans"].([]any)[0].(map[string]any)["resource"].(map[string]any)
	rs["attributes"] = append(rs["attributes"].([]any), kv("k8s.node.name", "alex-nuc"))
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/api/search") {
			writeJSON(w, map[string]any{"traces": []any{}})
			return
		}
		writeJSON(w, trace)
	}
	series := func(metric string, labels ...string) map[string]string {
		m := map[string]string{"__name__": metric, "ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "kube-system"}
		for i := 0; i+1 < len(labels); i += 2 {
			m[labels[i]] = labels[i+1]
		}
		return m
	}
	var mu sync.Mutex
	var queries, seriesAsked []string
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/series") {
			seriesAsked = append(seriesAsked, strings.Join(r.Form["match[]"], " "))
			writeJSON(w, map[string]any{"status": "success", "data": []any{
				series("k8s_pod_phase", "k8s_deployment_name", "coredns", "k8s_pod_name", "coredns-7b98-x", "k8s_node_name", "other"),
				series("k8s_pod_phase", "k8s_daemonset_name", "kube-proxy", "k8s_pod_name", "kube-proxy-a", "k8s_node_name", "alex-nuc"),
				series("k8s_pod_phase", "k8s_daemonset_name", "kube-proxy", "k8s_pod_name", "kube-proxy-b", "k8s_node_name", "other"),
				series("k8s_deployment_desired", "k8s_deployment_name", "metrics-server"), // no DNS, no node agent: not infrastructure
			}})
			return
		}
		queries = append(queries, r.Form.Get("query"))
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	view := infraView()
	view.Services = slices.DeleteFunc(view.Services, func(sv TopoService) bool { return sv.Namespace == "kube-system" })
	view.Links = slices.DeleteFunc(view.Links, func(l TopoLink) bool { return l.To == "dns" })
	opts, err := ParseFuseOptions(map[string][]string{ParamInclude: {"dependencies"}, ParamMeasures: {"workload,availability"}})
	if err != nil {
		t.Fatal(err)
	}
	opts.Extras = &fakeExtras{view: view}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]TraceDependency{}
	for _, d := range got.Dependencies.Entries {
		byName[d.Service] = d
	}
	dns, proxy := byName["coredns"], byName["kube-proxy"]
	if dns.Case != DepInfrastructure || dns.Kind != "Deployment" || dns.Namespace != "kube-system" || len(dns.Resources) != 1 {
		t.Fatalf("coredns: %+v (dependencies %+v, series asked %v)", dns, got.Dependencies.Entries, seriesAsked)
	}
	if proxy.Case != DepInfrastructure || proxy.Kind != "DaemonSet" || len(proxy.Resources) != 1 {
		t.Errorf("kube-proxy: %+v", proxy)
	}
	if _, ok := byName["metrics-server"]; ok {
		t.Errorf("a system Deployment that is not the DNS is infrastructure: %+v", byName["metrics-server"])
	}
	for _, r := range got.Resources {
		switch {
		case r.Dependency == nil:
		case r.Service == "coredns":
			if r.Pod != "coredns-7b98-x" || strAttr(r.Attributes, "k8s.deployment.name") != "coredns" {
				t.Errorf("coredns's resource: %+v", r)
			}
		case r.Service == "kube-proxy":
			if r.Pod != "kube-proxy-a" || r.Node != "alex-nuc" {
				t.Errorf("kube-proxy's resource (its pod on the trace's node only): %+v", r)
			}
		}
	}
	// Its workload's figures are read: whether it had its replicas.
	if !slices.ContainsFunc(queries, func(q string) bool {
		return strings.Contains(q, "k8s_deployment_available{") && strings.Contains(q, "coredns") && strings.Contains(q, "kube-system")
	}) {
		t.Errorf("the DNS's replicas were not read: %v", queries)
	}
	if !slices.ContainsFunc(seriesAsked, func(q string) bool {
		return strings.Contains(q, `k8s_pod_phase{ikhnos_cluster_id="cl-1", k8s_namespace_name=~"`) && strings.Contains(q, "kube-system")
	}) {
		t.Errorf("the system workloads were not asked for by the trace's cluster and the system namespaces: %v", seriesAsked)
	}

	// A token that may not see kube-system finds none of them.
	got, err = f.client().FuseTrace(context.Background(), Scope{Signals: Signals, Namespaces: []string{"boutique"}}, traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range got.Dependencies.Entries {
		if d.Namespace == "kube-system" {
			t.Errorf("a token limited to boutique has %s/%s", d.Namespace, d.Service)
		}
	}
}
