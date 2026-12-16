package fusionapi

// The services a trace called that sent no span of their own. A call whose callee died before its handler ran (an OOM kill
// mid-request), or that went to a service with no tracing at all, has a client span and nothing under it: the trace has no
// resource for the callee, so nothing would be joined to it, and the service that failed would be the one the fused read
// cannot see. So the fused read works out who each such call went to, from the call itself and from what ikhnos knows, and
// adds the callee to the resources, marked as inferred, for the joins to treat like any other.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Inferred says how a resource that sent no span was found.
type Inferred struct {
	// Calls are the ids of the client or producer spans that called it and that no span of the callee answered.
	Calls []string `json:"calls"`
	// By is what named it: peer.service, server.address (a DNS name), url (the host of the URL), or rpc.method (the gRPC
	// service, matched with the services ikhnos knows in the caller's namespace). With topology, also the port ikhnos saw the
	// caller call it on (topology.port), alone or confirming the rest.
	By []string `json:"by"`
	// Note says the same in words, and what is uncertain: which of a workload's pods the call reached is hidden by the
	// Service, so each of its pods in the window is a resource of its own.
	Note string `json:"note"`
}

// The words of Inferred.By.
const (
	InferredPeerService   = "peer.service"
	InferredServerAddress = "server.address"
	InferredURL           = "url"
	InferredRPC           = "rpc.method"
	InferredTopologyPort  = "topology.port"
)

// maxInferredPods is the most pods of one inferred service made resources of.
const maxInferredPods = 5

// callee is a service calls went to, as worked out: its name, namespace and cluster, its workload's kind when ikhnos knows it,
// and the calls and what named it.
type callee struct {
	name, namespace, cluster, kind string
	calls                          []string
	by                             []string
	checked                        bool      // the topology knows it
	elsewhere                      bool      // in another cluster than its caller
	topoAt                         time.Time // when the topology it was checked against was made (zero when unknown)
}

func (c *callee) key() string { return c.cluster + "\x00" + c.namespace + "\x00" + c.name }

// inferCallees adds to the trace a resource for each service its unanswered calls went to (see the file's comment), and
// returns what it could not work out, for the warnings. view is the topology (nil without it); pods reads, for each callee,
// its workload's pods in the window (nil to read none).
func inferCallees(tr *Trace, s Scope, view *TopologyView, pods func([]*callee) map[string][]podSeen) []string {
	byID := map[string]*Span{}
	for _, sp := range tr.Spans {
		byID[sp.SpanID] = sp
	}
	resOf := map[string]*Resource{}
	for _, r := range tr.Resources {
		resOf[r.Key] = r
	}
	ix := newTopoIndex(view)
	found := map[string]*callee{}
	var order []*callee
	var unknown []string
	for _, sp := range unansweredCalls(tr) {
		caller := resOf[sp.Resource]
		if caller == nil {
			continue
		}
		c := identifyCallee(sp, caller, ix)
		if c == nil {
			unknown = append(unknown, sp.SpanID)
			continue
		}
		attrs := map[string]any{attrService: c.name, attrNamespace: c.namespace, attrCluster: c.cluster}
		if c.kind != "" {
			attrs[workloadAttr(c.kind)] = c.name
		}
		if !s.attrsVisible(attrs) {
			continue // not the caller's to know of, nor to be told it was left out
		}
		if prev := found[c.key()]; prev != nil {
			prev.calls = append(prev.calls, sp.SpanID)
			prev.by = uniqueInOrder(append(prev.by, c.by...))
			continue
		}
		c.calls = []string{sp.SpanID}
		found[c.key()] = c
		order = append(order, c)
	}
	if len(order) == 0 {
		return unknown
	}
	sort.Slice(order, func(i, j int) bool { return order[i].key() < order[j].key() })
	var seen map[string][]podSeen
	if pods != nil {
		seen = pods(order)
	}
	n := len(tr.Resources)
	for _, c := range order {
		// A service that answered other calls of the trace has resources already: the unanswered calls point to those, and
		// their joins are the service's.
		var own []string
		for _, r := range tr.Resources {
			if r.Inferred == nil && r.Service == c.name && r.Namespace == c.namespace && r.Cluster == c.cluster {
				own = append(own, r.Key)
			}
		}
		if len(own) > 0 {
			for _, id := range c.calls {
				byID[id].Callees = append(byID[id].Callees, own...)
			}
			continue
		}
		ps := seen[c.key()]
		if c.kind == "" && len(ps) > 0 {
			c.kind = ps[0].kind // the kind its pods' series name it under, where ikhnos did not say
		}
		if len(ps) > maxInferredPods {
			ps = ps[:maxInferredPods]
		}
		note := inferredNote(c, len(seen[c.key()]), len(ps))
		add := func(pod, node string) {
			n++
			attrs := map[string]any{attrService: c.name, attrNamespace: c.namespace, attrCluster: c.cluster}
			if c.kind != "" {
				attrs[workloadAttr(c.kind)] = c.name
			}
			if pod != "" {
				attrs[attrPod] = pod
			}
			if node != "" {
				attrs[attrNode] = node
			}
			r := &Resource{Key: "r" + strconv.Itoa(n), Service: c.name, Namespace: c.namespace, Pod: pod, Node: node, Cluster: c.cluster,
				Attributes: attrs, Inferred: &Inferred{Calls: c.calls, By: c.by, Note: note}}
			tr.Resources = append(tr.Resources, r)
			for _, id := range c.calls {
				byID[id].Callees = append(byID[id].Callees, r.Key)
			}
		}
		if len(ps) == 0 {
			add("", "")
		}
		for _, p := range ps {
			add(p.pod, p.node)
		}
	}
	return unknown
}

