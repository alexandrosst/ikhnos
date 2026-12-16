package fusionapi

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// historyExtras is fakeExtras that keeps the landscape's history: the topology of a moment, and the moments it was asked for.
type historyExtras struct {
	*fakeExtras
	past  *TopologyView
	mu    sync.Mutex
	asked []time.Time
}

func (h *historyExtras) TopologyAsOf(_ context.Context, at time.Time) (*TopologyView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, at)
	return h.past, nil
}

// depsView is the boutique as the topology saw it when the trace ran: checkoutservice calls emailservice and cartservice (in
// the trace, inferred: they sent no span) and productcatalogservice (in the trace, with spans); cartservice calls redis-cart;
// productcatalogservice calls postgres; frontend calls checkoutservice, the trace's root. A link gone quiet, DNS and an
// external address are not dependencies, nor is a service in a namespace the caller may not see.
func depsView() *TopologyView {
	v := boutiqueView()
	v.At = time.Date(2026, 10, 5, 11, 29, 30, 0, time.UTC)
	v.Services = append(v.Services,
		TopoService{ID: "redis", Name: "redis-cart", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		TopoService{ID: "pg", Name: "postgres", Namespace: "boutique", Cluster: "cl-1", Kind: "StatefulSet"},
		TopoService{ID: "fe", Name: "frontend", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		TopoService{ID: "old", Name: "legacy", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"},
		TopoService{ID: "dns", Name: "coredns", Namespace: "kube-system", Cluster: "cl-1", Kind: "Deployment"},
		TopoService{ID: "vault", Name: "vault", Namespace: "secrets", Cluster: "cl-1", Kind: "Deployment"},
	)
	v.Links = append(v.Links,
		TopoLink{From: "cart", To: "redis", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 6379},
		TopoLink{From: "catalog", To: "pg", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 5432},
		TopoLink{From: "fe", To: "checkout", FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 5050},
		TopoLink{From: "checkout", To: "old", FromKind: "service", ToKind: "service", Stale: true},
		TopoLink{From: "checkout", To: "dns", FromKind: "service", ToKind: "service", Noise: "dns"},
		TopoLink{From: "checkout", To: "x-1", FromKind: "service", ToKind: "external", Port: 443},
		TopoLink{From: "checkout", To: "vault", FromKind: "service", ToKind: "service"},
	)
	return v
}

// depsTempo answers the trace, and a search for a service's own traces: frontend sends some, the others none.
func depsTempo(searched *[]string, mu *sync.Mutex) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/search") {
			writeJSON(w, boutiqueTrace())
			return
		}
		q := r.Form.Get("q")
		mu.Lock()
		*searched = append(*searched, q)
		mu.Unlock()
		hits := []any{}
		if strings.Contains(q, `resource.service.name = "frontend"`) {
			hits = append(hits, map[string]any{"traceID": "11111111111111111111111111111111", "rootServiceName": "frontend",
				"rootTraceName": "GET /", "startTimeUnixNano": "1791199700000000000", "durationMs": 12,
				"spanSet": map[string]any{"matched": 1, "spans": []any{map[string]any{"startTimeUnixNano": "1791199700000000000", "durationNanos": "12000000",
					"attributes": []any{kv("service.name", "frontend"), kv("k8s.namespace.name", "boutique"), kv("ikhnos.cluster.id", "cl-1")}}}}})
		}
		writeJSON(w, map[string]any{"traces": hits})
	}
}

// depsProm answers redis-cart's pod, for the pods of the dependencies, and a figure for it, at the trace's time.
func depsProm(queries *[]string, mu *sync.Mutex) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.Form.Get("query")
		mu.Lock()
		*queries = append(*queries, q)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/series") {
			writeJSON(w, map[string]any{"status": "success", "data": []any{map[string]string{"__name__": "k8s_pod_phase",
				"ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "boutique", "k8s_deployment_name": "redis-cart",
				"k8s_pod_name": "redis-cart-5d4-q8", "k8s_node_name": "alex-nuc"}}})
			return
		}
		res := []any{}
		if strings.Contains(q, "redis-cart") {
			res = append(res, map[string]any{"metric": map[string]string{"ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "boutique",
				"k8s_pod_name": "redis-cart-5d4-q8", "k8s_deployment_name": "redis-cart", "k8s_node_name": "alex-nuc"},
				"values": []any{[]any{1791199800.0, "0.97"}}})
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": res}})
	}
}

