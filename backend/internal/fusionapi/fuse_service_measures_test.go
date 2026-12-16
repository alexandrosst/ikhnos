package fusionapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// tempoRate is a series of Tempo's metrics answer: a rate by status, at the trace's minute, with the labels given (a value
// of zero is left out, as Tempo does).
func tempoRate(labels map[string]string, values ...float64) map[string]any {
	var ls []any
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range labels {
			if !yield(k) {
				return
			}
		}
	}) {
		ls = append(ls, map[string]any{"key": k, "value": map[string]any{"stringValue": labels[k]}})
	}
	var samples []any
	base := int64(1791199800000) // 2026-10-05 11:30 UTC, in ms
	for i, v := range values {
		s := map[string]any{"timestampMs": strconv.FormatInt(base+int64(i)*15000, 10)}
		if v != 0 {
			s["value"] = v
		}
		samples = append(samples, s)
	}
	return map[string]any{"labels": ls, "samples": samples}
}

// The services of a trace get their requests and their callers' calls, with the share of each that did not end in an error:
// checkoutservice handled 3 requests a second, one in four of them failing at the trace's time; emailservice, which died
// mid-request and sent no span, handled none, and its callers' calls to it all failed.
func TestEachServiceOfATraceHasItsRequestsAndItsCallersCalls(t *testing.T) {
	f := newFake(t)
	var mu sync.Mutex
	var asked []string
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/metrics/query_range") {
			writeJSON(w, boutiqueTrace())
			return
		}
		q := r.Form.Get("q")
		mu.Lock()
		asked = append(asked, q)
		mu.Unlock()
		if r.Form.Get("step") == "" || r.Form.Get("start") == "" || r.Form.Get("end") == "" {
			t.Errorf("a metrics query without its range: %v", r.Form)
		}
		svc := func(name, status string) map[string]string {
			return map[string]string{"resource.service.name": name, "resource.k8s.namespace.name": "boutique", "resource.ikhnos.cluster.id": "cl-1", "status": status}
		}
		var series []any
		switch {
		case strings.HasPrefix(q, "{ kind = server"):
			series = []any{tempoRate(svc("checkoutservice", "unset"), 2, 2.25, 3), tempoRate(svc("checkoutservice", "error"), 0, 0.75, 0),
				tempoRate(svc("productcatalogservice", "unset"), 1, 1, 1)}
		case strings.HasPrefix(q, "{ nestedSetParent < 0"):
			series = []any{tempoRate(svc("checkoutservice", "unset"), 1, 0.5, 1), tempoRate(svc("checkoutservice", "error"), 0, 0.5, 0)}
		case strings.HasPrefix(q, "{ kind = server && ((resource.k8s.pod.name"):
			pod := func(name, status string) map[string]string {
				return map[string]string{"resource.k8s.pod.name": name, "resource.k8s.namespace.name": "boutique", "resource.ikhnos.cluster.id": "cl-1", "status": status}
			}
			series = []any{tempoRate(pod("checkoutservice-1", "unset"), 2, 2, 2), tempoRate(pod("productcatalogservice-1", "unset"), 1, 0, 0),
				tempoRate(pod("productcatalogservice-1", "error"), 1, 2, 0)}
		case strings.Contains(q, `span.peer.service = "emailservice"`):
			series = []any{tempoRate(map[string]string{"status": "error"}, 0, 0.5, 0.5)}
		case strings.Contains(q, `span.peer.service = "checkoutservice"`):
			series = []any{tempoRate(map[string]string{"status": "unset"}, 1, 1, 1)}
		}
		writeJSON(w, map[string]any{"series": series})
	}
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": []any{}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Measures: []string{MeasureService}, Extras: &fakeExtras{view: boutiqueView()}})
	if err != nil {
		t.Fatal(err)
	}
	fm := got.Measures
	if fm == nil || got.Sources[SourceMeasures] != SourceOK {
		t.Fatalf("%v %v", got.Sources, got.Warnings)
	}
	by := map[string]ServiceMeasures{}
	for _, s := range fm.Services {
		by[s.Service] = s
	}
	measure := func(s, id string) *Measure {
		for i, m := range by[s].Measures {
			if m.ID == id {
				return &by[s].Measures[i]
			}
		}
		return nil
	}
	co := measure("checkoutservice", "service.requests")
	cs := measure("checkoutservice", "service.request_success")
	if co == nil || cs == nil || *co.Series[0].Max != 3 || len(co.Series[0].Points) != 3 {
		t.Fatalf("checkoutservice: %+v", by["checkoutservice"])
	}
	// The share over the window is of all its requests (7.25 of 8 succeeded), not the mean of the three points.
	if a := *cs.Series[0].Avg; a != 7.25/8 || *cs.Series[0].Min != 0.75 || cs.Unit != unitRatio {
		t.Errorf("checkoutservice's share: %+v", cs.Series[0])
	}
	if cs.Query != `{ kind = server && resource.service.name = "checkoutservice" && resource.k8s.namespace.name = "boutique" && resource.ikhnos.cluster.id = "cl-1" } | rate() by (status)` {
		t.Errorf("its query: %s", cs.Query)
	}
	if c := measure("checkoutservice", "service.call_success"); c == nil || *c.Series[0].Avg != 1 {
		t.Errorf("checkoutservice's callers: %+v", c)
	}
	// emailservice: no request of its own, every call to it failed; and the minute with no call to it has no share.
	if measure("emailservice", "service.requests") != nil {
		t.Errorf("emailservice handled requests: %+v", by["emailservice"])
	}
	es := measure("emailservice", "service.call_success")
	if es == nil || *es.Series[0].Avg != 0 || len(es.Series[0].Points) != 2 || !strings.Contains(es.Query, `span.rpc.method =~ "^/?(.+\\.)?(?i:email_?(service)?)/.+$"`) ||
		!strings.Contains(es.Query, `(resource.service.name = "checkoutservice" && resource.k8s.namespace.name = "boutique" && resource.ikhnos.cluster.id = "cl-1" && span.server.port = 5000)`) {
		t.Errorf("emailservice's callers: %+v", es)
	}
	if !slices.Contains(by["emailservice"].Resources, "r3") && len(by["emailservice"].Resources) == 0 {
		t.Errorf("emailservice's resources: %v", by["emailservice"].Resources)
	}
	// Their own spans in one query, their callers' in one each.
	if server := slices.IndexFunc(asked, func(q string) bool { return strings.HasPrefix(q, "{ kind = server") }); server < 0 || len(asked) != 7 { // (and the latency)
		t.Errorf("asked: %v", asked)
	}
	// The trace began with checkoutservice (its PlaceOrder has no parent): the traces that began with it, and the share of them
	// whose first span did not fail (2.5 of 3). No other service has these.
	ent := measure("checkoutservice", "service.entry_success")
	if e := measure("checkoutservice", "service.entry_requests"); e == nil || ent == nil || *ent.Series[0].Avg != 2.5/3 ||
		!strings.HasPrefix(ent.Query, "{ nestedSetParent < 0 && resource.service.name = \"checkoutservice\"") {
		t.Errorf("checkoutservice's entry: %+v %+v", e, ent)
	}
	if measure("productcatalogservice", "service.entry_requests") != nil || measure("emailservice", "service.entry_requests") != nil {
		t.Errorf("an entry figure for a service the trace did not begin with")
	}

	// A token limited to namespaces: its limits are in every query, and the services are still read.
	mu.Lock()
	asked = nil
	mu.Unlock()
	scope := Scope{Signals: Signals, Namespaces: []string{"boutique"}}
	got, err = f.client().FuseTrace(context.Background(), scope, traceHex, FuseOptions{Measures: []string{MeasureService}, Extras: &fakeExtras{view: boutiqueView()}})
	if err != nil || len(got.Measures.Services) == 0 {
		t.Fatalf("%v %+v", err, got.Measures)
	}
	for _, q := range asked {
		if !strings.Contains(q, `resource.k8s.namespace.name`) || !strings.Contains(q, "boutique") {
			t.Errorf("a query without the token's namespaces: %s", q)
		}
	}
}

