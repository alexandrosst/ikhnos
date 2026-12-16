package fusionapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// boutiqueTrace is the shape of the memory_leak trace: checkoutservice calls EmailService, whose pod was dead before any
// handler ran (an error, and no span under it), and CartService, which has no tracing (no span under it either). The calls
// name the services' ClusterIPs only, and the gRPC method. It also calls productcatalogservice, which answers.
func boutiqueTrace() map[string]any {
	span := func(id, parent, name, kind string, start int64, code string, attrs ...map[string]any) map[string]any {
		return map[string]any{"traceId": traceHex, "spanId": id, "parentSpanId": parent, "name": name, "kind": kind,
			"startTimeUnixNano": json.Number(itoa(start)), "endTimeUnixNano": json.Number(itoa(start + 5e6)),
			"attributes": attrs, "status": map[string]any{"code": code}}
	}
	intKV := func(k string, v int) map[string]any {
		return map[string]any{"key": k, "value": map[string]any{"intValue": itoa(int64(v))}}
	}
	base := time.Date(2026, 10, 5, 11, 30, 0, 0, time.UTC).UnixNano()
	res := func(svc, pod string) map[string]any {
		return map[string]any{"attributes": []any{kv("service.name", svc), kv("k8s.namespace.name", "boutique"), kv("k8s.pod.name", pod),
			kv("k8s.deployment.name", svc), kv("ikhnos.cluster.id", "cl-1")}}
	}
	return map[string]any{"trace": map[string]any{"resourceSpans": []any{
		map[string]any{"resource": res("checkoutservice", "checkoutservice-1"), "scopeSpans": []any{map[string]any{"spans": []any{
			span("00000000000000a1", "", "hipstershop.CheckoutService/PlaceOrder", "SPAN_KIND_SERVER", base, "STATUS_CODE_UNSET"),
			span("00000000000000a2", "00000000000000a1", "hipstershop.EmailService/SendOrderConfirmation", "SPAN_KIND_CLIENT", base+1e6, "STATUS_CODE_ERROR",
				kv("rpc.method", "hipstershop.EmailService/SendOrderConfirmation"), kv("server.address", "10.43.114.65"), intKV("server.port", 5000)),
			span("00000000000000a3", "00000000000000a1", "hipstershop.EmailService/SendOrderConfirmation", "SPAN_KIND_CLIENT", base+2e6, "STATUS_CODE_ERROR",
				kv("rpc.method", "hipstershop.EmailService/SendOrderConfirmation"), kv("server.address", "10.43.114.65"), intKV("server.port", 5000)),
			span("00000000000000a4", "00000000000000a1", "hipstershop.CartService/GetCart", "SPAN_KIND_CLIENT", base+3e6, "STATUS_CODE_UNSET",
				kv("rpc.method", "hipstershop.CartService/GetCart"), kv("server.address", "10.43.250.231"), intKV("server.port", 7070)),
			span("00000000000000a5", "00000000000000a1", "hipstershop.ProductCatalogService/GetProduct", "SPAN_KIND_CLIENT", base+4e6, "STATUS_CODE_UNSET",
				kv("rpc.method", "hipstershop.ProductCatalogService/GetProduct"), kv("server.address", "10.43.1.1"), intKV("server.port", 3550)),
			span("00000000000000a6", "00000000000000a1", "POST", "SPAN_KIND_CLIENT", base+4e6, "STATUS_CODE_UNSET",
				kv("server.address", "10.43.9.9"), intKV("server.port", 9999)),
		}}}},
		map[string]any{"resource": res("productcatalogservice", "productcatalogservice-1"), "scopeSpans": []any{map[string]any{"spans": []any{
			span("00000000000000b1", "00000000000000a5", "hipstershop.ProductCatalogService/GetProduct", "SPAN_KIND_SERVER", base+4e6, "STATUS_CODE_UNSET"),
		}}}},
	}}}
}

