package fusionapi

// The availability of the trace's services (measures=availability): over a longer window than the other figures, which ends
// where they do (availability_window before the end of the read's window, 1 hour by default), how much of what was asked of
// each service got an answer that was not an error, how much of that time its workload had the pods it wanted ready, and how
// often its containers restarted, with why they last stopped. Each answers its own question and they are not blended:
//
//   - calls: its callers' calls to it (their client spans that name it), the share that did not end in an error. This is the
//     one that counts the time it was down: a service that is restarting records nothing of the requests it never handled,
//     its callers record every failed call. It depends on there being calls in that time, and a caller that retries turns
//     failures into slower calls.
//   - requests: the requests it handled itself (its server spans), the same share. It does not see the time it was down.
//   - workloads[].ready: the share of the window its workload had its desired pods ready (the time average of ready over
//     desired, at most 1), from the cluster's object states, which are sampled about every 30 seconds: a restart shorter
//     than that can fall between two samples.
//   - workloads[].restarts: how many times its containers restarted in the window, which a counter never misses, and the
//     reasons their last stops were given (OOMKilled for memory; Error or Completed for a process that exited).

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MeasureAvailability is the group of the services' availability over availability_window.
const MeasureAvailability = "availability"

// The bounds of availability_window.
const (
	defaultAvailabilityWindow = time.Hour
	minAvailabilityWindow     = 5 * time.Minute
	maxAvailabilityWindow     = 24 * time.Hour // (as far as the trace store answers a TraceQL metrics query, tempo-config.yaml)
)

// AvailabilityMeasures are the availability figures of the trace's services, over Window, with points StepSeconds apart.
type AvailabilityMeasures struct {
	Window      ReadWindow            `json:"window"`
	StepSeconds float64               `json:"stepSeconds"`
	Services    []ServiceAvailability `json:"services"`
}

// ServiceAvailability is a service's availability over the window. Each part is absent when nothing gave it.
type ServiceAvailability struct {
	Cluster     string   `json:"cluster,omitempty"`
	ClusterName string   `json:"clusterName,omitempty"`
	Namespace   string   `json:"namespace,omitempty"`
	Service     string   `json:"service"`
	Resources   []string `json:"resources"`
	// Calls is its callers' calls to it; Requests the requests it handled itself.
	Calls    *WindowShare `json:"calls,omitempty"`
	Requests *WindowShare `json:"requests,omitempty"`
	// Workloads are the Deployments, StatefulSets and DaemonSets its pods in the trace belong to.
	Workloads []WorkloadAvailability `json:"workloads,omitempty"`
}

// WindowShare is a share of requests or calls that did not end in an error, over the window.
type WindowShare struct {
	// Share is of all of them in the window (not the mean of the steps'); Count how many there were and Failed how many
	// ended in an error, from the trace store's rates (rounded); Worst the share of the worst step that had any.
	Share  float64 `json:"share"`
	Count  float64 `json:"count"`
	Failed float64 `json:"failed"`
	Worst  float64 `json:"worst"`
	// Query is the TraceQL metrics query for this service alone, a rate by status.
	Query string `json:"query"`
	// Points are the share at each step that had any.
	Points []Point `json:"points,omitempty"`
}

// WorkloadAvailability is a workload's ready time and restarts over the window.
type WorkloadAvailability struct {
	Kind     string          `json:"kind"`
	Name     string          `json:"name"`
	Ready    *WindowReady    `json:"ready,omitempty"`
	Restarts *WindowRestarts `json:"restarts,omitempty"`
	// NotRunning is the most pods it had at once in the window that were pending or unknown. A low ready share with no
	// restarts and pods not running is a workload whose pods could not run (a failed node or disk, nothing schedulable, an
	// image that cannot be pulled), not one that crashed. Failed pods are not counted: they are dead and kept until deleted
	// (evicted ones among them), and would keep the figure up after the workload is healthy again.
	NotRunning *float64 `json:"notRunning,omitempty"`
}

