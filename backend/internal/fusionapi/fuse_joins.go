package fusionapi

import (
	"slices"
	"strings"
	"time"
)

// The joins of a fused read, one method of fuseRun each: what it reads, and where in the answer it puts it (see FuseTrace).

// FusedReads is how many store reads one fused read is charged for a caller with Scope s, by what it asks for (opts)
// and may read, as the joins below make them: the trace (Tempo), then one Loki read for each of logs, context_logs and
// system_logs, one Prometheus read for metrics, one for each of its own queries (promql) and one for each group of measures. The topology and the
// changes are ikhnos' own and read no store. It counts what is asked, not what the trace turns out to need (a resource's
// own reads after the joint one, a query once per resource), so that the charge is known before the trace is read: it is
// the least the read makes, and the server bounds the charge (chargeReads) all the same. What the caller may not read
// is not read and not counted: a signal it has not, the system logs and promql of a caller limited to applications.
func FusedReads(s Scope, opts FuseOptions) int {
	n := 1
	if s.Allows(SignalLogs) {
		// (system_logs reads the system namespaces' lines and the kernel's: two; context_logs the lines around the trace and the
		// warnings and errors before them: two)
		for _, asked := range []bool{opts.Logs, opts.ContextLogs, opts.ContextLogs, opts.SystemLogs && !s.AppLimited, opts.SystemLogs && !s.AppLimited,
			opts.K8sEvents && !s.AppLimited} {
			if asked {
				n++
			}
		}
	}
	if s.Allows(SignalMetrics) {
		if opts.Metrics {
			n++
		}
		if !s.AppLimited { // (refused before any read, see checkFilters; the measures are not read for such a caller)
			n += len(opts.PromQL) + len(opts.Measures)
			if opts.Dependencies {
				n++ // whether they send traces of their own
			}
		}
	}
	return n
}

// promQLJoin is how the caller's queries are tied to the trace: those that name a resource variable for each resource, the
// others once for the whole trace (see FuseOptions.PromQL).
func promQLJoin(qs []PromQuery) string {
	per, whole := false, false
	for i := range qs {
		if qs[i].perResource {
			per = true
		} else {
			whole = true
		}
	}
	switch {
	case per && whole:
		return JoinResourceOrWindow
	case per:
		return JoinResourceWindow
	}
	return JoinWindow
}

// traceLogs reads the lines that carry the trace's id and puts each on its span (include=logs).
func (r *fuseRun) traceLogs() {
	if !r.allowed(r.opts.Logs, SignalLogs, SignalLogs) {
		return
	}
	narrowed := r.opts.Application != nil
	if len(r.logServices) == 0 && narrowed { // nothing to read lines of (an empty list would mean every service)
		r.setSource(SignalLogs, SourceOK)
		return
	}
	r.start(func() {
		release, err := acquire(r.ctx, r.sem) // (one read, but one of the read's all the same: see fuseConcurrency)
		if err != nil {
			r.warn(SignalLogs, err)
			return
		}
		// Newest first, so that what a pod loses to the cap is its oldest lines, not the ones near the trace's end, where a
		// failing request usually writes what went wrong. They are put back in time order for the answer. A pool larger than max_logs is read, for the cap to be shared between the pods that wrote them when they do not fit;
		// when a few pods filled it on their own, the others are read again without them.
		f := LogFilter{TraceID: r.f.TraceID, Services: r.logServices, Severity: r.opts.LogSeverity, Contains: r.opts.LogContains, Backward: true}
		pool := min(tracePool*r.opts.MaxLogs, lokiMaxEntries)
		lines, full, err := r.c.Logs(r.ctx, r.s, f, r.window, pool)
		more := func(LogSource) bool { return full }
		if noisy := noisyPods(lines, full); err == nil && len(noisy) > 0 {
			f.notPods = noisy
			rest, restFull, rerr := r.c.Logs(r.ctx, r.s, f, r.window, pool)
			if rerr != nil {
				r.note("logs: the pods %s filled the read; the other pods' lines could not be read without them: %v", strings.Join(noisy, ", "), rerr)
			} else {
				lines = append(slices.DeleteFunc(lines, func(l LogEntry) bool { return !slices.Contains(noisy, l.Pod) }), rest...)
				more = func(k LogSource) bool { return slices.Contains(noisy, k.Pod) || restFull }
			}
		}
		release()
		if err != nil {
			r.warn(SignalLogs, err)
			return
		}
		if narrowed {
			// The read named the services; a line is kept only if it is from one of the application's resources' own places (a
			// service of the same name in another namespace or cluster, on the same trace, is not part of what was asked for).
			// It is the application's every resource, not looked: a resource whose spans the span_* filters all leave out, or one
			// past the first maxFusedResources, still wrote lines on this trace, and those are counted as they are without
			// application= (logs.onFilteredSpans), not dropped.
			lines = slices.DeleteFunc(lines, func(l LogEntry) bool { return !fromOneOf(l, r.appResources) })
		}
		// When they do not fit, each pod gets its turn, its errors and newest lines first: one service that logs a line for
		// every item of a loop cannot hide the one line another wrote when it failed. Each line sits on its own span, so its
		// repeats are not collapsed.
		// (No end: a trace's lines end with it, which is no source going quiet.)
		lines, sources := fairShare(lines, r.opts.MaxLogs, time.Time{}, more, false)
		truncated := false
		for _, src := range sources {
			truncated = truncated || src.More || src.Dropped > 0
		}
		r.apply(func() {
			r.f.Sources[SignalLogs] = SourceOK
			r.f.Logs.Sources = sources
			attachLogs(r.f, lines, truncated)
			if len(lines) == 0 {
				// The commonest reason, said so that an empty list is not read as a quiet request.
				r.f.Warnings = append(r.f.Warnings, noTraceLines)
			}
		})
	})
}