func boutiqueView() *TopologyView {
	return &TopologyView{Services: []TopoService{
		{ID: "checkout", Name: "checkoutservice", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		{ID: "email", Name: "emailservice", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		{ID: "cart", Name: "cartservice", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		{ID: "catalog", Name: "productcatalogservice", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		{ID: "email-elsewhere", Name: "emailservice", Namespace: "other", Cluster: "cl-1", Kind: "Deployment"},
	}, Links: []TopoLink{
		{From: "checkout", To: "email", FromKind: "service", ToKind: "service", Port: 5000},
		{From: "checkout", To: "cart", FromKind: "service", ToKind: "service", Port: 7070},
	}}
}

// The services a trace called that sent no span are resources of the trace, inferred from the calls: the one that died
// mid-request gets its pod's figures, last lines and measures like any other, and its calls point to it.
func TestTheServicesATraceCalledThatSentNoSpanAreJoinedToo(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, boutiqueTrace()) }
	var sels []string
	var mu sync.Mutex // (the stores are asked from several reads at once)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/series") {
			mu.Lock()
			sels = append(sels, r.Form["match[]"]...)
			mu.Unlock()
			writeJSON(w, map[string]any{"status": "success", "data": []any{
				map[string]string{"__name__": "k8s_pod_phase", "ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "boutique",
					"k8s_deployment_name": "emailservice", "k8s_pod_name": "emailservice-7d9-x2", "k8s_node_name": "alex-nuc"},
				map[string]string{"__name__": "k8s_pod_memory_working_set_bytes", "ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "boutique",
					"k8s_deployment_name": "emailservice", "k8s_pod_name": "emailservice-7d9-x2"},
			}})
			return
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	var lokiQueries []string
	f.loki = func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lokiQueries = append(lokiQueries, r.Form.Get("query"))
		mu.Unlock()
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": []any{}}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex,
		FuseOptions{ContextLogs: true, Measures: []string{MeasurePod, MeasureWorkload}, Extras: &fakeExtras{view: boutiqueView()}})
	if err != nil {
		t.Fatal(err)
	}
	var email, cart *Resource
	for _, r := range got.Resources {
		switch {
		case r.Service == "emailservice":
			email = r
		case r.Service == "cartservice":
			cart = r
		case r.Inferred != nil:
			t.Errorf("an inferred resource for %s, which answered with spans of its own", r.Service)
		}
	}
	if email == nil || cart == nil {
		t.Fatalf("resources: %+v", got.Resources)
	}
	if email.Pod != "emailservice-7d9-x2" || email.Node != "alex-nuc" || email.Namespace != "boutique" || email.Inferred == nil ||
		!slices.Equal(email.Inferred.Calls, []string{"00000000000000a2", "00000000000000a3"}) ||
		!slices.Equal(email.Inferred.By, []string{InferredRPC, InferredTopologyPort}) || email.Workload() != "emailservice" {
		t.Errorf("emailservice: %+v %+v", email, email.Inferred)
	}
	if cart.Pod != "" || !strings.Contains(cart.Inferred.Note, "No pod of it was found") {
		t.Errorf("cartservice, with no pod in the window: %+v %+v", cart, cart.Inferred)
	}
	for _, sp := range got.Spans {
		if sp.SpanID == "00000000000000a2" && !slices.Equal(sp.Callees, []string{email.Key}) {
			t.Errorf("the failed call points to %v", sp.Callees)
		}
	}
	// Its last lines are read by its pod, its pod and workload measured.
	if !slices.ContainsFunc(lokiQueries, func(q string) bool { return strings.Contains(q, `"emailservice-7d9-x2"`) }) {
		t.Errorf("no context lines read for the dead pod: %v", lokiQueries)
	}
	if got.Measures == nil || !slices.ContainsFunc(sels, func(s string) bool { return strings.Contains(s, `k8s_deployment_name="emailservice"`) }) {
		t.Errorf("measures %+v; pods asked for by %v", got.Measures, sels)
	}
	// The call that names nothing ikhnos knows is said to have no callee.
	if !slices.ContainsFunc(got.Warnings, func(w string) bool {
		return strings.Contains(w, "callees: 1 call(s)") && strings.Contains(w, "00000000000000a6")
	}) {
		t.Errorf("warnings: %v", got.Warnings)
	}

	// A token that may not see the namespace is not told of the service, nor that a call went unnamed there.
	got, err = f.client().FuseTrace(context.Background(), Scope{Signals: Signals, Namespaces: []string{"elsewhere"}}, traceHex,
		FuseOptions{ContextLogs: true, Extras: &fakeExtras{view: boutiqueView()}})
	if err == nil && slices.ContainsFunc(got.Resources, func(r *Resource) bool { return r.Inferred != nil }) {
		t.Errorf("a token of another namespace sees %+v", got.Resources)
	}
	// A read that joins nothing to the resources infers nothing.
	got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Logs: true, Extras: &fakeExtras{view: boutiqueView()}})
	if err != nil || slices.ContainsFunc(got.Resources, func(r *Resource) bool { return r.Inferred != nil }) {
		t.Errorf("logs only: %v %+v", err, got.Resources)
	}
}

