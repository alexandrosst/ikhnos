package fusionapi

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// What a part of a fused read reports about itself.
const (
	SourceOK           = "ok"
	SourceNotRequested = "not requested"
	SourceNotAllowed   = "not allowed" // the token's scope does not include this signal
	SourceUnavailable  = "unavailable" // the store could not be reached: FUSION off or starting
	SourceError        = "error"

	// The keys of Fused.Sources beyond the three signals, for the log reads that are not tied to a span.
	SourceContextLogs = "contextLogs"
	SourceSystemLogs  = "systemLogs"
)

// sourceState is what a part of a read reports about itself when err ended it.
func sourceState(err error) string {
	if IsUnavailable(err) {
		return SourceUnavailable
	}
	return SourceError
}

// callerGone is the error of a context whose caller went away. A request that merely ran out of its time is not that: it
// still returns what the stores answered, with the parts that did not make it named in the sources and warnings.
func callerGone(ctx context.Context) error {
	if err := ctx.Err(); errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// FusedLogs says what became of the trace's log lines. The lines whose span is in the trace sit on that span; these
// are the rest.
type FusedLogs struct {
	// Total is the number of lines returned: at most max_logs, the newest of the trace's lines when it has more (Truncated).
	Total   int `json:"total"`
	Matched int `json:"matched"` // lines attached to a span
	// Unmatched carries a trace id but no span id, or the id of a span this read does not have.
	Unmatched []LogEntry `json:"unmatched,omitempty"`
	// Truncated says the trace has more lines than were returned: max_logs is shared between the pods that wrote them, each
	// giving its errors and newest lines first (Sources says which lost how many).
	Truncated bool `json:"truncated,omitempty"`
	// OnFilteredSpans counts lines that sit on spans span_* filters left out of the answer (they are in Total and Matched).
	OnFilteredSpans int `json:"onFilteredSpans,omitempty"`
	// Sources are the pods the lines came from, each with what it gave (read, shown, dropped, more). When the lines do not
	// fit max_logs, the cap is shared between them in turns, each giving its errors and newest lines first.
	Sources []LogSource `json:"sources,omitempty"`
}

// SystemLogs are the lines of the system namespaces on the nodes a trace ran on.
type SystemLogs struct {
	Namespaces []string   `json:"namespaces"`
	Nodes      []string   `json:"nodes"`
	Entries    []LogEntry `json:"entries"`
	Truncated  bool       `json:"truncated,omitempty"`
	// Sources are the pods (and journals) the lines came from, each with what it gave: the lines read of it, the entries
	// shown, the lines the cap left out, whether there were more further back, and when it stopped logging. The cap is
	// shared between them, so one that logs a lot cannot hide the others.
	Sources []LogSource `json:"sources"`
	// Kernel are the kernel's lines in the nodes' journals (the OOM killer, drivers), oldest first, max_system_logs of them:
	// there when the agent reads the nodes' journals (telemetry.systemLogs with journaling). KernelTruncated says there were
	// more.
	Kernel          []LogEntry `json:"kernel"`
	KernelTruncated bool       `json:"kernelTruncated,omitempty"`
	// NodeServices are the lines of the nodes' Kubernetes services in their journals (the kubelet and the container runtime,
	// or the one service of k3s, rke2 or MicroK8s): a pod that cannot start, an image that cannot be pulled, an eviction.
	// Oldest first, max_system_logs of them shared between the nodes and units (their sources are in Sources, with the unit
	// as service); there with the kernel's lines, when the agent reads the nodes' journals.
	NodeServices          []LogEntry `json:"nodeServices"`
	NodeServicesTruncated bool       `json:"nodeServicesTruncated,omitempty"`
}

// Fused is a trace with the logs and metrics saved around it: each span carries the log lines written under its id,
// and each resource the metric series of the same service, namespace and pod over the trace's time. A part that could
// not be read is named in Sources and Warnings; the trace itself always comes back or the whole read fails.
type Fused struct {
	*Trace
	Logs FusedLogs `json:"logs"`
	// SystemLogs is set when include=system_logs was asked for and the logs could be read.
	SystemLogs *SystemLogs `json:"systemLogs,omitempty"`
	// K8sEvents are the Kubernetes events about the trace's pods, workloads and nodes (include=k8s_events).
	K8sEvents *K8sEvents `json:"k8sEvents,omitempty"`
	// Dependencies are the services the trace's services were seen talking to that it does not show (include=dependencies).
	Dependencies *FusedDependencies `json:"dependencies,omitempty"`
	// Queries are the caller's own queries that are not about one resource (promql); the others sit on the resources.
	Queries []QueryResult `json:"queries,omitempty"`
	// Changes are events ikhnos recorded about the trace's services, nodes and clusters around the trace (include=changes).
	Changes []ChangeEvent `json:"changes,omitempty"`
	// SpansOmitted counts spans the span_* filters left out; the trace's spanCount is that of the whole trace.
	SpansOmitted int `json:"spansOmitted,omitempty"`
	// SpanMetricsOmitted counts spans that were given none of their resource's metrics or promql_spans queries because the
	// points all the spans may carry between them (maxSpanPoints) were spent on earlier spans.
	SpanMetricsOmitted int `json:"spanMetricsOmitted,omitempty"`
	// Application is the application the joins were narrowed to (application=); the trace's spans are all there regardless.
	Application *AppRef           `json:"application,omitempty"`
	Sources     map[string]string `json:"sources"`
	// Joins says in words how each requested signal was tied to the trace, because the two are not alike: a log line
	// carries the trace and span id, a metric sample carries neither.
	Joins map[string]string `json:"joins,omitempty"`
	// JoinedBy says the same as Joins, source by source, in the words of a closed list (the Join* constants), so a program
	// can tell an exact join from an associated one without reading the prose. It has the same keys as Joins.
	JoinedBy map[string]string `json:"joinedBy,omitempty"`
	// Window is the time the logs and metrics were read over: the trace's time padded by pad (cut to its newest 30 days).
	// Absent when the trace has no span with a start time, and so no window. MetricsStepSeconds is the metrics' step, when
	// they were read.
	Window             *ReadWindow `json:"window,omitempty"`
	MetricsStepSeconds float64     `json:"metricsStepSeconds,omitempty"`
	// PromQLWindow and PromQLStepSeconds are what the caller's queries were evaluated over (promql_pad, promql_step), when
	// there were any.
	PromQLWindow      *ReadWindow `json:"promqlWindow,omitempty"`
	PromQLStepSeconds float64     `json:"promqlStepSeconds,omitempty"`
	// Measures are the dashboards' figures for the pods, workloads, nodes and clusters the trace ran on and the links between
	// its clusters (include=measures).
	Measures *FusedMeasures `json:"measures,omitempty"`
	// Coverage says, for each part that was asked for, what its contents mean: complete (read in full), nothing_found (read
	// in full, and empty: nothing happened as far as the store knows), cut (a cap or the read's size left some out), stopped
	// (a source stopped reporting inside the window), or, for a part that was not read, its Sources status.
	Coverage map[string]string `json:"coverage,omitempty"`
	// Context names the organisation, the clusters and the applications the trace is part of, where ikhnos knows them.
	Context  *FusedContext `json:"context,omitempty"`
	Warnings []string      `json:"warnings,omitempty"`
}

// ReadWindow is a time range a fused read read over.
type ReadWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// How a part of a fused read is tied to the trace (Fused.JoinedBy). Only the first is exact; the rest are associated, not
// proven: what was read sits where the trace ran, when it ran, but carries nothing that says it belongs to the trace.
const (
	// JoinTraceID: the records carry the trace's id, and each sits on the span whose id it carries (include=logs).
	JoinTraceID = "trace_id"
	// JoinResourceWindow: what the same service, namespace and pod as a resource wrote or reported in the trace's window,
	// padded (include=context_logs, include=metrics, and promql queries that name a resource variable).
	JoinResourceWindow = "resource_window"
	// JoinNodeWindow: what was written on the nodes the trace ran on, in the trace's window (include=system_logs).
	JoinNodeWindow = "node_window"
	// JoinWindow: read once for the whole trace over its window, tied to no resource (promql queries that name none).
	JoinWindow = "window"
	// JoinResourceOrWindow is promql when some queries name a resource variable and some do not: each query is read the
	// one way or the other, its results on a resource (resource_window) or in queries (window). One word, so that a
	// program compares it and never splits it.
	JoinResourceOrWindow = "resource_or_window"
	// JoinTopology: the service ikhnos knows by the same name, namespace and cluster, as of now (include=topology).
	JoinTopology = "topology"
	// JoinChangesWindow: what ikhnos recorded about the trace's services, nodes and clusters around its window
	// (include=changes).
	JoinChangesWindow = "changes_window"
	// JoinPlacesWindow (fuse_measures.go): the dashboards' figures for the places the trace ran on (include=measures).
	// JoinEventsWindow (fuse_events.go): the Kubernetes events about them (include=k8s_events).
	// JoinTopologyNeighbours (fuse_deps.go): the services they were seen talking to that the trace does not show.
)

// JoinWords is every value Fused.JoinedBy may hold.
var JoinWords = []string{JoinTraceID, JoinResourceWindow, JoinNodeWindow, JoinWindow, JoinResourceOrWindow,
	JoinTopology, JoinChangesWindow, JoinPlacesWindow, JoinEventsWindow, JoinTopologyNeighbours}

// join says how a source was tied to the trace, in words and in the Join* words, so that the two cannot drift apart.
func (f *Fused) join(source, by, how string) {
	f.Joins[source], f.JoinedBy[source] = how, by
}

// FuseTrace reads one trace and joins logs and metrics to it as asked.
//
// It runs in three steps. Everything that can be the caller's mistake (a bad filter, a window or step out of bounds) is checked
// before any store is asked. Then each requested join is started (fuseRun's join methods, one per part of the answer), all
// at once, their store reads sharing one bound on how many are in flight. Last, when all are done, what was read about
// the resources is cut to each span and the options that only narrow the answer are applied.
func (c *Client) FuseTrace(ctx context.Context, s Scope, id string, opts FuseOptions) (*Fused, error) {
	if err := opts.defaults(); err != nil {
		return nil, err
	}
	if err := opts.checkFilters(s); err != nil {
		return nil, err
	}
	tr, err := c.Trace(ctx, s, id)
	if err != nil {
		return nil, err
	}
	var unanswered, depWarns []string
	var deps *FusedDependencies
	depsSource := ""
	if opts.Extras != nil && opts.joinsResources() {
		if _, shared := opts.Extras.(*topologyOnce); !shared {
			opts.Extras = &topologyOnce{Extras: opts.Extras} // read once, for the callees, the dependencies and the topology's own join
		}
	}
	if opts.joinsResources() && !tr.Start.IsZero() && (len(unansweredCalls(tr)) > 0 || opts.Dependencies) {
		// The services the trace called that sent no span (fuse_inferred.go), and with include=dependencies those it was seen
		// talking to that it does not show (fuse_deps.go), before anything is joined to the resources. Both read the topology
		// as it was when the trace ran, where the server keeps its history and the dependencies were asked for.
		var view *TopologyView
		asOfNow := true
		var verr error
		if opts.Extras != nil {
			if opts.Dependencies {
				view, asOfNow, verr = dependencyTopology(ctx, tr, opts.Extras, c.now())
			} else {
				view, verr = opts.Extras.Topology(ctx) // (a topology that cannot be read is reported by the topology's own join)
			}
		}
		w, _ := windowAround(tr, opts.Pad, MaxLogWindow)
		unanswered = inferCallees(tr, s, view, c.inferredPods(ctx, s, w))
		switch {
		case !opts.Dependencies:
		case s.AppLimited:
			depsSource = SourceNotAllowed
			depWarns = append(depWarns, "dependencies: a token limited to ikhnos applications sees only its applications' own services, so the services they talk to are not read")
		case opts.Extras == nil:
			depsSource = SourceUnavailable
			depWarns = append(depWarns, "dependencies: this server has no topology to read")
		case verr != nil || view == nil:
			depsSource = SourceUnavailable
			depWarns = append(depWarns, fmt.Sprintf("dependencies: the topology could not be read: %v", verr))
		default:
			deps, depWarns = c.findDependencies(ctx, s, tr, opts, view, asOfNow)
			depsSource = SourceOK
		}
	}
	run, err := c.newFuseRun(ctx, s, tr, opts)
	if err != nil {
		return nil, err
	}
	if opts.Dependencies {
		if depsSource == "" { // (no span has a start time: there is no time to read the topology or the health at)
			depsSource = SourceUnavailable
			depWarns = append(depWarns, "dependencies: no span of the trace has a start time, so there is no time to read them at")
		}
		run.f.Sources[SourceDependencies] = depsSource
		run.f.Dependencies = deps
		run.f.join(SourceDependencies, JoinTopologyNeighbours, "associated, not proven: services the trace's services were seen talking to "+
			"(ikhnos's topology, made of the traffic the agents observed, as of the trace's time) that the trace does not show, "+
			"joined as resources marked as a dependency. The topology says the services talk, not that this request went there")
		for _, w := range depWarns {
			run.note("%s", w)
		}
	}
	if len(unanswered) > 0 {
		run.note("callees: %d call(s) got no span from the service they went to, and nothing in them names a service ikhnos knows (spans %s), "+
			"so nothing of their callee is joined", len(unanswered), strings.Join(firstOf(unanswered, 3, func(rest int) string { return fmt.Sprintf("and %d more", rest) }), ", "))
	}
	if tr.Start.IsZero() {
		// No span says when it ran, so there is no window to read anything in (it would be read around the year 1). Only what
		// needs no window, the topology as of now, is joined; the rest is said to be what it is: read, with nothing in it.
		run.note("the trace has no span with a start time, so nothing read in a window around it is joined: no logs, metrics, queries or changes")
		// A part is "ok" (read, with nothing in it) only if it could have been read: one the caller may not read is "not
		// allowed" here as it is when the trace has a window, so that the answer does not depend on the trace to say what the
		// token may do. The changes are ikhnos' own and need no signal.
		for _, k := range []struct {
			asked          bool
			source, signal string
		}{{opts.Logs, SignalLogs, SignalLogs}, {opts.ContextLogs, SourceContextLogs, SignalLogs}, {opts.Metrics, SignalMetrics, SignalMetrics},
			{len(opts.PromQL) > 0, SourcePromQL, SignalMetrics}, {len(opts.Measures) > 0, SourceMeasures, SignalMetrics},
			{opts.K8sEvents, SourceK8sEvents, SignalLogs},
			{opts.Changes, SourceChanges, ""}} {
			if k.asked && (k.signal == "" || run.allowed(true, k.source, k.signal)) {
				run.setSource(k.source, SourceOK)
			}
		}
		if run.systemLogsAllowed() {
			run.setSource(SourceSystemLogs, SourceOK)
		}
		if opts.Topology {
			untimed := opts
			untimed.Changes = false
			run.opts = untimed
			run.ikhnos()
		}
	} else {
		run.traceLogs()
		run.contextLogs()
		run.systemLogs()
		run.k8sEvents()
		run.metrics()
		run.promQL()
		run.measures()
		run.ikhnos()
	}
	run.wg.Wait()
	if err := callerGone(ctx); err != nil {
		return nil, err
	}
	run.failureWarnings()
	f := run.f
	coverage(f)
	// A span is cut with at least one step either side: the samples of a long trace are a step apart, and a span shorter than
	// that, widened by span_pad alone, would often fall between two of them and get none of the points that cover its time.
	cuts := spanCuts{metrics: opts.Metrics, queries: len(opts.PromQL) > 0 && opts.PromQLSpans,
		metricsPad: max(opts.SpanPad, run.step), queriesPad: max(opts.SpanPad, run.qstep)}
	if f.SpanMetricsOmitted = attachToSpans(f, opts, cuts); f.SpanMetricsOmitted > 0 {
		f.Warnings = append(f.Warnings, fmt.Sprintf("spans: the spans carry at most %d metric and query points between them; %d later spans (in start order) "+
			"carry none (spanMetricsOmitted), though their resources carry the series over the whole trace", maxSpanPoints, f.SpanMetricsOmitted))
	}
	shape(f, opts)
	nameFused(f, s, opts.Names)
	tidyWarnings(f)
	return f, nil
}

// tidyWarnings gives each warning once (a store that is down is found down once for each of the trace's resources), and in an
// order of their own: the joins run at once and finish in any order, and the same read must say the same thing the same way
// twice.
func tidyWarnings(f *Fused) {
	f.Warnings = uniqueInOrder(f.Warnings)
	sort.Strings(f.Warnings)
}

// fuseRun is one fused read in progress: the answer being built, and what every join of it shares.
type fuseRun struct {
	c    *Client
	ctx  context.Context
	s    Scope
	opts FuseOptions
	f    *Fused

	// looked is the resources worth a lookup of their own: those with a service or a pod (of the application, when the read is
	// narrowed to one), at most maxFusedResources. logServices is whose trace-linked lines are read.
	looked      []*Resource
	logServices []string
	// appResources is, when the read is narrowed to an application, every resource of the trace that is part of it, before
	// the span_* filters and the cut to maxFusedResources narrow looked. The trace's own lines and the system lines of its
	// nodes are read for all of these: those cuts are about what is joined to each resource, and a line on a span the filters
	// leave out must still be counted (logs.onFilteredSpans), as it is when the read is not narrowed.
	appResources []*Resource
	// window is the trace's time padded by pad, which logs and metrics are read over; step the metrics' step. qwin and qstep
	// are the caller's queries' (promql_pad, promql_step), the same unless asked otherwise.
	window, qwin TimeRange
	step, qstep  time.Duration

	// failed is, per part and per error, the keys of the resources whose own read of that part failed so (resourceFailed); the
	// warnings name them once the joins are done (failureWarnings).
	failed map[string]map[string][]string

	sem chan struct{} // bounds the store reads of all the joins together (fuseConcurrency)
	wg  sync.WaitGroup

	// calleeIx is the topology the callers' view names a service with (calleeCond), read once: callees.
	calleeOnce sync.Once
	calleeIx   *topoIndex
	mu         sync.Mutex // guards f (and the resources' fields) while the joins run
}

// newFuseRun sets up the answer (its sources, joins and the warnings known before anything is read), chooses the resources to
// look up and works out the windows and steps, refusing a window or step that cannot be read.
func (c *Client) newFuseRun(ctx context.Context, s Scope, tr *Trace, opts FuseOptions) (*fuseRun, error) {
	f := &Fused{Trace: tr, Sources: map[string]string{SignalTraces: SourceOK, SignalLogs: SourceNotRequested, SignalMetrics: SourceNotRequested},
		Joins: map[string]string{}, JoinedBy: map[string]string{}}
	if opts.Logs {
		f.join(SignalLogs, JoinTraceID, "exact: log records of the trace's services that carry this trace's id, each placed on the span whose id it carries")
	}
	if opts.ContextLogs {
		f.Sources[SourceContextLogs] = SourceNotRequested
		f.join(SourceContextLogs, JoinResourceWindow, "associated, not proven: lines with no trace id from the same service, namespace and pod, from pad before the trace to 10 seconds after it (the newest kept, so those during and just before it); on the resource, not on a span")
	}
	if opts.SystemLogs {
		f.Sources[SourceSystemLogs] = SourceNotRequested
		f.join(SourceSystemLogs, JoinNodeWindow, "associated, not proven: lines of "+strings.Join(opts.SystemNamespaces, ", ")+" on the nodes the trace's pods ran on, and the kernel's lines in their journals, from pad before the trace to 10 seconds after it")
	}
	if opts.K8sEvents {
		f.Sources[SourceK8sEvents] = SourceNotRequested
		f.join(SourceK8sEvents, JoinEventsWindow, "associated, not proven: the events Kubernetes recorded about the pods the trace's resources ran in, their workloads and nodes, from changes_before before the trace to pad after it")
	}
	if opts.Metrics {
		f.join(SignalMetrics, JoinResourceWindow, "associated, not proven: series saved for the same service, namespace and pod (the service's own series of that pod, or naming no pod); each resource carries them over the trace's time and each span the points inside its own time (plus span_pad, or the step when it is longer, either side); a metric sample carries no trace id")
	}
	if len(opts.PromQL) > 0 {
		f.Sources[SourcePromQL] = SourceNotRequested
		how := "associated, not proven: your own queries, each evaluated for a resource with its service, namespace and pod filled in (or once for the trace), over the trace's time; a metric sample carries no trace id"
		if opts.Application != nil && !opts.PromQLAsWritten {
			how += "; a query for the trace as a whole (or one naming only ${namespace} or ${cluster}) reads the " +
				"application's series only: its service names, as service_name, and its namespaces and clusters are on " +
				"every selector, so a series is matched by service_name only, not also by its workload's name " +
				"(k8s_deployment_name and the like) as a metrics read narrowed to the application is " +
				"(promql_as_written=true keeps it as written)"
		}
		f.join(SourcePromQL, promQLJoin(opts.PromQL), how)
	}
	if len(opts.Measures) > 0 {
		f.Sources[SourceMeasures] = SourceNotRequested
		f.join(SourceMeasures, JoinPlacesWindow, "associated, not proven: the Grafana dashboards' figures, with their PromQL, for the pods, workloads, nodes and "+
			"clusters the trace's resources ran in and the links between clusters its calls crossed, over the trace's window; a metric sample carries no trace id")
	}
	opts.ikhnosJoins(f)
	run := &fuseRun{c: c, ctx: ctx, s: s, opts: opts, f: f, sem: make(chan struct{}, fuseConcurrency)}

	// A trace that spans weeks must not turn into an unbounded store read (nor one Loki refuses).
	var cut bool
	if run.window, cut = windowAround(tr, opts.Pad, MaxLogWindow); cut {
		run.note("the trace is longer than %d days; logs and metrics cover its last %d days", int(MaxLogWindow.Hours()/24), int(MaxLogWindow.Hours()/24))
	}
	if opts.Metrics && s.Allows(SignalMetrics) {
		var err error
		if run.step, err = ChooseStep(run.window, 0, opts.Points); err != nil {
			return nil, err
		}
	}
	if len(opts.PromQL) > 0 && s.Allows(SignalMetrics) {
		run.qwin = run.window
		if opts.PromQLPad > 0 {
			if run.qwin, cut = windowAround(tr, opts.PromQLPad, MaxWindow); cut {
				run.note("promql: the trace and promql_pad are longer than %d days; the queries cover the last %d days", int(MaxWindow.Hours()/24), int(MaxWindow.Hours()/24))
			}
		}
		chosen, err := ChooseStep(run.qwin, opts.PromQLStep, opts.Points)
		if err != nil {
			return nil, err
		}
		if run.qstep = opts.PromQLStep; run.qstep == 0 {
			run.qstep = chosen
		}
	}
	if !tr.Start.IsZero() {
		// What was read over, so that a reader can tell an empty answer from one read in another window than it thought. (A
		// trace with no start time has no window: nothing is read in one, see FuseTrace.)
		f.Window = &ReadWindow{From: run.window.From, To: run.window.To}
		f.MetricsStepSeconds = run.step.Seconds()
		if run.qstep > 0 {
			f.PromQLWindow, f.PromQLStepSeconds = &ReadWindow{From: run.qwin.From, To: run.qwin.To}, run.qstep.Seconds()
		}
	}
	run.chooseResources()
	return run, nil
}

// chooseResources tags every resource with its applications and picks those to look up (looked, logServices), saying what was
// left out and which resources cannot be pinned to one cluster or namespace.
func (r *fuseRun) chooseResources() {
	tr, opts := r.f.Trace, r.opts
	tagApplications(tr.Resources, opts.Applications)
	looked := tr.Resources
	r.logServices = tr.Services
	if opts.Application != nil {
		ref := opts.Application.Ref()
		r.f.Application = &ref
		var warns []string
		// (the dependencies are kept with the application's resources they are tied to, and are no part of its warnings)
		own := slices.DeleteFunc(slices.Clone(tr.Resources), func(res *Resource) bool { return res.Dependency != nil })
		looked, warns = focusResources(opts.Application, own)
		r.f.Warnings = append(r.f.Warnings, warns...)
		r.logServices = servicesOf(looked) // (the trace's own lines are of its own services)
		in := map[string]bool{}
		for _, res := range looked {
			in[res.Key] = true
		}
		for _, res := range tr.Resources {
			if res.Dependency != nil && slices.ContainsFunc(res.Dependency.Via, func(k string) bool { return in[k] }) {
				looked = append(looked, res)
			}
		}
		r.appResources = looked
	}
	if opts.Spans.active() {
		// Only the spans the span_* filters keep are returned, so what is joined to the resources is what those spans ran on: a
		// resource none of whose spans is kept has no span left in the answer for its metrics, context lines or queries. (The
		// trace's own lines are still read for every service: those on spans left out are counted, in logs.onFilteredSpans.)
		kept := map[string]bool{}
		for _, sp := range tr.Spans {
			if opts.Spans.keeps(sp) {
				kept[sp.Resource] = true
				for _, k := range sp.Callees { // a service that sent no span is kept with the calls that went to it
					kept[k] = true
				}
			}
		}
		looked = slices.DeleteFunc(slices.Clone(looked), func(res *Resource) bool {
			// (a dependency is kept with the kept resources it is tied to)
			return !kept[res.Key] && (res.Dependency == nil || !slices.ContainsFunc(res.Dependency.Via, func(k string) bool { return kept[k] }))
		})
		if len(looked) == 0 {
			r.note("no span matches the span_* filters, so nothing is joined")
		}
	}
	looked = slices.DeleteFunc(slices.Clone(looked), func(res *Resource) bool { return res.Service == "" && res.Pod == "" })
	// The dependencies are looked up on top of the trace's own resources, never in their place: they are bounded already
	// (maxDepsJoined, maxDepPods), and a large trace must not lose its own services to them.
	var deps []*Resource
	looked = slices.DeleteFunc(looked, func(res *Resource) bool {
		if res.Dependency != nil {
			deps = append(deps, res)
			return true
		}
		return false
	})
	if len(looked) > maxFusedResources {
		r.note("the trace has more than %d resources; those with the most error spans, then the most spans, are looked up, and the rest "+
			"have no metrics, context logs, queries or topology here", maxFusedResources)
		looked = mostTelling(looked, tr.Spans, opts.Spans, maxFusedResources)
	}
	looked = append(looked, deps...)
	r.looked = looked
	if opts.Metrics || opts.ContextLogs || opts.K8sEvents || len(opts.PromQL) > 0 || len(opts.Measures) > 0 || opts.Topology || opts.Changes ||
		opts.Dependencies {
		// Each resource says whether it was looked up, so that one left out (by the cap, the span_* filters, application=, or
		// for naming neither a service nor a pod) is not taken for one that was searched and had nothing.
		in := make(map[*Resource]bool, len(looked))
		for _, res := range looked {
			in[res] = true
		}
		for _, res := range tr.Resources {
			was := in[res]
			res.Looked = &was
		}
	}
	if opts.Metrics || opts.ContextLogs {
		// A resource that does not say which cluster (or namespace) it is from cannot be pinned to one: the series and lines of the
		// same service or pod in every cluster (or namespace) are read for it - a pod called web-0 exists in each - and the answer
		// must say so.
		for _, d := range []struct {
			what, attr, where string
			of                func(*Resource) string
		}{
			{"cluster id", attrCluster, "cluster", func(res *Resource) string { return res.Cluster }},
			{"namespace", attrNamespace, "namespace", func(res *Resource) string { return res.Namespace }},
		} {
			var unpinned []string
			for _, res := range looked {
				if d.of(res) == "" {
					unpinned = append(unpinned, res.Key)
				}
			}
			if len(unpinned) > 0 {
				sort.Strings(unpinned)
				r.note("%d resource(s) carry no %s (%s), so their metrics and context logs may include those of a service or pod of the same name in another %s: %s", len(unpinned), d.what, d.attr, d.where, names(unpinned))
			}
		}
	}
}

// mostTelling is the n resources whose spans say the most: those with the most error spans, then the most spans, then the
// first in the trace's order (by identity, see buildTrace), so that the choice is the same however Tempo ordered the trace.
// Only the spans the span filter keeps count. The resources are returned in the trace's order.
func mostTelling(resources []*Resource, spans []*Span, filter SpanFilter, n int) []*Resource {
	errs, count := map[string]int{}, map[string]int{}
	for _, sp := range spans {
		if filter.active() && !filter.keeps(sp) {
			continue
		}
		count[sp.Resource]++
		if sp.Status == "error" {
			errs[sp.Resource]++
		}
		// A service that sent no span (inferred from the calls to it) has the calls' errors: a callee that died mid-request
		// is what the read is most about, and must not be the first left out of a large trace.
		for _, k := range sp.Callees {
			count[k]++
			if sp.Status == "error" {
				errs[k]++
			}
		}
	}
	order := make(map[*Resource]int, len(resources))
	for i, res := range resources {
		order[res] = i
	}
	ranked := slices.Clone(resources)
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i].Key, ranked[j].Key
		if errs[a] != errs[b] {
			return errs[a] > errs[b]
		}
		return count[a] > count[b]
	})
	ranked = ranked[:n]
	sort.Slice(ranked, func(i, j int) bool { return order[ranked[i]] < order[ranked[j]] })
	return ranked
}