// unansweredCalls are the trace's client and producer spans with no span under them: calls no span of the callee answered.
func unansweredCalls(tr *Trace) []*Span {
	children := map[string]bool{}
	for _, sp := range tr.Spans {
		children[sp.ParentSpanID] = true
	}
	var out []*Span
	for _, sp := range tr.Spans {
		if (sp.Kind == "client" || sp.Kind == "producer") && !children[sp.SpanID] {
			out = append(out, sp)
		}
	}
	return out
}

// podSeen is a pod of an inferred service's workload that reported in the window.
type podSeen struct{ pod, node, kind string }

// workloadAttr is the resource attribute that names a workload of a kind (Deployment and the like); "" for another kind.
func workloadAttr(kind string) string {
	for i, k := range workloadKindNames {
		if k == kind {
			return workloadKinds[i].attr
		}
	}
	return ""
}

func inferredNote(c *callee, pods, kept int) string {
	how := map[string]string{
		InferredPeerService:   "its peer.service",
		InferredServerAddress: "the DNS name it called (server.address)",
		InferredURL:           "the host of the URL it called",
		InferredRPC:           "the gRPC service of its rpc.method, matched with a service ikhnos knows in the caller's namespace",
		InferredTopologyPort:  "the port ikhnos saw the caller call this service on",
	}
	var parts []string
	for _, b := range c.by {
		parts = append(parts, how[b])
	}
	out := "No span of this service answered the call(s) that went to it (it may have died before its handler ran, or have no tracing); " +
		"it was named by " + strings.Join(parts, ", and ") + "."
	switch {
	case !c.checked:
		out += " ikhnos has no topology to check the name against."
	case !c.topoAt.IsZero():
		out += " It was checked against ikhnos's topology as of " + c.topoAt.UTC().Format(time.RFC3339) + " (the trace's time with include=dependencies, else the latest)."
	}
	if c.elsewhere {
		out += " It runs in another cluster than its caller, which has no service of that name running (none, or one scaled to zero): the call went through a multi-cluster Service."
	}
	switch {
	case pods > kept:
		out += fmt.Sprintf(" Its workload had %d pods in the window; the first %d are resources, and which of them the call reached is hidden by the Service.", pods, kept)
	case pods > 1:
		out += fmt.Sprintf(" Its workload had %d pods in the window, each a resource; which of them the call reached is hidden by the Service.", pods)
	case pods == 0:
		out += " No pod of it was found in the window, so what is joined is the service's own, by name."
	}
	return out
}

