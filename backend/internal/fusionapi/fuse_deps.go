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
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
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
	// DepIntermediary: a call of the trace failed or got no span back, and its caller was seen calling it and it was seen
	// calling the service the call went to: it sits between the two (a proxy, a gateway, a load balancer that runs as a
	// service), and the error may be its own.
	DepIntermediary = "intermediary"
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

// DepBackend: what a dependency of the trace forwards to: the dependency (a proxy, a gateway, a load balancer that runs as a
// service) was seen calling it on the port the trace's service reached the dependency on, or it is the only service the
// dependency was seen calling. A datastore behind a proxy sends no span and is two hops from the trace, and is what a
// failure behind the proxy is about. Listed right after the dependency it is reached through (Through), with its strength.
const DepBackend = "backend"

// DepInfrastructure: a service of the system namespaces the trace's pods depend on without calling it in the trace: the
// DNS they were seen asking (or their cluster's), and the node agents (network, proxy, storage: a DaemonSet) on the nodes
// they ran on. Listed apart from the others, with their own bound, since nothing of the trace would ever name them.
const DepInfrastructure = "infrastructure"

// depStrength is how strongly each case ties a dependency to the trace, in words.
var depStrength = map[string]string{DepIntermediary: "medium", DepUninstrumented: "medium", DepCaller: "medium", DepUntraced: "weak",
	DepInfrastructure: "weak"}

// infraNamespaces are namespaces whose services are the clusters' own machinery, besides the system namespaces asked for:
// those the common network, ingress, mesh and storage add-ons install into.
var infraNamespaces = []string{"kube-system", "kube-flannel", "calico-system", "tigera-operator", "cilium", "cilium-system",
	"istio-system", "linkerd", "metallb-system", "longhorn-system", "openebs", "kube-ovn"}

// The bounds of the dependencies of one read.
const (
	maxDeps         = 8  // joined (the strongest ties first); Omitted counts the rest
	maxInfra        = 6  // infrastructure joined, on top of those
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
	// Entries are the dependencies, the strongest ties first, then the infrastructure. Omitted counts those past the most
	// that are joined (8, and 6 of the infrastructure).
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
	// Case is how it is tied to the trace (intermediary, uninstrumented_dependency, caller, untraced_dependency,
	// infrastructure), and Strength the same as medium or weak. Associated, never proven: the topology says the services
	// talk, not that this request did.
	Case     string `json:"case"`
	Strength string `json:"strength"`
	// Via are the trace's resources it is tied to, and how the topology saw them talk.
	Via []TraceDependencyEdge `json:"via"`
	// Between are, for an intermediary, the failed or unanswered calls it sits in: the caller's resource and the callee's.
	Between []TraceDependencyHop `json:"between,omitempty"`
	// Through names, for a backend, the dependency it is reached through (its namespace/name), which is in the list too.
	Through string `json:"through,omitempty"`
	// Resources are the keys of the resources made of it (its pods, or the service by name when they are not known), which
	// every join reached.
	Resources []string `json:"resources"`
}

// TraceDependencyHop is a call an intermediary sits in.
type TraceDependencyHop struct {
	Caller string `json:"caller"` // the key of the calling resource
	Callee string `json:"callee"` // the key of the resource the call went to
}

// TraceDependencyEdge is how the topology saw a resource of the trace and a dependency talk.
type TraceDependencyEdge struct {
	Resource string `json:"resource"` // the key of the trace's resource
	// Direction is calls (the resource called it), calledBy (it called the resource), or, for infrastructure, sameNode (it
	// runs on the node the resource ran on).
	Direction string `json:"direction"`
	Protocol  string `json:"protocol,omitempty"`
	Port      int    `json:"port,omitempty"`
}

// ResourceDependency marks a resource made of a dependency (Resource.Dependency).
type ResourceDependency struct {
	Of   string   `json:"of"`   // the key of the entry in dependencies
	Case string   `json:"case"` // its case
	Via  []string `json:"via"`  // the keys of the trace's resources it is tied to
}

// depCandidate is a dependency being worked out.
type depCandidate struct {
	sv      *TopoService
	cas     string
	via     []TraceDependencyEdge
	between []TraceDependencyHop
	// nodes, for infrastructure on the trace's nodes, are those nodes' names: only its pods there are joined.
	nodes []string
	// through is, for a backend, the candidate it is reached through.
	through *depCandidate
}

// failingResources are the keys of the trace's resources that have a span in error.
func failingResources(tr *Trace) map[string]bool {
	out := map[string]bool{}
	for _, sp := range tr.Spans {
		if sp.Status == "error" {
			out[sp.Resource] = true
		}
	}
	return out
}