// The services a trace does not show, from the topology as it was when the trace ran: what its uninstrumented services
// called, what called its root, what an instrumented service called with no span for it. Each says how it is tied to the
// trace, the strongest ties first, and its pods are resources every join reaches. No verdict is drawn about them. A caller
// or an untraced dependency that sends traces of its own was not reached by this request, and is left out.
func TestATracesDependenciesAreTheServicesItTalksToThatItDoesNotShow(t *testing.T) {
	f := newFake(t)
	var queries, searched []string
	var mu sync.Mutex
	f.tempo = depsTempo(&searched, &mu)
	f.prom = depsProm(&queries, &mu)
	var lokiQueries []string
	f.loki = func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lokiQueries = append(lokiQueries, r.Form.Get("query"))
		mu.Unlock()
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": []any{}}})
	}
	ex := &historyExtras{fakeExtras: &fakeExtras{view: boutiqueView()}, past: depsView()}
	opts, err := ParseFuseOptions(map[string][]string{ParamInclude: {"dependencies,context_logs,system_logs,k8s_events,measures"}})
	if err != nil {
		t.Fatal(err)
	}
	opts.Extras = ex
	scope := Scope{Signals: Signals, Namespaces: []string{"boutique", "kube-system"}} // not "secrets": vault is not this caller's
	got, err := f.client().FuseTrace(context.Background(), scope, traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sources[SourceDependencies] != SourceOK || got.JoinedBy[SourceDependencies] != JoinTopologyNeighbours {
		t.Fatalf("sources %v, warnings %v", got.Sources, got.Warnings)
	}
	fd := got.Dependencies
	// The topology of the trace's time, asked for its start: the trace is half an hour old.
	if fd.AsOfNow || !fd.TopologyAt.Equal(depsView().At) || len(ex.asked) != 1 || !ex.asked[0].Equal(got.Start) {
		t.Errorf("topology at %v, as of now %v, asked %v", fd.TopologyAt, fd.AsOfNow, ex.asked)
	}
	var names []string
	for _, d := range fd.Entries {
		names = append(names, d.Service)
	}
	// (and, apart, the DNS checkoutservice was seen asking: infrastructure, never asked whether it sends traces)
	if !slices.Equal(names, []string{"redis-cart", "postgres", "coredns"}) || !slices.Equal(fd.TracedElsewhere, []string{"frontend"}) {
		t.Fatalf("dependencies: %v, traced elsewhere %v, warnings %v, searched %v", names, fd.TracedElsewhere, got.Warnings, searched)
	}
	// Asked about frontend and postgres, over the half hour around the trace; never about redis-cart, called by cartservice,
	// which sent no span (its own spans, if any, would be in another trace).
	if len(searched) != 2 || slices.ContainsFunc(searched, func(q string) bool { return strings.Contains(q, "redis-cart") }) {
		t.Errorf("searched: %v", searched)
	}
	redis, pg := fd.Entries[0], fd.Entries[1]
	if redis.Key != "d1" || redis.Case != DepUninstrumented || redis.Strength != "medium" || len(redis.Via) != 1 || redis.Via[0].Port != 6379 ||
		redis.Via[0].Direction != "calls" {
		t.Errorf("redis-cart: %+v", redis)
	}
	if pg.Case != DepUntraced || pg.Strength != "weak" || len(pg.Resources) != 1 {
		t.Errorf("postgres: %+v", pg)
	}
	if dns := fd.Entries[2]; dns.Case != DepInfrastructure || dns.Strength != "weak" || len(dns.Via) != 1 || dns.Via[0].Direction != "calls" {
		t.Errorf("coredns: %+v", dns)
	}
	// redis-cart's pod is a resource, marked as a dependency, and was looked up: its context lines were read.
	var dep *Resource
	for _, r := range got.Resources {
		if r.Dependency != nil && r.Dependency.Of == "d1" {
			dep = r
		}
	}
	if dep == nil || dep.Pod != "redis-cart-5d4-q8" || dep.Node != "alex-nuc" || dep.Looked == nil || !*dep.Looked || !slices.Equal(redis.Resources, []string{dep.Key}) {
		t.Fatalf("redis-cart's resource: %+v", dep)
	}
	// Every part asked for reached it: its context lines, its node's system and kernel lines, the events about its pod and
	// workload, its pod's and workload's figures, taken at the time of the call to cartservice it is tied to.
	lokiHas := func(what string, parts ...string) {
		t.Helper()
		if !slices.ContainsFunc(lokiQueries, func(q string) bool {
			return !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(q, p) })
		}) {
			t.Errorf("no %s read for the dependency: %v", what, lokiQueries)
		}
	}
	// (by its pod alone: an uninstrumented container's lines need not carry its workload's name as their service_name)
	lokiHas("context lines", `k8s_pod_name="redis-cart-5d4-q8"`, `service_name=~".+"`, `trace_id=""`)
	lokiHas("system lines", "alex-nuc", "kube-system")
	lokiHas("Kubernetes events", "redis-cart")
	if got.Measures == nil {
		t.Fatalf("no measures: %v", got.Sources)
	}
	var pm *PodMeasures
	for i, p := range got.Measures.Pods {
		if p.Pod == "redis-cart-5d4-q8" {
			pm = &got.Measures.Pods[i]
		}
	}
	call := time.Date(2026, 10, 5, 11, 30, 0, 3e6, time.UTC) // a4, checkoutservice's call to cartservice
	if pm == nil || !slices.Equal(pm.Resources, []string{dep.Key}) || pm.SpanTime == nil || !pm.SpanTime.From.Equal(call) {
		t.Errorf("the dependency's pod measures: %+v", pm)
	}
	// (the DNS is infrastructure, with its workload's figures too: whether it had its replicas)
	if !slices.ContainsFunc(queries, func(q string) bool {
		return strings.Contains(q, "k8s_deployment_available{") && strings.Contains(q, "coredns")
	}) {
		t.Errorf("the DNS's workload was not read: %v", queries)
	}
	if !slices.ContainsFunc(got.Measures.Workloads, func(w WorkloadMeasures) bool { return w.Name == "redis-cart" }) {
		t.Errorf("no workload measures for the dependency: %+v", got.Measures.Workloads)
	}
	for _, q := range queries {
		if strings.Contains(q, "vault") || strings.Contains(q, "legacy") {
			t.Errorf("a query about what is no dependency: %s", q)
		}
	}

	// A token that sees every namespace: the dependency in a namespace the first could not see is there, and the kernel's
	// lines of the dependencies' nodes are read too.
	mu.Lock()
	lokiQueries = nil
	mu.Unlock()
	opts.Extras = ex
	got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil || !slices.ContainsFunc(got.Dependencies.Entries, func(d TraceDependency) bool { return d.Service == "vault" }) {
		t.Fatalf("every namespace: %v %+v", err, got.Dependencies)
	}
	lokiHas("kernel lines", "alex-nuc", "journald")

	// Not asked for: none of it, and no topology of the past read.
	ex.asked = nil
	got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{ContextLogs: true, Extras: ex})
	if err != nil || got.Dependencies != nil || len(ex.asked) != 0 || slices.ContainsFunc(got.Resources, func(r *Resource) bool { return r.Dependency != nil }) {
		t.Errorf("not asked for: %v %+v %v", err, got.Dependencies, ex.asked)
	}
	// No topology at all: said, and the read goes on.
	got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Dependencies: true})
	if err != nil || got.Sources[SourceDependencies] != SourceUnavailable {
		t.Errorf("no topology: %v %v", err, got.Sources)
	}
	// A token limited to applications: not allowed.
	got, err = f.client().FuseTrace(context.Background(), shopOnly(t), traceHex, FuseOptions{Dependencies: true, Extras: ex})
	if err == nil && got.Sources[SourceDependencies] != SourceNotAllowed {
		t.Errorf("an application token: %v", got.Sources)
	}
}