// WindowReady is the share of the window the workload had its desired pods ready.
type WindowReady struct {
	// Share is the average of ready over desired (at most 1) over the window, from its 30-second samples; Worst the share of
	// its worst step. A time it wanted no pods at all (scaled to zero) is left out. Coverage is the share of the window's
	// steps that had a reading: a time it wanted no pods, or its cluster sent nothing (measureLookback), leaves a step out,
	// so a share over a low coverage says little about the rest of the window.
	Share    float64 `json:"share"`
	Worst    float64 `json:"worst"`
	Coverage float64 `json:"coverage"`
	Query    string  `json:"query"`
	// Points are, at the end of each step, the share of that step it had its pods ready.
	Points []Point `json:"points,omitempty"`
}

// WindowRestarts is how many times the workload's containers restarted in the window.
type WindowRestarts struct {
	Count float64 `json:"count"`
	// Reasons are the reasons the last stops of the containers that restarted were given, at the end of the window
	// (OOMKilled, Error, Completed...): the last of each container, not one per restart. Absent from an agent too old
	// to say them.
	Reasons []string `json:"reasons,omitempty"`
	Query   string   `json:"query"`
}

// availabilityIDs are the availability figures, in the answer's order.
var availabilityIDs = []string{"availability.calls", "availability.requests", "availability.ready", "availability.restarts"}

// What the availability figures need, in the agent chart's words.
var availabilityNeeds = map[string]string{
	"availability.calls":    needCallerSpans,
	"availability.requests": needServerSpans,
	"availability.ready":    needState,
	"availability.restarts": needState,
}

// The PromQL of a workload's ready share and restarts ({W}, {M:...} and {SEL} as a workload measure's; [WINDOW] the window).
var (
	// The share of each step it had them ready, from the samples of the step at the pace the cluster's object states are
	// sent (30 seconds): read only at the steps, a workload down between two of them would count as up or down for a whole
	// step, and over a day's window the steps are minutes long.
	availabilityReady = measureDef{id: "availability.ready", group: MeasureWorkload, expr: `avg_over_time((clamp_max(` +
		`max by (ikhnos_cluster_id, k8s_namespace_name, {W}) ({M:k8s_deployment_available|k8s_statefulset_ready_pods|k8s_daemonset_ready_nodes}{SEL}) / ` +
		`(max by (ikhnos_cluster_id, k8s_namespace_name, {W}) ({M:k8s_deployment_desired|k8s_statefulset_desired_pods|k8s_daemonset_desired_scheduled_nodes}{SEL}) > 0), 1))[STEP])`}
	// A container's restart count is a gauge whose series is split when the reason of its last stop (a label) changes:
	// the restarts in the window are, per container, the highest count it had less the lowest, whichever series had them.
	availabilityNotRunning = measureDef{id: "availability.ready", group: MeasureWorkload, expr: `max_over_time((count by (ikhnos_cluster_id, k8s_namespace_name, {W}) ((k8s_pod_phase{SEL} == 1) or (k8s_pod_phase{SEL} == 5)) or ` +
		`0 * max by (ikhnos_cluster_id, k8s_namespace_name, {W}) ({M:k8s_deployment_desired|k8s_statefulset_desired_pods|k8s_daemonset_desired_scheduled_nodes}{SEL}))[WINDOW:30s])`}
	availabilityRestarts = measureDef{id: "availability.restarts", group: MeasureWorkload, expr: `sum by (ikhnos_cluster_id, k8s_namespace_name, {W}) (` + restartsInWindow + `)`}
	availabilityReasons  = measureDef{id: "availability.restarts", group: MeasureWorkload, expr: `count by (ikhnos_cluster_id, k8s_namespace_name, {W}, k8s_container_status_last_terminated_reason) (` +
		`last_over_time(k8s_container_restarts{SEL, k8s_container_status_last_terminated_reason!=""}[5m]) and on (ikhnos_cluster_id, k8s_cluster_name, k8s_namespace_name, k8s_pod_name, k8s_container_name) (` + restartsInWindow + ` > 0))`}
)

