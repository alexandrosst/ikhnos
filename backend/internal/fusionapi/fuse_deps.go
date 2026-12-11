package fusionapi

// The dependencies a trace does not show (include=dependencies). A trace shows a service only where it sent a span, or where a
// span called it (fuse_inferred.go). What an uninstrumented service called, what sits in front of the trace's first span (an
// ingress, a gateway), and what an instrumented service reached through a client library with no tracing (a database, a
// cache) are not in it, and a failure there points nowhere. ikhnos's topology knows them: it is made of the traffic the
// agents observed between services. So the services the trace's services were seen talking to, as the topology was when the
// trace ran, and that the trace does not show, are listed with how they are tied to the trace, and added to the resources
// (each pod a resource, marked as a dependency), so that every join reaches them: their context lines, their nodes' system
// and kernel lines, the Kubernetes events about them, their series and the dashboards' figures for their pods and
// workloads. No verdict is drawn: what their telemetry shows is there to read, as for the trace's own services.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"
)

// SourceDependencies is the key of Fused.Sources (and Joins) for the dependencies.
const SourceDependencies = "dependencies"

// JoinTopologyNeighbours: services the trace's services were seen talking to (ikhnos's topology, as of the trace's time) that
// the trace does not show (include=dependencies).
const JoinTopologyNeighbours = "topology_neighbours"

// TopologyHistory is what Extras add when the server keeps the landscape's history: the topology as it was recorded at or
// before a moment.
type TopologyHistory interface {
	TopologyAsOf(ctx context.Context, at time.Time) (*TopologyView, error)
}

// How a dependency is tied to the trace (TraceDependency.Case), strongest first.
const (
	// DepUninstrumented: a service of the trace that sent no span (inferred from the calls to it) was seen calling it. It
	// most probably needed it for the request; nothing of that service shows whether it did.
	DepUninstrumented = "uninstrumented_dependency"
	// DepCaller: it was seen calling the service of one of the trace's roots, a span with no parent: what sits in front of the
	// trace (an ingress, a gateway) when it has no tracing.
	DepCaller = "caller"
	// DepUntraced: an instrumented service of the trace was seen calling it, and the trace has no span for it: its client
	// library may have no tracing (a database or cache driver), or this request did not call it at all.
	DepUntraced = "untraced_dependency"
)

// depStrength is how strongly each case ties a dependency to the trace, in words.
var depStrength = map[string]string{DepUninstrumented: "medium", DepCaller: "medium", DepUntraced: "weak"}

// The bounds of the dependencies of one read.
const (
	maxDeps         = 8  // joined (the strongest ties first); Omitted counts the rest
	maxDepPods      = 3  // pods of one of them made resources
	maxTraceChecks  = 16 // services asked at most whether they send traces of their own (as many as fill the list)
	depTraceIsFresh = 10 * time.Minute
	// depTracedAround is how far around the trace a service's own traces are looked for.
	depTracedAround = 30 * time.Minute
)

// FusedDependencies are the services the trace's services were seen talking to that the trace does not show.
type FusedDependencies struct {
	// TopologyAt is when the topology they come from was recorded; AsOfNow says it is the topology as it is now, because the
	// one of the trace's time could not be had (the trace is recent, or the server keeps no history).
	TopologyAt time.Time `json:"topologyAt"`
	AsOfNow    bool      `json:"asOfNow,omitempty"`
	// Entries are the dependencies, the strongest ties first. Omitted counts those past the most that are joined (8).
	Entries []TraceDependency `json:"entries"`
	Omitted int               `json:"omitted,omitempty"`
	// TracedElsewhere names the services left out because they send traces of their own (an instrumented service the
	// trace's services talk to, or that calls its root, and that is not in it: this request did not reach it, so it is no
	// gap). A service called by one that sent no span is never left out so: its spans, if any, are in another trace.
	TracedElsewhere []string `json:"tracedElsewhere,omitempty"`
}