// A trace that ran a moment ago reads the topology as it is now, and says so.
func TestARecentTracesDependenciesComeFromTheTopologyOfNow(t *testing.T) {
	tr := &Trace{Start: time.Date(2026, 10, 5, 11, 58, 0, 0, time.UTC), End: time.Date(2026, 10, 5, 11, 58, 1, 0, time.UTC)}
	ex := &historyExtras{fakeExtras: &fakeExtras{view: &TopologyView{At: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)}}, past: depsView()}
	v, now, err := dependencyTopology(context.Background(), tr, ex, time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC))
	if err != nil || !now || v != ex.view || len(ex.asked) != 0 {
		t.Errorf("%v %v %v %v", v, now, err, ex.asked)
	}
}

// A recording from long before the trace is further from its time than the topology of now: now's is used, and said.
func TestADependencysTopologyIsTheOneNearestTheTrace(t *testing.T) {
	tr := &Trace{Start: time.Date(2026, 10, 5, 11, 0, 0, 0, time.UTC), End: time.Date(2026, 10, 5, 11, 0, 1, 0, time.UTC)}
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	old := &TopologyView{At: time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)}
	ex := &historyExtras{fakeExtras: &fakeExtras{view: &TopologyView{At: now}}, past: old}
	if v, asNow, _ := dependencyTopology(context.Background(), tr, ex, now); v != ex.view || !asNow {
		t.Errorf("a day-old recording: %v %v", v.At, asNow)
	}
	old.At = time.Date(2026, 10, 5, 10, 58, 0, 0, time.UTC)
	if v, asNow, _ := dependencyTopology(context.Background(), tr, ex, now); v != old || asNow {
		t.Errorf("a recording of two minutes before: %v %v", v.At, asNow)
	}
}

