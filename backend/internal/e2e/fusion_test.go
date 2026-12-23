//go:build e2e

package e2e

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetrics "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"ikhnos/internal/fusionapi"
)

// What the test sends and expects back. orgID is what the gateway is configured to stamp (central.orgId); a sender claims
// forgedOrg, which must not survive.
const (
	orgID     = "org-e2e"
	forgedOrg = "org-forged"
	clusterID = "c-e2e-1"
)

type binaries struct{ otelcol, prometheus, loki, tempo string }

// needBinaries reads where the four programs are, skipping the test when one is not given. With IKHNOS_REQUIRE_TOOLS=1 (CI)
// a missing one fails it instead: a skip there would be a green check for a test that never ran.
func needBinaries(t *testing.T) binaries {
	t.Helper()
	b := binaries{os.Getenv("IKHNOS_OTELCOL"), os.Getenv("IKHNOS_PROMETHEUS"), os.Getenv("IKHNOS_LOKI"), os.Getenv("IKHNOS_TEMPO")}
	var missing []string
	for name, path := range map[string]string{"IKHNOS_OTELCOL": b.otelcol, "IKHNOS_PROMETHEUS": b.prometheus, "IKHNOS_LOKI": b.loki, "IKHNOS_TEMPO": b.tempo} {
		if path == "" {
			missing = append(missing, name)
		} else if _, err := os.Stat(path); err != nil {
			missing = append(missing, name+" ("+err.Error()+")")
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		msg := "FUSION end to end needs the binaries the ikhnos-fusion chart pins; set " + strings.Join(missing, ", ") +
			" (see docs-site/docs/contributing/developer-guide.md)"
		if os.Getenv("IKHNOS_REQUIRE_TOOLS") == "1" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	return b
}

// A resource as the agent stamps it (resource/ikhnos, k8sattributes, transform/service_name and the extractor's
// ikhnos.source); the operator's attributes only where a regional operator passed the data on.
type pod struct {
	service, namespace, name, node string
	workload                       [2]string // the k8s.<kind>.name attribute and its value
	operator                       string    // ikhnos.operator.id, "" for data sent straight to FUSION
}

var (
	frontend = pod{"frontend", "shop", "frontend-6d4cf56db6-x7k2p", "node-a", [2]string{"k8s.deployment.name", "frontend"}, "op-west"}
	checkout = pod{"checkout", "payments", "checkout-0", "node-b", [2]string{"k8s.statefulset.name", "checkout"}, ""}
)

func (p pod) resource(source string) *resourcepb.Resource {
	attrs := []*commonpb.KeyValue{
		str("service.name", p.service), str("k8s.namespace.name", p.namespace), str("k8s.pod.name", p.name),
		str("k8s.node.name", p.node), str(p.workload[0], p.workload[1]),
		str("ikhnos.cluster.id", clusterID), str("ikhnos.org.id", forgedOrg), str("ikhnos.source", source),
	}
	if p.operator != "" {
		attrs = append(attrs, str("ikhnos.operator.id", p.operator), str("ikhnos.operator.name", "West"))
	}
	return &resourcepb.Resource{Attributes: attrs}
}

func str(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func randomID(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func ns(t time.Time) uint64 { return uint64(t.UnixNano()) }

// sent is what the test sent, to be looked for.
type sent struct {
	traceID                          string
	feRoot, feClient, coServer, coDB string // span ids
	start                            time.Time
}

// sendTelemetry sends one trace across both pods, their log lines (two under the trace's spans, two of context with no
// trace, and a line of a node's journal) and their metrics (a counter, a gauge, a histogram and a delta counter each, and a
// kubelet gauge for the frontend's pod), as a cluster's collector would: OTLP over gRPC, with the client certificate.
func sendTelemetry(t *testing.T, ctx context.Context, conn *grpc.ClientConn) sent {
	t.Helper()
	tid := randomID(16)
	ids := [][]byte{randomID(8), randomID(8), randomID(8), randomID(8)}
	start := time.Now().Add(-5 * time.Second).Truncate(time.Millisecond)
	s := sent{traceID: hex.EncodeToString(tid), feRoot: hex.EncodeToString(ids[0]), feClient: hex.EncodeToString(ids[1]), coServer: hex.EncodeToString(ids[2]), coDB: hex.EncodeToString(ids[3]), start: start}
	span := func(id, parent []byte, name string, kind tracepb.Span_SpanKind, from, to time.Duration, status *tracepb.Status, attrs ...*commonpb.KeyValue) *tracepb.Span {
		return &tracepb.Span{TraceId: tid, SpanId: id, ParentSpanId: parent, Name: name, Kind: kind,
			StartTimeUnixNano: ns(start.Add(from)), EndTimeUnixNano: ns(start.Add(to)), Status: status, Attributes: attrs}
	}
	traces := &coltrace.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{
		{Resource: frontend.resource("otlp"), ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{
			span(ids[0], nil, "GET /cart", tracepb.Span_SPAN_KIND_SERVER, 0, 300*time.Millisecond, nil, str("http.route", "/cart")),
			// A sender that writes provenance on the span itself: the gateway drops it (transform/provenance).
			span(ids[1], ids[0], "POST checkout", tracepb.Span_SPAN_KIND_CLIENT, 20*time.Millisecond, 280*time.Millisecond, nil,
				str("ikhnos.cluster.id", "spoofed"), str("peer.service", "checkout")),
		}}}},
		{Resource: checkout.resource("otlp"), ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{
			span(ids[2], ids[1], "POST /checkout", tracepb.Span_SPAN_KIND_SERVER, 30*time.Millisecond, 270*time.Millisecond,
				&tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "card declined"}),
			span(ids[3], ids[2], "SELECT orders", tracepb.Span_SPAN_KIND_CLIENT, 40*time.Millisecond, 90*time.Millisecond, nil),
		}}}},
	}}
	if _, err := coltrace.NewTraceServiceClient(conn).Export(ctx, traces); err != nil {
		t.Fatalf("the gateway refused the trace: %v", err)
	}

	line := func(at time.Duration, body, severity string, spanID []byte) *logspb.LogRecord {
		r := &logspb.LogRecord{TimeUnixNano: ns(start.Add(at)), ObservedTimeUnixNano: ns(start.Add(at)), SeverityText: severity,
			Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: body}}}
		if spanID != nil {
			r.TraceId, r.SpanId = tid, spanID
		}
		return r
	}
	logs := &collogs.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{
		{Resource: frontend.resource("container-logs"), ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
			line(-time.Second, "cache warmed with 120 entries", "INFO", nil),
			line(10*time.Millisecond, "handling GET /cart for user 7", "INFO", ids[0]),
		}}}},
		{Resource: checkout.resource("container-logs"), ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
			line(-2*time.Second, "connection pool ready with 10 connections", "INFO", nil),
			// Said once, ten minutes before (as HAProxy writes it, with no level a store would read), and an ordinary line by it.
			line(-10*time.Minute, "[ALERT]    (8) : backend 'orders-db' has no server available!", "", nil),
			line(-10*time.Minute+time.Second, "rotated the access log", "", nil),
			line(200*time.Millisecond, "card declined for order 42", "ERROR", ids[2]),
		}}}},
		// The node's own journal: no pod, no namespace, a system line by its source.
		{Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("k8s.node.name", "node-b"), str("ikhnos.cluster.id", clusterID),
			str("ikhnos.source", "journald")}}, ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
			line(-3*time.Second, "kubelet: node-b status is now NodeReady", "INFO", nil),
			// Journal entries as the journald receiver stores them (the entry's fields): the kubelet's, the kernel's, and a unit
			// that is none of the node's Kubernetes services.
			line(-4*time.Second, `{"MESSAGE":"Failed to create sandbox for pod checkout-0","PRIORITY":"3","_SYSTEMD_UNIT":"kubelet.service","_TRANSPORT":"journal"}`, "", nil),
			line(-4*time.Second, `{"MESSAGE":"Memory cgroup out of memory: Killed process 77 (java)","PRIORITY":"3","_TRANSPORT":"kernel"}`, "", nil),
			line(-4*time.Second, `{"MESSAGE":"Accepted publickey for admin","PRIORITY":"6","_SYSTEMD_UNIT":"sshd.service","_TRANSPORT":"syslog"}`, "", nil),
		}}}},
		// A system pod on checkout's node, and a Kubernetes event about checkout's pod as the agent stores it (in the system
		// namespace it was recorded in): the event is in the events, and not among the system lines.
		{Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("service.name", "kube-proxy"), str("k8s.namespace.name", "kube-system"),
			str("k8s.pod.name", "kube-proxy-b"), str("k8s.node.name", "node-b"), str("k8s.daemonset.name", "kube-proxy"),
			str("ikhnos.cluster.id", clusterID), str("ikhnos.source", "container-logs")}}, ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
			line(-2*time.Second, "Syncing iptables rules", "INFO", nil),
		}}}},
		{Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("k8s.namespace.name", "kube-system"), str("k8s.node.name", "node-b"),
			str("k8s.pod.name", checkout.name), str("ikhnos.cluster.id", clusterID), str("ikhnos.source", "k8s-events")}},
			ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
				line(-time.Second, `{"object":{"metadata":{"name":"checkout-0.1","namespace":"payments","uid":"ev-1"},"type":"Warning","reason":"BackOff","message":"Back-off restarting failed container","count":3,"involvedObject":{"kind":"Pod","name":"checkout-0","namespace":"payments"}}}`, "", nil),
			}}}},
		// An event about a system pod on checkout's node, as the agent stores it (the pod's node added from its pod):
		// about none of the trace's resources, beside them.
		{Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("service.name", "coredns"), str("k8s.namespace.name", "kube-system"),
			str("k8s.node.name", "node-b"), str("k8s.pod.name", "coredns-7b98-x"), str("ikhnos.cluster.id", clusterID), str("ikhnos.source", "k8s-events")}},
			ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
				line(-time.Second, `{"object":{"metadata":{"name":"coredns-7b98-x.2","namespace":"kube-system","uid":"ev-2"},"type":"Normal","reason":"Killing","message":"Stopping container coredns","count":1,"involvedObject":{"kind":"Pod","name":"coredns-7b98-x","namespace":"kube-system"}}}`, "", nil),
			}}}},
	}}
	if _, err := collogs.NewLogsServiceClient(conn).Export(ctx, logs); err != nil {
		t.Fatalf("the gateway refused the logs: %v", err)
	}

	// Two rounds of samples, a minute apart (more than the fused read's step, so both are seen), so that the counter has an
	// increase to show.
	for round, at := range []time.Time{start.Add(-time.Minute), start} {
		var rms []*metricspb.ResourceMetrics
		for _, p := range []pod{frontend, checkout} {
			n := uint64(round + 1)
			rms = append(rms, &metricspb.ResourceMetrics{Resource: p.resource("otlp"), ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{
				{Name: "http.server.requests", Unit: "{request}", Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
					IsMonotonic: true, AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
					DataPoints: []*metricspb.NumberDataPoint{{StartTimeUnixNano: ns(start.Add(-2 * time.Minute)), TimeUnixNano: ns(at),
						Value: &metricspb.NumberDataPoint_AsInt{AsInt: int64(100 * n)}}}}}},
				{Name: "app.queue.depth", Unit: "{item}", Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
					DataPoints: []*metricspb.NumberDataPoint{{TimeUnixNano: ns(at), Value: &metricspb.NumberDataPoint_AsDouble{AsDouble: float64(3 * n)}}}}}},
				{Name: "http.server.request.duration", Unit: "s", Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
					AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
					DataPoints: []*metricspb.HistogramDataPoint{{StartTimeUnixNano: ns(start.Add(-2 * time.Minute)), TimeUnixNano: ns(at),
						Count: 10 * n, Sum: ptr(2.5 * float64(n)), ExplicitBounds: []float64{0.1, 0.5, 1},
						BucketCounts: []uint64{4 * n, 4 * n, 2 * n, 0}}}}}},
				// A sender that exports deltas (5, then 7 more): the gateway adds them up (delta_to_cumulative), since Prometheus
				// keeps cumulative series only.
				{Name: "jobs.processed", Unit: "{job}", Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
					IsMonotonic: true, AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
					DataPoints: []*metricspb.NumberDataPoint{{StartTimeUnixNano: ns(at.Add(-time.Minute)), TimeUnixNano: ns(at),
						Value: &metricspb.NumberDataPoint_AsInt{AsInt: int64(5 + 2*round)}}}}}},
			}}}})
		}
		// What the kubelet says about the frontend's pod: a kubernetes metric by its source, whatever its name.
		rms = append(rms, &metricspb.ResourceMetrics{Resource: frontend.resource("kubeletstats"), ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{
			{Name: "k8s.pod.memory.working_set", Unit: "By", Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
				DataPoints: []*metricspb.NumberDataPoint{{TimeUnixNano: ns(at), Value: &metricspb.NumberDataPoint_AsInt{AsInt: 64 << 20}}}}}},
		}}}})
		// The cluster's object states of a datastore no span names (it is behind the cache, see depExtras): running, its container
		// restarted three times, the last time killed for want of memory.
		gauge := func(name string, v int64) *metricspb.Metric {
			return &metricspb.Metric{Name: name, Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
				DataPoints: []*metricspb.NumberDataPoint{{TimeUnixNano: ns(at), Value: &metricspb.NumberDataPoint_AsInt{AsInt: v}}}}}}
		}
		backend := &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("k8s.namespace.name", "shop"), str("k8s.pod.name", "cache-backend-0"),
			str("k8s.node.name", "node-a"), str("k8s.statefulset.name", "cache-backend"), str("k8s.container.name", "redis"),
			str("k8s.container.status.last_terminated_reason", "OOMKilled"), str("ikhnos.cluster.id", clusterID), str("ikhnos.source", "k8s-cluster")}}
		rms = append(rms, &metricspb.ResourceMetrics{Resource: backend, ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{
			gauge("k8s.pod.phase", 2), gauge("k8s.container.restarts", int64(2+round)),
		}}}})
		if _, err := colmetrics.NewMetricsServiceClient(conn).Export(ctx, &colmetrics.ExportMetricsServiceRequest{ResourceMetrics: rms}); err != nil {
			t.Fatalf("the gateway refused the metrics: %v", err)
		}
	}
	return s
}