func caseRank(c string) int {
	switch c {
	case DepIntermediary:
		return 0
	case DepUninstrumented:
		return 1
	case DepCaller:
		return 2
	case DepUntraced:
		return 3
	}
	return 4
}

// failedCalls are the trace's calls that failed or got no span back, as the caller's resource and the callee's: a client
// (or producer) span in error, or answered by a span in error, with the resources of the spans that answered it, and one no
// span answered with the resources inferred for its callee (Span.Callees).
func failedCalls(tr *Trace) []TraceDependencyHop {
	children := map[string][]*Span{}
	for _, sp := range tr.Spans {
		children[sp.ParentSpanID] = append(children[sp.ParentSpanID], sp)
	}
	var out []TraceDependencyHop
	for _, sp := range tr.Spans {
		if sp.Kind != "client" && sp.Kind != "producer" {
			continue
		}
		failed := sp.Status == "error" || len(children[sp.SpanID]) == 0
		var to []string
		for _, ch := range children[sp.SpanID] {
			if ch.Resource != sp.Resource {
				to = append(to, ch.Resource)
				failed = failed || ch.Status == "error"
			}
		}
		if !failed {
			continue
		}
		for _, k := range uniqueInOrder(append(to, sp.Callees...)) {
			if h := (TraceDependencyHop{Caller: sp.Resource, Callee: k}); !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	return out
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
	// What sits between the two ends of a call that failed or got no span back: a service the caller was seen calling that
	// was seen calling the callee.
	keyed := map[string]*Resource{}
	for _, r := range tr.Resources {
		keyed[r.Key] = r
	}
	for _, h := range failedCalls(tr) {
		from, to := svOf[keyed[h.Caller]], svOf[keyed[h.Callee]]
		if from == nil || to == nil || from.ID == to.ID {
			continue
		}
		for _, li := range ix.linksOf[from.ID] {
			l := ix.v.Links[li]
			if !serviceLink(l) || l.From != from.ID || l.To == to.ID || l.To == from.ID {
				continue
			}
			x := l.To
			if !slices.ContainsFunc(ix.linksOf[x], func(j int) bool { m := ix.v.Links[j]; return serviceLink(m) && m.From == x && m.To == to.ID }) {
				continue
			}
			add(ix.byID[x], DepIntermediary, TraceDependencyEdge{Resource: h.Caller, Direction: "calls", Protocol: l.Protocol, Port: l.Port})
			if cd := byID[x]; cd != nil && !slices.Contains(cd.between, h) {
				cd.between = append(cd.between, h)
			}
		}
	}
	w, _ := windowAround(tr, opts.Pad, MaxLogWindow)
	infraNS := uniqueInOrder(append(slices.Clone(opts.SystemNamespaces), infraNamespaces...))
	system := c.systemWorkloads(ctx, s, tr, w, ix, infraNS)
	infra := slices.DeleteFunc(c.infrastructure(s, tr, infraNS, ix, inTrace, named, system), func(cd *depCandidate) bool { return byID[cd.sv.ID] != nil })
	if len(byID) == 0 && len(infra) == 0 {
		return fd, nil
	}
	// What the dependencies forward to (DepBackend): one hop further, through a dependency only.
	c.backends(ix, byID, inTrace, named, s)
	cands := make([]*depCandidate, 0, len(byID))
	for _, cd := range byID {
		cands = append(cands, cd)
	}
	// The strongest ties first, those of a resource with a span in error before the others, then by name, so that the same
	// trace gives the same list; a backend right after what it is reached through.
	failing := failingResources(tr)
	slices.SortFunc(cands, func(a, b *depCandidate) int {
		ka, kb := depKey(a, failing), depKey(b, failing)
		for i := range ka {
			if c := cmp.Compare(ka[i], kb[i]); c != 0 {
				return c
			}
		}
		return 0
	})
	var warns []string
	cands, fd.Omitted, fd.TracedElsewhere, warns = c.pickDependencies(ctx, s, tr, cands)
	if len(infra) > maxInfra {
		fd.Omitted += len(infra) - maxInfra
		infra = infra[:maxInfra]
	}
	cands = append(cands, infra...)
	// Their pods.
	var callees []*callee
	for _, cd := range cands {
		callees = append(callees, &callee{name: cd.sv.Name, namespace: cd.sv.Namespace, cluster: cd.sv.Cluster, kind: cd.sv.Kind})
	}
	seen := c.inferredPods(ctx, s, w)(callees)
	n := len(tr.Resources)
	for i, cd := range cands {
		var d TraceDependency
		d.Key = "d" + strconv.Itoa(i+1)
		d.Service, d.Namespace, d.Cluster, d.Kind = cd.sv.Name, cd.sv.Namespace, cd.sv.Cluster, cd.sv.Kind
		d.Case, d.Strength, d.Via, d.Between = cd.cas, depStrength[cd.cas], cd.via, cd.between
		if cd.through != nil {
			d.Through = cd.through.sv.Namespace + "/" + cd.through.sv.Name
			d.Strength = depStrength[cd.through.cas] // as strong as the tie of what it is reached through
		}
		var vias []string
		for _, e := range cd.via {
			vias = append(vias, e.Resource)
		}
		vias = uniqueInOrder(vias)
		pods := seen[callees[i].key()]
		if len(cd.nodes) > 0 {
			// A node agent: its pods on the trace's nodes, and none of the others.
			pods = slices.DeleteFunc(slices.Clone(pods), func(p podSeen) bool { return !slices.Contains(cd.nodes, p.node) })
			if len(pods) == 0 {
				warns = append(warns, fmt.Sprintf("dependencies: the pods of %s/%s on the trace's nodes are not known, so it is listed and not joined", d.Namespace, d.Service))
				d.Resources = []string{}
				fd.Entries = append(fd.Entries, d)
				continue
			}
		}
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
				Cluster: d.Cluster, Attributes: attrs, Dependency: &ResourceDependency{Of: d.Key, Case: d.Case, Via: vias}}
			tr.Resources = append(tr.Resources, r)
			d.Resources = append(d.Resources, r.Key)
		}
		fd.Entries = append(fd.Entries, d)
	}
	return fd, warns
}