// Past 8 dependencies, the weakest ties are left out, and counted.
func TestATracesDependenciesAreBounded(t *testing.T) {
	f := newFake(t)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": []any{}})
	}
	v := &TopologyView{Services: []TopoService{{ID: "a", Name: "api", Namespace: "ns", Cluster: "c"}}}
	for i := range 12 {
		id := "s" + itoa(int64(i))
		v.Services = append(v.Services, TopoService{ID: id, Name: "db-" + itoa(int64(10+i)), Namespace: "ns", Cluster: "c", Kind: "Deployment"})
		v.Links = append(v.Links, TopoLink{From: "a", To: id, FromKind: "service", ToKind: "service"})
	}
	v.Services = append(v.Services, TopoService{ID: "gw", Name: "zz-gateway", Namespace: "ns", Cluster: "c"})
	v.Links = append(v.Links, TopoLink{From: "gw", To: "a", FromKind: "service", ToKind: "service"})
	tr := &Trace{Start: time.Date(2026, 10, 5, 11, 0, 0, 0, time.UTC), End: time.Date(2026, 10, 5, 11, 0, 1, 0, time.UTC),
		Resources: []*Resource{{Key: "r1", Service: "api", Namespace: "ns", Cluster: "c"}}, Spans: []*Span{{SpanID: "1", Resource: "r1"}}}
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]any{"traces": []any{}}) }
	fd, warns := f.client().findDependencies(context.Background(), AllSignals(), tr, FuseOptions{}, v, false)
	if len(warns) != 0 {
		t.Errorf("warnings: %v", warns)
	}
	if len(fd.Entries) != maxDeps || fd.Omitted != 5 || fd.Entries[0].Service != "zz-gateway" || fd.Entries[1].Service != "db-10" {
		t.Errorf("%d listed, %d omitted, first %+v", len(fd.Entries), fd.Omitted, fd.Entries[0])
	}
	if len(tr.Resources) != 1+maxDeps || tr.Resources[1].Dependency == nil || tr.Resources[1].Key != "r2" {
		t.Errorf("resources: %d", len(tr.Resources))
	}

	// Four of them send traces of their own: left out, and the list is filled from the next ones, asking only about those.
	var mu sync.Mutex
	asked := 0
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		q := r.Form.Get("q")
		mu.Lock()
		asked++
		mu.Unlock()
		hits := []any{}
		for _, n := range []string{"db-10", "db-11", "db-12", "db-13"} {
			if strings.Contains(q, `"`+n+`"`) {
				hits = append(hits, map[string]any{"traceID": "11111111111111111111111111111111", "rootServiceName": n, "startTimeUnixNano": "1791199700000000000", "durationMs": 1})
			}
		}
		writeJSON(w, map[string]any{"traces": hits})
	}
	tr.Resources = tr.Resources[:1]
	fd, _ = f.client().findDependencies(context.Background(), AllSignals(), tr, FuseOptions{}, v, false)
	var names []string
	for _, d := range fd.Entries {
		names = append(names, d.Service)
	}
	if !slices.Equal(names, []string{"zz-gateway", "db-14", "db-15", "db-16", "db-17", "db-18", "db-19", "db-20"}) ||
		!slices.Equal(fd.TracedElsewhere, []string{"db-10", "db-11", "db-12", "db-13"}) || fd.Omitted != 1 || asked != 12 {
		t.Errorf("%v, traced elsewhere %v, omitted %d, asked %d", names, fd.TracedElsewhere, fd.Omitted, asked)
	}
}