// identifyCallee works out the service an unanswered call went to: by what the call names (peer.service, a DNS name, a URL's
// host, the gRPC service), checked against the topology when there is one, or by the port ikhnos saw the caller call a service
// on. nil when nothing names a service, or what does names none ikhnos knows.
func identifyCallee(sp *Span, caller *Resource, ix *topoIndex) *callee {
	a := sp.Attributes
	port := intAttr(a, "server.port", "net.peer.port")
	var names []struct{ name, ns, by string }
	if v := strAttr(a, "peer.service"); v != "" {
		names = append(names, struct{ name, ns, by string }{v, "", InferredPeerService})
	}
	for _, k := range []string{"server.address", "net.peer.name"} {
		if n, ns, ok := dnsService(strAttr(a, k)); ok {
			names = append(names, struct{ name, ns, by string }{n, ns, InferredServerAddress})
			break
		}
	}
	for _, k := range []string{"url.full", "http.url"} {
		if u, err := url.Parse(strAttr(a, k)); err == nil && u.Hostname() != "" {
			if n, ns, ok := dnsService(u.Hostname()); ok {
				names = append(names, struct{ name, ns, by string }{n, ns, InferredURL})
				if port == 0 {
					port, _ = strconv.Atoi(u.Port())
				}
				break
			}
		}
	}
	rpc := rpcService(strAttr(a, "rpc.service"), strAttr(a, "rpc.method"))

	if ix == nil {
		// No topology: a name the call itself gives is taken as given; the gRPC service and the port need the topology.
		if len(names) == 0 {
			return nil
		}
		ns := names[0].ns
		if ns == "" {
			ns = caller.Namespace
		}
		return &callee{name: names[0].name, namespace: ns, cluster: caller.Cluster, by: []string{names[0].by}}
	}

	// With topology, every name is checked: the service must be one ikhnos knows, in the namespace the name gives, or else the
	// caller's; in the caller's cluster, or, where it has none of that name there, in the one other cluster that does (a
	// multi-cluster Service answers in the caller's cluster for a workload that runs in another).
	known := func(name, ns string) *TopoService {
		return oneOf(ix, caller, func(sv *TopoService) bool { return sv.Name == name && sv.Namespace == ns })
	}
	var sv *TopoService
	var by []string
	for _, n := range names {
		ns := n.ns
		if ns == "" {
			ns = caller.Namespace
		}
		if got := known(n.name, ns); got != nil {
			sv, by = got, []string{n.by}
			break
		}
	}
	if sv == nil && rpc != "" {
		// The gRPC service (hipstershop.EmailService) is the API, not the Deployment (emailservice): matched by its letters,
		// with or without a "service" at the end, among the services of the caller's namespace, and only when one fits.
		if got := oneOf(ix, caller, func(c *TopoService) bool { return c.Namespace == caller.Namespace && sameService(c.Name, rpc) }); got != nil {
			sv, by = got, []string{InferredRPC}
		}
	}
	// The port the caller was seen calling a service on, from the flows ikhnos observes: alone when it is one service, or as a
	// second word for what the call named.
	if callerSv, _ := ix.matchService(caller); callerSv != nil && port > 0 {
		var on []*TopoService
		for _, li := range ix.linksOf[callerSv.ID] {
			l := ix.v.Links[li]
			if l.From == callerSv.ID && l.ToKind == "service" && l.Port == port {
				if to := ix.byID[l.To]; to != nil && !slices.Contains(on, to) {
					on = append(on, to)
				}
			}
		}
		switch {
		case sv != nil && slices.Contains(on, sv):
			by = append(by, InferredTopologyPort)
		case sv == nil && len(on) == 1:
			sv, by = on[0], []string{InferredTopologyPort}
		}
	}
	if sv == nil {
		return nil
	}
	return &callee{name: sv.Name, namespace: sv.Namespace, cluster: sv.Cluster, kind: sv.Kind, by: by, checked: true,
		elsewhere: sv.Cluster != caller.Cluster, topoAt: ix.v.At}
}

// oneOf is the service that fits, in the caller's cluster when one there does and it is the only one there; else the only
// one that fits in all the other clusters together; else none (two that fit are a guess, not a match).
//
// A workload that wants no replica (Replicas 0: scaled to zero, as the copy of a workload left off in a cluster where another
// cluster runs it behind a multi-cluster Service) cannot have answered the call, and counts as absent: the call went to the
// one that runs. Only when none of those that fit wants a replica anywhere does every one count again, as if all ran (the
// call then failed for want of any, and the caller's own cluster is the best guess). The topology is the trace's time's with
// include=dependencies, else as of now (fuse.go).
func oneOf(ix *topoIndex, caller *Resource, fits func(*TopoService) bool) *TopoService {
	var here, elsewhere []*TopoService
	for i := range ix.v.Services {
		sv := &ix.v.Services[i]
		if !fits(sv) {
			continue
		}
		if sv.Cluster == caller.Cluster {
			here = append(here, sv)
		} else {
			elsewhere = append(elsewhere, sv)
		}
	}
	wanted := func(svs []*TopoService) []*TopoService {
		return slices.DeleteFunc(slices.Clone(svs), func(sv *TopoService) bool { return sv.Replicas == 0 })
	}
	if h, e := wanted(here), wanted(elsewhere); len(h)+len(e) > 0 {
		here, elsewhere = h, e
	}
	switch {
	case len(here) == 1:
		return here[0]
	case len(here) == 0 && len(elsewhere) == 1:
		return elsewhere[0]
	}
	return nil
}