// A call names its callee by its peer.service, the DNS name it called, or its gRPC service, in rpc.service (the older
// convention) or folded into rpc.method (the newer one, which OpenTelemetry's Go gRPC instrumentation sends with neither
// rpc.service nor peer.service): as Tempo reads the regular expressions (Go's, whole value), these match the service's and
// not another's, and its gRPC names as the inference matches them (EmailService for emailservice).
func TestACallNamesItsCalleeOnlyByItsOwnName(t *testing.T) {
	cond := calleeCond(map[string]string{lblService: "emailservice", lblNamespace: "shop"}, nil)
	res := regexp.MustCompile(`=~ ("(?:[^"\\]|\\.)*")`).FindAllStringSubmatch(cond, -1)
	if len(res) != 3 || strings.Contains(cond, "resource.") {
		t.Fatalf("%s", cond)
	}
	unq := func(s string) *regexp.Regexp {
		u, err := strconv.Unquote(s)
		if err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile(u)
	}
	dns, rpc, method := unq(res[0][1]), unq(res[1][1]), unq(res[2][1])
	for _, a := range []string{"emailservice", "emailservice.shop", "emailservice.shop.svc.cluster.local"} {
		if !dns.MatchString(a) {
			t.Errorf("%s does not name it", a)
		}
	}
	for _, a := range []string{"emailservice2", "emailservice.other", "myemailservice.shop", "10.43.114.65"} {
		if dns.MatchString(a) {
			t.Errorf("%s names it", a)
		}
	}
	for _, a := range []string{"hipstershop.EmailService", "emailservice", "Email", "oteldemo.email_service"} {
		if !rpc.MatchString(a) {
			t.Errorf("rpc.service %s does not name it: %s", a, rpc)
		}
	}
	for _, a := range []string{"hipstershop.NotEmailService", "hipstershop.EmailServiceV2", "hipstershop.EmailService/Send"} {
		if rpc.MatchString(a) {
			t.Errorf("rpc.service %s names it: %s", a, rpc)
		}
	}
	for _, a := range []string{"hipstershop.EmailService/SendOrderConfirmation", "/hipstershop.EmailService/SendOrderConfirmation", "EmailService/Send"} {
		if !method.MatchString(a) {
			t.Errorf("rpc.method %s does not name it: %s", a, method)
		}
	}
	for _, a := range []string{"hipstershop.CheckoutService/PlaceOrder", "SendOrderConfirmation", "hipstershop.NotEmailService/Send", "hipstershop.EmailService"} {
		if method.MatchString(a) {
			t.Errorf("rpc.method %s names it: %s", a, method)
		}
	}
}

