package fusionapi

// The service measures (measures=service): how many requests each service of the trace handled around it and what share of
// them did not end in an error, as its own server spans say; and how many calls its callers made to it and what share of those
// did not, as their client spans say. They are Tempo's TraceQL metrics, read for each service of the trace; the Applications
// dashboard shows the first share for all its services in one panel, and its callers' failed calls in another. The callers' view is the one that still counts when the service could not answer
// at all: a pod that died mid-request records nothing of the requests it never handled, its callers record every failed call.

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MeasureService is the group of the services' request and call figures.
const MeasureService = "service"

// What the service measures need.
const (
	needServerSpans = "traces of the service itself (its server spans), and the trace store's metrics generator (the FUSION chart's tempo.traceqlMetrics, on by default)"
	needCallerSpans = "traces of its callers whose client spans name it (peer.service, its DNS name in server.address, or its gRPC service in rpc.service), and the trace store's metrics generator (tempo.traceqlMetrics)"
)

// maxCallPlaces is how many services the callers' view is read for (one query each, since each is matched on its own way).
const maxCallPlaces = 10

// The two queries of the service measures, with PLACE for the conditions of the place: its own spans (server) or its callers'
// spans that name it (callers). Each measure of the group is one of them, read as a rate by status: the requests or calls a
// second are the sum of the statuses, the share without an error is that sum less the error status, over that sum.
const (
	serverQuery  = `{ kind = server && PLACE } | rate() by (status)`
	callersQuery = `{ kind = client && (PLACE) } | rate() by (status)`
)

// serviceMeasureDefs are the service measures, in the order the answer gives them.
var serviceMeasureDefs = []measureDef{
	{id: "service.requests", label: "Requests it handled (its server spans), per second", unit: unitPerSec, group: MeasureService,
		needs: needServerSpans, expr: serverQuery},
	{id: "service.request_success", label: "Requests it handled that did not end in an error (for HTTP, not a 5xx), share", unit: unitRatio, group: MeasureService,
		dashboard: "Applications › Requests that did not end in an error, share, by service", needs: needServerSpans, expr: serverQuery},
	{id: "service.calls", label: "Calls its callers made to it (their client spans that name it), per second", unit: unitPerSec, group: MeasureService,
		needs: needCallerSpans, expr: callersQuery},
	{id: "service.call_success", label: "Calls its callers made to it that did not end in an error, share", unit: unitRatio, group: MeasureService,
		dashboard: "Applications › Calls to its services that failed, per second, by the name called", needs: needCallerSpans, expr: callersQuery},
}

