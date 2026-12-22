package fusionapi

// The measures join of a fused read (include=measures): the dashboards' figures (measures.go) read for the places the trace
// ran on. Each measure is one range query for all the places of its group at once (a regular expression of their names), and
// its answer is split among them by their labels: the cost is the number of measures, whatever the size of the trace.

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SourceMeasures is the key of Fused.Sources (and Joins) for the measures.
const SourceMeasures = "measures"

// JoinPlacesWindow: the dashboards' figures for the pods, workloads, nodes and clusters the trace ran on and the links between
// its clusters, in its window (include=measures).
const JoinPlacesWindow = "places_window"

// Measure is one of the dashboards' figures, read for one place.
type Measure struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Unit  string `json:"unit"`
	// Dashboard is the Grafana panel it is taken from, as "<dashboard> › <panel>"; absent for a figure no panel shows as such.
	Dashboard string `json:"dashboard,omitempty"`
	// Query is the PromQL for this place alone, as it can be pasted into Grafana or Prometheus. It was read together with the
	// other places' (its matchers widened to all of them), which gives the same series; a token's namespace or cluster limits
	// were added to every selector of what was read.
	Query  string          `json:"query"`
	Series []MeasureSeries `json:"series"`
}

// MeasureSeries is one series of a measure for one place: most measures have one, a measure by direction one per direction.
type MeasureSeries struct {
	// Labels are those that tell the measure's series for the place apart (direction, dscp); for a link, also which cluster
	// measured it towards which (cluster, peer). Absent when the place has one series.
	Labels map[string]string `json:"labels,omitempty"`
	// AtSpans is the value at the point nearest the middle of the place's spanTime: when the trace was there, which in a
	// long or asynchronous trace is not the middle of the trace. Min, Max, Avg and Last summarise the points over the window.
	// All are absent when the series has no point (never zero for nothing).
	AtSpans *float64 `json:"atSpans,omitempty"`
	// EndedAt is, for a series that stops before the end of the window, the unix time of its last point: its source sent
	// nothing after (its last sample was at most measureLookback before, a rate's at most its rate window). From then on the
	// figure is missing, not its last value.
	EndedAt *float64 `json:"endedAt,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Avg     *float64 `json:"avg,omitempty"`
	Last    *float64 `json:"last,omitempty"`
	Points  []Point  `json:"points,omitempty"`
}

// FusedMeasures are the measures of a fused read, by the place they are about.
type FusedMeasures struct {
	// Groups are the groups asked for (measures=, or all of them for include=measures).
	Groups []string `json:"groups"`
	// StepSeconds is the step of every measure's points; RateWindow the window of their rates, as Grafana's $__rate_interval.
	StepSeconds float64 `json:"stepSeconds"`
	RateWindow  string  `json:"rateWindow"`

	Services  []ServiceMeasures  `json:"services,omitempty"`
	Pods      []PodMeasures      `json:"pods,omitempty"`
	Workloads []WorkloadMeasures `json:"workloads,omitempty"`
	Nodes     []NodeMeasures     `json:"nodes,omitempty"`
	Clusters  []ClusterMeasures  `json:"clusters,omitempty"`
	Links     []LinkMeasures     `json:"links,omitempty"`
	// Availability is the services' availability over a longer window (measures=availability, fuse_availability.go).
	Availability *AvailabilityMeasures `json:"availability,omitempty"`

	// Silent are the trace's clusters whose metrics stopped arriving before the end of the window, or never arrived in the
	// day before it: their places' figures stop or are missing because nothing came from them.
	Silent []SilentCluster `json:"silent,omitempty"`
	// Truncated names the measures whose read had more series than it takes: some places may lack some of theirs.
	Truncated []string `json:"truncated,omitempty"`
	// Missing are the measures that were read and had nothing for any place, with the telemetry that gives them.
	Missing []MissingMeasure `json:"missing,omitempty"`
	// Skipped says, by group, why a group asked for was not read: the trace has no such place, or the token may not.
	Skipped map[string]string `json:"skipped,omitempty"`
}

// ServiceMeasures are the measures of a service the trace ran in (or called): its requests and its callers' calls to it.
type ServiceMeasures struct {
	Cluster     string   `json:"cluster,omitempty"`
	ClusterName string   `json:"clusterName,omitempty"`
	Namespace   string   `json:"namespace,omitempty"`
	Service     string   `json:"service"`
	Resources   []string `json:"resources"`
	// SpanTime is from the first start to the last end of the trace's spans that ran here; for a service that sent no span,
	// of the calls made to it; for a dependency, of the spans of the resources it is tied to.
	SpanTime *ReadWindow `json:"spanTime,omitempty"`
	Measures []Measure   `json:"measures"`
}

// PodMeasures are the measures of a pod the trace ran in. Resources are the keys of the trace's resources in it.
type PodMeasures struct {
	Cluster     string   `json:"cluster,omitempty"`
	ClusterName string   `json:"clusterName,omitempty"`
	Namespace   string   `json:"namespace,omitempty"`
	Pod         string   `json:"pod"`
	Resources   []string `json:"resources"`
	// SpanTime is from the first start to the last end of the trace's spans that ran here; for a service that sent no span,
	// of the calls made to it; for a dependency, of the spans of the resources it is tied to.
	SpanTime *ReadWindow `json:"spanTime,omitempty"`
	Measures []Measure   `json:"measures"`
}

// WorkloadMeasures are the measures of the workload (all of its pods) a pod of the trace belongs to.
type WorkloadMeasures struct {
	Cluster     string      `json:"cluster,omitempty"`
	ClusterName string      `json:"clusterName,omitempty"`
	Namespace   string      `json:"namespace,omitempty"`
	Kind        string      `json:"kind"` // Deployment, StatefulSet or DaemonSet
	Name        string      `json:"name"`
	Resources   []string    `json:"resources"`
	SpanTime    *ReadWindow `json:"spanTime,omitempty"`
	Measures    []Measure   `json:"measures"`
}

// NodeMeasures are the measures of a node the trace's pods ran on.
type NodeMeasures struct {
	Cluster     string      `json:"cluster,omitempty"`
	ClusterName string      `json:"clusterName,omitempty"`
	Node        string      `json:"node"`
	Resources   []string    `json:"resources"`
	SpanTime    *ReadWindow `json:"spanTime,omitempty"`
	Measures    []Measure   `json:"measures"`
}

// ClusterMeasures are the measures of a cluster the trace ran in, as a whole.
type ClusterMeasures struct {
	Cluster     string      `json:"cluster"`
	ClusterName string      `json:"clusterName,omitempty"`
	Resources   []string    `json:"resources"`
	SpanTime    *ReadWindow `json:"spanTime,omitempty"`
	Measures    []Measure   `json:"measures"`
}

// LinkMeasures are the measures of the link between two clusters that calls of the trace crossed. A sorts before B; Calls
// is how many of the trace's calls (a span whose parent ran in the other cluster, or a call to a service inferred in the other
// cluster) crossed it, either way, and SpanTime from the first start to the last end of those calls (the spans that made them).
type LinkMeasures struct {
	A        string      `json:"a"`
	AName    string      `json:"aName,omitempty"`
	B        string      `json:"b"`
	BName    string      `json:"bName,omitempty"`
	Calls    int         `json:"calls"`
	SpanTime *ReadWindow `json:"spanTime,omitempty"`
	Measures []Measure   `json:"measures"`
}

// SilentCluster is a cluster of the trace that sent no metrics at the end of the window. LastData is when its newest sample
// was taken (absent when none arrived in the day before the window's end).
type SilentCluster struct {
	Cluster     string     `json:"cluster"`
	ClusterName string     `json:"clusterName,omitempty"`
	LastData    *time.Time `json:"lastData,omitempty"`
}

// MissingMeasure is a measure that was read and had nothing for any place of the trace: the telemetry that gives it (Needs)
// is off, or its places were not running or not reporting then (a pod that never started has no usage; a cluster that
// stopped sending is in Silent).
type MissingMeasure struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	// Needs is the telemetry that gives it.
	Needs string `json:"needs"`
	// Reason is not_reported (the store has none of what it is made of for these places: Needs says what gives it), or none
	// (what it is made of is sent from these clusters, and none of these places has any: no container here has stopped since
	// it started, no workload is below its replicas). An empty measure is an answer only as none.
	Reason string `json:"reason"`
}

// basisAsk is a question emptyIsNone answers: is what measure id is made of (basis) sent from these clusters?
type basisAsk struct {
	id, basis string
	clusters  []string
	scope     Scope
}

// emptyIsNone answers, for each measure that came back empty, whether the series it is made of are sent from its places'
// clusters at all (some over the window, up to its end or now): if they are, its places have none, which is an answer.
// One question per measure, few of them; one that fails leaves the measure "not reported".
func (r *fuseRun) emptyIsNone(asks []basisAsk) map[string]bool {
	out := map[string]bool{}
	done := map[string]bool{}
	end := r.c.readEnd(r.window)
	secs := strconv.Itoa(int(math.Ceil(max(end.Sub(r.window.From), time.Minute).Seconds()))) + "s"
	for _, a := range asks {
		if done[a.id] {
			continue // (a workload measure is read once per kind; the clusters are the same)
		}
		done[a.id] = true
		basis := strings.ReplaceAll(a.basis, "{SEL, ", "{")
		if len(a.clusters) > 0 {
			sel := lblCluster + matchAny(a.clusters)
			basis = strings.ReplaceAll(strings.ReplaceAll(a.basis, "{SEL, ", "{"+sel+", "), "{SEL}", "{"+sel+"}")
		}
		basis = strings.ReplaceAll(basis, "{SEL}", "")
		expr := `count(last_over_time(` + basis + `[` + secs + `]))`
		release, err := acquire(r.ctx, r.sem)
		if err != nil {
			return out
		}
		series, _, err := r.c.promRangeLookback(r.ctx, a.scope, expr, TimeRange{From: end, To: end}, time.Minute, 2, measureLookback)
		release()
		if err == nil && len(series) > 0 && len(series[0].Points) > 0 && series[0].Points[len(series[0].Points)-1][1] > 0 {
			out[a.id] = true
		}
	}
	return out
}

// The reasons of a MissingMeasure.
const (
	MissingNotReported = "not_reported"
	MissingNone        = "none"
)

var workloadKindNames = []string{"Deployment", "StatefulSet", "DaemonSet"}

// mplace is a place measures are read for: the values of its group's key labels (by label, "" where the trace does not say),
// the resources in it, and for a workload its kind.
type mplace struct {
	keys      map[string]string
	resources []string
	kind      int
	calls     int
	measures  []Measure
	// from and to are when the trace was here: the first start and the last end of its spans here (a link's, of the calls
	// that crossed it). Zero when none of them says when it ran.
	from, to time.Time
}

// during widens the place's time to cover a span's.
func (p *mplace) during(sp *Span) {
	if sp.Start.IsZero() {
		return
	}
	if p.from.IsZero() || sp.Start.Before(p.from) {
		p.from = sp.Start
	}
	end := sp.End
	if end.Before(sp.Start) {
		end = sp.Start
	}
	if end.After(p.to) {
		p.to = end
	}
}

// spanTime is the place's time for the answer, nil when it has none.
func (p *mplace) spanTime() *ReadWindow {
	if p.from.IsZero() {
		return nil
	}
	return &ReadWindow{From: p.from, To: p.to}
}

// middle is the unix time a place's values are taken at: the middle of its time, or of the trace's when it has none.
func (p *mplace) middle(tr *Trace) float64 {
	from, to := p.from, p.to
	if from.IsZero() {
		from, to = tr.Start, tr.End
	}
	return float64(from.UnixNano()+to.Sub(from).Nanoseconds()/2) / 1e9
}

func (p *mplace) id() string { return labelKey(p.keys) }

// measureRateWindow is the window of a measure's rates: as Grafana's $__rate_interval with samples every 30 seconds, the step
// and one more sample, and at least four samples.
func measureRateWindow(step time.Duration) string {
	w := max(step+30*time.Second, 2*time.Minute)
	return strconv.Itoa(int(w.Seconds())) + "s"
}

// resourceTimes are, for each resource, the spans that say when the trace was there: its own; for a service that sent no
// span (fuse_inferred.go), the calls made to it; for a dependency (fuse_deps.go), those of the trace's resources it is tied to.
func resourceTimes(tr *Trace, looked []*Resource) map[string][]*Span {
	out := map[string][]*Span{}
	for _, sp := range tr.Spans {
		out[sp.Resource] = append(out[sp.Resource], sp)
		for _, k := range uniqueInOrder(sp.Callees) {
			out[k] = append(out[k], sp)
		}
	}
	for _, r := range looked {
		if r.Dependency == nil {
			continue
		}
		var sps []*Span
		for _, v := range r.Dependency.Via {
			for _, sp := range out[v] {
				if !slices.Contains(sps, sp) {
					sps = append(sps, sp)
				}
			}
		}
		out[r.Key] = sps
	}
	return out
}

// measurePlaces are the places of a group the trace ran on: those of the looked-up resources, and for links the cluster pairs
// a call between two of them crossed.
func measurePlaces(group string, tr *Trace, looked []*Resource) []*mplace {
	byID := map[string]*mplace{}
	var order []*mplace
	add := func(keys map[string]string, res string, kind int) *mplace {
		k := labelKey(keys)
		p := byID[k]
		if p == nil {
			p = &mplace{keys: keys, kind: kind}
			byID[k] = p
			order = append(order, p)
		}
		if res != "" && !slices.Contains(p.resources, res) {
			p.resources = append(p.resources, res)
		}
		return p
	}
	switch group {
	case MeasureLinks:
		in := map[string]*Resource{}
		for _, r := range looked {
			in[r.Key] = r
		}
		spans := map[string]*Span{}
		for _, sp := range tr.Spans {
			spans[sp.SpanID] = sp
		}
		for _, sp := range tr.Spans {
			parent := spans[sp.ParentSpanID]
			if parent == nil || in[sp.Resource] == nil || in[parent.Resource] == nil {
				continue
			}
			a, b := in[parent.Resource].Cluster, in[sp.Resource].Cluster
			if a == "" || b == "" || a == b {
				continue
			}
			if b < a {
				a, b = b, a
			}
			p := add(map[string]string{lblLinkCluster: a, lblLinkPeer: b}, "", 0)
			p.calls++
			p.during(parent)
		}
		// A call to a service that sent no span crossed the link to the cluster that service runs in (fuse_inferred.go).
		for _, sp := range tr.Spans {
			from := in[sp.Resource]
			if from == nil || from.Cluster == "" {
				continue
			}
			var to []string
			for _, k := range sp.Callees {
				if r := in[k]; r != nil && r.Cluster != "" && r.Cluster != from.Cluster {
					to = append(to, r.Cluster)
				}
			}
			for _, b := range uniqueInOrder(to) {
				a := from.Cluster
				if b < a {
					a, b = b, a
				}
				p := add(map[string]string{lblLinkCluster: a, lblLinkPeer: b}, "", 0)
				p.calls++
				p.during(sp)
			}
		}
	default:
		for _, r := range looked {
			switch group {
			case MeasureService:
				if r.Service != "" {
					add(map[string]string{lblService: r.Service, lblNamespace: r.Namespace, lblCluster: r.Cluster}, r.Key, 0)
				}
			case MeasurePod:
				if r.Pod != "" {
					add(map[string]string{lblCluster: r.Cluster, lblNamespace: r.Namespace, lblPod: r.Pod}, r.Key, 0)
				}
			case MeasureWorkload:
				if kind, name, ok := measureWorkload(r); ok {
					add(map[string]string{lblCluster: r.Cluster, lblNamespace: r.Namespace, workloadKinds[kind].label: name}, r.Key, kind)
				}
			case MeasureNode:
				if r.Node != "" {
					add(map[string]string{lblCluster: r.Cluster, lblNode: r.Node}, r.Key, 0)
				}
			case MeasureCluster:
				if r.Cluster != "" {
					add(map[string]string{lblCluster: r.Cluster}, r.Key, 0)
				}
			}
		}
	}
	if group != MeasureLinks {
		byRes := map[string][]*mplace{}
		for _, p := range order {
			for _, k := range p.resources {
				byRes[k] = append(byRes[k], p)
			}
		}
		for k, sps := range resourceTimes(tr, looked) {
			for _, p := range byRes[k] {
				for _, sp := range sps {
					p.during(sp)
				}
			}
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].kind != order[j].kind {
			return order[i].kind < order[j].kind
		}
		return order[i].id() < order[j].id()
	})
	return order
}

// measureSelector is the matchers that read the places: per key label, one value or a regular expression of all of them.
// A label one of the places does not know is left out, so that place's series are read wherever it is (and its series say
// where, in their labels). A link is read with both of its clusters on either side, and split by pair afterwards.
func measureSelector(group string, places []*mplace) string {
	labels := slices.Sorted(maps.Keys(places[0].keys))
	if group == MeasureLinks {
		var clusters []string
		for _, p := range places {
			clusters = append(clusters, p.keys[lblLinkCluster], p.keys[lblLinkPeer])
		}
		clusters = uniqueInOrder(clusters)
		sort.Strings(clusters)
		return lblLinkCluster + matchAny(clusters) + ", " + lblLinkPeer + matchAny(clusters)
	}
	var ms []string
	for _, l := range labels {
		var vals []string
		known := true
		for _, p := range places {
			if p.keys[l] == "" {
				known = false
				break
			}
			vals = append(vals, p.keys[l])
		}
		if !known {
			continue
		}
		vals = uniqueInOrder(vals)
		sort.Strings(vals)
		ms = append(ms, l+matchAny(vals))
	}
	return strings.Join(ms, ", ")
}

// matchAny is the operator and value of a matcher for any of vals: = for one, =~ for several.
func matchAny(vals []string) string {
	if len(vals) == 1 {
		return "=" + quote(vals[0])
	}
	return "=~" + quote(regexAny(vals))
}

// owns says whether a series is a place's: its key labels hold the place's values (a link's either way round).
func (p *mplace) owns(group string, ls map[string]string) bool {
	if group == MeasureLinks {
		a, b := p.keys[lblLinkCluster], p.keys[lblLinkPeer]
		c, q := ls[lblLinkCluster], ls[lblLinkPeer]
		return (c == a && q == b) || (c == b && q == a)
	}
	for l, v := range p.keys {
		if v != "" && ls[l] != v {
			return false
		}
	}
	return true
}

// measureSeries is a series as a measure gives it: the labels that say which place it is about dropped (but for a link's,
// which say which way it was measured, and those the place does not know), and its value at the trace.
func measureSeries(group string, p *mplace, m MetricSeries, at float64) MeasureSeries {
	out := MeasureSeries{Min: m.Min, Max: m.Max, Avg: m.Avg, Last: m.Last, Points: m.Points}
	for k, v := range m.Labels {
		if group != MeasureLinks && p.keys[k] != "" {
			continue
		}
		if out.Labels == nil {
			out.Labels = map[string]string{}
		}
		out.Labels[k] = v
	}
	best := math.Inf(1)
	for _, pt := range m.Points {
		if d := math.Abs(pt[0] - at); d < best {
			best = d
			v := pt[1]
			out.AtSpans = &v
		}
	}
	return out
}

// measures reads the dashboards' figures for the places the trace ran on (include=measures).
func (r *fuseRun) measures() {
	groups := r.opts.Measures
	if !r.allowed(len(groups) > 0, SourceMeasures, SignalMetrics) {
		return
	}
	fm := &FusedMeasures{Groups: groups, Skipped: map[string]string{}}
	r.apply(func() { r.f.Measures = fm })
	if r.s.AppLimited {
		// The figures are about pods, nodes, clusters and links as such, not about an application's services.
		r.setSource(SourceMeasures, SourceNotAllowed)
		for _, g := range groups {
			fm.Skipped[g] = "a token limited to ikhnos applications sees only its applications' own series, and these figures are about places, not services"
		}
		return
	}
	r.setSource(SourceMeasures, SourceOK)
	step, err := ChooseStep(r.window, 0, r.opts.Points)
	if err != nil {
		r.warn(SourceMeasures, err)
		return
	}
	rate := measureRateWindow(step)
	times := measureTimes{rate: rate, start: strconv.FormatInt(r.window.From.Unix(), 10)}
	fm.StepSeconds, fm.RateWindow = step.Seconds(), rate

	type job struct {
		def    measureDef
		kind   int
		places []*mplace
		sel    string
		scope  Scope
		err    error
		series []MetricSeries
		trunc  bool
	}
	var jobs []*job
	placesOf := map[string][]*mplace{}
	var svcPlaces []*mplace
	var availServices, availWorkloads []*mplace
	for _, g := range groups {
		if g == MeasureAvailability {
			// (Tempo's TraceQL metrics and Prometheus, over a window of its own: fuse_availability.go)
			if availServices = measurePlaces(MeasureService, r.f.Trace, r.looked); len(availServices) == 0 {
				fm.Skipped[g] = noPlaces[g]
				continue
			}
			availWorkloads = measurePlaces(MeasureWorkload, r.f.Trace, r.looked)
			continue
		}
		if g == MeasureService {
			// (Tempo's TraceQL metrics, not Prometheus: fuse_service_measures.go)
			if !r.s.Allows(SignalTraces) {
				fm.Skipped[g] = "these figures are counted from traces, which this token may not read"
				continue
			}
			if svcPlaces = measurePlaces(g, r.f.Trace, r.looked); len(svcPlaces) == 0 {
				fm.Skipped[g] = noPlaces[g]
				continue
			}
			placesOf[g] = svcPlaces
			continue
		}
		if len(r.s.Namespaces) > 0 && g != MeasurePod && g != MeasureWorkload {
			fm.Skipped[g] = "these figures belong to no namespace, so a token limited to namespaces cannot read them"
			continue
		}
		places := measurePlaces(g, r.f.Trace, r.looked)
		scope := r.s
		if g == MeasureLinks {
			// Link series name their two clusters as cluster and peer, which a token's cluster limits would not match; a pair is
			// read only when the token may see both of its clusters (as the links screen does), and then as a whole.
			if err := r.s.NeedLinks(); err != nil {
				fm.Skipped[g] = err.Error()
				continue
			}
			var hidden []string
			places = slices.DeleteFunc(places, func(p *mplace) bool {
				if r.s.LinkPairVisible(p.keys[lblLinkCluster], p.keys[lblLinkPeer]) {
					return false
				}
				hidden = append(hidden, p.keys[lblLinkCluster]+"↔"+p.keys[lblLinkPeer])
				return true
			})
			scope = Scope{Signals: r.s.Signals}
			why := linksUnseen(r.f.Trace, r.looked)
			switch {
			case len(places) == 0 && len(hidden) > 0:
				fm.Skipped[g] = fmt.Sprintf("calls of the trace crossed %s, but this token may not see both clusters of %s", strings.Join(hidden, ", "), plural(len(hidden), "that pair", "those pairs"))
				continue
			case len(places) == 0:
				fm.Skipped[g] = noPlaces[g] + why
				continue
			case len(hidden) > 0:
				r.note("measures links: calls of the trace also crossed %s, which this token may not see both clusters of", strings.Join(hidden, ", "))
			}
		}
		if len(places) == 0 {
			fm.Skipped[g] = noPlaces[g]
			continue
		}
		placesOf[g] = places
		for _, d := range measuresOf(g) {
			if g != MeasureWorkload {
				jobs = append(jobs, &job{def: d, places: places, sel: measureSelector(g, places), scope: scope})
				continue
			}
			for kind := range workloadKinds {
				var of []*mplace
				for _, p := range places {
					if p.kind == kind {
						of = append(of, p)
					}
				}
				if _, ok := d.exprFor(kind, "", times); ok && len(of) > 0 {
					jobs = append(jobs, &job{def: d, kind: kind, places: of, sel: measureSelector(g, of), scope: scope})
				}
			}
		}
	}
	// The pods' requests are counted from traces too, when the token may read them (and the pods' other figures then still are).
	var podPlaces []*mplace
	if r.s.Allows(SignalTraces) {
		podPlaces = placesOf[MeasurePod]
	}
	if len(jobs) == 0 && len(svcPlaces) == 0 && len(podPlaces) == 0 && len(availServices) == 0 {
		return
	}
	r.start(func() {
		var svcRan, svcFound map[string]bool
		var svcFailed map[string]error
		var av *AvailabilityMeasures
		var avRan, avFound map[string]bool
		var avFailed map[string]error
		var wg sync.WaitGroup
		// Whether each cluster of the trace was still sending at the end of the window (not for a token limited to namespaces:
		// the newest-sample record belongs to no namespace).
		var silent []SilentCluster
		if clusters := traceClusters(r.s, r.looked); len(clusters) > 0 && len(r.s.Namespaces) == 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				silent = r.silentClusters(clusters)
			}()
		}
		if len(availServices) > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				av, avRan, avFound, avFailed = r.availability(availServices, availWorkloads)
			}()
		}
		if len(svcPlaces) > 0 || len(podPlaces) > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				svcRan, svcFound, svcFailed = r.traceMeasures(svcPlaces, podPlaces, step)
			}()
		}
		for _, j := range jobs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				release, err := acquire(r.ctx, r.sem)
				if err != nil {
					j.err = err
					return
				}
				defer release()
				expr, _ := j.def.exprFor(j.kind, j.sel, times)
				// Each place has a few series of a measure (one per direction, dscp, reason or claim); the limit is far above that, and an answer
				// that reaches it says so.
				j.series, j.trunc, j.err = r.c.promRangeLookback(r.ctx, j.scope, expr, r.window, step, min(len(j.places)*16, hardMaxSeries*4), measureLookback)
			}()
		}
		wg.Wait()

		found := map[string]bool{} // measure id -> some place had a series of it
		ran := map[string]bool{}
		failed := map[string]error{}
		maps.Copy(found, svcFound)
		maps.Copy(ran, svcRan)
		maps.Copy(failed, svcFailed)
		maps.Copy(found, avFound)
		maps.Copy(ran, avRan)
		maps.Copy(failed, avFailed)
		var truncated []string
		for _, j := range jobs {
			if j.err != nil {
				if _, ok := failed[j.def.id]; !ok {
					failed[j.def.id] = j.err
				}
				continue
			}
			ran[j.def.id] = true
			if j.trunc {
				truncated = append(truncated, j.def.id)
			}
			for _, p := range j.places {
				at := p.middle(r.f.Trace)
				var own []MeasureSeries
				for _, m := range j.series {
					if p.owns(j.def.group, m.Labels) {
						ms := measureSeries(j.def.group, p, m, at)
						// (up to now: a window that ends after it, around a trace of the last minutes, has nothing there yet)
						ms.endedEarly(TimeRange{From: r.window.From, To: r.c.readEnd(r.window)}, step)
						own = append(own, ms)
					}
				}
				if len(own) == 0 {
					continue
				}
				found[j.def.id] = true
				sort.SliceStable(own, func(a, b int) bool { return labelKey(own[a].Labels) < labelKey(own[b].Labels) })
				q, _ := j.def.exprFor(j.kind, measureSelector(j.def.group, []*mplace{p}), times)
				p.measures = append(p.measures, Measure{ID: j.def.id, Label: j.def.label, Unit: j.def.unit, Dashboard: j.def.dashboard, Query: q, Series: own})
			}
		}

		// For an empty measure whose emptiness can be an answer, whether what it is made of is sent from the places' clusters.
		var asks []basisAsk
		for _, j := range jobs {
			if b := measureBasis[j.def.id]; b != "" && ran[j.def.id] && !found[j.def.id] && j.err == nil {
				var cl []string
				for _, p := range j.places {
					if c := p.keys[lblCluster]; c != "" {
						cl = append(cl, c)
					}
				}
				asks = append(asks, basisAsk{id: j.def.id, basis: b, clusters: uniqueInOrder(cl), scope: j.scope})
			}
		}
		none := r.emptyIsNone(asks)
		// A list (the workloads that restarted, those below their replicas, the pods not running, by name) that has nothing in
		// it for a place, where what it is made of is sent, is an empty list: given as the measure with no series, not as missing.
		for _, j := range jobs {
			if !listMeasures[j.def.id] || j.err != nil || !(found[j.def.id] || none[j.def.id]) {
				continue
			}
			for _, p := range j.places {
				if slices.ContainsFunc(p.measures, func(m Measure) bool { return m.ID == j.def.id }) {
					continue
				}
				q, _ := j.def.exprFor(j.kind, measureSelector(j.def.group, []*mplace{p}), times)
				p.measures = append(p.measures, Measure{ID: j.def.id, Label: j.def.label, Unit: j.def.unit, Dashboard: j.def.dashboard, Query: q, Series: []MeasureSeries{}})
			}
			found[j.def.id] = true
		}
		r.apply(func() {
			for _, g := range groups {
				for _, p := range placesOf[g] {
					if len(p.measures) == 0 {
						continue
					}
					// The measures in the list's order, whatever order their reads finished in.
					sort.SliceStable(p.measures, func(a, b int) bool { return measureIndex(p.measures[a].ID) < measureIndex(p.measures[b].ID) })
					fm.add(g, p)
				}
			}
			for _, d := range allMeasureDefs() {
				if ran[d.id] && !found[d.id] {
					why := MissingNotReported
					if none[d.id] {
						why = MissingNone
					}
					fm.Missing = append(fm.Missing, MissingMeasure{ID: d.id, Group: d.group, Needs: d.needs, Reason: why})
				}
			}
			if av != nil {
				fm.Availability = av
				for _, id := range availabilityIDs {
					if ran[id] && !found[id] {
						fm.Missing = append(fm.Missing, MissingMeasure{ID: id, Group: MeasureAvailability, Needs: availabilityNeeds[id], Reason: MissingNotReported})
					}
				}
			}
			if len(fm.Skipped) == 0 {
				fm.Skipped = nil
			}
			fm.Silent = silent
			for _, sc := range silent {
				if sc.LastData == nil {
					r.f.Warnings = append(r.f.Warnings, fmt.Sprintf("measures: cluster %s sent no metrics in the day before the window's end: its metrics telemetry is off, or it has been silent that long", sc.Cluster))
					continue
				}
				r.f.Warnings = append(r.f.Warnings, fmt.Sprintf("measures: cluster %s stopped sending metrics before the end of the window (its newest sample was taken at %s): its places' figures stop or are missing because nothing came from it, not because a telemetry setting is off",
					sc.Cluster, sc.LastData.UTC().Format(time.RFC3339)))
			}
			r.f.Warnings = append(r.f.Warnings, linkDisagreements(fm.Links)...)
			fm.Truncated = slices.Sorted(slices.Values(truncated))
			for _, id := range truncated {
				r.f.Warnings = append(r.f.Warnings, fmt.Sprintf("measures %s: the store had more series than were read; some places may lack some of theirs", id))
			}
		})
		ids := slices.Sorted(maps.Keys(failed))
		for _, id := range ids {
			r.warn(SourceMeasures, fmt.Errorf("%s: %w", id, failed[id]))
		}
	})
}

// noPlaces says, by group, why a trace has no place of it.
var noPlaces = map[string]string{
	MeasurePod:          "no resource of the trace (of those looked up) names its pod",
	MeasureWorkload:     "no resource of the trace (of those looked up) names a Deployment, StatefulSet or DaemonSet",
	MeasureNode:         "no resource of the trace (of those looked up) names its node",
	MeasureCluster:      "no resource of the trace (of those looked up) names its cluster",
	MeasureLinks:        "no call of the trace crosses from one cluster to another (that you may see both of)",
	MeasureService:      "no resource of the trace (of those looked up) names its service",
	MeasureAvailability: "no resource of the trace (of those looked up) names its service",
}

// measureIndex is a measure's place in the list.
func measureIndex(id string) int {
	return slices.IndexFunc(allMeasureDefs(), func(d measureDef) bool { return d.id == id })
}

// add puts a place's measures in the answer, under its group.
func (fm *FusedMeasures) add(group string, p *mplace) {
	k := p.keys
	switch group {
	case MeasureService:
		fm.Services = append(fm.Services, ServiceMeasures{Cluster: k[lblCluster], Namespace: k[lblNamespace], Service: k[lblService], Resources: p.resources,
			SpanTime: p.spanTime(), Measures: p.measures})
	case MeasurePod:
		fm.Pods = append(fm.Pods, PodMeasures{Cluster: k[lblCluster], Namespace: k[lblNamespace], Pod: k[lblPod], Resources: p.resources, SpanTime: p.spanTime(), Measures: p.measures})
	case MeasureWorkload:
		fm.Workloads = append(fm.Workloads, WorkloadMeasures{Cluster: k[lblCluster], Namespace: k[lblNamespace], Kind: workloadKindNames[p.kind],
			Name: k[workloadKinds[p.kind].label], Resources: p.resources, SpanTime: p.spanTime(), Measures: p.measures})
	case MeasureNode:
		fm.Nodes = append(fm.Nodes, NodeMeasures{Cluster: k[lblCluster], Node: k[lblNode], Resources: p.resources, SpanTime: p.spanTime(), Measures: p.measures})
	case MeasureCluster:
		fm.Clusters = append(fm.Clusters, ClusterMeasures{Cluster: k[lblCluster], Resources: p.resources, SpanTime: p.spanTime(), Measures: p.measures})
	case MeasureLinks:
		fm.Links = append(fm.Links, LinkMeasures{A: k[lblLinkCluster], B: k[lblLinkPeer], Calls: p.calls, SpanTime: p.spanTime(), Measures: p.measures})
	}
}

// name gives the places the names of their clusters, where ikhnos knows them and the Scope may see them.
func (fm *FusedMeasures) name(s Scope, n *Names) {
	for i := range fm.Services {
		fm.Services[i].ClusterName = n.cluster(s, fm.Services[i].Cluster)
	}
	for i := range fm.Pods {
		fm.Pods[i].ClusterName = n.cluster(s, fm.Pods[i].Cluster)
	}
	for i := range fm.Workloads {
		fm.Workloads[i].ClusterName = n.cluster(s, fm.Workloads[i].Cluster)
	}
	for i := range fm.Nodes {
		fm.Nodes[i].ClusterName = n.cluster(s, fm.Nodes[i].Cluster)
	}
	for i := range fm.Clusters {
		fm.Clusters[i].ClusterName = n.cluster(s, fm.Clusters[i].Cluster)
	}
	for i := range fm.Links {
		fm.Links[i].AName, fm.Links[i].BName = n.cluster(s, fm.Links[i].A), n.cluster(s, fm.Links[i].B)
	}
	for i := range fm.Silent {
		fm.Silent[i].ClusterName = n.cluster(s, fm.Silent[i].Cluster)
	}
	if fm.Availability != nil {
		for i := range fm.Availability.Services {
			fm.Availability.Services[i].ClusterName = n.cluster(s, fm.Availability.Services[i].Cluster)
		}
	}
}