const restartsInWindow = `max by (ikhnos_cluster_id, k8s_cluster_name, k8s_namespace_name, {W}, k8s_pod_name, k8s_container_name) (max_over_time(k8s_container_restarts{SEL}[WINDOW])) - ` +
	`min by (ikhnos_cluster_id, k8s_cluster_name, k8s_namespace_name, {W}, k8s_pod_name, k8s_container_name) (min_over_time(k8s_container_restarts{SEL}[WINDOW]))`

// availabilityWindow is the window of the availability figures: availability_window before the end of the read's window, or
// the whole of it when that is longer; and the step of their points.
func (r *fuseRun) availabilityWindow() (TimeRange, time.Duration, error) {
	// It ends with the trace's window, or now when that is still to come: a share of a time that has not happened would count
	// it as down.
	end := r.c.readEnd(r.window)
	w := TimeRange{From: end.Add(-r.opts.AvailabilityWindow), To: end}
	if r.window.From.Before(w.From) {
		w.From = r.window.From
	}
	step, err := ChooseStep(w, 0, 60)
	return w, step, err
}

// availability reads the availability figures of the services and the workloads of their pods in the trace. It says which
// figures were read, which had something, and which failed, as traceMeasures does.
func (r *fuseRun) availability(services, workloads []*mplace) (am *AvailabilityMeasures, ran, found map[string]bool, failed map[string]error) {
	ran, found, failed = map[string]bool{}, map[string]bool{}, map[string]error{}
	w, step, err := r.availabilityWindow()
	if err != nil {
		for id := range availabilityNeeds {
			failed[id] = err
		}
		return nil, ran, found, failed
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	fail := func(id string, err error) {
		mu.Lock()
		defer mu.Unlock()
		if _, ok := failed[id]; !ok {
			failed[id] = err
		}
	}
	// run reads in the background, within the read's bound on store calls at once; id is the figure it is for.
	run := func(id string, f func() error) {
		mu.Lock()
		ran[id] = true
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := acquire(r.ctx, r.sem)
			if err == nil {
				err = f()
				release()
			}
			if err != nil {
				fail(id, err)
			}
		}()
	}
	tempo := func(q string, dst *[]tempoSeries) func() error {
		return func() error {
			if len(q)+len(noExemplars) > maxTraceQL { // (a token's long list of namespaces: Tempo would misread it, see maxTraceQL)
				return fmt.Errorf("the query is longer than the %d bytes Tempo reads", maxTraceQL)
			}
			s, err := r.c.tempoMetricsRange(r.ctx, q, w, step, false)
			mu.Lock()
			defer mu.Unlock()
			*dst = append(*dst, s...)
			return err
		}
	}

	// From traces: the services' own requests (in as few queries as fit), and their callers' calls (one query each).
	own := &placeRead{places: services, pre: "kind = server", cond: serverCond,
		attrs: [][2]string{{lblService, "resource." + attrService}, {lblNamespace, "resource." + attrNamespace}, {lblCluster, "resource." + attrCluster}},
		rate:  traceDef("service.requests")}
	calls := make([][]tempoSeries, len(services))
	callConds := make([]string, len(services))
	if r.s.Allows(SignalTraces) && len(services) > 0 {
		if sc, err := scopeCond(r.s); err != nil {
			fail("availability.requests", err)
			fail("availability.calls", err)
		} else {
			for _, q := range own.queries(sc) {
				run("availability.requests", tempo(q, &own.series))
			}
			for i, p := range callersOrder(services, r.looked) {
				if i >= maxCallPlaces {
					r.note("measures availability.calls: read for the first %d services of the trace, of %d", maxCallPlaces, len(services))
					break
				}
				j := slices.Index(services, p)
				cond, q := callersRead(p.keys, r.callees(), sc)
				callConds[j] = cond
				run("availability.calls", tempo(q, &calls[j]))
			}
		}
	}

	// From the cluster's object states: each workload's ready share over the window, and its restarts in it (read at its end),
	// one query per kind of workload for each.
	var ready, restarts, reasons, notRunning []MetricSeries
	secs := strconv.Itoa(int(math.Ceil(w.To.Sub(w.From).Seconds()))) + "s"
	stepSecs := strconv.Itoa(int(math.Ceil(step.Seconds()))) + "s"
	sample := "30s" // (the pace the object states are sent at; a step shorter than that is its own sample)
	if step < 30*time.Second {
		sample = stepSecs
	}
	// Each ready point is the share of the step before it, so the first is a step into the window.
	steps := math.Max(1, math.Floor(w.To.Sub(w.From).Seconds()/step.Seconds()))
	readyRange := TimeRange{From: w.From.Add(step), To: w.To}
	if readyRange.From.After(readyRange.To) {
		readyRange.From = readyRange.To
	}
	times := measureTimes{rate: measureRateWindow(step)}
	expr := func(d measureDef, kind int, sel string) (string, bool) {
		e, ok := d.exprFor(kind, sel, times)
		return strings.NewReplacer("[WINDOW]", "["+secs+"]", "[WINDOW:", "["+secs+":", "[STEP]", "["+stepSecs+":"+sample+"]").Replace(e), ok
	}
	prom := func(e string, tr TimeRange, max int, dst *[]MetricSeries) func() error {
		return func() error {
			s, _, err := r.c.promRangeLookback(r.ctx, r.s, e, tr, step, max, measureLookback)
			mu.Lock()
			defer mu.Unlock()
			*dst = append(*dst, s...)
			return err
		}
	}
	end := TimeRange{From: w.To, To: w.To}
	for kind := range workloadKinds {
		var of []*mplace
		for _, p := range workloads {
			if p.kind == kind {
				of = append(of, p)
			}
		}
		if len(of) == 0 {
			continue
		}
		sel := measureSelector(MeasureWorkload, of)
		max := min(len(of)*16, hardMaxSeries*4)
		if e, ok := expr(availabilityReady, kind, sel); ok {
			run("availability.ready", prom(e, readyRange, max, &ready))
		}
		if e, ok := expr(availabilityNotRunning, kind, sel); ok {
			run("availability.ready", prom(e, end, max, &notRunning))
		}
		if e, ok := expr(availabilityRestarts, kind, sel); ok {
			run("availability.restarts", prom(e, end, max, &restarts))
		}
		if e, ok := expr(availabilityReasons, kind, sel); ok {
			run("availability.restarts", prom(e, end, max, &reasons))
		}
	}
	wg.Wait()

	am = &AvailabilityMeasures{Window: ReadWindow{From: w.From, To: w.To}, StepSeconds: step.Seconds(), Services: []ServiceAvailability{}}
	ok := func(id string) bool {
		_, bad := failed[id]
		return ran[id] && !bad
	}
	for i, p := range services {
		sa := ServiceAvailability{Cluster: p.keys[lblCluster], Namespace: p.keys[lblNamespace], Service: p.keys[lblService], Resources: p.resources}
		if ok("availability.requests") {
			if ws := windowShare(own.of(p), step); ws != nil {
				ws.Query = strings.Replace(serverQuery, "PLACE", serverCond(p.keys), 1)
				sa.Requests = ws
				found["availability.requests"] = true
			}
		}
		if ok("availability.calls") {
			if ws := windowShare(calls[i], step); ws != nil {
				ws.Query = strings.Replace(callersQuery, "PLACE", callConds[i], 1)
				sa.Calls = ws
				found["availability.calls"] = true
			}
		}
		for _, wp := range workloads {
			if !slices.ContainsFunc(wp.resources, func(k string) bool { return slices.Contains(p.resources, k) }) {
				continue
			}
			one := measureSelector(MeasureWorkload, []*mplace{wp})
			wa := WorkloadAvailability{Kind: workloadKindNames[wp.kind], Name: wp.keys[workloadKinds[wp.kind].label]}
			if s := ownSeries(wp, ready); ok("availability.ready") && s != nil && len(s.Points) > 0 {
				q, _ := expr(availabilityReady, wp.kind, one)
				wa.Ready = &WindowReady{Query: q, Points: s.Points, Worst: math.Inf(1)}
				var sum float64
				for _, pt := range s.Points {
					sum += pt[1]
					wa.Ready.Worst = math.Min(wa.Ready.Worst, pt[1])
				}
				wa.Ready.Share = sum / float64(len(s.Points))
				wa.Ready.Coverage = math.Min(1, float64(len(s.Points))/steps)
				found["availability.ready"] = true
				if n := ownSeries(wp, notRunning); n != nil && len(n.Points) > 0 {
					v := math.Round(n.Points[len(n.Points)-1][1])
					wa.NotRunning = &v
				}
			}
			if s := ownSeries(wp, restarts); ok("availability.restarts") && s != nil && len(s.Points) > 0 {
				q, _ := expr(availabilityRestarts, wp.kind, one)
				wa.Restarts = &WindowRestarts{Count: math.Round(s.Points[len(s.Points)-1][1]), Query: q}
				for _, m := range reasons {
					if why := m.Labels[lblLastTerminated]; why != "" && wp.owns(MeasureWorkload, m.Labels) && !slices.Contains(wa.Restarts.Reasons, why) {
						wa.Restarts.Reasons = append(wa.Restarts.Reasons, why)
					}
				}
				slices.Sort(wa.Restarts.Reasons)
				found["availability.restarts"] = true
			}
			if wa.Ready != nil || wa.Restarts != nil {
				sa.Workloads = append(sa.Workloads, wa)
			}
		}
		if sa.Calls != nil || sa.Requests != nil || len(sa.Workloads) > 0 {
			am.Services = append(am.Services, sa)
		}
	}
	return am, ran, found, failed
}