// depKey orders the candidates: by the case of the tie (a backend by that of what it is reached through), those tied to a
// resource with a span in error first, by name, and a backend after what it is reached through.
func depKey(cd *depCandidate, failing map[string]bool) []string {
	head, after := cd, "0"
	if cd.through != nil {
		head, after = cd.through, "1"+cd.sv.Namespace+"/"+cd.sv.Name+"/"+cd.sv.Cluster
	}
	fail := "1"
	if slices.ContainsFunc(head.via, func(e TraceDependencyEdge) bool { return failing[e.Resource] }) {
		fail = "0"
	}
	return []string{strconv.Itoa(caseRank(head.cas)), fail, head.sv.Namespace + "/" + head.sv.Name + "/" + head.sv.Cluster, after}
}

// backends adds what the candidates reached from the trace forward to (DepBackend): for each candidate the trace's services
// were seen calling (on a port), the services it was seen calling on that same port, or, when it was seen calling only one
// service, that one. A proxy forwards what it receives; a service that calls many on other ports is no proxy, and what it
// calls is no part of the trace's path. Only one hop past the trace's own dependencies, and never past a backend.
func (c *Client) backends(ix *topoIndex, byID map[string]*depCandidate, inTrace map[string]bool, named map[[3]string]bool, s Scope) {
	proxies := make([]*depCandidate, 0, len(byID))
	for _, cd := range byID {
		proxies = append(proxies, cd)
	}
	slices.SortFunc(proxies, func(a, b *depCandidate) int { return cmp.Compare(a.sv.ID, b.sv.ID) })
	for _, px := range proxies {
		var ports []int
		for _, e := range px.via {
			if e.Direction == "calls" {
				ports = append(ports, e.Port)
			}
		}
		if len(ports) == 0 {
			continue // (a caller of the trace's root: what it calls is the trace itself)
		}
		var out []TopoLink
		for _, li := range ix.linksOf[px.sv.ID] {
			if l := ix.v.Links[li]; serviceLink(l) && l.From == px.sv.ID && l.To != px.sv.ID {
				out = append(out, l)
			}
		}
		for _, l := range out {
			to := ix.byID[l.To]
			if to == nil || inTrace[to.ID] || named[[3]string{to.Name, to.Namespace, to.Cluster}] || !s.serviceVisible(to) || byID[to.ID] != nil {
				continue
			}
			samePort := l.Port != 0 && slices.Contains(ports, l.Port)
			if !samePort && len(out) != 1 {
				continue
			}
			cd := &depCandidate{sv: to, cas: DepBackend, through: px}
			for _, e := range px.via {
				if e.Direction == "calls" {
					cd.via = append(cd.via, TraceDependencyEdge{Resource: e.Resource, Direction: "callsThrough", Protocol: l.Protocol, Port: l.Port})
				}
			}
			byID[to.ID] = cd
		}
	}
}

