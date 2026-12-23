//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"ikhnos/internal/fusionapi"
)

// The checks of TestFusionEndToEnd, one per part of the API, each against what sendTelemetry sent.

func resourceOf(t *testing.T, tr *fusionapi.Trace, service string) *fusionapi.Resource {
	t.Helper()
	for _, r := range tr.Resources {
		if r.Service == service {
			return r
		}
	}
	t.Fatalf("the trace has no resource of %s", service)
	return nil
}

func spanOf(t *testing.T, tr *fusionapi.Trace, id string) *fusionapi.Span {
	t.Helper()
	for _, sp := range tr.Spans {
		if sp.SpanID == id {
			return sp
		}
	}
	t.Fatalf("the trace has no span %s", id)
	return nil
}

// wantAttrs fails for each attribute whose value is not the one wanted ("" wants it absent).
func wantAttrs(t *testing.T, what string, got map[string]string, want map[string]string) {
	t.Helper()
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if v, ok := got[k]; want[k] == "" && ok {
			t.Errorf("%s: %s = %q, want it absent", what, k, v)
		} else if want[k] != "" && v != want[k] {
			t.Errorf("%s: %s = %q, want %q (all: %v)", what, k, v, want[k], got)
		}
	}
}

func strAttrs(m map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = fmt.Sprint(v)
	}
	return out
}

// The trace as Tempo has it: both services' spans, under the resources the agent stamped, with the gateway's stamps.
func checkTrace(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent) {
	tr, err := c.Trace(ctx, fusionapi.AllSignals(), s.traceID)
	if err != nil {
		t.Fatal(err)
	}
	if tr.SpanCount != 4 || len(tr.Resources) != 2 || !slices.Equal(tr.Services, []string{"checkout", "frontend"}) {
		t.Fatalf("spans %d, resources %d, services %v; want 4 spans of checkout and frontend in 2 resources", tr.SpanCount, len(tr.Resources), tr.Services)
	}
	if tr.ErrorCount != 1 || spanOf(t, tr, s.coServer).Status != "error" || spanOf(t, tr, s.coServer).StatusMessage != "card declined" {
		t.Errorf("errors %d; want the one error span, checkout's, with its message", tr.ErrorCount)
	}
	if !slices.Equal(tr.Roots, []string{s.feRoot}) {
		t.Errorf("roots %v, want the frontend's server span %s", tr.Roots, s.feRoot)
	}
	if d := spanOf(t, tr, s.coDB).Depth; d != 3 {
		t.Errorf("the database span is at depth %d, want 3", d)
	}
	fe, co := resourceOf(t, tr, "frontend"), resourceOf(t, tr, "checkout")
	for _, r := range []*fusionapi.Resource{fe, co} {
		if r.Cluster != clusterID || r.ClusterName != "" {
			t.Errorf("%s: cluster %q (name %q), want %s and no name (nothing here knows one)", r.Service, r.Cluster, r.ClusterName, clusterID)
		}
	}
	if fe.Namespace != "shop" || fe.Pod != frontend.name || fe.Node != "node-a" || co.Namespace != "payments" || co.Pod != "checkout-0" || co.Node != "node-b" {
		t.Errorf("resources: %+v / %+v", fe, co)
	}
	wantAttrs(t, "frontend's resource", strAttrs(fe.Attributes), map[string]string{
		"ikhnos.org.id": orgID, "ikhnos.operator.id": "op-west", "ikhnos.operator.name": "West", "ikhnos.category": "application",
		"ikhnos.source": "otlp", "k8s.deployment.name": "frontend",
	})
	wantAttrs(t, "checkout's resource", strAttrs(co.Attributes), map[string]string{
		"ikhnos.org.id": orgID, "ikhnos.operator.id": "op-central", "ikhnos.operator.name": "Central (FUSION)", "ikhnos.category": "application",
		"k8s.statefulset.name": "checkout",
	})
	wantAttrs(t, "the client span", strAttrs(spanOf(t, tr, s.feClient).Attributes), map[string]string{"ikhnos.cluster.id": ""})
}

