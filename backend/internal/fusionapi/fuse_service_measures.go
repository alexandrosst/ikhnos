package fusionapi

// The service measures (measures=service): how many requests each service of the trace handled around it and what share of
// them did not end in an error, as its own server spans say; and how many calls its callers made to it and what share of those
// did not, as their client spans say. They are Tempo's TraceQL metrics, read for each service of the trace; the Applications
// dashboard shows the first share for all its services in one panel, and its callers' failed calls in another. The callers' view is the one that still counts when the service could not answer
// at all: a pod that died mid-request records nothing of the requests it never handled, its callers record every failed call.

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// MeasureService is the group of the services' request and call figures.
const MeasureService = "service"

// What the figures counted from traces need.
const (
	needServerSpans = "traces of the service itself (its server spans), and the trace store's metrics generator (the FUSION chart's tempo.traceqlMetrics, on by default)"
	needCallerSpans = "traces of its callers whose client spans name it (peer.service, its DNS name in server.address, its gRPC service in rpc.service or rpc.method, or the port ikhnos saw them call it on), and the trace store's metrics generator (tempo.traceqlMetrics)"
	needRootSpans   = "the trace's first span, of a service with tracing, and the trace store's metrics generator (tempo.traceqlMetrics)"
	needPodSpans    = "traces of the pod's service (its server spans, with the pod's name, which the agent adds), and the trace store's metrics generator (tempo.traceqlMetrics)"
)

// maxCallPlaces is how many services the callers' view is read for (one query each, since each is matched on its own way).
const maxCallPlaces = 10

// The queries of the figures counted from traces, with PLACE for the conditions of the place: a service's own requests (its
// server spans), the traces that began with it (their first span, whatever its kind: a load generator's or a client's
// call, or the first service's own request when the caller has no tracing), its callers' calls that name it, and a pod's
// requests. Each figure is one of them, read as a rate by status: the requests a second are the sum of the statuses, the
// share without an error is that sum less the error status, over that sum.
const (
	serverQuery  = `{ kind = server && PLACE } | rate() by (status)`
	rootQuery    = `{ nestedSetParent < 0 && PLACE } | rate() by (status)`
	callersQuery = `{ kind = client && (PLACE) } | rate() by (status)`
	latencyQuery = `{ kind = server && PLACE } | quantile_over_time(duration, .5, .9, .95)`
)

// latencyQuantiles are the quantiles of the latency figures, as Tempo labels their series (p) and as the answer does.
var latencyQuantiles = [][2]string{{"0.5", "p50"}, {"0.9", "p90"}, {"0.95", "p95"}}

// traceMeasureDefs are the figures counted from traces (Tempo's TraceQL metrics, not Prometheus), in the order the answer
// gives them within their groups.
var traceMeasureDefs = []measureDef{
	{id: "service.requests", label: "Requests it handled (its server spans), per second", unit: unitPerSec, group: MeasureService,
		dashboard: "Applications › Requests handled per second, by service", needs: needServerSpans, expr: serverQuery},
	{id: "service.request_success", label: "Requests it handled that did not end in an error (for HTTP, not a 5xx), share", unit: unitRatio, group: MeasureService,
		dashboard: "Applications › Requests that did not end in an error, share, by service", needs: needServerSpans, expr: serverQuery},
	{id: "service.latency", label: "Request latency (its server spans' duration), p50, p90 and p95: Tempo's estimate, from power-of-two buckets of durations, close at p50 and often a few tens of percent high at p90 and p95; good for a change over time or between services, not for a tight objective", unit: unitSeconds, group: MeasureService,
		dashboard: "Applications › Request latency p50 / p90 / p95, by service", needs: needServerSpans, expr: latencyQuery},
	{id: "service.calls", label: "Calls its callers made to it (their client spans that name it), per second", unit: unitPerSec, group: MeasureService,
		needs: needCallerSpans, expr: callersQuery},
	{id: "service.call_success", label: "Calls its callers made to it that did not end in an error, share", unit: unitRatio, group: MeasureService,
		dashboard: "Applications › Calls to its services that failed, per second, by the name called", needs: needCallerSpans, expr: callersQuery},
	{id: "service.entry_requests", label: "Traces that began with it (their first span), per second: the load coming in through it, for the service the trace began with", unit: unitPerSec, group: MeasureService,
		needs: needRootSpans, expr: rootQuery},
	{id: "service.entry_success", label: "Traces that began with it whose first span did not end in an error, share: what the requests coming in through it got", unit: unitRatio, group: MeasureService,
		needs: needRootSpans, expr: rootQuery},
	{id: "pod.requests", label: "Requests it handled (the server spans of its service in this pod), per second", unit: unitPerSec, group: MeasurePod,
		dashboard: "Applications › Requests that did not end in an error, share, by pod", needs: needPodSpans, expr: serverQuery},
	{id: "pod.latency", label: "Request latency (the server spans of its service in this pod), p50, p90 and p95: Tempo's estimate, as its service's; one slow replica shows here", unit: unitSeconds, group: MeasurePod,
		dashboard: "Applications › Request latency p95, by pod", needs: needPodSpans, expr: latencyQuery},
	{id: "pod.request_success", label: "Requests it handled that did not end in an error, share: one bad replica among good ones shows here, not in its service's share", unit: unitRatio, group: MeasurePod,
		dashboard: "Applications › Requests that did not end in an error, share, by pod", needs: needPodSpans, expr: serverQuery},
}