// Narrowed to an application, the dependencies of its services are kept with them (and are no part of its warnings); those of
// the services outside it are not looked up.
func TestADependencyIsKeptWithTheApplicationsServicesItIsTiedTo(t *testing.T) {
	f := newFake(t)
	var queries, searched []string
	var mu sync.Mutex
	f.tempo = depsTempo(&searched, &mu)
	f.prom = depsProm(&queries, &mu)
	f.loki = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": []any{}}})
	}
	// The application holds productcatalogservice alone: postgres (its dependency) is looked up, redis-cart (cartservice's) is not.
	app := AppGroup{ID: "app-cat", Name: "catalog", Members: []AppMember{{Name: "productcatalogservice", Namespace: "boutique", Cluster: "cl-1", Kind: "Deployment"}}}
	ex := &historyExtras{fakeExtras: &fakeExtras{view: boutiqueView(), groups: []AppGroup{app}}, past: depsView()}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Dependencies: true, ContextLogs: true,
		Extras: ex, Applications: []AppGroup{app}, Application: &app})
	if err != nil {
		t.Fatal(err)
	}
	looked := map[string]bool{}
	for _, r := range got.Resources {
		if r.Dependency != nil {
			looked[r.Service] = r.Looked != nil && *r.Looked
		}
	}
	if !looked["postgres"] || looked["redis-cart"] {
		t.Errorf("looked up: %v", looked)
	}
	for _, w := range got.Warnings {
		if strings.Contains(w, "postgres") || strings.Contains(w, "redis-cart") || strings.Contains(w, "frontend") {
			t.Errorf("a warning about a dependency: %s", w)
		}
	}
}

// A caller whose own traces cannot be searched for is kept, and the warning says so.
func TestADependencyWhoseTracesCannotBeCheckedIsKept(t *testing.T) {
	f := newFake(t)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": []any{}})
	}
	f.tempo = func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusServiceUnavailable) }
	v := &TopologyView{Services: []TopoService{{ID: "a", Name: "api", Namespace: "ns", Cluster: "c"}, {ID: "gw", Name: "gateway", Namespace: "ns", Cluster: "c"}},
		Links: []TopoLink{{From: "gw", To: "a", FromKind: "service", ToKind: "service"}}}
	tr := &Trace{Start: time.Date(2026, 10, 5, 11, 0, 0, 0, time.UTC), End: time.Date(2026, 10, 5, 11, 0, 1, 0, time.UTC),
		Resources: []*Resource{{Key: "r1", Service: "api", Namespace: "ns", Cluster: "c"}}, Spans: []*Span{{SpanID: "1", Resource: "r1"}}}
	fd, warns := f.client().findDependencies(context.Background(), AllSignals(), tr, FuseOptions{}, v, false)
	if len(fd.Entries) != 1 || fd.Entries[0].Case != DepCaller || len(warns) != 1 || !strings.Contains(warns[0], "could not be checked") {
		t.Errorf("%+v %v", fd.Entries, warns)
	}
}