// A fused read: the trace's lines on their spans, the context lines and the metric series on their resources.
func checkFused(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent) {
	f, err := c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{Logs: true, ContextLogs: true, Metrics: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{fusionapi.SignalTraces, fusionapi.SignalLogs, fusionapi.SourceContextLogs, fusionapi.SignalMetrics} {
		if f.Sources[src] != fusionapi.SourceOK {
			t.Errorf("source %s is %q, want ok (all: %v; warnings: %v)", src, f.Sources[src], f.Sources, f.Warnings)
		}
	}
	if !slices.Equal(slices.Sorted(maps.Keys(f.JoinedBy)), slices.Sorted(maps.Keys(f.Joins))) {
		t.Errorf("joinedBy %v and joins %v name different sources", f.JoinedBy, slices.Collect(maps.Keys(f.Joins)))
	}
	if f.JoinedBy["logs"] != fusionapi.JoinTraceID || f.JoinedBy["metrics"] != fusionapi.JoinResourceWindow || f.JoinedBy[fusionapi.SourceContextLogs] != fusionapi.JoinResourceWindow {
		t.Errorf("joinedBy %v", f.JoinedBy)
	}
	if f.Logs.Total != 2 || f.Logs.Matched != 2 || len(f.Logs.Unmatched) != 0 {
		t.Errorf("logs: total %d, matched %d, unmatched %d; want the trace's 2 lines, both on their spans", f.Logs.Total, f.Logs.Matched, len(f.Logs.Unmatched))
	}
	lines := func(es []fusionapi.LogEntry) []string {
		var out []string
		for _, e := range es {
			out = append(out, e.Line)
		}
		return out
	}
	if got := lines(spanOf(t, f.Trace, s.feRoot).Logs); !slices.Equal(got, []string{"handling GET /cart for user 7"}) {
		t.Errorf("the frontend's server span carries %q", got)
	}
	coLogs := spanOf(t, f.Trace, s.coServer).Logs
	if got := lines(coLogs); !slices.Equal(got, []string{"card declined for order 42"}) {
		t.Errorf("checkout's server span carries %q", got)
	} else if e := coLogs[0]; !strings.EqualFold(e.Severity, "error") || e.TraceID != s.traceID || e.SpanID != s.coServer ||
		e.Service != "checkout" || e.Namespace != "payments" || e.Pod != "checkout-0" || e.Cluster != clusterID {
		t.Errorf("checkout's line: %+v", e)
	}
	fe, co := resourceOf(t, f.Trace, "frontend"), resourceOf(t, f.Trace, "checkout")
	if got := lines(fe.Logs); !slices.Equal(got, []string{"cache warmed with 120 entries"}) {
		t.Errorf("the frontend's context lines: %q", got)
	}
	if got := lines(co.Logs); !slices.Equal(got, []string{"connection pool ready with 10 connections"}) {
		t.Errorf("checkout's context lines: %q", got)
	}
	// checkout failed: what it said was wrong before the trace is read too, and only that; the frontend did not fail.
	if lb := co.LogsBefore; lb == nil || !slices.Equal(lines(lb.Entries), []string{"[ALERT]    (8) : backend 'orders-db' has no server available!"}) {
		t.Errorf("checkout's lines before: %+v", lb)
	} else if lb.To.Sub(lb.From) != 30*time.Minute {
		t.Errorf("checkout's lines before are read over %s", lb.To.Sub(lb.From))
	}
	if fe.LogsBefore != nil {
		t.Errorf("the frontend, which did not fail, has lines before: %+v", fe.LogsBefore)
	}
	type kindUnit struct{ kind, unit string }
	want := map[string]kindUnit{
		"http_server_requests_total":                 {fusionapi.KindCounter, ""},
		"app_queue_depth":                            {fusionapi.KindGauge, ""},
		"http_server_request_duration_seconds_sum":   {fusionapi.KindCounter, "seconds"},
		"http_server_request_duration_seconds_count": {fusionapi.KindCounter, ""},
		"jobs_processed_total":                       {fusionapi.KindCounter, ""},
	}
	for _, r := range []*fusionapi.Resource{fe, co} {
		got := map[string]kindUnit{}
		for _, m := range r.Metrics {
			if m.Labels["k8s_namespace_name"] != r.Namespace || m.Labels["k8s_pod_name"] != r.Pod || m.Labels["ikhnos_cluster_id"] != clusterID {
				t.Errorf("%s carries a series of another resource: %s %v", r.Service, m.Name, m.Labels)
			}
			if strings.HasSuffix(m.Name, "_bucket") || m.Name == "target_info" {
				t.Errorf("%s carries %s, which a read with no metric= leaves out", r.Service, m.Name)
			}
			if m.Name == "http_server_requests_total" && (m.Increase == nil || *m.Increase != 100) {
				t.Errorf("%s: the counter rose by %v, want the 100 between the two samples sent", r.Service, m.Increase)
			}
			if m.Name == "jobs_processed_total" && (m.Last == nil || *m.Last != 12) {
				t.Errorf("%s: the delta counter's last value is %v, want the 5 and 7 sent added up", r.Service, m.Last)
			}
			if m.Last == nil {
				t.Errorf("%s: %s has no last value", r.Service, m.Name)
			}
			got[m.Name] = kindUnit{m.Kind, m.Unit}
		}
		for name, ku := range want {
			if got[name] != ku {
				t.Errorf("%s: %s is %+v, want %+v (all: %v)", r.Service, name, got[name], ku, got)
			}
		}
		if r == fe && got["k8s_pod_memory_working_set_bytes"] != (kindUnit{fusionapi.KindGauge, "bytes"}) {
			t.Errorf("the frontend's pod view lacks the kubelet's memory gauge: %v", got)
		}
	}
	// Each span carries its resource's points that fall around it.
	if len(spanOf(t, f.Trace, s.coServer).Metrics) == 0 {
		t.Error("checkout's server span carries no metric points")
	}
}

// The labels the API selects on, as each store keeps them.
func checkLabels(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent, window fusionapi.TimeRange) {
	all := fusionapi.AllSignals()
	series, _, err := c.Series(ctx, all, fusionapi.MetricFilter{Cluster: clusterID, NameRegex: "http_server_requests_total|k8s_pod_memory_working_set_bytes"}, window, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 3 {
		t.Errorf("%d series, want the counter of each pod and the frontend's memory: %v", len(series), series)
	}
	for _, l := range series {
		want := map[string]string{
			"service_name": l["service_name"], "k8s_namespace_name": l["k8s_namespace_name"], "k8s_pod_name": l["k8s_pod_name"],
			"ikhnos_cluster_id": clusterID, "ikhnos_org_id": orgID, "ikhnos_category": "application", "ikhnos_source": "otlp",
			"ikhnos_operator_id": "op-central", "ikhnos_operator_name": "Central (FUSION)",
		}
		if l["service_name"] == "" || l["k8s_namespace_name"] == "" || l["k8s_pod_name"] == "" || l["k8s_node_name"] == "" {
			t.Errorf("a series lacks the labels it is joined by: %v", l)
		}
		if l["service_name"] == "frontend" {
			want["ikhnos_operator_id"], want["ikhnos_operator_name"] = "op-west", "West"
			want["k8s_deployment_name"] = "frontend"
		}
		if l["__name__"] == "k8s_pod_memory_working_set_bytes" {
			want["ikhnos_category"], want["ikhnos_source"] = "kubernetes", "kubeletstats"
		}
		wantAttrs(t, "series "+l["__name__"]+" of "+l["service_name"], l, want)
	}

	// Loki: the cluster and the organisation are stream labels (loki.yaml's otlp_config), the service, namespace and pod too
	// (Loki's defaults); the trace and span ids and the gateway's category are structured metadata.
	es, _, err := c.Logs(ctx, all, fusionapi.LogFilter{Cluster: clusterID, TraceID: s.traceID}, window, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 2 {
		t.Fatalf("%d lines of the trace, want 2", len(es))
	}
	for _, e := range es {
		wantAttrs(t, "the stream labels of "+e.Line, e.Labels, map[string]string{
			"ikhnos_cluster_id": clusterID, "ikhnos_org_id": orgID, "service_name": e.Service, "k8s_namespace_name": e.Namespace,
			"k8s_pod_name": e.Pod, "trace_id": "", "ikhnos_category": "",
		})
		wantAttrs(t, "the metadata of "+e.Line, e.Metadata, map[string]string{
			"trace_id": s.traceID, "ikhnos_category": "application", "ikhnos_source": "container-logs", "ikhnos_cluster_id": "",
		})
	}
	// The node's journal line is a system line, by its source (the gateway's transform/category), and so by the API's own
	// rule, which reads the namespace it lacks.
	es, _, err = c.Logs(ctx, all, fusionapi.LogFilter{Cluster: clusterID, Contains: "NodeReady"}, window, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 1 || es[0].Metadata["ikhnos_category"] != "system" || es[0].Category != "system" {
		t.Errorf("the journal line: %+v", es)
	}
}

// A Scope limited to one namespace sees that namespace's spans, lines and series only.
func checkScope(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent, window fusionapi.TimeRange) {
	shop := fusionapi.AllSignals()
	shop.Namespaces = []string{"shop"}
	tr, err := c.Trace(ctx, shop, s.traceID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tr.Services, []string{"frontend"}) || tr.SpanCount != 2 {
		t.Errorf("a shop-only scope sees services %v and %d spans, want the frontend's 2", tr.Services, tr.SpanCount)
	}
	f, err := c.FuseTrace(ctx, shop, s.traceID, fusionapi.FuseOptions{Logs: true, ContextLogs: true, Metrics: true})
	if err != nil {
		t.Fatal(err)
	}
	if f.Logs.Total != 1 {
		t.Errorf("a shop-only fused read has %d of the trace's lines, want the frontend's 1", f.Logs.Total)
	}
	for _, r := range f.Resources {
		for _, m := range r.Metrics {
			if m.Labels["k8s_namespace_name"] != "shop" {
				t.Errorf("a shop-only fused read carries %s of %s", m.Name, m.Labels["k8s_namespace_name"])
			}
		}
	}
	es, _, err := c.Logs(ctx, shop, fusionapi.LogFilter{Cluster: clusterID}, window, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 2 {
		t.Errorf("a shop-only scope reads %d lines, want the frontend's 2", len(es))
	}
	for _, e := range es {
		if e.Namespace != "shop" {
			t.Errorf("a shop-only scope reads a line of %s: %q", e.Namespace, e.Line)
		}
	}
	series, _, err := c.Series(ctx, shop, fusionapi.MetricFilter{Cluster: clusterID}, window, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) == 0 {
		t.Error("a shop-only scope reads no series")
	}
	for _, l := range series {
		if l["k8s_namespace_name"] != "shop" {
			t.Errorf("a shop-only scope reads a series of %q: %v", l["k8s_namespace_name"], l)
		}
	}
	if _, err := c.Trace(ctx, fusionapi.Scope{Signals: []string{fusionapi.SignalTraces}, Namespaces: []string{"elsewhere"}}, s.traceID); err == nil {
		t.Error("a scope of another namespace reads the trace")
	}
}

// An application narrows the joins of a fused read, and the lists, to its members.
func checkApplication(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent, window fusionapi.TimeRange) {
	app := fusionapi.AppGroup{ID: "app-pay", Name: "payments", Members: []fusionapi.AppMember{
		{ID: "svc-checkout", Name: "checkout", Namespace: "payments", Cluster: clusterID, Kind: "StatefulSet"},
	}}
	f, err := c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{Logs: true, ContextLogs: true, Metrics: true,
		Applications: []fusionapi.AppGroup{app}, Application: &app})
	if err != nil {
		t.Fatal(err)
	}
	if f.SpanCount != 4 {
		t.Errorf("an application read has %d spans; the trace's spans are all there regardless", f.SpanCount)
	}
	if f.Application == nil || f.Application.ID != "app-pay" {
		t.Errorf("application %+v", f.Application)
	}
	fe, co := resourceOf(t, f.Trace, "frontend"), resourceOf(t, f.Trace, "checkout")
	if fe.Looked == nil || *fe.Looked || len(fe.Metrics) != 0 || len(fe.Logs) != 0 {
		t.Errorf("the frontend is not in the application but was looked up (looked %v, %d series, %d lines)", fe.Looked, len(fe.Metrics), len(fe.Logs))
	}
	if co.Looked == nil || !*co.Looked || len(co.Metrics) == 0 || len(co.Logs) == 0 {
		t.Errorf("checkout is the application's but has %d series and %d context lines", len(co.Metrics), len(co.Logs))
	}
	if len(co.Applications) != 1 || co.Applications[0].ID != "app-pay" || len(fe.Applications) != 0 {
		t.Errorf("applications: checkout %v, frontend %v", co.Applications, fe.Applications)
	}

	focused, err := fusionapi.AllSignals().FocusOn(&app)
	if err != nil {
		t.Fatal(err)
	}
	series, _, err := c.Series(ctx, focused, fusionapi.MetricFilter{Cluster: clusterID}, window, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) == 0 {
		t.Error("the application's series are not found")
	}
	// A series is the application's by its service name, or by its workload's name (target_info carries the service's name
	// as job only, and the StatefulSet's name).
	for _, l := range series {
		if l["k8s_namespace_name"] != "payments" || (l["service_name"] != "checkout" && l["k8s_statefulset_name"] != "checkout") {
			t.Errorf("a read focused on the application reads a series of another service: %v", l)
		}
	}
}

// A search with filters finds the trace, and one whose filters it does not meet does not.
func checkSearch(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent, window fusionapi.TimeRange) {
	find := func(f fusionapi.TraceFilter, sc fusionapi.Scope) (bool, error) {
		hits, _, err := c.SearchTraces(ctx, sc, f, window, 20)
		if err != nil {
			return false, err
		}
		for _, h := range hits {
			if h.TraceID == s.traceID {
				return true, nil
			}
		}
		return false, nil
	}
	hit := fusionapi.TraceFilter{Service: "checkout", Namespace: "payments", Cluster: clusterID, Status: "error", Categories: []string{"application"}}
	eventually(t, "the search finds the trace", 45*time.Second, func() string {
		ok, err := find(hit, fusionapi.AllSignals())
		if err != nil {
			return err.Error()
		}
		if !ok {
			return "not found"
		}
		return ""
	})
	if ok, err := find(fusionapi.TraceFilter{Service: "frontend", Status: "error"}, fusionapi.AllSignals()); err != nil || ok {
		t.Errorf("a search for the frontend's errors found the trace (%v): the error is checkout's", err)
	}
	shop := fusionapi.AllSignals()
	shop.Namespaces = []string{"shop"}
	if ok, err := find(fusionapi.TraceFilter{Status: "error"}, shop); err != nil || ok {
		t.Errorf("a shop-only search for errors found the trace (%v): its error span is in payments", err)
	}
	if ok, err := find(fusionapi.TraceFilter{Service: "frontend"}, shop); err != nil || !ok {
		t.Errorf("a shop-only search for the frontend did not find the trace (%v)", err)
	}
}

// The gateway's own counters, which it pushes to Prometheus over the path its chart gives it (nothing scrapes it), read as the
// API reads them: what it took in and sent on, per signal, and how full each store's queue is. The figures are increases,
// and a counter's first sample is not one, so a little more telemetry is sent while they are awaited.
func checkTraffic(t *testing.T, ctx context.Context, c *fusionapi.Client, conn *grpc.ClientConn) {
	var got *fusionapi.GatewayTraffic
	eventually(t, "the gateway's counters show the telemetry", 45*time.Second, func() string {
		sendHeartbeat(t, ctx, conn)
		var err error
		if got, err = c.GatewayTraffic(ctx, fusionapi.AllSignals()); err != nil {
			return err.Error()
		}
		if got == nil {
			return "no counters"
		}
		for name, sig := range map[string]fusionapi.SignalTraffic{"metrics": got.Metrics, "logs": got.Logs, "traces": got.Traces} {
			if sig.Accepted <= 0 || sig.Sent <= 0 {
				return fmt.Sprintf("%s: %+v", name, sig)
			}
		}
		return ""
	})
	for name, sig := range map[string]fusionapi.SignalTraffic{"metrics": got.Metrics, "logs": got.Logs, "traces": got.Traces} {
		if sig.Refused != 0 || sig.Failed != 0 {
			t.Errorf("%s: the gateway refused or failed to send some: %+v", name, sig)
		}
		if sig.Queue == nil {
			t.Errorf("%s: the gateway's queue to its store is not known (otelcol_exporter_queue_size and _capacity by exporter)", name)
		}
	}
}