// TraceDependency is one service the trace does not show.
type TraceDependency struct {
	Key         string `json:"key"` // d1, d2 ... in the order of the list
	Service     string `json:"service"`
	Namespace   string `json:"namespace,omitempty"`
	Cluster     string `json:"cluster,omitempty"`
	ClusterName string `json:"clusterName,omitempty"`
	Kind        string `json:"kind,omitempty"` // Deployment, StatefulSet ...
	// Case is how it is tied to the trace (uninstrumented_dependency, caller, untraced_dependency), and Strength the same as
	// medium or weak. Associated, never proven: the topology says the services talk, not that this request did.
	Case     string `json:"case"`
	Strength string `json:"strength"`
	// Via are the trace's resources it is tied to, and how the topology saw them talk.
	Via []TraceDependencyEdge `json:"via"`
	// Resources are the keys of the resources made of it (its pods, or the service by name when they are not known), which
	// every join reached.
	Resources []string `json:"resources"`
}

// TraceDependencyEdge is how the topology saw a resource of the trace and a dependency talk.
type TraceDependencyEdge struct {
	Resource  string `json:"resource"`  // the key of the trace's resource
	Direction string `json:"direction"` // calls (the resource called it) or calledBy (it called the resource)
	Protocol  string `json:"protocol,omitempty"`
	Port      int    `json:"port,omitempty"`
}

// ResourceDependency marks a resource made of a dependency (Resource.Dependency).
type ResourceDependency struct {
	Of  string   `json:"of"`  // the key of the entry in dependencies
	Via []string `json:"via"` // the keys of the trace's resources it is tied to
}

// depCandidate is a dependency being worked out.
type depCandidate struct {
	sv  *TopoService
	cas string
	via []TraceDependencyEdge
}

func caseRank(c string) int {
	switch c {
	case DepUninstrumented:
		return 0
	case DepCaller:
		return 1
	}
	return 2
}

// dependencyTopology is the topology the dependencies are read from: as recorded at the trace's time when the server keeps
// history and the trace is not recent, else as it is now. A recording older before the trace than now is after it (the
// server stopped recording, or started after the trace) is the further of the two from the trace's time, and now's is used.
func dependencyTopology(ctx context.Context, tr *Trace, ex Extras, now time.Time) (*TopologyView, bool, error) {
	if h, ok := ex.(TopologyHistory); ok && now.Sub(tr.End) > depTraceIsFresh {
		if v, err := h.TopologyAsOf(ctx, tr.Start); err == nil && v != nil && (v.At.IsZero() || tr.Start.Sub(v.At) <= now.Sub(tr.End)) {
			return v, false, nil
		}
	}
	v, err := ex.Topology(ctx)
	return v, true, err
}