// setSource records how a part of the answer went. A part that already failed stays failed: later reads of it only add to it.
func (r *fuseRun) setSource(signal, state string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur := r.f.Sources[signal]; cur == SourceError || cur == SourceUnavailable {
		return
	}
	r.f.Sources[signal] = state
}

// warn records that a part failed, and why.
func (r *fuseRun) warn(signal string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.f.Sources[signal] = sourceState(err)
	r.f.Warnings = append(r.f.Warnings, fmt.Sprintf("%s: %v", signal, err))
}

// resourceFailed records that a part of one resource failed: the part's source as warn does, the error on the resource itself
// (Resource.Errors), so that a resource whose read failed does not look like one that had nothing, and its key for the warning.
func (r *fuseRun) resourceFailed(signal string, res *Resource, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.f.Sources[signal] = sourceState(err)
	if res.Errors == nil {
		res.Errors = map[string]string{}
	}
	msg := err.Error()
	res.Errors[signal] = msg
	if r.failed == nil {
		r.failed = map[string]map[string][]string{}
	}
	if r.failed[signal] == nil {
		r.failed[signal] = map[string][]string{}
	}
	r.failed[signal][msg] = append(r.failed[signal][msg], res.Key)
}

// failureWarnings adds one warning per part and error that resources failed with, naming the resources.
func (r *fuseRun) failureWarnings() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, signal := range slices.Sorted(maps.Keys(r.failed)) {
		for _, msg := range slices.Sorted(maps.Keys(r.failed[signal])) {
			keys := uniqueInOrder(r.failed[signal][msg])
			sortResourceKeys(keys)
			r.f.Warnings = append(r.f.Warnings, fmt.Sprintf("%s: %s (resources %s)", signal, msg, strings.Join(keys, ", ")))
		}
	}
}