// allMeasureDefs is every measure, in the answer's order.
func allMeasureDefs() []measureDef {
	return append(append([]measureDef{}, measureDefs...), traceMeasureDefs...)
}

// traceDef is the figure of traceMeasureDefs with this id.
func traceDef(id string) measureDef {
	return traceMeasureDefs[slices.IndexFunc(traceMeasureDefs, func(d measureDef) bool { return d.id == id })]
}

// serverCond is the TraceQL conditions of a service's own spans: its name, and its namespace and cluster where the trace
// says them.
func serverCond(keys map[string]string) string {
	c := []string{"resource." + attrService + " = " + strconv.Quote(keys[lblService])}
	if ns := keys[lblNamespace]; ns != "" {
		c = append(c, "resource."+attrNamespace+" = "+strconv.Quote(ns))
	}
	if cl := keys[lblCluster]; cl != "" {
		c = append(c, "resource."+attrCluster+" = "+strconv.Quote(cl))
	}
	return strings.Join(c, " && ")
}

// podCond is the TraceQL conditions of a pod's own spans: its name, and its namespace and cluster where the trace says them.
func podCond(keys map[string]string) string {
	c := []string{"resource." + attrPod + " = " + strconv.Quote(keys[lblPod])}
	if ns := keys[lblNamespace]; ns != "" {
		c = append(c, "resource."+attrNamespace+" = "+strconv.Quote(ns))
	}
	if cl := keys[lblCluster]; cl != "" {
		c = append(c, "resource."+attrCluster+" = "+strconv.Quote(cl))
	}
	return strings.Join(c, " && ")
}

// calleeCond is the TraceQL conditions of a client span that names the service, by the same evidence the services a trace
// called that sent no span are named by (fuse_inferred.go): its peer.service; the DNS name it called (the service, or the
// service, its namespace and anything after, as emailservice.shop.svc.cluster.local); its gRPC service, in rpc.service (the
// older convention, hipstershop.EmailService) or folded into rpc.method (the newer one, hipstershop.EmailService/Send, with
// neither rpc.service nor peer.service, as OpenTelemetry's Go gRPC instrumentation sends), matched as sameService does
// (EmailService for emailservice, email or email-service); and, from ikhnos's
// topology, the port a caller was seen calling it on, where that caller was seen calling no other service on that port. A
// call to a bare IP that nothing of these names is not counted.
//
// ix is the topology (nil without it): with it, a gRPC name another service of the namespace answers to as well is not
// used (two that fit are a guess, as for the inference), one a service of another namespace answers to as well is used for
// callers in the service's own namespace only (where the inference looks for it), and the callers' ports are added.
func calleeCond(keys map[string]string, ix *topoIndex) string {
	return calleeCondN(keys, ix, maxCallerPorts)
}