// findDependencies works out the trace's dependencies from the topology and adds them to the trace's resources. It returns
// what to put in the answer, and the warnings.
func (c *Client) findDependencies(ctx context.Context, s Scope, tr *Trace, opts FuseOptions, view *TopologyView, asOfNow bool) (*FusedDependencies, []string) {
	fd := &FusedDependencies{TopologyAt: view.At, AsOfNow: asOfNow, Entries: []TraceDependency{}}
	ix := newTopoIndex(view)
	// The trace's resources as the topology knows them; those it does not (a pod of a service ikhnos has not seen) have no
	// edges to follow.
	inTrace := map[string]bool{}
	// (and by name, for a resource of the trace the topology could not match: a service it shows is no dependency, whether
	// or not ikhnos knows which it is)
	named := map[[3]string]bool{}
	svOf := map[*Resource]*TopoService{}
	for _, r := range tr.Resources {
		named[[3]string{r.Service, r.Namespace, r.Cluster}] = true
		if sv, _ := ix.matchService(r); sv != nil {
			inTrace[sv.ID] = true
			svOf[r] = sv
		}
	}
	ids := make(map[string]bool, len(tr.Spans))
	for _, sp := range tr.Spans {
		ids[sp.SpanID] = true
	}
	roots := map[string]bool{}
	for _, sp := range tr.Spans {
		if sp.ParentSpanID == "" || !ids[sp.ParentSpanID] {
			roots[sp.Resource] = true
		}
	}
	byID := map[string]*depCandidate{}
	add := func(to *TopoService, cas string, e TraceDependencyEdge) {
		if to == nil || inTrace[to.ID] || named[[3]string{to.Name, to.Namespace, to.Cluster}] || !s.serviceVisible(to) {
			return // in the trace already, or not the caller's to know of
		}
		cd := byID[to.ID]
		if cd == nil {
			cd = &depCandidate{sv: to, cas: cas}
			byID[to.ID] = cd
		}
		if caseRank(cas) < caseRank(cd.cas) {
			cd.cas = cas
		}
		if !slices.Contains(cd.via, e) {
			cd.via = append(cd.via, e)
		}
	}
	for _, r := range tr.Resources {
		sv := svOf[r]
		if sv == nil {
			continue
		}
		for _, li := range ix.linksOf[sv.ID] {
			l := ix.v.Links[li]
			if l.Stale || l.Noise != "" || l.FromKind != "service" || l.ToKind != "service" {
				continue // gone quiet, the machinery (DNS), or an external address: not a service to join anything to
			}
			switch {
			case l.From == sv.ID && l.To != sv.ID:
				cas := DepUntraced
				if r.Inferred != nil {
					cas = DepUninstrumented
				}
				add(ix.byID[l.To], cas, TraceDependencyEdge{Resource: r.Key, Direction: "calls", Protocol: l.Protocol, Port: l.Port})
			case l.To == sv.ID && l.From != sv.ID && roots[r.Key]:
				add(ix.byID[l.From], DepCaller, TraceDependencyEdge{Resource: r.Key, Direction: "calledBy", Protocol: l.Protocol, Port: l.Port})
			}
		}
	}
	if len(byID) == 0 {
		return fd, nil
	}
	cands := make([]*depCandidate, 0, len(byID))
	for _, cd := range byID {
		cands = append(cands, cd)
	}
	// The strongest ties first, then by name, so that the same trace gives the same list.
	slices.SortFunc(cands, func(a, b *depCandidate) int {
		return cmp.Or(cmp.Compare(caseRank(a.cas), caseRank(b.cas)),
			cmp.Compare(a.sv.Namespace+"/"+a.sv.Name+"/"+a.sv.Cluster, b.sv.Namespace+"/"+b.sv.Name+"/"+b.sv.Cluster))
	})
	var warns []string
	cands, fd.Omitted, fd.TracedElsewhere, warns = c.pickDependencies(ctx, s, tr, cands)
	// Their pods.
	var callees []*callee
	for _, cd := range cands {
		callees = append(callees, &callee{name: cd.sv.Name, namespace: cd.sv.Namespace, cluster: cd.sv.Cluster, kind: cd.sv.Kind})
	}
	w, _ := windowAround(tr, opts.Pad, MaxLogWindow)
	seen := c.inferredPods(ctx, s, w)(callees)
	n := len(tr.Resources)
	for i, cd := range cands {
		var d TraceDependency
		d.Key = "d" + strconv.Itoa(i+1)
		d.Service, d.Namespace, d.Cluster, d.Kind = cd.sv.Name, cd.sv.Namespace, cd.sv.Cluster, cd.sv.Kind
		d.Case, d.Strength, d.Via = cd.cas, depStrength[cd.cas], cd.via
		var vias []string
		for _, e := range cd.via {
			vias = append(vias, e.Resource)
		}
		vias = uniqueInOrder(vias)
		pods := seen[callees[i].key()]
		if len(pods) > maxDepPods {
			pods = pods[:maxDepPods]
		}
		if len(pods) == 0 {
			pods = []podSeen{{}} // the service by name: its pods are not known
		}
		for _, p := range pods {
			n++
			attrs := map[string]any{attrService: d.Service, attrNamespace: d.Namespace, attrCluster: d.Cluster}
			if a := workloadAttr(d.Kind); a != "" {
				attrs[a] = d.Service
			}
			if p.pod != "" {
				attrs[attrPod] = p.pod
			}
			if p.node != "" {
				attrs[attrNode] = p.node
			}
			r := &Resource{Key: "r" + strconv.Itoa(n), Service: d.Service, Namespace: d.Namespace, Pod: p.pod, Node: p.node,
				Cluster: d.Cluster, Attributes: attrs, Dependency: &ResourceDependency{Of: d.Key, Via: vias}}
			tr.Resources = append(tr.Resources, r)
			d.Resources = append(d.Resources, r.Key)
		}
		fd.Entries = append(fd.Entries, d)
	}
	return fd, warns
}

