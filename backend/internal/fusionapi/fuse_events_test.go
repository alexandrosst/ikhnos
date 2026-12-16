package fusionapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// eventLine is a Kubernetes Event as the agent stores it: the watch record's body, as JSON.
func eventLine(uid, kind, name, ns, typ, reason, msg string, count int) string {
	b, _ := json.Marshal(map[string]any{"type": "MODIFIED", "object": map[string]any{
		"kind": "Event", "metadata": map[string]any{"name": name + "." + uid, "namespace": ns, "uid": uid},
		"type": typ, "reason": reason, "message": msg, "count": count, "source": map[string]any{"component": "kubelet"},
		"involvedObject": map[string]any{"kind": kind, "name": name, "namespace": ns}}})
	return string(b)
}

// eventsLoki answers the events' and the kernel lines' queries with what memory_leak would leave: the dead pod's back-off
// (twice, the newer with a higher count), the node's "System OOM encountered", an event about a pod of the same name in
// another namespace, and the kernel's OOM-killer line in the node's journal. Anything else is empty. It records the queries.
type eventsLoki struct {
	mu      sync.Mutex
	queries []string
}

func (e *eventsLoki) serve(w http.ResponseWriter, r *http.Request) {
	q := r.Form.Get("query")
	e.mu.Lock()
	e.queries = append(e.queries, q)
	e.mu.Unlock()
	t0 := time.Date(2026, 10, 5, 11, 29, 0, 0, time.UTC)
	at := func(d time.Duration) string { return strconv.FormatInt(t0.Add(d).UnixNano(), 10) }
	stream := func(labels map[string]string, values ...[]any) map[string]any {
		return map[string]any{"stream": labels, "values": values}
	}
	var result []any
	switch {
	case strings.Contains(q, `ikhnos_source="k8s-events"`):
		pod := map[string]string{"service_name": "emailservice", "k8s_namespace_name": "boutique", "ikhnos_cluster_id": "cl-1"}
		node := map[string]string{"service_name": "unknown_service", "ikhnos_cluster_id": "cl-1"}
		other := map[string]string{"service_name": "emailservice", "k8s_namespace_name": "other", "ikhnos_cluster_id": "cl-1"}
		result = []any{
			stream(pod, []any{at(50 * time.Second), eventLine("u1", "Pod", "emailservice-7d9-x2", "boutique", "Warning", "BackOff", "Back-off restarting failed container", 4)},
				[]any{at(20 * time.Second), eventLine("u1", "Pod", "emailservice-7d9-x2", "boutique", "Warning", "BackOff", "Back-off restarting failed container", 3)}),
			stream(node, []any{at(10 * time.Second), eventLine("u2", "Node", "alex-nuc", "", "Warning", "SystemOOM", "System OOM encountered, victim process: python, pid: 4211", 1)}),
			stream(other, []any{at(30 * time.Second), eventLine("u3", "Pod", "emailservice-7d9-x2", "other", "Normal", "Pulled", "pulled", 1)}),
		}
	case strings.Contains(q, `ikhnos_source="journald"`):
		entry, _ := json.Marshal(map[string]any{"MESSAGE": "Memory cgroup out of memory: Killed process 4211 (python)", "_TRANSPORT": "kernel", "PRIORITY": "3"})
		result = []any{stream(map[string]string{"service_name": "unknown_service", "ikhnos_cluster_id": "cl-1"},
			[]any{at(10 * time.Second), string(entry), map[string]any{"structuredMetadata": map[string]string{"k8s_node_name": "alex-nuc", "ikhnos_source": "journald"}}})}
	}
	if result == nil {
		result = []any{}
	}
	writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": result}})
}