// serviceLink is a link between two services that is neither gone quiet nor the machinery's.
func serviceLink(l TopoLink) bool {
	return !l.Stale && l.Noise == "" && l.FromKind == "service" && l.ToKind == "service"
}

// infrastructure are the system services the trace's pods depend on without calling them in the trace (DepInfrastructure):
// the DNS services they were seen asking (or, when none was seen, those of their clusters), and the DaemonSets of the system
// and infrastructure namespaces ns on the nodes they ran on. They are looked for among the topology's services and system,
// the workloads of those namespaces the topology leaves out (systemWorkloads). In a stable order: the DNS first, then by name.
func (c *Client) infrastructure(s Scope, tr *Trace, ns []string, ix *topoIndex, inTrace map[string]bool, named map[[3]string]bool,
	system []TopoService) []*depCandidate {
	clusters := map[string]bool{}
	nodeIDs := map[string][]string{} // node id (or name, for a node the topology does not know) -> the trace's resources on it
	nodeName := map[string]string{}  // node id -> name
	var own []*Resource
	for _, r := range tr.Resources {
		if r.Dependency != nil {
			continue
		}
		own = append(own, r)
		if r.Cluster != "" {
			clusters[r.Cluster] = true
		}
		if r.Node == "" {
			continue
		}
		for _, n := range ix.v.Nodes {
			if n.Name == r.Node && (r.Cluster == "" || n.Cluster == r.Cluster) {
				nodeIDs[n.ID] = append(nodeIDs[n.ID], r.Key)
				nodeName[n.ID] = n.Name
			}
		}
		nodeIDs[r.Node] = append(nodeIDs[r.Node], r.Key)
		nodeName[r.Node] = r.Node
	}
	inCluster := func(sv *TopoService) bool { return len(clusters) == 0 || clusters[sv.Cluster] }
	ok := func(sv *TopoService) bool {
		return sv != nil && !inTrace[sv.ID] && !named[[3]string{sv.Name, sv.Namespace, sv.Cluster}] && s.serviceVisible(sv) &&
			slices.Contains(ns, sv.Namespace) && inCluster(sv)
	}
	byID := map[string]*depCandidate{}
	var dns, agents []*depCandidate
	edge := func(cd *depCandidate, e TraceDependencyEdge) {
		if !slices.Contains(cd.via, e) {
			cd.via = append(cd.via, e)
		}
	}
	// The DNS the trace's services were seen asking.
	for _, r := range own {
		sv, _ := ix.matchService(r)
		if sv == nil {
			continue
		}
		for _, li := range ix.linksOf[sv.ID] {
			l := ix.v.Links[li]
			if l.Noise != "dns" || l.From != sv.ID || l.ToKind != "service" || l.Stale {
				continue
			}
			to := ix.byID[l.To]
			if !ok(to) {
				continue
			}
			cd := byID[to.ID]
			if cd == nil {
				cd = &depCandidate{sv: to, cas: DepInfrastructure}
				byID[to.ID] = cd
				dns = append(dns, cd)
			}
			edge(cd, TraceDependencyEdge{Resource: r.Key, Direction: "calls", Protocol: l.Protocol, Port: l.Port})
		}
	}
	all := make([]*TopoService, 0, len(ix.v.Services)+len(system))
	for i := range ix.v.Services {
		all = append(all, &ix.v.Services[i])
	}
	for i := range system {
		all = append(all, &system[i])
	}
	for _, sv := range all {
		if !ok(sv) || byID[sv.ID] != nil {
			continue
		}
		switch {
		case len(dns) == 0 && clusterDNS.MatchString(sv.Name):
			// No query was seen (the topology leaves DNS out below some tiers): the clusters' DNS, tied to their resources.
			cd := &depCandidate{sv: sv, cas: DepInfrastructure}
			for _, r := range own {
				if r.Cluster == sv.Cluster || r.Cluster == "" {
					edge(cd, TraceDependencyEdge{Resource: r.Key, Direction: "calls"})
				}
			}
			if len(cd.via) > 0 {
				byID[sv.ID] = cd
				agents = append([]*depCandidate{cd}, agents...)
			}
		case sv.Kind == "DaemonSet":
			cd := &depCandidate{sv: sv, cas: DepInfrastructure}
			for _, id := range sv.NodeIDs {
				for _, k := range nodeIDs[id] {
					edge(cd, TraceDependencyEdge{Resource: k, Direction: "sameNode"})
				}
				if len(nodeIDs[id]) > 0 && !slices.Contains(cd.nodes, nodeName[id]) {
					cd.nodes = append(cd.nodes, nodeName[id])
				}
			}
			if len(cd.nodes) > 0 {
				byID[sv.ID] = cd
				agents = append(agents, cd)
			}
		}
	}
	slices.SortStableFunc(agents, func(a, b *depCandidate) int {
		da, db := clusterDNS.MatchString(a.sv.Name), clusterDNS.MatchString(b.sv.Name)
		if da != db {
			if da {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.sv.Namespace+"/"+a.sv.Name+"/"+a.sv.Cluster, b.sv.Namespace+"/"+b.sv.Name+"/"+b.sv.Cluster)
	})
	return append(dns, agents...)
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
			if cd.through != nil && !slices.Contains(kept, cd.through) {
				continue // what it is reached through was not on this request's path, so neither is it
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

// systemWorkloads are the workloads of the namespaces ns in the trace's clusters that the topology does not have, as the
// cluster's object states name them in the window w: ikhnos's topology leaves the system namespaces out (kube-system,
// kube-public, kube-node-lease), so CoreDNS, kube-proxy and the CNI agents that run there are known only from these. Each
// is a service of the kind of its workload, with the nodes its pods ran on as its nodes (by name). None when the caller may
// not read metrics, or the read fails: the infrastructure is then what the topology has.
func (c *Client) systemWorkloads(ctx context.Context, s Scope, tr *Trace, w TimeRange, ix *topoIndex, ns []string) []TopoService {
	if !s.Allows(SignalMetrics) || s.AppLimited || len(ns) == 0 {
		return nil
	}
	var clusters, nodes []string
	for _, r := range tr.Resources {
		if r.Dependency == nil && r.Cluster != "" {
			clusters = append(clusters, r.Cluster)
		}
		if r.Dependency == nil && r.Node != "" {
			nodes = append(nodes, r.Node)
		}
	}
	clusters, nodes = uniqueInOrder(clusters), uniqueInOrder(nodes)
	sort.Strings(clusters)
	sort.Strings(nodes)
	ns = slices.Sorted(slices.Values(ns))
	m := lblNamespace + matchAny(ns)
	if len(clusters) > 0 {
		m = lblCluster + matchAny(clusters) + ", " + m
	}
	// The workloads by their desired counts (a DNS whose pods are all gone among them), and the pods on the trace's nodes by
	// their phase, which names each one's workload and node (the node agents there). Only those nodes' pods: a large
	// cluster's system namespaces have a pod or two on every node.
	metrics := []string{"k8s_deployment_desired{" + m + "}", "k8s_statefulset_desired_pods{" + m + "}", "k8s_daemonset_desired_scheduled_nodes{" + m + "}"}
	if len(nodes) > 0 {
		metrics = append(metrics, "k8s_pod_phase{"+m+", "+lblNode+matchAny(nodes)+"}")
	}
	var sels []string
	for _, metric := range metrics {
		sel, err := restrictPromQL(metric, s)
		if err != nil {
			return nil
		}
		sels = append(sels, sel)
	}
	env, err := c.promForm(ctx, "/api/v1/series", url.Values{"match[]": sels, "start": {unixFloat(w.From)}, "end": {unixFloat(w.To)},
		"limit": {"2000"}})
	if err != nil {
		return nil
	}
	var series []map[string]string
	if err := json.Unmarshal(env.Data, &series); err != nil {
		return nil
	}
	known := map[[3]string]bool{}
	for _, sv := range ix.v.Services {
		known[[3]string{sv.Name, sv.Namespace, sv.Cluster}] = true
	}
	byID := map[string]*TopoService{}
	for _, ls := range visibleSeries(s, series) {
		cl, nsName := ls[lblCluster], ls[lblNamespace]
		for i, k := range workloadKinds {
			name := ls[k.label]
			if name == "" || cl == "" || known[[3]string{name, nsName, cl}] {
				continue
			}
			id := "system/" + cl + "/" + nsName + "/" + workloadKindNames[i] + "/" + name
			sv := byID[id]
			if sv == nil {
				sv = &TopoService{ID: id, Name: name, Namespace: nsName, Cluster: cl, Kind: workloadKindNames[i]}
				byID[id] = sv
			}
			if n := ls[lblNode]; n != "" && !slices.Contains(sv.NodeIDs, n) {
				sv.NodeIDs = append(sv.NodeIDs, n)
			}
		}
	}
	out := make([]TopoService, 0, len(byID))
	for _, sv := range byID {
		sort.Strings(sv.NodeIDs)
		out = append(out, *sv)
	}
	slices.SortFunc(out, func(a, b TopoService) int { return cmp.Compare(a.ID, b.ID) })
	return out
}
