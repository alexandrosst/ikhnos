package fusionapi

import (
	"regexp"
	"slices"
	"sort"
	"strings"
)

// touched is what a trace is about in the topology, by the ids that events about it carry.
type touched struct {
	services map[string]*Resource // service id
	deps     map[string]*Resource // dependency id: a link of one of the services
	apps     map[string]*Resource // application id
	nodes    map[string]*Resource // node id, and node name for a node the topology does not know
	clusters map[string]bool
	ns       map[string]string // service id -> namespace
	// system are the system namespaces' services the trace depends on without calling them (id -> namespace): those on the
	// nodes its pods ran on, and the cluster DNS of its clusters. Their changes (scaled, fewer ready, restarts) are the
	// trace's too, though they are about none of its resources.
	system map[string]string
}

// clusterDNS is the name of a cluster's DNS service.
var clusterDNS = regexp.MustCompile(`(?i)^(core-?dns|kube-dns|rke2-coredns.*|coredns-.*)$`)

// touchedBy is what the resources are about; only is the application the read is narrowed to ("" for none), whose events are
// then the only application events kept (the others' services may be on the resources too).
//
// systemNS are the system namespaces (system_namespaces), whose services on the trace's nodes, and whose cluster DNS, are
// touched too.
func touchedBy(ix *topoIndex, resources []*Resource, only string, systemNS []string) touched {
	t := touched{map[string]*Resource{}, map[string]*Resource{}, map[string]*Resource{}, map[string]*Resource{}, map[string]bool{},
		map[string]string{}, map[string]string{}}
	var v *TopologyView
	if ix != nil {
		v = ix.v
	}
	for _, r := range resources {
		if v != nil {
			if sv, _ := ix.matchService(r); sv != nil {
				t.services[sv.ID], t.ns[sv.ID] = r, sv.Namespace
				for _, a := range sv.AppIDs {
					if only == "" || a == only {
						t.apps[a] = r
					}
				}
			}
			for _, n := range v.Nodes {
				if r.Node != "" && n.Name == r.Node && (r.Cluster == "" || n.Cluster == r.Cluster) {
					t.nodes[n.ID] = r
				}
			}
		}
		if r.Node != "" {
			t.nodes[r.Node] = r
		}
		if r.Cluster != "" {
			t.clusters[r.Cluster] = true
		}
	}
	if v != nil {
		// The DNS the trace's services were seen asking, and else the clusters' (by name).
		asked := map[string]bool{}
		for _, l := range v.Links {
			if l.Noise == "dns" && !l.Stale && t.services[l.From] != nil {
				asked[l.To] = true
			}
		}
		ns := append(slices.Clone(systemNS), infraNamespaces...)
		for _, sv := range v.Services {
			inCluster := t.clusters[sv.Cluster] || len(t.clusters) == 0
			if !slices.Contains(ns, sv.Namespace) || !inCluster || t.services[sv.ID] != nil {
				continue
			}
			onNode := slices.ContainsFunc(sv.NodeIDs, func(id string) bool { return t.nodes[id] != nil })
			if onNode || asked[sv.ID] || (len(asked) == 0 && clusterDNS.MatchString(sv.Name)) {
				t.system[sv.ID] = sv.Namespace
			}
		}
		for _, l := range v.Links {
			if l.Noise != "" || l.ID == "" {
				continue
			}
			if r := t.services[l.From]; r != nil {
				t.deps[l.ID] = r
			} else if r := t.services[l.To]; r != nil {
				t.deps[l.ID] = r
			}
		}
	}
	return t
}