// The events Kubernetes recorded about where the trace ran, and the kernel's lines of its nodes: for the service that died
// mid-request (inferred from the calls that got no answer), its pod's back-off and its node's OOM, apart from the
// applications' own lines; the kernel's OOM-killer line with the system lines.
func TestAFusedReadCarriesTheKubernetesEventsAndTheKernelLinesOfWhereTheTraceRan(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, boutiqueTrace()) }
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/series") {
			writeJSON(w, map[string]any{"status": "success", "data": []any{map[string]string{"__name__": "k8s_pod_phase",
				"ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "boutique", "k8s_deployment_name": "emailservice",
				"k8s_pod_name": "emailservice-7d9-x2", "k8s_node_name": "alex-nuc"}}})
			return
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	lk := &eventsLoki{}
	f.loki = lk.serve
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex,
		FuseOptions{K8sEvents: true, SystemLogs: true, Extras: &fakeExtras{view: boutiqueView()}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Sources[SourceK8sEvents] != SourceOK || got.JoinedBy[SourceK8sEvents] != JoinEventsWindow || got.K8sEvents == nil {
		t.Fatalf("sources %v, warnings %v", got.Sources, got.Warnings)
	}
	var email string
	for _, r := range got.Resources {
		if r.Service == "emailservice" {
			email = r.Key
		}
	}
	ev := got.K8sEvents.Entries
	if len(ev) != 2 {
		t.Fatalf("events: %+v", ev)
	}
	// Oldest first: the node's OOM, then the pod's back-off once, as its newest record.
	if ev[0].Kind != "Node" || ev[0].Reason != "SystemOOM" || !slices.Contains(ev[0].Resources, email) {
		t.Errorf("the node's event: %+v", ev[0])
	}
	if ev[1].Kind != "Pod" || ev[1].Reason != "BackOff" || ev[1].Count != 4 || ev[1].Reporter != "kubelet" || !slices.Equal(ev[1].Resources, []string{email}) {
		t.Errorf("the pod's event: %+v", ev[1])
	}
	var asked string
	for _, q := range lk.queries {
		if strings.Contains(q, `ikhnos_source="k8s-events"`) {
			asked = q
		}
	}
	if !strings.Contains(asked, `k8s_pod_name=~`) || !strings.Contains(asked, `emailservice-7d9-x2`) || !strings.Contains(asked, `k8s_node_name=~"alex-nuc"`) {
		t.Errorf("the events' query: %s", asked)
	}

	sl := got.SystemLogs
	if sl == nil || len(sl.Kernel) != 1 || sl.Kernel[0].Line != "Memory cgroup out of memory: Killed process 4211 (python)" {
		t.Fatalf("kernel lines: %+v (warnings %v)", sl, got.Warnings)
	}

	// A token limited to namespaces reads its pods' events, not the node's, and no kernel lines; one limited to applications none.
	lk.queries = nil
	got, err = f.client().FuseTrace(context.Background(), Scope{Signals: Signals, Namespaces: []string{"boutique", "kube-system"}}, traceHex,
		FuseOptions{K8sEvents: true, SystemLogs: true, Extras: &fakeExtras{view: boutiqueView()}})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range got.K8sEvents.Entries {
		if e.Kind == "Node" {
			t.Errorf("a namespace token sees a node's event: %+v", e)
		}
	}
	if got.SystemLogs != nil && len(got.SystemLogs.Kernel) != 0 || !slices.Contains(got.Warnings, kernelNote) {
		t.Errorf("a namespace token's kernel lines: %+v, warnings %v", got.SystemLogs, got.Warnings)
	}
	if slices.ContainsFunc(lk.queries, func(q string) bool { return strings.Contains(q, `ikhnos_source="journald"`) }) {
		t.Errorf("the journal was read for a namespace token: %v", lk.queries)
	}
}

func TestEventsAreOfAPlaceByItsWholeIdentity(t *testing.T) {
	pod := &Resource{Key: "r1", Pod: "web-0", Namespace: "shop", Cluster: "cl-1", Node: "n1",
		Attributes: map[string]any{"k8s.statefulset.name": "web", "k8s.replicaset.name": "rs-1"}}
	for _, c := range []struct {
		e    K8sEvent
		want bool
	}{
		{K8sEvent{Kind: "Pod", Name: "web-0", Namespace: "shop", Cluster: "cl-1"}, true},
		{K8sEvent{Kind: "Pod", Name: "web-0", Namespace: "other", Cluster: "cl-1"}, false},
		{K8sEvent{Kind: "Pod", Name: "web-0", Namespace: "shop", Cluster: "cl-2"}, false},
		{K8sEvent{Kind: "Node", Name: "n1", Cluster: "cl-1"}, true},
		{K8sEvent{Kind: "StatefulSet", Name: "web", Namespace: "shop"}, true},
		{K8sEvent{Kind: "Deployment", Name: "web", Namespace: "shop"}, false},
		{K8sEvent{Kind: "ReplicaSet", Name: "rs-1", Namespace: "shop"}, true},
	} {
		if got := eventAbout(c.e, pod); got != c.want {
			t.Errorf("%+v: %v", c.e, got)
		}
	}
}