// dnsService reads a service's name, and its namespace when the name gives one, from a DNS name as Kubernetes makes them
// (emailservice, emailservice.shop, emailservice.shop.svc, emailservice.shop.svc.cluster.local). An address, or a name that
// is not a cluster's (api.example.com), gives none.
func dnsService(host string) (name, namespace string, ok bool) {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "" || net.ParseIP(host) != nil || host == "localhost" {
		return "", "", false
	}
	labels := strings.Split(host, ".")
	switch {
	case len(labels) == 1:
		return labels[0], "", true
	case len(labels) == 2:
		return labels[0], labels[1], true
	case labels[2] == "svc":
		return labels[0], labels[1], true
	}
	return "", "", false
}

// rpcService is the gRPC service a call went to, without its package: EmailService of hipstershop.EmailService, from
// rpc.service or from rpc.method when that holds the whole path (hipstershop.EmailService/SendOrderConfirmation).
func rpcService(service, method string) string {
	s := service
	if s == "" {
		m := strings.TrimPrefix(method, "/")
		i := strings.IndexByte(m, '/')
		if i < 0 {
			return ""
		}
		s = m[:i]
	}
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// sameService says whether a service's name is the gRPC service's, by their letters and digits alone and with or without a
// "service" at the end of either: emailservice, email-service and email are EmailService.
func sameService(name, rpc string) bool {
	norm := func(s string) string {
		var b strings.Builder
		for _, r := range strings.ToLower(s) {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				b.WriteRune(r)
			}
		}
		return strings.TrimSuffix(b.String(), "service")
	}
	n, r := norm(name), norm(rpc)
	return n != "" && n == r
}

func intAttr(a map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := a[k].(type) {
		case int64:
			return int(v)
		case float64:
			return int(v)
		case string:
			if n, err := strconv.Atoi(v); err == nil {
				return n
			}
		}
	}
	return 0
}

// inferredPods reads the pods each callee's workload had in the window: the series of its pods' phase (kubernetesState) and
// memory (the kubelet's), by the workload's name under the label of its kind (all three kinds when ikhnos does not know it).
func (c *Client) inferredPods(ctx context.Context, s Scope, w TimeRange) func([]*callee) map[string][]podSeen {
	return func(cs []*callee) map[string][]podSeen {
		if !s.Allows(SignalMetrics) || s.AppLimited {
			return nil
		}
		var sels []string
		for _, cl := range cs {
			for i, k := range workloadKinds {
				if cl.kind != "" && workloadKindNames[i] != cl.kind {
					continue
				}
				m := fmt.Sprintf(`{%s=%s, %s=%s, %s=%s}`, lblCluster, quote(cl.cluster), lblNamespace, quote(cl.namespace), k.label, quote(cl.name))
				for _, metric := range []string{"k8s_pod_phase", "k8s_pod_memory_working_set_bytes"} {
					sel, err := restrictPromQL(metric+m, s)
					if err != nil {
						return nil
					}
					sels = append(sels, sel)
				}
			}
		}
		env, err := c.promForm(ctx, "/api/v1/series", url.Values{"match[]": sels, "start": {unixFloat(w.From)}, "end": {unixFloat(w.To)},
			"limit": {"1000"}})
		if err != nil {
			return nil // the callee is still a resource, by name; its pods are what is missing
		}
		var series []map[string]string
		if err := json.Unmarshal(env.Data, &series); err != nil {
			return nil
		}
		out := map[string][]podSeen{}
		for _, ls := range visibleSeries(s, series) {
			for _, cl := range cs {
				if ls[lblCluster] != cl.cluster || ls[lblNamespace] != cl.namespace || ls[lblPod] == "" {
					continue
				}
				for i, k := range workloadKinds {
					if ls[k.label] != cl.name || (cl.kind != "" && workloadKindNames[i] != cl.kind) {
						continue
					}
					p := podSeen{pod: ls[lblPod], node: ls[lblNode], kind: workloadKindNames[i]}
					key := cl.key()
					if i := slices.IndexFunc(out[key], func(q podSeen) bool { return q.pod == p.pod }); i >= 0 {
						if out[key][i].node == "" {
							out[key][i].node = p.node
						}
						continue
					}
					out[key] = append(out[key], p)
				}
			}
		}
		for k := range out {
			sort.Slice(out[k], func(i, j int) bool { return out[k][i].pod < out[k][j].pod })
		}
		return out
	}
}