// calleeCondN is calleeCond with at most ports of the callers' ports.
func calleeCondN(keys map[string]string, ix *topoIndex, ports int) string {
	name := regexp.QuoteMeta(keys[lblService])
	ns := keys[lblNamespace]
	dns := "^" + name + `(\..+)?$`
	if ns != "" {
		dns = "^" + name + `(\.` + regexp.QuoteMeta(ns) + `(\..+)?)?$`
	}
	alts := []string{"span.peer.service = " + strconv.Quote(keys[lblService]), "span.server.address =~ " + strconv.Quote(dns)}
	if rpc := rpcName(keys[lblService]); rpc != "" {
		byRPC := "span.rpc.service =~ " + strconv.Quote(`^(.+\.)?(?i:`+rpc+`)$`) + " || span.rpc.method =~ " + strconv.Quote(`^/?(.+\.)?(?i:`+rpc+`)/.+$`)
		switch here, elsewhere := ix.rpcClash(keys); {
		case here:
			// (another service of its namespace answers to the same names: a guess, so not used)
		case elsewhere && ns != "":
			alts = append(alts, "(resource."+attrNamespace+" = "+strconv.Quote(ns)+" && ("+byRPC+"))")
		default:
			alts = append(alts, "("+byRPC+")")
		}
	}
	cps := ix.callerPorts(keys)
	for _, cp := range cps[:min(len(cps), ports)] {
		c := []string{"resource." + attrService + " = " + strconv.Quote(cp.service)}
		if cp.namespace != "" {
			c = append(c, "resource."+attrNamespace+" = "+strconv.Quote(cp.namespace))
		}
		if cp.cluster != "" {
			c = append(c, "resource."+attrCluster+" = "+strconv.Quote(cp.cluster))
		}
		alts = append(alts, "("+strings.Join(append(c, "span.server.port = "+strconv.Itoa(cp.port)), " && ")+")")
	}
	return strings.Join(alts, " || ")
}

// callersRead is the callers' view of a service: its condition, and its query with the Scope's conditions sc, kept as long as
// Tempo reads whole (maxTraceQL) by leaving out the callers' ports, the last first.
func callersRead(keys map[string]string, ix *topoIndex, sc string) (cond, q string) {
	for n := maxCallerPorts; n >= 0; n-- {
		cond = calleeCondN(keys, ix, n)
		if q = withScope(strings.Replace(callersQuery, "PLACE", cond, 1), sc); len(q)+len(noExemplars) <= maxTraceQL {
			break
		}
	}
	return cond, q
}

// callees is the topology the callers' view names a service with: the one the read was given, read once (nil without it,
// or when it cannot be read: the view then names a service by what its callers' spans say alone).
func (r *fuseRun) callees() *topoIndex {
	r.calleeOnce.Do(func() {
		if r.opts.Extras == nil {
			return
		}
		if v, err := r.opts.Extras.Topology(r.ctx); err == nil {
			r.calleeIx = newTopoIndex(v)
		}
	})
	return r.calleeIx
}

// rpcName is the regular expression of the gRPC service names a service answers to, as sameService matches them: its
// name's letters and digits without a "service" at the end, then an optional "service" (emailservice, email and
// email-service all answer to EmailService). "" when nothing is left of the name.
func rpcName(service string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(service) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	n := strings.TrimSuffix(b.String(), "service")
	if n == "" {
		return ""
	}
	return regexp.QuoteMeta(n) + "_?(service)?"
}

// rpcClash says whether another service of the topology answers to the same gRPC names as the service: in its namespace
// (here), or in another (elsewhere). A copy of the service in another cluster is the same service, not another.
func (ix *topoIndex) rpcClash(keys map[string]string) (here, elsewhere bool) {
	if ix == nil {
		return false, false
	}
	for _, sv := range ix.v.Services {
		if (sv.Name == keys[lblService] && sv.Namespace == keys[lblNamespace]) || !sameService(sv.Name, keys[lblService]) {
			continue
		}
		if sv.Namespace == keys[lblNamespace] {
			here = true
		} else {
			elsewhere = true
		}
	}
	return here, elsewhere
}

// callerPort is a service ikhnos saw calling another on a port.
type callerPort struct {
	service, namespace, cluster string
	port                        int
}

// maxCallerPorts is the most callers' ports a callee's condition takes (each is a few dozen bytes of a query Tempo reads
// whole only up to maxTraceQL).
const maxCallerPorts = 4