func TestACalleeIsNamedByWhatTheCallSays(t *testing.T) {
	caller := &Resource{Key: "r1", Service: "checkout", Namespace: "shop", Cluster: "cl-1"}
	call := func(attrs map[string]any) *Span {
		return &Span{SpanID: "s1", Kind: "client", Resource: "r1", Attributes: attrs}
	}
	for _, c := range []struct {
		attrs        map[string]any
		name, ns, by string
	}{
		{map[string]any{"peer.service": "ledger"}, "ledger", "shop", InferredPeerService},
		{map[string]any{"server.address": "payments.billing.svc.cluster.local"}, "payments", "billing", InferredServerAddress},
		{map[string]any{"server.address": "email:8080"}, "email", "shop", InferredServerAddress},
		{map[string]any{"url.full": "http://quotes.shop:8090/quote"}, "quotes", "shop", InferredURL},
		{map[string]any{"server.address": "10.43.1.2"}, "", "", ""},
		{map[string]any{"server.address": "api.stripe.com"}, "", "", ""},
		{map[string]any{"rpc.method": "hipstershop.EmailService/Send"}, "", "", ""}, // the gRPC service needs the topology
	} {
		got := identifyCallee(call(c.attrs), caller, nil)
		if (got == nil) != (c.name == "") || got != nil && (got.name != c.name || got.namespace != c.ns || got.by[0] != c.by || got.checked) {
			t.Errorf("%v: %+v", c.attrs, got)
		}
	}
	for _, c := range []struct{ name, rpc string }{{"emailservice", "EmailService"}, {"email-service", "EmailService"}, {"email", "EmailService"}, {"cart", "CartService"}} {
		if !sameService(c.name, c.rpc) {
			t.Errorf("%s is %s", c.name, c.rpc)
		}
	}
	if sameService("emailsender", "EmailService") || sameService("service", "Service") {
		t.Error("too loose a match")
	}
	if rpcService("", "/hipstershop.ProductCatalogService/ListProducts") != "ProductCatalogService" || rpcService("oteldemo.CartService", "") != "CartService" {
		t.Error("rpcService")
	}
}