// tracePool is how many times max_logs the read of the trace's own lines asks for.
const tracePool = 4

// noTraceLines is the warning of a trace none of whose services wrote a line with its id.
const noTraceLines = "logs: no line carries this trace's id. Its services may log without their trace context (an " +
	"OpenTelemetry logging bridge, or trace_id in the log record, adds it); context_logs gives each resource's lines around the trace by time"

// fromOneOf says whether a line is from one of the resources: the same service, in the same namespace and cluster where both say one.
func fromOneOf(l LogEntry, resources []*Resource) bool {
	for _, res := range resources {
		if l.Service != res.Service {
			continue
		}
		if (l.Namespace != "" && res.Namespace != "" && l.Namespace != res.Namespace) || (l.Cluster != "" && res.Cluster != "" && l.Cluster != res.Cluster) {
			continue
		}
		return true
	}
	return false
}

// contextLogs reads, for each looked-up resource, the lines it wrote in the trace's window without a trace id (include=context_logs).
// The resources are read together, in one query, and the answer split among them; a resource whose own lines that answer
// cannot tell exactly is then read on its own (see contextLogsAtOnce).
func (r *fuseRun) contextLogs() {
	if !r.allowed(r.opts.ContextLogs, SourceContextLogs, SignalLogs) {
		return
	}
	r.setSource(SourceContextLogs, SourceOK)
	r.logsBefore()
	if len(r.looked) < 2 {
		r.forEach(r.looked, SourceContextLogs, r.contextLogsOf)
		return
	}
	r.start(func() { r.forEach(r.contextLogsAtOnce(), SourceContextLogs, r.contextLogsOf) })
}

// LogsBefore are the warnings and errors a resource wrote before its context lines.
type LogsBefore struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Entries are the lines, oldest first, condensed and capped as the context lines are (max_context_logs); empty when it
	// wrote none.
	Entries   []LogEntry `json:"entries"`
	Truncated bool       `json:"truncated,omitempty"`
}

// troubleLine is what a line of trouble says: a level, or the words a failure is told in when no level is given.
const troubleLine = `(?i)\b(warn|warning|err|error|alert|crit|critical|fatal|emerg|panic|fail|failed|failure|refused|unreachable|` +
	`timeout|timed out|no such host|unavailable|denied|down|oom|killed|exhausted|reset)\b`

// logsBefore reads, for each looked-up resource that failed (it has a span in error) or sent no span (inferred, or a
// dependency), the warnings and errors it wrote in the changes_before before its context lines. What explains a failure
// is often said once, when a state changed, and then not again: HAProxy marks a server down when its name stops resolving
// and from then on answers 503, a pool says once that it is exhausted, minutes before the trace that shows the failures.
func (r *fuseRun) logsBefore() {
	around := r.around()
	w := TimeRange{From: around.From.Add(-r.opts.ChangesBefore), To: around.From}
	if r.opts.ChangesBefore <= 0 || !w.From.Before(w.To) {
		return
	}
	failing := failingResources(r.f.Trace)
	for _, res := range r.looked {
		if !failing[res.Key] && res.Inferred == nil && res.Dependency == nil {
			continue
		}
		r.start(func() {
			release, err := acquire(r.ctx, r.sem)
			if err != nil {
				r.note("context_logs: the warnings and errors %s wrote before the trace were not read: %v", res.Key, err)
				return
			}
			defer release()
			f := r.contextFilter(res)
			f.lineMatch = troubleLine
			lines, more, err := r.c.Logs(r.ctx, r.s, f, w, r.contextPool())
			if err != nil {
				r.note("context_logs: the warnings and errors %s wrote before the trace could not be read: %v", res.Key, err)
				return
			}
			c := condense(lines, r.opts.MaxContextLogs)
			lb := &LogsBefore{From: w.From, To: w.To, Entries: c.Entries, Truncated: more || c.Dropped > 0}
			if lb.Entries == nil {
				lb.Entries = []LogEntry{}
			}
			r.apply(func() { res.LogsBefore = lb })
		})
	}
}