// callerPorts are the services ikhnos's topology saw calling the service, each with the port, where that caller was seen
// calling no other service on that port: the port then names the service (a Go gRPC call names only a ClusterIP and the
// port in server.address and server.port). The service is the topology's of the place's name, namespace and cluster; none
// when there is no topology or no such service.
func (ix *topoIndex) callerPorts(keys map[string]string) []callerPort {
	if ix == nil {
		return nil
	}
	var to *TopoService
	for i := range ix.v.Services {
		sv := &ix.v.Services[i]
		if sv.Name == keys[lblService] && (keys[lblNamespace] == "" || sv.Namespace == keys[lblNamespace]) && (keys[lblCluster] == "" || sv.Cluster == keys[lblCluster]) {
			to = sv
			break
		}
	}
	if to == nil {
		return nil
	}
	var out []callerPort
	for _, li := range ix.linksOf[to.ID] {
		l := ix.v.Links[li]
		from := ix.byID[l.From]
		if l.To != to.ID || l.ToKind != "service" || l.FromKind != "service" || l.Port <= 0 || from == nil || l.Stale {
			continue
		}
		alone := true
		for _, oi := range ix.linksOf[from.ID] {
			o := ix.v.Links[oi]
			if o.From == from.ID && o.ToKind == "service" && o.Port == l.Port && o.To != to.ID {
				alone = false
				break
			}
		}
		cp := callerPort{service: from.Name, namespace: from.Namespace, cluster: from.Cluster, port: l.Port}
		if alone && !slices.Contains(out, cp) {
			out = append(out, cp)
		}
	}
	slices.SortFunc(out, func(a, b callerPort) int {
		return cmp.Or(cmp.Compare(a.service, b.service), cmp.Compare(a.namespace, b.namespace), cmp.Compare(a.cluster, b.cluster), cmp.Compare(a.port, b.port))
	})
	return out[:min(len(out), maxCallerPorts)]
}

// scopeCond is the TraceQL conditions a Scope puts on every span read, "" for one with no limit.
func scopeCond(s Scope) (string, error) {
	q, err := TraceFilter{}.traceQL(s)
	if err != nil {
		return "", err
	}
	in := strings.TrimSuffix(strings.TrimPrefix(q, "{ "), " }")
	if in == "true" {
		return "", nil
	}
	return in, nil
}

// withScope puts the Scope's conditions into a service measure's query, as the first conditions of its spans.
func withScope(q, sc string) string {
	if sc == "" {
		return q
	}
	return strings.Replace(q, "{ ", "{ ("+sc+") && ", 1) // (in parentheses: whatever its own operators, it holds as a whole)
}

// noExemplars has Tempo answer without the exemplar traces of each series, which the figures do not use. (Its exemplars
// parameter is ignored: the hint is what Tempo 2.8 honours.)
const noExemplars = " with (exemplars=0)"

// tempoSeries is one series of Tempo's metrics answer: its labels, as Tempo names them (resource.service.name, status, p),
// and its points, at the step's times. Tempo leaves a sample's value out when it is zero: for a rate that is none, for a
// quantile it is a step with no span, which has no point.
type tempoSeries struct {
	labels map[string]string
	points []Point
}

// tempoMetricsRange reads a TraceQL metrics query over the window at the step.
func (c *Client) tempoMetricsRange(ctx context.Context, q string, w TimeRange, step time.Duration, quantiles bool) ([]tempoSeries, error) {
	var res struct {
		Series []struct {
			Labels []struct {
				Key   string         `json:"key"`
				Value map[string]any `json:"value"`
			} `json:"labels"`
			Samples []struct {
				TimestampMs string   `json:"timestampMs"`
				Value       *float64 `json:"value"`
			} `json:"samples"`
		} `json:"series"`
	}
	if err := c.get(ctx, storeTempo, c.Tempo, "/api/metrics/query_range", url.Values{"q": {q + noExemplars}, "start": {unixSec(w.From)}, "end": {unixSec(w.To)},
		"step": {strconv.Itoa(max(int(step.Seconds()), 1)) + "s"}}, nil, &res); err != nil {
		return nil, err
	}
	out := make([]tempoSeries, 0, len(res.Series))
	for _, s := range res.Series {
		ts := tempoSeries{labels: map[string]string{}}
		for _, l := range s.Labels {
			for _, v := range l.Value {
				ts.labels[l.Key] = fmt.Sprint(v)
			}
		}
		for _, p := range s.Samples {
			ms, err := strconv.ParseInt(p.TimestampMs, 10, 64)
			if err != nil {
				continue
			}
			switch {
			case p.Value != nil:
				ts.points = append(ts.points, Point{float64(ms) / 1000, *p.Value})
			case !quantiles:
				ts.points = append(ts.points, Point{float64(ms) / 1000, 0})
			}
		}
		out = append(out, ts)
	}
	return out, nil
}