// With the topology, a gRPC name another service of the namespace answers to as well is a guess and is not used (as for
// the inference); the port a caller was seen calling the service on names it, where that caller calls no other service on
// that port; and a query too long for Tempo drops those ports rather than fail.
func TestTheCallersViewNamesAServiceAsTheInferenceDoes(t *testing.T) {
	keys := map[string]string{lblService: "emailservice", lblNamespace: "shop", lblCluster: "cl-1"}
	sv := func(id, name string) TopoService {
		return TopoService{ID: id, Name: name, Namespace: "shop", Cluster: "cl-1", Kind: "Deployment", Replicas: 1}
	}
	link := func(from, to string, port int) TopoLink {
		return TopoLink{From: from, To: to, FromKind: "service", ToKind: "service", Port: port}
	}
	view := &TopologyView{Services: []TopoService{sv("email", "emailservice"), sv("checkout", "checkoutservice"), sv("front", "frontend"), sv("cart", "cartservice")},
		Links: []TopoLink{link("checkout", "email", 5000), link("front", "email", 5000), link("front", "cart", 5000), link("checkout", "cart", 7070)}}
	cond := calleeCond(keys, newTopoIndex(view))
	if !strings.Contains(cond, `span.rpc.method =~`) {
		t.Errorf("no gRPC names: %s", cond)
	}
	// checkoutservice calls only emailservice on 5000; frontend calls cartservice on 5000 too, so its port names nothing.
	if !strings.Contains(cond, `(resource.service.name = "checkoutservice" && resource.k8s.namespace.name = "shop" && resource.ikhnos.cluster.id = "cl-1" && span.server.port = 5000)`) ||
		strings.Contains(cond, `resource.service.name = "frontend"`) {
		t.Errorf("ports: %s", cond)
	}
	if strings.Contains(cond, `resource.k8s.namespace.name = "shop" && (span.rpc`) {
		t.Errorf("no other service answers to EmailService, so its callers anywhere name it: %s", cond)
	}
	// Another namespace's emailservice answers to EmailService as well: only the callers in its own namespace name it so.
	other := sv("email-other", "emailservice")
	other.Namespace = "other"
	view.Services = append(view.Services, other)
	if cond := calleeCond(keys, newTopoIndex(view)); !strings.Contains(cond, `(resource.k8s.namespace.name = "shop" && (span.rpc.service =~`) {
		t.Errorf("not narrowed to its namespace: %s", cond)
	}
	view.Services = append(view.Services, sv("email2", "email"))
	if cond := calleeCond(keys, newTopoIndex(view)); strings.Contains(cond, "span.rpc.") {
		t.Errorf("email and emailservice both answer to EmailService: %s", cond)
	}
	// A long Scope leaves no room for the ports.
	long := `resource.k8s.namespace.name =~ "` + strings.Repeat("a-very-long-namespace|", 36) + `x"`
	if c, q := callersRead(keys, newTopoIndex(view), long); len(q)+len(noExemplars) > maxTraceQL || strings.Contains(c, "span.server.port") {
		t.Errorf("%d bytes: %s", len(q), q)
	}
	if c, _ := callersRead(keys, newTopoIndex(view), ""); !strings.Contains(c, "span.server.port = 5000") {
		t.Errorf("no port with room for it: %s", c)
	}
}