// pickDependencies takes the first maxDeps of the candidates, in their order, that are gaps: a caller or an untraced
// dependency that sends traces of its own around the trace's time is left out (traced), since an instrumented service missing
// from the trace was not reached by this request; its spans would be in it if it had been (the trace's own services propagate
// its context, since they sent its spans). The dependencies of a service that sent no span are kept whatever they send: that
// service carries no context on, so their spans are in other traces. Only as many are asked about as it takes to fill the
// list, at most maxTraceChecks; one whose question fails, or past those, is kept, and a warning says so. omitted counts the
// candidates not looked at.
func (c *Client) pickDependencies(ctx context.Context, s Scope, tr *Trace, cands []*depCandidate) (kept []*depCandidate, omitted int, traced, warns []string) {
	w := TimeRange{From: tr.Start.Add(-depTracedAround), To: tr.End.Add(depTracedAround)}
	if now := c.now(); w.To.After(now) {
		w.To = now
	}
	checks, failed, unchecked, i := 0, 0, 0, 0
	for i < len(cands) && len(kept) < maxDeps {
		batch := cands[i:min(i+maxDeps-len(kept), len(cands))]
		i += len(batch)
		var ask []*depCandidate
		for _, cd := range batch {
			switch {
			case cd.cas == DepUninstrumented:
			case checks < maxTraceChecks:
				ask = append(ask, cd)
				checks++
			default:
				unchecked++
			}
		}
		has, nFailed := c.sendTraces(ctx, s, w, ask)
		failed += nFailed
		for _, cd := range batch {
			if has[cd] {
				traced = append(traced, cd.sv.Name)
				continue
			}
			kept = append(kept, cd)
		}
	}
	if failed > 0 {
		warns = append(warns, fmt.Sprintf("dependencies: whether %d of them send traces of their own could not be checked, so they are kept", failed))
	}
	if unchecked > 0 {
		warns = append(warns, fmt.Sprintf("dependencies: whether %d of them send traces of their own was not checked (past the first %d asked), so they are kept", unchecked, maxTraceChecks))
	}
	return kept, len(cands) - i, traced, warns
}

// sendTraces asks, for each service, whether it has a trace of its own in the window, a few at a time. A question that fails
// is counted, and its service taken as sending none.
func (c *Client) sendTraces(ctx context.Context, s Scope, w TimeRange, ask []*depCandidate) (map[*depCandidate]bool, int) {
	has := make([]bool, len(ask))
	failed := make([]bool, len(ask))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, cd := range ask {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			hits, _, err := c.SearchTraces(ctx, s, TraceFilter{Service: cd.sv.Name, Namespace: cd.sv.Namespace, Cluster: cd.sv.Cluster}, w, 1)
			has[i], failed[i] = err == nil && len(hits) > 0, err != nil // (each goroutine writes its own index)
		}()
	}
	wg.Wait()
	out := map[*depCandidate]bool{}
	n := 0
	for i, cd := range ask {
		if has[i] {
			out[cd] = true
		}
		if failed[i] {
			n++
		}
	}
	return out, n
}

// name gives the dependencies the names of their clusters.
func (fd *FusedDependencies) name(s Scope, n *Names) {
	for i := range fd.Entries {
		fd.Entries[i].ClusterName = n.cluster(s, fd.Entries[i].Cluster)
	}
}