// byStatus adds up the series by time: every status, and the error status alone.
func byStatus(series []tempoSeries) (times []float64, all, errs map[float64]float64) {
	all, errs = map[float64]float64{}, map[float64]float64{}
	for _, s := range series {
		for _, p := range s.points {
			if _, ok := all[p[0]]; !ok {
				times = append(times, p[0])
			}
			all[p[0]] += p[1]
			if s.labels["status"] == "error" {
				errs[p[0]] += p[1]
			}
		}
	}
	slices.Sort(times)
	return times, all, errs
}

// outcomeMeasures are the two measures of a rate by status for a place: how many a second, and the share that did not end in
// an error (only at the times there were any; its avg is that share over the whole window, not the mean of the points). None
// when there were none at all.
//
// Tempo stamps a point with the start of the step it counts ([t, t+step)), where Prometheus stamps a rate with its end: the
// point for at is the one whose step holds it, which is the one nearest at less half a step.
func outcomeMeasures(rate, share measureDef, p *mplace, cond string, series []tempoSeries, at float64, step time.Duration) []Measure {
	at -= step.Seconds() / 2
	query := strings.Replace(rate.expr, "PLACE", cond, 1)
	times, all, errs := byStatus(series)
	if len(times) == 0 {
		return nil
	}
	r := MetricSeries{}
	sh := MetricSeries{}
	var sum, ok float64
	for _, t := range times {
		r.Points = append(r.Points, Point{t, all[t]})
		if all[t] > 0 {
			sh.Points = append(sh.Points, Point{t, (all[t] - errs[t]) / all[t]})
			sum += all[t]
			ok += all[t] - errs[t]
		}
	}
	r.summarise()
	out := []Measure{{ID: rate.id, Label: rate.label, Unit: rate.unit, Dashboard: rate.dashboard, Query: query,
		Series: []MeasureSeries{measureSeries(rate.group, p, r, at)}}}
	if len(sh.Points) > 0 {
		sh.summarise()
		avg := ok / sum
		sh.Avg = &avg
		out = append(out, Measure{ID: share.id, Label: share.label, Unit: share.unit, Dashboard: share.dashboard, Query: query,
			Series: []MeasureSeries{measureSeries(share.group, p, sh, at)}})
	}
	return out
}

// latencyMeasures is the latency measure of a place: one series per quantile (p50, p90, p95), each with a point only where a
// step had a span, taken at the step that holds the trace (see outcomeMeasures). None when no step had any. Its avg is the
// mean of the steps' quantiles, not a quantile of the window.
func latencyMeasures(d measureDef, p *mplace, cond string, series []tempoSeries, at float64, step time.Duration) []Measure {
	at -= step.Seconds() / 2
	m := Measure{ID: d.id, Label: d.label, Unit: d.unit, Dashboard: d.dashboard, Query: strings.Replace(d.expr, "PLACE", cond, 1)}
	for _, q := range latencyQuantiles {
		var of []tempoSeries
		for _, s := range series {
			// (by value, not by spelling: 0.95 whether Tempo writes it as a number or a string)
			if v, err := strconv.ParseFloat(strings.Trim(s.labels["p"], `"`), 64); err == nil && strconv.FormatFloat(v, 'f', -1, 64) == q[0] {
				of = append(of, s)
			}
		}
		// (Quantiles do not add up: a place the trace does not tell from another of the same name, which has two series, has
		// none of its own.)
		if len(of) != 1 || len(of[0].points) == 0 {
			continue
		}
		ms := MetricSeries{Points: slices.Clone(of[0].points)}
		slices.SortFunc(ms.Points, func(a, b Point) int { return cmp.Compare(a[0], b[0]) })
		ms.summarise()
		out := measureSeries(d.group, p, ms, at)
		out.Labels = map[string]string{"quantile": q[1]}
		m.Series = append(m.Series, out)
	}
	if len(m.Series) == 0 {
		return nil
	}
	return []Measure{m}
}