// Many services are read in several queries of their own spans, each short enough for Tempo (maxTraceQL).
func TestManyServicesAreReadInQueriesTempoCanParse(t *testing.T) {
	f := newFake(t)
	var mu sync.Mutex
	var asked []string
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Form.Get("q"))
		mu.Unlock()
		writeJSON(w, map[string]any{"series": []any{}})
	}
	var places []*mplace
	var looked []*Resource
	for i := range 30 {
		key := "r" + strconv.Itoa(i)
		places = append(places, &mplace{keys: map[string]string{lblService: "service-number-" + strconv.Itoa(i), lblNamespace: "a-long-namespace", lblCluster: "cl-0123456789"},
			resources: []string{key}})
		res := &Resource{Key: key}
		if i >= 27 { // the last three sent no span: their callers' view is read first
			res.Inferred = &Inferred{}
		}
		looked = append(looked, res)
	}
	r := &fuseRun{c: f.client(), s: AllSignals(), ctx: context.Background(), sem: make(chan struct{}, 4), f: &Fused{Trace: &Trace{}}, looked: looked}
	ran, found, failed := r.traceMeasures(places, nil, 15e9)
	server := 0
	for _, q := range asked {
		if len(q) > maxTraceQL {
			t.Errorf("%d bytes: %s", len(q), q)
		}
		if strings.HasPrefix(q, "{ kind = server") {
			server++
		}
	}
	if server < 2 || len(asked)-server != maxCallPlaces || len(failed) != 0 || !ran["service.requests"] || len(found) != 0 {
		t.Errorf("%d server queries, %d of callers, failed %v", server, len(asked)-server, failed)
	}
	for _, n := range []string{"27", "28", "29", "0"} {
		if !slices.ContainsFunc(asked, func(q string) bool { return strings.Contains(q, `span.peer.service = "service-number-`+n+`"`) }) {
			t.Errorf("the callers of service-number-%s were not read", n)
		}
	}
}