// contextFilter is what a resource's own read of its context lines asks for. A resource that sent no telemetry of its own (a
// service inferred from the calls to it, a dependency) is named after its workload, which need not be the service_name its
// lines carry: an uninstrumented container's lines take one from its labels (app, ...) or none at all. So where its pod is
// known, its lines are read by the pod alone.
func (r *fuseRun) contextFilter(res *Resource) LogFilter {
	svc := res.Service
	if res.Pod != "" && (res.Inferred != nil || res.Dependency != nil) {
		svc = ""
	}
	return LogFilter{Service: svc, Namespace: res.Namespace, Pod: res.Pod, Cluster: res.Cluster, NoTrace: true,
		Severity: r.opts.LogSeverity, Contains: r.opts.LogContains, Backward: true, notRecords: true}
}

// contextPool is how many of a resource's newest context lines are read for its cap (max_context_logs) to be spent on:
// enough that a line said a hundred times takes one place and the rarer ones around it are still there.
func (r *fuseRun) contextPool() int { return min(4*r.opts.MaxContextLogs, lokiMaxEntries) }

// setContext gives a resource its context lines: the lines read (newest first, more says the store had more further back)
// condensed into max_context_logs entries, and what its source gave.
func (r *fuseRun) setContext(res *Resource, lines []LogEntry, more bool) {
	c := condense(lines, r.opts.MaxContextLogs)
	src := &LogSource{Cluster: res.Cluster, Node: res.Node, Namespace: res.Namespace, Pod: res.Pod, Service: res.Service,
		Read: len(lines), Shown: len(c.Entries), Dropped: c.Dropped, More: more, SilentSince: silentSince(lines, r.c.readEnd(r.around()))}
	r.apply(func() { res.Logs, res.LogsTruncated, res.LogsSource = c.Entries, more || c.Dropped > 0, src })
}

// contextLogsOf reads one resource's context lines on their own.
func (r *fuseRun) contextLogsOf(res *Resource) error {
	lines, truncated, err := r.c.Logs(r.ctx, r.s, r.contextFilter(res), r.around(), r.contextPool())
	if err != nil {
		return err
	}
	r.setContext(res, lines, truncated)
	return nil
}

// systemLogs reads the system namespaces' lines on the nodes the trace's pods (or, narrowed, the application's) ran on
// (include=system_logs).
func (r *fuseRun) systemLogs() {
	if !r.systemLogsAllowed() {
		return
	}
	// The nodes of every resource of the trace, or of every resource of the application: as for the trace's own lines, not
	// only those the span_* filters keep or the first maxFusedResources (looked), which is what a read that is not narrowed
	// does too.
	nodesOf := r.f.Resources
	if r.opts.Application != nil {
		nodesOf = r.appResources
	}
	r.start(func() {
		sl, warns, err := r.c.systemLogs(r.ctx, r.s, nodesOf, r.opts, r.around(), r.sem)
		if err != nil {
			r.warn(SourceSystemLogs, err) // (the read of all the nodes failed, or, read one by one, every one of them did)
		}
		var kernel, units []LogEntry
		var unitSources []LogSource
		var kernelCut, unitsCut bool
		var kerr, uerr error
		if err == nil && len(sl.Nodes) > 0 { // (no node read: the system namespaces are not the token's, or the trace names none)
			kernel, kernelCut, kerr = r.kernel(nodesOf)
			units, unitSources, unitsCut, uerr = r.nodeServices(nodesOf)
		}
		r.apply(func() {
			if err == nil {
				r.f.Sources[SourceSystemLogs] = SourceOK
				if kernel == nil {
					kernel = []LogEntry{}
				}
				if units == nil {
					units = []LogEntry{}
				}
				sl.Kernel, sl.KernelTruncated = kernel, kernelCut
				sl.NodeServices, sl.NodeServicesTruncated = units, unitsCut
				sl.Sources = append(sl.Sources, unitSources...)
				r.f.SystemLogs = sl
			}
			r.f.Warnings = append(r.f.Warnings, warns...)
			if kerr != nil {
				r.f.Warnings = append(r.f.Warnings, "system_logs: the nodes' kernel lines: "+kerr.Error())
			}
			if uerr != nil {
				r.f.Warnings = append(r.f.Warnings, "system_logs: the nodes' Kubernetes services' lines: "+uerr.Error())
			}
		})
	})
}