// placeRead is a rate by status of some spans of each of the places, read in as few queries as fit Tempo's length (maxTraceQL):
// the spans pre picks, of the places as alternatives (cond), grouped by the attributes that say which place a series is about.
type placeRead struct {
	places []*mplace
	pre    string
	cond   func(map[string]string) string
	attrs  [][2]string // the place's key, and the TraceQL attribute that names it
	rate   measureDef
	share  measureDef // (none for a latency read: its one measure is rate)
	series []tempoSeries
	err    error
}

// latency says whether the read is of durations' quantiles rather than a rate by status.
func (pr *placeRead) latency() bool { return pr.rate.expr == latencyQuery }

// queries are the read's queries, with the Scope's conditions sc.
func (pr *placeRead) queries(sc string) []string {
	var by []string
	for _, a := range pr.attrs {
		by = append(by, a[1])
	}
	tail := " | rate() by (" + strings.Join(append(by, "status"), ", ") + ")"
	if pr.latency() {
		tail = " | quantile_over_time(duration, .5, .9, .95) by (" + strings.Join(by, ", ") + ")"
	}
	head := "{ " + pr.pre + " && "
	if sc != "" {
		head += "(" + sc + ") && "
	}
	var out, alts []string
	flush := func() {
		if len(alts) > 0 {
			out = append(out, head+"("+strings.Join(alts, " || ")+") }"+tail)
			alts = nil
		}
	}
	for _, p := range pr.places {
		alt := "(" + pr.cond(p.keys) + ")"
		if len(head)+len(strings.Join(append(slices.Clone(alts), alt), " || "))+len(tail)+4+len(noExemplars) > maxTraceQL {
			flush()
		}
		alts = append(alts, alt)
	}
	flush()
	return out
}

// of is the read's series about a place: those whose attributes are the place's, where the place names them.
func (pr *placeRead) of(p *mplace) []tempoSeries {
	var own []tempoSeries
	for _, s := range pr.series {
		if !slices.ContainsFunc(pr.attrs, func(a [2]string) bool { return p.keys[a[0]] != "" && s.labels[a[1]] != p.keys[a[0]] }) {
			own = append(own, s)
		}
	}
	return own
}