// lblLastTerminated is the label of a container's series that says why its last run ended (fuse_measures: pod.last_termination).
const lblLastTerminated = "k8s_container_status_last_terminated_reason"

// windowShare is a rate by status over the window as a share that did not end in an error: of all of them (the rates at
// each step times the step), and at each step that had any. Nil when there were none.
func windowShare(series []tempoSeries, step time.Duration) *WindowShare {
	times, all, errs := byStatus(series)
	ws := &WindowShare{Worst: 1}
	for _, t := range times {
		if all[t] <= 0 {
			continue
		}
		ws.Count += all[t] * step.Seconds()
		ws.Failed += errs[t] * step.Seconds()
		sh := (all[t] - errs[t]) / all[t]
		ws.Points = append(ws.Points, Point{t, sh})
		ws.Worst = math.Min(ws.Worst, sh)
	}
	if ws.Count <= 0 {
		return nil
	}
	ws.Share = (ws.Count - ws.Failed) / ws.Count
	ws.Count, ws.Failed = math.Round(ws.Count), math.Round(ws.Failed)
	return ws
}

// ownSeries is the one series of a read about a place, nil when it has none.
func ownSeries(p *mplace, series []MetricSeries) *MetricSeries {
	for i := range series {
		if p.owns(MeasureWorkload, series[i].Labels) {
			return &series[i]
		}
	}
	return nil
}

// callersOrder is the order the callers' view is read for the services in: first those that sent no span (fuse_inferred.go),
// whose callers' view is all there is of them, then in the trace's order.
func callersOrder(services []*mplace, looked []*Resource) []*mplace {
	inferred := map[string]bool{}
	for _, res := range looked {
		if res.Inferred != nil {
			inferred[res.Key] = true
		}
	}
	order := slices.Clone(services)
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
	return order
}