// kernel reads the kernel's lines of the nodes the resources ran on (at most maxSystemNodes of them, as their system lines).
func (r *fuseRun) kernel(resources []*Resource) ([]LogEntry, bool, error) {
	locs := r.journalNodes(resources)
	if len(locs) == 0 {
		return nil, false, nil
	}
	release, err := acquire(r.ctx, r.sem)
	if err != nil {
		return nil, false, err
	}
	defer release()
	return r.c.kernelLines(r.ctx, r.s, locs, r.opts, r.around())
}

// nodeServices reads the lines of the Kubernetes services in the journals of the nodes the resources ran on.
func (r *fuseRun) nodeServices(resources []*Resource) ([]LogEntry, []LogSource, bool, error) {
	locs := r.journalNodes(resources)
	if len(locs) == 0 {
		return nil, nil, false, nil
	}
	release, err := acquire(r.ctx, r.sem)
	if err != nil {
		return nil, nil, false, err
	}
	defer release()
	return r.c.nodeServiceLines(r.ctx, r.s, locs, r.opts, r.around())
}

// journalNodes are the nodes whose journals are read (at most maxSystemNodes, as their system lines); none for a token
// limited to namespaces, since a node's journal belongs to none.
func (r *fuseRun) journalNodes(resources []*Resource) []sysLoc {
	if len(r.s.Namespaces) > 0 {
		r.note(kernelNote)
		return nil
	}
	var locs []sysLoc
	for _, res := range resources {
		if res.Node != "" {
			locs = append(locs, sysLoc{res.Cluster, res.Node})
		}
	}
	if locs = uniqueInOrder(locs); len(locs) > maxSystemNodes {
		locs = locs[:maxSystemNodes]
	}
	return locs
}

// systemLogsAllowed says whether the system lines were asked for and may be read, recording why not when they may not: the
// caller must read logs, and not be limited to applications.
func (r *fuseRun) systemLogsAllowed() bool {
	if !r.allowed(r.opts.SystemLogs, SourceSystemLogs, SignalLogs) {
		return false
	}
	if r.s.AppLimited {
		// The lines of the system namespaces are about everything on a node, and carry no service of an application.
		r.setSource(SourceSystemLogs, SourceNotAllowed)
		r.note("system_logs: a token limited to ikhnos applications sees only its applications' own telemetry, and the system " +
			"namespaces' lines on a node belong to no application, so they are not read")
		return false
	}
	return true
}

// metrics reads each looked-up resource's series over the window (include=metrics); attachToSpans later cuts them to the spans.
func (r *fuseRun) metrics() {
	if !r.allowed(r.opts.Metrics, SignalMetrics, SignalMetrics) {
		return
	}
	r.setSource(SignalMetrics, SourceOK)
	if r.s.AppLimited && r.opts.MetricViews.Node {
		r.note("metrics: a node's own series name no service, so a token limited to ikhnos applications sees none of them; " +
			"the node view (metric_scope=node) is empty")
	}
	reads := newMetricReads(r.c, r.s, r.window, r.step, r.opts.MaxSeries)
	r.start(func() {
		// The views of all the resources are read at once first; what that read cannot answer exactly, each resource's own
		// reads then ask (see metricReads.prefetch).
		var filters []MetricFilter
		for _, res := range r.looked {
			filters = append(filters, metricFilters(res, r.opts)...)
		}
		if release, err := acquire(r.ctx, r.sem); err == nil {
			reads.prefetch(r.ctx, filters)
			release()
		}
		r.forEachLooked(SignalMetrics, func(res *Resource) error {
			series, truncated, err := resourceMetrics(r.ctx, res, r.opts, reads)
			if err != nil {
				return err
			}
			r.apply(func() { res.Metrics, res.MetricsTruncated = series, truncated })
			return nil
		})
	})
}

// promQL evaluates the caller's own queries (promql), for the looked-up resources and for the trace as a whole.
func (r *fuseRun) promQL() {
	if !r.allowed(len(r.opts.PromQL) > 0, SourcePromQL, SignalMetrics) {
		return
	}
	r.setSource(SourcePromQL, SourceOK)
	r.start(func() {
		global, warns, err := r.c.fusePromQL(r.ctx, r.s, r.f.Trace, r.looked, r.opts, r.qwin, r.qstep, r.sem, r.apply)
		r.apply(func() {
			r.f.Queries = global
			r.f.Warnings = append(r.f.Warnings, warns...)
		})
		if err != nil {
			r.warn(SourcePromQL, err)
		}
	})
}

// ikhnos adds what ikhnos knows about the trace's services: their topology and the changes recorded around the trace.
func (r *fuseRun) ikhnos() {
	if !r.opts.Topology && !r.opts.Changes {
		return
	}
	r.start(func() { r.c.fuseIkhnos(r.ctx, r.s, r.f, r.looked, r.opts, r.warn, r.setSource, r.note) })
}