// traceMeasures reads the figures counted from traces: for the services, their requests (their own server spans), the
// traces that began with them (for the services the trace began with), and their callers' calls to them (one query each, for
// the first maxCallPlaces of them, those that sent no span first); for the pods, their requests. It gives each place its
// measures, and says which measures were read, which had something, and which failed.
func (r *fuseRun) traceMeasures(services, pods []*mplace, step time.Duration) (ran, found map[string]bool, failed map[string]error) {
	ran, found, failed = map[string]bool{}, map[string]bool{}, map[string]error{}
	sc, err := scopeCond(r.s)
	if err != nil {
		for _, d := range traceMeasureDefs {
			failed[d.id] = err
		}
		return
	}
	svcAttrs := [][2]string{{lblService, "resource." + attrService}, {lblNamespace, "resource." + attrNamespace}, {lblCluster, "resource." + attrCluster}}
	podAttrs := [][2]string{{lblPod, "resource." + attrPod}, {lblNamespace, "resource." + attrNamespace}, {lblCluster, "resource." + attrCluster}}
	// The services the trace began with: those of its spans that have no parent in it.
	ids := make(map[string]bool, len(r.f.Trace.Spans))
	for _, sp := range r.f.Trace.Spans {
		ids[sp.SpanID] = true
	}
	rootRes := map[string]bool{}
	for _, sp := range r.f.Trace.Spans {
		if sp.ParentSpanID == "" || !ids[sp.ParentSpanID] {
			rootRes[sp.Resource] = true
		}
	}
	var roots []*mplace
	for _, p := range services {
		if slices.ContainsFunc(p.resources, func(k string) bool { return rootRes[k] }) {
			roots = append(roots, p)
		}
	}
	var reads []*placeRead
	if len(services) > 0 {
		reads = append(reads, &placeRead{places: services, pre: "kind = server", cond: serverCond, attrs: svcAttrs,
			rate: traceDef("service.requests"), share: traceDef("service.request_success")})
	}
	if len(roots) > 0 {
		reads = append(reads, &placeRead{places: roots, pre: "nestedSetParent < 0", cond: serverCond, attrs: svcAttrs,
			rate: traceDef("service.entry_requests"), share: traceDef("service.entry_success")})
	}
	if len(pods) > 0 {
		reads = append(reads, &placeRead{places: pods, pre: "kind = server", cond: podCond, attrs: podAttrs,
			rate: traceDef("pod.requests"), share: traceDef("pod.request_success")})
	}
	if len(services) > 0 {
		reads = append(reads, &placeRead{places: services, pre: "kind = server", cond: serverCond, attrs: svcAttrs, rate: traceDef("service.latency")})
	}
	if len(pods) > 0 {
		reads = append(reads, &placeRead{places: pods, pre: "kind = server", cond: podCond, attrs: podAttrs, rate: traceDef("pod.latency")})
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	read := func(q string, done func([]tempoSeries, error)) {
		if len(q)+len(noExemplars) > maxTraceQL { // (a token's long list of namespaces: Tempo would misread it, see maxTraceQL)
			done(nil, fmt.Errorf("the query is longer than the %d bytes Tempo reads", maxTraceQL))
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := acquire(r.ctx, r.sem)
			if err != nil {
				done(nil, err)
				return
			}
			defer release()
			done(r.c.tempoMetricsRange(r.ctx, q, r.window, step, strings.Contains(q, "quantile_over_time")))
		}()
	}
	for _, pr := range reads {
		for _, q := range pr.queries(sc) {
			read(q, func(s []tempoSeries, err error) {
				mu.Lock()
				defer mu.Unlock()
				if err != nil && pr.err == nil {
					pr.err = err
				}
				pr.series = append(pr.series, s...)
			})
		}
	}
	// The callers' view, one service at a time: first the services that sent no span (fuse_inferred.go), whose callers' view
	// is all there is of them, then in the trace's order.
	order := callersOrder(services, r.looked)
	callers := map[*mplace][]tempoSeries{}
	conds := map[*mplace]string{}
	var callersErr error
	for i, p := range order {
		if i >= maxCallPlaces {
			break
		}
		cond, q := callersRead(p.keys, r.callees(), sc)
		conds[p] = cond
		read(q, func(s []tempoSeries, err error) {
			mu.Lock()
			defer mu.Unlock()
			if err != nil && callersErr == nil {
				callersErr = err
			}
			callers[p] = s
		})
	}
	wg.Wait()

	note := func(d measureDef, err error) {
		if err != nil {
			failed[d.id] = err
		} else {
			ran[d.id] = true
		}
	}
	for _, pr := range reads {
		note(pr.rate, pr.err)
		if !pr.latency() {
			note(pr.share, pr.err)
		}
		if pr.err != nil {
			continue
		}
		for _, p := range pr.places {
			var ms []Measure
			if pr.latency() {
				ms = latencyMeasures(pr.rate, p, pr.cond(p.keys), pr.of(p), p.middle(r.f.Trace), step)
			} else {
				ms = outcomeMeasures(pr.rate, pr.share, p, pr.cond(p.keys), pr.of(p), p.middle(r.f.Trace), step)
			}
			for _, m := range ms {
				found[m.ID] = true
			}
			p.measures = append(p.measures, ms...)
		}
	}
	if len(order) > 0 {
		calls, share := traceDef("service.calls"), traceDef("service.call_success")
		note(calls, callersErr)
		note(share, callersErr)
		if callersErr == nil {
			for p, s := range callers {
				ms := outcomeMeasures(calls, share, p, conds[p], s, p.middle(r.f.Trace), step)
				for _, m := range ms {
					found[m.ID] = true
				}
				p.measures = append(p.measures, ms...)
			}
		}
	}
	if len(services) > maxCallPlaces {
		r.note("measures service.calls: read for the first %d services of the trace, of %d", maxCallPlaces, len(services))
	}
	return ran, found, failed
}
