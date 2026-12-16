package history

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"ikhnos/internal/model"
	"ikhnos/internal/store"
)

const (
	maxEventsPerDiff = 200
	// A service that disappears from one cluster and appears in another within this time is a move.
	migrationWindow = time.Hour
	restartBurst    = 3
)

type removed struct {
	cluster string
	name    string
	at      time.Time
}

// Differ compares consecutive topologies and describes what changed. It remembers what recently
// disappeared so that a move between clusters that spans two comparisons is still recognised.
type Differ struct {
	// recent is, by namespace/name/kind, every cluster the service recently disappeared from. It is a list because the same
	// namespace/name/kind is a different service in each cluster, and several of them can disappear together.
	recent map[string][]removed
}

func NewDiffer() *Differ { return &Differ{recent: map[string][]removed{}} }

func svcKey(s model.Service) string { return s.Namespace + "/" + s.Name + "/" + string(s.Kind) }

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Diff returns the events that explain how cur differs from prev. A nil prev (the first snapshot
// ever) yields none: there is no "before" to compare with.
func (d *Differ) Diff(prev *model.Topology, cur model.Topology, now time.Time) []store.Event {
	if prev == nil {
		return nil
	}
	var evs []store.Event
	add := func(e store.Event) {
		if e.At.IsZero() || e.At.After(now) {
			e.At = now
		}
		if e.Severity == "" {
			e.Severity = store.SeverityInfo
		}
		evs = append(evs, e)
	}

	pc, cc := map[string]model.Cluster{}, map[string]model.Cluster{}
	for _, c := range prev.Clusters {
		pc[c.ID] = c
	}
	for _, c := range cur.Clusters {
		cc[c.ID] = c
	}
	clusterName := func(id string) string {
		if c, ok := cc[id]; ok {
			return c.Name
		}
		return pc[id].Name
	}

	// ---- clusters ----
	newCluster, goneCluster := map[string]bool{}, map[string]bool{}
	for _, c := range cur.Clusters {
		p, had := pc[c.ID]
		if !had {
			newCluster[c.ID] = true
			nn, ns := 0, 0
			for _, n := range cur.Nodes {
				if n.ClusterID == c.ID {
					nn++
				}
			}
			for _, s := range cur.Services {
				if s.ClusterID == c.ID {
					ns++
				}
			}
			add(store.Event{Kind: "cluster-added", TargetKind: store.TargetCluster, TargetID: c.ID, Name: c.Name, ClusterID: c.ID, ClusterName: c.Name,
				Detail: fmt.Sprintf("%s joined with %s and %s", c.Name, plural(nn, "node", "nodes"), plural(ns, "service", "services")), Severity: store.SeverityNotice})
			continue
		}
		if !p.Stale && c.Stale {
			add(store.Event{Kind: "cluster-unreachable", TargetKind: store.TargetCluster, TargetID: c.ID, Name: c.Name, ClusterID: c.ID, ClusterName: c.Name,
				Detail: "its agent stopped reporting; the last known state is kept and marked stale", Severity: store.SeverityWarning})
		}
		if p.Stale && !c.Stale {
			add(store.Event{Kind: "cluster-reachable", TargetKind: store.TargetCluster, TargetID: c.ID, Name: c.Name, ClusterID: c.ID, ClusterName: c.Name, Detail: "its agent is reporting again"})
		}
		if p.Status != c.Status {
			sev := store.SeverityInfo
			if c.Status != "healthy" {
				sev = store.SeverityWarning
			}
			add(store.Event{Kind: "cluster-status", TargetKind: store.TargetCluster, TargetID: c.ID, Name: c.Name, ClusterID: c.ID, ClusterName: c.Name,
				Detail: fmt.Sprintf("%s → %s", p.Status, c.Status), Severity: sev})
		}
		if p.Version != c.Version && p.Version != "" && c.Version != "" {
			add(store.Event{Kind: "cluster-version", TargetKind: store.TargetCluster, TargetID: c.ID, Name: c.Name, ClusterID: c.ID, ClusterName: c.Name,
				Detail: fmt.Sprintf("Kubernetes %s → %s", p.Version, c.Version), Severity: store.SeverityNotice})
		}
	}
	for _, c := range prev.Clusters {
		if _, ok := cc[c.ID]; !ok {
			goneCluster[c.ID] = true
			add(store.Event{Kind: "cluster-removed", TargetKind: store.TargetCluster, TargetID: c.ID, Name: c.Name, ClusterID: c.ID, ClusterName: c.Name,
				Detail: c.Name + " is no longer part of the topology (its agent was revoked or removed)", Severity: store.SeverityWarning})
		}
	}
	skipCluster := func(id string) bool { return newCluster[id] || goneCluster[id] }

	// ---- nodes ----
	pn, cn := map[string]model.Node{}, map[string]model.Node{}
	for _, n := range prev.Nodes {
		pn[n.ID] = n
	}
	for _, n := range cur.Nodes {
		cn[n.ID] = n
	}
	leftNodes := map[string]bool{} // nodes that went away or became unhealthy in this comparison
	for _, n := range cur.Nodes {
		if skipCluster(n.ClusterID) {
			continue
		}
		p, had := pn[n.ID]
		if !had {
			add(store.Event{Kind: "node-added", TargetKind: store.TargetNode, TargetID: n.ID, Name: n.Name, ClusterID: n.ClusterID, ClusterName: clusterName(n.ClusterID),
				Detail: fmt.Sprintf("%s joined %s (%s, %s)", n.Name, clusterName(n.ClusterID), n.Role, n.Kind), Severity: store.SeverityNotice})
			continue
		}
		if p.Status != n.Status {
			sev := store.SeverityInfo
			if n.Status != "healthy" {
				sev = store.SeverityWarning
				leftNodes[n.ID] = true
			}
			add(store.Event{Kind: "node-status", TargetKind: store.TargetNode, TargetID: n.ID, Name: n.Name, ClusterID: n.ClusterID, ClusterName: clusterName(n.ClusterID),
				Detail: fmt.Sprintf("%s: %s → %s", n.Name, p.Status, n.Status), Severity: sev})
		}
	}
	for _, n := range prev.Nodes {
		if _, ok := cn[n.ID]; !ok && !skipCluster(n.ClusterID) {
			leftNodes[n.ID] = true
			add(store.Event{Kind: "node-removed", TargetKind: store.TargetNode, TargetID: n.ID, Name: n.Name, ClusterID: n.ClusterID, ClusterName: clusterName(n.ClusterID),
				Detail: fmt.Sprintf("%s left %s", n.Name, clusterName(n.ClusterID)), Severity: store.SeverityWarning})
		}
	}
	nodeName := func(id string) string {
		if n, ok := cn[id]; ok {
			return n.Name
		}
		if n, ok := pn[id]; ok {
			return n.Name
		}
		return id
	}

	// ---- services ----
	ps, cs := map[string]model.Service{}, map[string]model.Service{}
	for _, s := range prev.Services {
		ps[s.ID] = s
	}
	for _, s := range cur.Services {
		cs[s.ID] = s
	}
	// What was removed in this comparison, by namespace/name/kind. Each key holds a list: two clusters that both lose their
	// default/api in the same interval lost two services, and each is one event (or one half of a move).
	gone := map[string][]model.Service{}
	for _, s := range prev.Services {
		if _, ok := cs[s.ID]; !ok && !skipCluster(s.ClusterID) {
			gone[svcKey(s)] = append(gone[svcKey(s)], s)
		}
	}
	for _, s := range cur.Services {
		if skipCluster(s.ClusterID) {
			continue
		}
		p, had := ps[s.ID]
		cname := clusterName(s.ClusterID)
		base := store.Event{TargetKind: store.TargetService, TargetID: s.ID, Name: s.Name, ClusterID: s.ClusterID, ClusterName: cname}
		if !had {
			k := svcKey(s)
			// The arrival is the other half of one removal from another cluster, which is then not reported as a removal.
			if i := slices.IndexFunc(gone[k], func(g model.Service) bool { return g.ClusterID != s.ClusterID }); i >= 0 {
				g := gone[k][i]
				gone[k] = slices.Delete(gone[k], i, i+1)
				e := base
				e.Kind, e.Severity = "service-migrated", store.SeverityNotice
				e.Detail = fmt.Sprintf("%s moved from %s to %s", s.Name, clusterName(g.ClusterID), cname)
				add(e)
				continue
			}
			// A service back in the cluster it recently left came back; it did not move, and that removal is no longer a move's first half.
			if i := slices.IndexFunc(d.recent[k], func(r removed) bool { return r.cluster == s.ClusterID }); i >= 0 {
				d.recent[k] = slices.Delete(d.recent[k], i, i+1)
			} else if i := slices.IndexFunc(d.recent[k], func(r removed) bool { return now.Sub(r.at) <= migrationWindow }); i >= 0 {
				r := d.recent[k][i]
				d.recent[k] = slices.Delete(d.recent[k], i, i+1)
				e := base
				e.Kind, e.Severity = "service-migrated", store.SeverityNotice
				e.Detail = fmt.Sprintf("%s moved from %s to %s", s.Name, r.name, cname)
				add(e)
				continue
			}
			e := base
			e.Kind, e.Severity = "service-added", store.SeverityNotice
			e.Detail = fmt.Sprintf("%s (%s) started in %s", s.Name, s.Kind, cname)
			add(e)
			continue
		}
		if p.Replicas != s.Replicas {
			e := base
			e.Kind = "service-scaled"
			e.Detail = fmt.Sprintf("%s: %d → %d replicas", s.Name, p.Replicas, s.Replicas)
			if s.Autoscaler != nil {
				e.Cause = fmt.Sprintf("autoscaler (%d–%d)", s.Autoscaler.Min, s.Autoscaler.Max)
			} else {
				e.Cause = "changed by a person or a pipeline (no autoscaler is attached)"
			}
			add(e)
		}
		if p.Image != s.Image || (p.ImageDigest != "" && s.ImageDigest != "" && p.ImageDigest != s.ImageDigest) {
			e := base
			e.Kind, e.Severity, e.Cause = "service-image", "notice", "rollout"
			if p.Image != s.Image {
				e.Detail = fmt.Sprintf("%s: %s → %s", s.Name, p.Image, s.Image)
			} else {
				e.Detail = fmt.Sprintf("%s: same image tag, new digest", s.Name)
			}
			add(e)
		}
		if p.Status != s.Status {
			sev := store.SeverityInfo
			if s.Status != "healthy" {
				sev = store.SeverityWarning
			}
			e := base
			e.Kind, e.Severity = "service-status", sev
			e.Detail = fmt.Sprintf("%s: %s → %s (%d/%d ready)", s.Name, p.Status, s.Status, s.ReadyReplicas, s.Replicas)
			add(e)
		}
		if s.Restarts-p.Restarts >= restartBurst {
			e := base
			e.Kind, e.Severity = "service-restarts", store.SeverityWarning
			e.Detail = fmt.Sprintf("%s restarted %d times", s.Name, s.Restarts-p.Restarts)
			add(e)
		}
		// Placement: the same service now runs on other nodes of the same cluster.
		if p.Replicas == s.Replicas && p.ClusterID == s.ClusterID {
			from, to := setDiff(p.NodeIDs, s.NodeIDs), setDiff(s.NodeIDs, p.NodeIDs)
			if len(from) > 0 && len(to) > 0 {
				e := base
				e.Kind = "service-rescheduled"
				e.Detail = fmt.Sprintf("%s moved from %s to %s", s.Name, names(from, nodeName), names(to, nodeName))
				for _, f := range from {
					if leftNodes[f] {
						e.Cause = fmt.Sprintf("node %s went away or became unhealthy", nodeName(f))
						e.Severity = store.SeverityNotice
						break
					}
				}
				if e.Cause == "" {
					e.Cause = "rescheduled by Kubernetes (a drain, an eviction or a manual move)"
				}
				add(e)
			}
		}
	}
	keys := make([]string, 0, len(gone))
	for k := range gone {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ss := gone[k]
		sort.Slice(ss, func(i, j int) bool { return ss[i].ClusterID < ss[j].ClusterID })
		for _, s := range ss {
			// A newer removal from the same cluster replaces an older one: it is the same service, gone again.
			d.recent[k] = slices.DeleteFunc(d.recent[k], func(r removed) bool { return r.cluster == s.ClusterID })
			d.recent[k] = append(d.recent[k], removed{cluster: s.ClusterID, name: clusterName(s.ClusterID), at: now})
			add(store.Event{Kind: "service-removed", TargetKind: store.TargetService, TargetID: s.ID, Name: s.Name, ClusterID: s.ClusterID, ClusterName: clusterName(s.ClusterID),
				Detail: fmt.Sprintf("%s stopped running in %s", s.Name, clusterName(s.ClusterID)), Severity: store.SeverityNotice})
		}
	}
	for k, rs := range d.recent { // forget old removals
		if rs = slices.DeleteFunc(rs, func(r removed) bool { return now.Sub(r.at) > migrationWindow }); len(rs) == 0 {
			delete(d.recent, k)
		} else {
			d.recent[k] = rs
		}
	}

	// ---- observed dependencies ----
	pd := map[string]model.Dependency{}
	for _, x := range prev.Dependencies {
		pd[x.ID] = x
	}
	extHost := map[string]string{}
	for _, e := range cur.ExternalEndpoints {
		extHost[e.ID] = e.Host
	}
	endName := func(id string, kind model.EndpointKind) string {
		if kind == "service" {
			if s, ok := cs[id]; ok {
				return s.Name
			}
			if s, ok := ps[id]; ok {
				return s.Name
			}
		}
		if h, ok := extHost[id]; ok {
			return h
		}
		return id
	}
	for _, x := range cur.Dependencies {
		if x.Noise != "" || !contains(x.Sources, "observed") {
			continue
		}
		p, had := pd[x.ID]
		clusterID := ""
		if s, ok := cs[x.From]; ok {
			clusterID = s.ClusterID
		}
		if !had {
			label := fmt.Sprintf("%s → %s (%s %d)", endName(x.From, x.FromKind), endName(x.To, x.ToKind), x.Protocol, x.Port)
			sev := store.SeverityInfo
			if x.CrossCluster {
				sev = store.SeverityNotice
			}
			add(store.Event{Kind: "dependency-seen", TargetKind: store.TargetDependency, TargetID: x.ID, Name: label, ClusterID: clusterID, ClusterName: clusterName(clusterID),
				Detail: label + " seen in traffic for the first time", Severity: sev})
		} else if !p.Stale && x.Stale {
			label := fmt.Sprintf("%s → %s (%s %d)", endName(x.From, x.FromKind), endName(x.To, x.ToKind), x.Protocol, x.Port)
			// Dated when its traffic was last seen, not when the quiet period that marks it was over: the change is when the
			// traffic stopped, and the detail says how much later it was noticed.
			e := store.Event{Kind: "dependency-quiet", TargetKind: store.TargetDependency, TargetID: x.ID, Name: label, ClusterID: clusterID, ClusterName: clusterName(clusterID),
				Detail: label + " has gone quiet"}
			if last, err := time.Parse(time.RFC3339, x.LastSeen); err == nil && last.Before(now) {
				e.At = last
				e.Detail += fmt.Sprintf(": last seen in traffic at %s, noticed at %s (%s later)", last.UTC().Format(time.TimeOnly+" UTC"),
					now.UTC().Format(time.TimeOnly+" UTC"), now.Sub(last).Round(time.Second))
			}
			add(e)
		} else if p.Stale && !x.Stale {
			label := fmt.Sprintf("%s → %s (%s %d)", endName(x.From, x.FromKind), endName(x.To, x.ToKind), x.Protocol, x.Port)
			add(store.Event{Kind: "dependency-seen", TargetKind: store.TargetDependency, TargetID: x.ID, Name: label, ClusterID: clusterID, ClusterName: clusterName(clusterID),
				Detail: label + " is back in traffic"})
		}
	}

	if len(evs) > maxEventsPerDiff {
		n := len(evs) - maxEventsPerDiff
		evs = evs[:maxEventsPerDiff]
		evs = append(evs, store.Event{At: now, Kind: "many-changes", TargetKind: store.TargetCluster, Detail: fmt.Sprintf("%d more changes in the same moment were not listed", n), Severity: store.SeverityNotice})
	}
	return evs
}

func contains[T ~string](l []T, s T) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func setDiff(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	var out []string
	for _, x := range a {
		if !in[x] {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

func names(ids []string, name func(string) string) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = name(id)
	}
	if len(out) > 3 {
		return strings.Join(out[:3], ", ") + fmt.Sprintf(" and %d more", len(out)-3)
	}
	return strings.Join(out, ", ")
}