// ids are the targets events about the trace are about: all of them but the nodes the topology does not know by id.
func (t touched) ids() []string {
	var out []string
	for _, m := range []map[string]*Resource{t.services, t.deps, t.apps, t.nodes} {
		for id := range m {
			out = append(out, id)
		}
	}
	for id := range t.system {
		out = append(out, id)
	}
	for c := range t.clusters {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// relevantChanges keeps the events that are about the trace: those of its services (matched through the topology), of the
// traffic seen to and from them, of the applications they are in, of the nodes its pods ran on, and of its clusters (t is
// what the trace's resources touch: touchedBy, which also said which events to read). A Scope limited to namespaces sees
// only the events of services in them, and of links between what it may see.
func relevantChanges(evs []ChangeEvent, ix *topoIndex, s Scope, t touched) []ChangeEvent {
	var byID map[string]*TopoService
	var link map[string]TopoLink
	if ix != nil {
		byID, link = ix.byID, ix.link
	}
	var out []ChangeEvent
	for _, e := range evs {
		if !changeVisible(s, e, byID, link) {
			continue
		}
		switch e.TargetKind {
		case "service":
			r, ok := t.services[e.TargetID]
			if !ok {
				ns, sys := t.system[e.TargetID]
				if !sys {
					continue
				}
				e.Namespace = ns // (about none of the trace's resources: a system service it depends on)
				break
			}
			e.Namespace, e.Resource = t.ns[e.TargetID], r.Key
		case "dependency":
			r, ok := t.deps[e.TargetID]
			if !ok {
				continue
			}
			e.Resource = r.Key
		case "application":
			r, ok := t.apps[e.TargetID]
			if !ok {
				continue
			}
			e.Resource = r.Key
		case "node":
			r := t.nodes[e.TargetID]
			if r == nil {
				r = t.nodes[e.Name]
			}
			if r == nil {
				continue
			}
			e.Resource = r.Key
		case "cluster":
			if !t.clusters[e.TargetID] && !t.clusters[e.Cluster] {
				continue
			}
		default:
			continue
		}
		out = append(out, e)
	}
	return dedupeLinkChanges(out)
}

// dedupeLinkChanges keeps one of the two records of a change of a link between two clusters (server: fusion_linkevents.go,
// which records it for each of its clusters, with the other as target): a trace that ran in both has both, which are one
// change. They share the time, the kind and the name.
func dedupeLinkChanges(evs []ChangeEvent) []ChangeEvent {
	seen := map[string]bool{}
	out := evs[:0]
	for _, e := range evs {
		if e.TargetKind == "cluster" && strings.HasPrefix(e.Kind, "link-") {
			k := e.Kind + "\x00" + e.Name + "\x00" + e.Time.String()
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		out = append(out, e)
	}
	return out
}

// changeVisible is whether a caller with Scope s may see an event at all, by what the topology says its target is;
// relevantChanges and the events of an application's topology both ask it, so that the two cannot drift apart. byID and
// link are the topology's services and links by id.
//
// An event's cluster must be one the Scope may see. A service's event needs the service known to the topology, in a
// namespace and cluster the Scope may see (whatever cluster the event itself names); a link's event needs
// both its ends visible. An application's event says which services it gained and lost, some of which a limited caller
// may not see, so it is for an unrestricted caller only; a node's or a cluster's is about everything running there, so
// not for one limited to namespaces, nor to applications. For a caller limited to applications a service is visible only
// where a member of its applications of that name runs (serviceVisible), and so is each end of a link.
func changeVisible(s Scope, e ChangeEvent, byID map[string]*TopoService, link map[string]TopoLink) bool {
	if e.Cluster != "" && !s.ClusterVisible(e.Cluster) {
		return false
	}
	switch e.TargetKind {
	case "service":
		return s.serviceVisible(byID[e.TargetID])
	case "dependency":
		l, ok := link[e.TargetID]
		return ok && endVisible(s, byID, l.From, l.FromKind) && endVisible(s, byID, l.To, l.ToKind)
	case "application":
		return s.Unrestricted()
	case "node", "cluster":
		// (a link's change, recorded as one of each of its clusters with the other as target, names both)
		if e.TargetKind == "cluster" && strings.HasPrefix(e.Kind, "link-") && !s.ClusterVisible(e.TargetID) {
			return false
		}
		return len(s.Namespaces) == 0 && !s.AppLimited && s.ClusterVisible(e.Cluster)
	}
	return false
}

// visibleChanges keeps the events a caller with Scope s may see, by changeVisible, against the topology v.
func visibleChanges(evs []ChangeEvent, v *TopologyView, s Scope) []ChangeEvent {
	if v == nil {
		return []ChangeEvent{}
	}
	byID, link := v.byID(), make(map[string]TopoLink, len(v.Links))
	for _, l := range v.Links {
		link[l.ID] = l
	}
	out := make([]ChangeEvent, 0, len(evs))
	for _, e := range evs {
		if changeVisible(s, e, byID, link) {
			out = append(out, e)
		}
	}
	return out
}