// allMeasureDefs is every measure, in the answer's order.
func allMeasureDefs() []measureDef {
	return append(append([]measureDef{}, measureDefs...), serviceMeasureDefs...)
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

// calleeCond is the TraceQL conditions of a client span that names the service: its peer.service; the DNS name it called
// (the service, or the service, its namespace and anything after, as emailservice.shop.svc.cluster.local); or its gRPC
// service, which ends with the service's name in any case (hipstershop.EmailService for emailservice). A call to a bare IP
// names nothing, and is not counted.
func calleeCond(keys map[string]string) string {
	name := regexp.QuoteMeta(keys[lblService])
	dns := "^" + name + `(\..+)?$`
	if ns := keys[lblNamespace]; ns != "" {
		dns = "^" + name + `(\.` + regexp.QuoteMeta(ns) + `(\..+)?)?$`
	}
	return "span.peer.service = " + strconv.Quote(keys[lblService]) +
		" || span.server.address =~ " + strconv.Quote(dns) +
		" || span.rpc.service =~ " + strconv.Quote(`^(.+\.)?(?i:`+name+`)$`)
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

// tempoSeries is one series of Tempo's metrics answer: its labels, as Tempo names them (resource.service.name, status), and
// its points, at the step's times (a sample with no value is zero).
type tempoSeries struct {
	labels map[string]string
	points []Point
}

// tempoMetricsRange reads a TraceQL metrics query over the window at the step.
func (c *Client) tempoMetricsRange(ctx context.Context, q string, w TimeRange, step time.Duration) ([]tempoSeries, error) {
	var res struct {
		Series []struct {
			Labels []struct {
				Key   string         `json:"key"`
				Value map[string]any `json:"value"`
			} `json:"labels"`
			Samples []struct {
				TimestampMs string  `json:"timestampMs"`
				Value       float64 `json:"value"`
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
			ts.points = append(ts.points, Point{float64(ms) / 1000, p.Value})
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
func outcomeMeasures(rate, share measureDef, query string, p *mplace, series []tempoSeries, at float64) []Measure {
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
		Series: []MeasureSeries{measureSeries(MeasureService, p, r, at)}}}
	if len(sh.Points) > 0 {
		sh.summarise()
		avg := ok / sum
		sh.Avg = &avg
		out = append(out, Measure{ID: share.id, Label: share.label, Unit: share.unit, Dashboard: share.dashboard, Query: query,
			Series: []MeasureSeries{measureSeries(MeasureService, p, sh, at)}})
	}
	return out
}

// serviceMeasures reads the service measures for the places: their own spans in as few queries as fit Tempo's length
// (maxTraceQL), and their callers' spans in one query each, for the first maxCallPlaces of them. It gives each place its
// measures, and says which measures were read, which had something, and which failed.
func (r *fuseRun) serviceMeasures(places []*mplace, step time.Duration) (ran, found map[string]bool, failed map[string]error) {
	ran, found, failed = map[string]bool{}, map[string]bool{}, map[string]error{}
	sc, err := scopeCond(r.s)
	if err != nil {
		for _, d := range serviceMeasureDefs {
			failed[d.id] = err
		}
		return
	}
	defs := serviceMeasureDefs
	group := func(series []tempoSeries, p *mplace) []tempoSeries {
		var own []tempoSeries
		for _, s := range series {
			if s.labels["resource."+attrService] == p.keys[lblService] &&
				(p.keys[lblNamespace] == "" || s.labels["resource."+attrNamespace] == p.keys[lblNamespace]) &&
				(p.keys[lblCluster] == "" || s.labels["resource."+attrCluster] == p.keys[lblCluster]) {
				own = append(own, s)
			}
		}
		return own
	}
	// Their own spans: the places as alternatives, as many to a query as fit.
	by := " | rate() by (resource." + attrService + ", resource." + attrNamespace + ", resource." + attrCluster + ", status)"
	head := "{ kind = server && "
	if sc != "" {
		head += "(" + sc + ") && "
	}
	var queries []string
	var alts []string
	flush := func() {
		if len(alts) > 0 {
			queries = append(queries, head+"("+strings.Join(alts, " || ")+") }"+by)
			alts = nil
		}
	}
	for _, p := range places {
		alt := "(" + serverCond(p.keys) + ")"
		if len(head)+len(strings.Join(append(slices.Clone(alts), alt), " || "))+len(by)+4+len(noExemplars) > maxTraceQL {
			flush()
		}
		alts = append(alts, alt)
	}
	flush()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var server []tempoSeries
	var serverErr error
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
			done(r.c.tempoMetricsRange(r.ctx, q, r.window, step))
		}()
	}
	for _, q := range queries {
		read(q, func(s []tempoSeries, err error) {
			mu.Lock()
			defer mu.Unlock()
			if err != nil && serverErr == nil {
				serverErr = err
			}
			server = append(server, s...)
		})
	}
	// Their callers' spans, one place at a time: first the services that sent no span (fuse_inferred.go), whose callers'
	// view is all there is of them, then in the trace's order.
	order := slices.Clone(places)
	inferred := map[string]bool{}
	for _, res := range r.looked {
		if res.Inferred != nil {
			inferred[res.Key] = true
		}
	}
	slices.SortStableFunc(order, func(a, b *mplace) int {
		ia := slices.ContainsFunc(a.resources, func(k string) bool { return inferred[k] })
		ib := slices.ContainsFunc(b.resources, func(k string) bool { return inferred[k] })
		switch {
		case ia == ib:
			return 0
		case ia:
			return -1
		}
		return 1
	})
	callers := map[*mplace][]tempoSeries{}
	var callersErr error
	for i, p := range order {
		if i >= maxCallPlaces {
			break
		}
		read(withScope(strings.Replace(callersQuery, "PLACE", calleeCond(p.keys), 1), sc), func(s []tempoSeries, err error) {
			mu.Lock()
			defer mu.Unlock()
			if err != nil && callersErr == nil {
				callersErr = err
			}
			callers[p] = s
		})
	}
	wg.Wait()

	if serverErr != nil {
		failed[defs[0].id], failed[defs[1].id] = serverErr, serverErr
	} else {
		ran[defs[0].id], ran[defs[1].id] = true, true
	}
	if callersErr != nil {
		failed[defs[2].id], failed[defs[3].id] = callersErr, callersErr
	} else {
		ran[defs[2].id], ran[defs[3].id] = true, true
	}
	for _, p := range places {
		at := p.middle(r.f.Trace)
		var ms []Measure
		if serverErr == nil {
			ms = append(ms, outcomeMeasures(defs[0], defs[1], strings.Replace(serverQuery, "PLACE", serverCond(p.keys), 1), p, group(server, p), at)...)
		}
		if s, read := callers[p]; read && callersErr == nil {
			ms = append(ms, outcomeMeasures(defs[2], defs[3], strings.Replace(callersQuery, "PLACE", calleeCond(p.keys), 1), p, s, at)...)
		}
		for _, m := range ms {
			found[m.ID] = true
		}
		p.measures = append(p.measures, ms...)
	}
	if len(places) > maxCallPlaces {
		r.note("measures service.calls: read for the first %d services of the trace, of %d", maxCallPlaces, len(places))
	}
	return ran, found, failed
}