// sortResourceKeys sorts resource keys (r1, r2 ... r10) by their number, as the resources are listed.
func sortResourceKeys(keys []string) {
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) < len(keys[j])
		}
		return keys[i] < keys[j]
	})
}

// note adds a warning.
func (r *fuseRun) note(format string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.f.Warnings = append(r.f.Warnings, fmt.Sprintf(format, a...))
}

// linesAfter is how far past the trace's end the lines around it (context_logs, system_logs and the kernel's) are read.
const linesAfter = 10 * time.Second

// around is the window the lines around the trace are read over: from pad before it to linesAfter after its end (pad, when
// that is shorter). They are read newest first and cut to their limit, so over the whole window a busy service's lines would
// all be from the minutes after the trace ended, and none from the request itself or what led up to it; read to just after
// the end, the newest are the lines during the trace and before it, which is what context means.
func (r *fuseRun) around() TimeRange {
	w := r.window
	if r.f.End.IsZero() {
		return w
	}
	if end := r.f.End.Add(min(linesAfter, r.opts.Pad)); end.Before(w.To) && end.After(w.From) {
		w.To = end
	}
	return w
}

// apply runs fn holding the answer's lock.
func (r *fuseRun) apply(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn()
}

// start runs fn in its own goroutine, waited for before the answer is shaped.
func (r *fuseRun) start(fn func()) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		fn()
	}()
}

// forEachLooked runs fn for every looked-up resource, each in its own goroutine but at most fuseConcurrency at a time across all
// the joins of the read: a trace of many resources must not take every slot the stores share. A resource that cannot get a slot
// before the deadline is recorded as a failure of signal.
func (r *fuseRun) forEachLooked(signal string, fn func(*Resource) error) {
	r.forEach(r.looked, signal, fn)
}

// forEach is forEachLooked for some of the resources.
func (r *fuseRun) forEach(resources []*Resource, signal string, fn func(*Resource) error) {
	for _, res := range resources {
		res := res
		r.start(func() {
			release, err := acquire(r.ctx, r.sem)
			if err != nil {
				r.resourceFailed(signal, res, err)
				return
			}
			defer release()
			if err := fn(res); err != nil {
				r.resourceFailed(signal, res, err)
			}
		})
	}
}

// allowed says whether a requested part may be read at all, recording why not when it may not.
func (r *fuseRun) allowed(requested bool, source, signal string) bool {
	if !requested {
		return false
	}
	if !r.s.Allows(signal) {
		r.setSource(source, SourceNotAllowed)
		return false
	}
	return true
}
