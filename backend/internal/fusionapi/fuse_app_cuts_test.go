package fusionapi

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// tempoTraceWithErrorOn is tempoTraceOf with the span of the resource at index errAt marked as failed, so that
// span_status=error keeps that span alone.
func tempoTraceWithErrorOn(errAt int, res ...testRes) map[string]any {
	t := tempoTraceOf(res...)
	rs := t["trace"].(map[string]any)["resourceSpans"].([]any)
	sp := rs[errAt].(map[string]any)["scopeSpans"].([]any)[0].(map[string]any)["spans"].([]any)[0].(map[string]any)
	sp["status"] = map[string]any{"code": "STATUS_CODE_ERROR"}
	return t
}

// spanIDOf is the span id tempoTraceOf gives the span of the resource at index i.
func spanIDOf(i int) string { return strings.Repeat("0", 14) + strconv.Itoa(10+i) }

// traceLine is a line of the trace written by a service on the span of the resource at index i.
func traceLine(service, ns, cluster string, i int) storedLine {
	return storedLine{stream: map[string]string{"service_name": service, "k8s_namespace_name": ns, "ikhnos_cluster_id": cluster},
		meta: map[string]string{"trace_id": traceHex, "span_id": spanIDOf(i)}, at: at(i), text: service + " on its span"}
}

// A line of the trace on a span the span_* filters leave out is counted (logs.onFilteredSpans), and the nodes of every
// resource have their system lines read, whether or not the read is narrowed to an application: narrowing it keeps the
// application's resources, not only those of the spans the filters keep.
func TestALineOnAFilteredSpanIsCountedWithAndWithoutAnApplication(t *testing.T) {
	f := newFake(t)
	res := []testRes{{"cart", "shop", "cart-1", "node-a", "cl-1"}, {"web", "shop", "web-1", "node-b", "cl-1"}}
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tempoTraceWithErrorOn(0, res...)) }
	ls := &lokiStore{lines: []storedLine{traceLine("cart", "shop", "cl-1", 0), traceLine("web", "shop", "cl-1", 1)}}
	f.loki = ls.handler(t)
	shop := AppGroup{ID: "app-shop", Name: "Shop", Members: []AppMember{{Name: "cart", Namespace: "shop", Cluster: "cl-1"},
		{Name: "web", Namespace: "shop", Cluster: "cl-1"}}}
	for _, app := range []*AppGroup{nil, &shop} {
		opts := FuseOptions{Logs: true, SystemLogs: true, Spans: SpanFilter{Status: "error"}, Applications: []AppGroup{shop}, Application: app}
		got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Spans) != 1 || got.Spans[0].Service != "cart" || len(got.Spans[0].Logs) != 1 {
			t.Fatalf("application %v: the error span with its line is kept: %+v", app != nil, got.Spans)
		}
		if got.Logs.Total != 2 || got.Logs.Matched != 2 || got.Logs.OnFilteredSpans != 1 {
			t.Errorf("application %v: web's line on its left-out span is counted, not lost: %+v (warnings %v)", app != nil, got.Logs, got.Warnings)
		}
		if got.SystemLogs == nil || !slices.Equal(got.SystemLogs.Nodes, []string{"node-a", "node-b"}) {
			t.Errorf("application %v: the system lines of every node of the trace (or the application) are read: %+v", app != nil, got.SystemLogs)
		}
	}
}

// An application of more resources than are looked up one by one (maxFusedResources) still has the trace's lines of all of
// them, and the system lines of all their nodes: the cut is to what is joined to each resource, not to the trace's lines.
func TestAnApplicationOfManyResourcesKeepsTheTraceLinesOfAll(t *testing.T) {
	f := newFake(t)
	n := maxFusedResources + 1
	var res []testRes
	var members []AppMember
	ls := &lokiStore{}
	for i := 0; i < n; i++ {
		svc := "svc-" + strconv.Itoa(i)
		res = append(res, testRes{svc, "shop", "pod-" + strconv.Itoa(i), "node-" + strconv.Itoa(i), "cl-1"})
		members = append(members, AppMember{Name: svc, Namespace: "shop", Cluster: "cl-1"})
		ls.lines = append(ls.lines, traceLine(svc, "shop", "cl-1", i))
	}
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tempoTraceOf(res...)) }
	f.loki = ls.handler(t)
	app := AppGroup{ID: "app-big", Name: "Big", Members: members}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex,
		FuseOptions{Logs: true, SystemLogs: true, Applications: []AppGroup{app}, Application: &app})
	if err != nil {
		t.Fatal(err)
	}
	if got.Logs.Total != n || got.Logs.Matched != n {
		t.Fatalf("the trace's lines of all %d resources: %+v (warnings %v)", n, got.Logs, got.Warnings)
	}
	last := got.Spans[n-1]
	if len(last.Logs) != 1 || last.Service != "svc-"+strconv.Itoa(n-1) {
		t.Fatalf("the last resource's line is on its span: %+v", last)
	}
	if got.SystemLogs == nil || len(got.SystemLogs.Nodes) != min(n, maxSystemNodes) {
		t.Fatalf("system lines: %+v", got.SystemLogs)
	}
}