// In a mesh of clusters a call can go to a multi-cluster Service: the caller's cluster answers for a workload that runs in
// another. The callee is the one service of that name elsewhere (two would be a guess), and the call crossed the link between
// the two clusters, whose figures the measures then read.
func TestACalleeInAnotherClusterIsFoundAndItsLinkMeasured(t *testing.T) {
	checkout := &Resource{Key: "r1", Service: "checkoutservice", Namespace: "boutique", Cluster: "cl-a"}
	tr := &Trace{Start: time.Unix(1790000000, 0), End: time.Unix(1790000001, 0), Resources: []*Resource{checkout}, Spans: []*Span{
		{SpanID: "s1", Kind: "server", Resource: "r1", Start: time.Unix(1790000000, 0), End: time.Unix(1790000001, 0)},
		{SpanID: "s2", ParentSpanID: "s1", Kind: "client", Resource: "r1", Start: time.Unix(1790000000, 0), End: time.Unix(1790000000, 5e8),
			Status: "error", Attributes: map[string]any{"rpc.method": "hipstershop.EmailService/SendOrderConfirmation", "server.address": "10.43.114.65"}},
	}}
	view := &TopologyView{Services: []TopoService{
		{ID: "checkout", Name: "checkoutservice", Namespace: "boutique", Cluster: "cl-a", Kind: "Deployment"},
		{ID: "email", Name: "emailservice", Namespace: "boutique", Cluster: "cl-b", Kind: "Deployment"},
	}, At: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
	if unknown := inferCallees(tr, AllSignals(), view, nil); len(unknown) != 0 || len(tr.Resources) != 2 {
		t.Fatalf("unknown %v, resources %+v", unknown, tr.Resources)
	}
	email := tr.Resources[1]
	if email.Cluster != "cl-b" || !strings.Contains(email.Inferred.Note, "another cluster") ||
		!strings.Contains(email.Inferred.Note, "checked against ikhnos's topology as of 2026-12-16T09:00:00Z") {
		t.Errorf("emailservice: %+v %+v", email, email.Inferred)
	}
	links := measurePlaces(MeasureLinks, tr, tr.Resources)
	if len(links) != 1 || links[0].keys[lblLinkCluster] != "cl-a" || links[0].keys[lblLinkPeer] != "cl-b" || links[0].calls != 1 {
		t.Errorf("links: %+v", links)
	}

	// Two of that name in other clusters, and none in the caller's: a guess, so none.
	view.Services = append(view.Services, TopoService{ID: "email-c", Name: "emailservice", Namespace: "boutique", Cluster: "cl-c"})
	tr.Resources = tr.Resources[:1]
	tr.Spans[1].Callees = nil
	if unknown := inferCallees(tr, AllSignals(), view, nil); len(unknown) != 1 || len(tr.Resources) != 1 {
		t.Errorf("two candidates: unknown %v, resources %+v", unknown, tr.Resources)
	}
}

// A copy of the workload left off in the caller's cluster (scaled to zero, while another cluster runs it behind a
// multi-cluster Service) cannot have answered the call: it counts as absent, and the one that runs is named. Only when none
// of them wants a replica anywhere does the caller's own count again.
func TestACalleeScaledToZeroInTheCallersClusterIsTheOneThatRuns(t *testing.T) {
	caller := &Resource{Key: "r1", Service: "checkoutservice", Namespace: "boutique", Cluster: "cl-a"}
	call := &Span{SpanID: "s2", Kind: "client", Resource: "r1", Status: "error",
		Attributes: map[string]any{"rpc.method": "hipstershop.EmailService/SendOrderConfirmation", "server.address": "emailservice"}}
	email := func(cluster string, replicas int) TopoService {
		return TopoService{ID: "email-" + cluster, Name: "emailservice", Namespace: "boutique", Cluster: cluster, Kind: "Deployment", Replicas: replicas}
	}
	for _, c := range []struct {
		why      string
		services []TopoService
		want     string // the cluster named, "" for none
	}{
		{"the caller's copy is scaled to zero, cl-b runs it", []TopoService{email("cl-a", 0), email("cl-b", 1), email("cl-c", 0)}, "cl-b"},
		{"the caller's runs", []TopoService{email("cl-a", 2), email("cl-b", 1)}, "cl-a"},
		{"two others run it: a guess", []TopoService{email("cl-a", 0), email("cl-b", 1), email("cl-c", 3)}, ""},
		{"none runs anywhere: the caller's", []TopoService{email("cl-a", 0), email("cl-b", 0)}, "cl-a"},
	} {
		view := &TopologyView{Services: append([]TopoService{{ID: "checkout", Name: "checkoutservice", Namespace: "boutique", Cluster: "cl-a", Replicas: 1}}, c.services...)}
		got := identifyCallee(call, caller, newTopoIndex(view))
		switch {
		case c.want == "" && got != nil:
			t.Errorf("%s: named %+v", c.why, got)
		case c.want != "" && (got == nil || got.cluster != c.want || got.elsewhere != (c.want != "cl-a")):
			t.Errorf("%s: %+v, want %s", c.why, got, c.want)
		}
	}
}