// Each service measure names the panel it is taken from, and that panel reads the same spans, as a rate by status.
func TestEveryServiceMeasureIsItsPanels(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "chart", "ikhnos-fusion", "files", "dashboards", "applications.json"))
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Title  string
		Panels []struct {
			Title   string
			Repeat  string
			Targets []struct{ Query string }
		}
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	for _, m := range traceMeasureDefs {
		if m.label == "" || m.unit == "" || m.needs == "" || !strings.HasPrefix(m.id, m.group+".") {
			t.Errorf("%s: says too little", m.id)
		}
		if m.dashboard == "" {
			continue
		}
		i := slices.IndexFunc(d.Panels, func(p struct {
			Title   string
			Repeat  string
			Targets []struct{ Query string }
		}) bool {
			return d.Title+" › "+p.Title == m.dashboard
		})
		if i < 0 {
			t.Errorf("%s: no panel %q", m.id, m.dashboard)
			continue
		}
		q := d.Panels[i].Targets[0].Query
		kind := strings.Fields(m.expr)[3] // server or client
		if m.unit == unitSeconds {
			if !strings.HasPrefix(q, "{ kind = server && ") || !strings.Contains(q, "| quantile_over_time(duration, ") {
				t.Errorf("%s: its panel reads %s", m.id, q)
			}
			continue
		}
		if !strings.HasPrefix(q, "{ kind = "+kind+" && ") || !strings.Contains(q, "| rate() by (") {
			t.Errorf("%s: its panel reads %s", m.id, q)
		}
		// A share panel reads the same spans by status, the failed calls panel the calls that ended in an error, each naming its
		// callee as the fused read does.
		if kind == "server" && m.unit == unitRatio && !strings.Contains(q, "status)") || kind == "client" && (!strings.Contains(q, "status = error") ||
			!strings.Contains(q, "span.peer.service") || !strings.Contains(q, "span.server.address") || !strings.Contains(q, "span.rpc.service") ||
			!strings.Contains(q, "span.rpc.method")) {
			t.Errorf("%s: its panel reads %s", m.id, q)
		}
	}
}

// Each pod of the trace gets its own requests and their share without an error, one query for all of them: a bad replica
// shows on its own (productcatalogservice-1 failed 3 of its 4 requests), beside its pod's other figures.
func TestEachPodOfATraceHasItsOwnRequests(t *testing.T) {
	f := newFake(t)
	var mu sync.Mutex
	var asked []string
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/metrics/query_range") {
			writeJSON(w, boutiqueTrace())
			return
		}
		q := r.Form.Get("q")
		mu.Lock()
		asked = append(asked, q)
		mu.Unlock()
		pod := func(name, status string) map[string]string {
			return map[string]string{"resource.k8s.pod.name": name, "resource.k8s.namespace.name": "boutique", "resource.ikhnos.cluster.id": "cl-1", "status": status}
		}
		writeJSON(w, map[string]any{"series": []any{tempoRate(pod("checkoutservice-1", "unset"), 2, 2, 2),
			tempoRate(pod("productcatalogservice-1", "unset"), 1, 0, 0), tempoRate(pod("productcatalogservice-1", "error"), 1, 2, 0)}})
	}
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Measures: []string{MeasurePod}})
	if err != nil {
		t.Fatal(err)
	}
	share := func(pod string) *float64 {
		for _, p := range got.Measures.Pods {
			for _, m := range p.Measures {
				if p.Pod == pod && m.ID == "pod.request_success" {
					return m.Series[0].Avg
				}
			}
		}
		return nil
	}
	if a, b := share("checkoutservice-1"), share("productcatalogservice-1"); a == nil || b == nil || *a != 1 || *b != 0.25 {
		t.Errorf("shares %v %v: %+v", a, b, got.Measures.Pods)
	}
	// One query for the pods' requests, one for their latency.
	rate := slices.IndexFunc(asked, func(q string) bool {
		return strings.Contains(q, `rate() by (resource.k8s.pod.name, resource.k8s.namespace.name, resource.ikhnos.cluster.id, status)`)
	})
	if len(asked) != 2 || rate < 0 || !strings.Contains(asked[rate], `resource.k8s.pod.name = "checkoutservice-1"`) {
		t.Errorf("asked: %v", asked)
	}
	// The Prometheus figures had nothing: they are missing; the pods' requests are not.
	if slices.ContainsFunc(got.Measures.Missing, func(m MissingMeasure) bool { return m.ID == "pod.request_success" }) ||
		!slices.ContainsFunc(got.Measures.Missing, func(m MissingMeasure) bool { return m.ID == "pod.cpu" }) {
		t.Errorf("missing: %+v", got.Measures.Missing)
	}
	// A token that may not read traces still gets the pods' other figures, and no question to Tempo.
	mu.Lock()
	asked = nil
	mu.Unlock()
	noTraces := Scope{Signals: []string{SignalMetrics, SignalLogs}}
	if _, err := f.client().FuseTrace(context.Background(), noTraces, traceHex, FuseOptions{Measures: []string{MeasurePod}}); err == nil && len(asked) != 0 {
		t.Errorf("a token without traces asked Tempo: %v", asked)
	}
}