// sendHeartbeat sends one span, one log line and one gauge point of the frontend, outside the trace the checks read.
func sendHeartbeat(t *testing.T, ctx context.Context, conn *grpc.ClientConn) {
	t.Helper()
	now := time.Now()
	if _, err := coltrace.NewTraceServiceClient(conn).Export(ctx, &coltrace.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource: frontend.resource("otlp"), ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{{TraceId: randomID(16),
			SpanId: randomID(8), Name: "GET /healthz", StartTimeUnixNano: ns(now), EndTimeUnixNano: ns(now.Add(time.Millisecond))}}}}}}}); err != nil {
		t.Fatalf("the gateway refused a span: %v", err)
	}
	if _, err := collogs.NewLogsServiceClient(conn).Export(ctx, &collogs.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{
		Resource: frontend.resource("container-logs"), ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{{TimeUnixNano: ns(now),
			Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "healthz ok"}}}}}}}}}); err != nil {
		t.Fatalf("the gateway refused a log line: %v", err)
	}
	if _, err := colmetrics.NewMetricsServiceClient(conn).Export(ctx, &colmetrics.ExportMetricsServiceRequest{ResourceMetrics: []*metricspb.ResourceMetrics{{
		Resource: frontend.resource("otlp"), ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{{Name: "app.queue.depth",
			Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{DataPoints: []*metricspb.NumberDataPoint{{TimeUnixNano: ns(now),
				Value: &metricspb.NumberDataPoint_AsDouble{AsDouble: 1}}}}}}}}}}}}); err != nil {
		t.Fatalf("the gateway refused a metric point: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

// eventually retries fn until it reports nothing missing or the deadline passes, then fails with what was last missing.
// The stores take what the gateway sends at once, but the gateway batches for up to central.batch.timeout (5 s) first.
func eventually(t *testing.T, what string, within time.Duration, fn func() string) {
	t.Helper()
	began := time.Now()
	deadline := began.Add(within)
	for {
		missing := fn()
		if missing == "" {
			t.Logf("%s after %s", what, time.Since(began).Round(100*time.Millisecond))
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: still %s after %s", what, missing, within)
		}
		time.Sleep(time.Second)
	}
}

func TestFusionEndToEnd(t *testing.T) {
	bins := needBinaries(t)
	began := time.Now()
	st := startStack(t, bins, "central.orgId="+orgID)
	t.Logf("the gateway and the stores are ready after %s", time.Since(began).Round(100*time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	conn, err := grpc.NewClient(st.gateway, grpc.WithTransportCredentials(credentials.NewTLS(st.client)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s := sendTelemetry(t, ctx, conn)

	t.Run("the gateway refuses a sender with no client certificate", func(t *testing.T) {
		anon, err := grpc.NewClient(st.gateway, grpc.WithTransportCredentials(credentials.NewTLS(st.anonymous)))
		if err != nil {
			t.Fatal(err)
		}
		defer anon.Close()
		cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
		defer ccancel()
		_, err = coltrace.NewTraceServiceClient(anon).Export(cctx, &coltrace.ExportTraceServiceRequest{})
		if err == nil {
			t.Fatal("an export with no client certificate was accepted")
		}
	})

	c := &fusionapi.Client{Prometheus: st.prometheus, Loki: st.loki, Tempo: st.tempo}
	all := fusionapi.AllSignals()
	window := fusionapi.TimeRange{From: s.start.Add(-10 * time.Minute), To: time.Now().Add(5 * time.Minute)}

	// Wait for each store to have what was sent, through the API, before anything is asserted about it.
	eventually(t, "Tempo has the trace", 60*time.Second, func() string {
		tr, err := c.Trace(ctx, all, s.traceID)
		if err != nil {
			return err.Error()
		}
		if tr.SpanCount < 4 {
			return "fewer than 4 spans"
		}
		return ""
	})
	eventually(t, "Loki has the lines", 60*time.Second, func() string {
		es, _, err := c.Logs(ctx, all, fusionapi.LogFilter{Cluster: clusterID}, window, 100)
		if err != nil {
			return err.Error()
		}
		if len(es) < 5 {
			return "fewer than 5 lines"
		}
		return ""
	})
	// Both rounds of samples: the counters at their second value (the two rounds may reach the gateway's batch apart).
	eventually(t, "Prometheus has the series", 60*time.Second, func() string {
		ss, _, err := c.MetricRange(ctx, all, fusionapi.MetricFilter{Cluster: clusterID, NameRegex: "http_server_requests_total|jobs_processed_total"},
			window, 15*time.Second, 100)
		if err != nil {
			return err.Error()
		}
		done := 0
		for _, m := range ss {
			if m.Last != nil && (*m.Last == 200 || *m.Last == 12) {
				done++
			}
		}
		if done < 4 {
			return fmt.Sprintf("%d of the 4 counters at their last value", done)
		}
		return ""
	})

	t.Run("trace", func(t *testing.T) { checkTrace(t, ctx, c, s) })
	t.Run("fused", func(t *testing.T) { checkFused(t, ctx, c, s) })
	t.Run("labels", func(t *testing.T) { checkLabels(t, ctx, c, s, window) })
	t.Run("scope", func(t *testing.T) { checkScope(t, ctx, c, s, window) })
	t.Run("application", func(t *testing.T) { checkApplication(t, ctx, c, s, window) })
	t.Run("search", func(t *testing.T) { checkSearch(t, ctx, c, s, window) })
	t.Run("traffic", func(t *testing.T) { checkTraffic(t, ctx, c, conn) })
	t.Run("lists", func(t *testing.T) { checkLists(t, ctx, c, s, window) })
	t.Run("dashboards", func(t *testing.T) { checkDashboards(t, st) })
	t.Run("measures", func(t *testing.T) { checkMeasures(t, ctx, c, st, s) })
	t.Run("events and kernel lines", func(t *testing.T) { checkEventsAndKernel(t, ctx, c, s) })
	t.Run("dependencies", func(t *testing.T) { checkDependencies(t, ctx, c, s) })
}

// sendGoGRPCCall sends a trace of one call from frontend to checkout as OpenTelemetry's Go gRPC instrumentation records it
// when the callee's pod is dead: a client span naming the callee only by the gRPC service folded into rpc.method, a
// ClusterIP and a port (no peer.service, no rpc.service, no DNS name), its status an error, and nothing under it.
func sendGoGRPCCall(t *testing.T, ctx context.Context, st *stack) {
	t.Helper()
	conn, err := grpc.NewClient(st.gateway, grpc.WithTransportCredentials(credentials.NewTLS(st.client)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	start := time.Now().Add(-2 * time.Second)
	call := &tracepb.Span{TraceId: randomID(16), SpanId: randomID(8), Name: "hipstershop.CheckoutService/PlaceOrder", Kind: tracepb.Span_SPAN_KIND_CLIENT,
		StartTimeUnixNano: ns(start), EndTimeUnixNano: ns(start.Add(3 * time.Millisecond)),
		Status: &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "connection refused"},
		Attributes: []*commonpb.KeyValue{str("rpc.method", "hipstershop.CheckoutService/PlaceOrder"), str("rpc.system.name", "grpc"),
			str("rpc.response.status_code", "UNAVAILABLE"), str("server.address", "10.43.49.123"),
			{Key: "server.port", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 5050}}}}}
	if _, err := coltrace.NewTraceServiceClient(conn).Export(ctx, &coltrace.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{
		{Resource: frontend.resource("otlp"), ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{call}}}},
	}}); err != nil {
		t.Fatalf("the gateway refused the trace: %v", err)
	}
}