// Tempo stamps a point with the start of the step it counts: a request 14 seconds into a 15-second step is in that step's
// point, not in the next one, which is nearer in time.
func TestAFigureFromTracesIsTakenFromTheStepThatHoldsTheTrace(t *testing.T) {
	series := []tempoSeries{{labels: map[string]string{"status": "unset"}, points: []Point{{1000, 5}, {1015, 0}, {1030, 1}}},
		{labels: map[string]string{"status": "error"}, points: []Point{{1000, 5}, {1015, 0}, {1030, 0}}}}
	ms := outcomeMeasures(traceDef("service.requests"), traceDef("service.request_success"), &mplace{keys: map[string]string{}}, "x", series, 1014, 15e9)
	if len(ms) != 2 || *ms[0].Series[0].AtSpans != 10 || *ms[1].Series[0].AtSpans != 0.5 {
		t.Errorf("%+v %+v", ms[0].Series[0], ms[1].Series[0])
	}
	// The share has no point where there was no request: the step that holds the trace has one, and it is the one taken.
	if len(ms[1].Series[0].Points) != 2 || *ms[1].Series[0].Avg != 6.0/11 {
		t.Errorf("%+v", ms[1].Series[0])
	}
}

// A service's and a pod's latency are Tempo's quantiles of their server spans' durations, one series per quantile, with a
// point only where a step had a span (Tempo leaves an empty step's value out, which is not a latency of zero), taken at the
// step that holds the trace.
func TestAServicesLatencyIsItsQuantilesWhereThereWereRequests(t *testing.T) {
	f := newFake(t)
	var mu sync.Mutex
	var asked []string
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/metrics/query_range") {
			writeJSON(w, boutiqueTrace())
			return
		}
		q := r.Form.Get("q")
		mu.Lock()
		asked = append(asked, q)
		mu.Unlock()
		var series []any
		if strings.Contains(q, "quantile_over_time(duration, .5, .9, .95) by (resource.service.name,") {
			for p, v := range map[string]float64{"0.5": 0.05, "0.9": 0.11, "0.95": 0.12} {
				s := tempoRate(map[string]string{"resource.service.name": "checkoutservice", "resource.k8s.namespace.name": "boutique", "resource.ikhnos.cluster.id": "cl-1"}, v, 0, v*2)
				s["labels"] = append(s["labels"].([]any), map[string]any{"key": "p", "value": map[string]any{"doubleValue": json.Number(p)}})
				series = append(series, s)
			}
		}
		writeJSON(w, map[string]any{"series": series})
	}
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": []any{}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Measures: []string{MeasureService}, Extras: &fakeExtras{view: boutiqueView()}})
	if err != nil {
		t.Fatal(err)
	}
	var lat *Measure
	for _, s := range got.Measures.Services {
		for i, m := range s.Measures {
			if s.Service == "checkoutservice" && m.ID == "service.latency" {
				lat = &s.Measures[i]
			}
		}
	}
	if lat == nil || len(lat.Series) != 3 || lat.Unit != unitSeconds {
		t.Fatalf("%+v", lat)
	}
	p95 := lat.Series[2]
	if p95.Labels["quantile"] != "p95" || len(p95.Points) != 2 || *p95.AtSpans != 0.12 || *p95.Max != 0.24 || *p95.Min != 0.12 {
		t.Errorf("p95: %+v", p95)
	}
	if lat.Query != `{ kind = server && resource.service.name = "checkoutservice" && resource.k8s.namespace.name = "boutique" && resource.ikhnos.cluster.id = "cl-1" } | quantile_over_time(duration, .5, .9, .95)` {
		t.Errorf("its query: %s", lat.Query)
	}
}
