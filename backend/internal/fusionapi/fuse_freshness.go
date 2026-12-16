package fusionapi

// What the figures say when what they describe stops: FUSION's series arrive over OTLP, which marks none as stale when its
// sender stops, so without care a silent pod, node, cluster or link would go on showing its last value. The figures are read
// with a short lookback (measureLookback), a series that stops before the end of the window says when (endedAt), a cluster
// that stopped sending is named (measures.silent), and a link whose figures contradict the trace's own calls is flagged.

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// measureLookback is how long after its last sample a series still gives a value to the figures: the agents send every 30
// seconds by default (resource usage, the cluster's object states, the link meter's scrape; a link probe's state is sent at
// every scrape whatever its own interval), so this covers two missed sends. A source set to send less often than this shows
// as gaps. Prometheus' own is 5 minutes, which with OTLP's lack of staleness would stretch a silent series' last value over
// the next 5 minutes. (A range function such as rate() has its own window, the figures' rateWindow.)
const measureLookback = 90 * time.Second

// silentAfter is how far before the end of the window a cluster's newest sample may be before it counts as silent: the
// newest-sample record is evaluated every minute over samples sent every 30 seconds.
const silentAfter = 3 * time.Minute

// endedEarly marks a series that stops before the last step of the window, with the time of its last point.
func (ms *MeasureSeries) endedEarly(w TimeRange, step time.Duration) {
	if len(ms.Points) == 0 || step <= 0 {
		return
	}
	from := float64(w.From.UnixNano()) / 1e9
	lastStep := from + math.Floor((float64(w.To.UnixNano())/1e9-from)/step.Seconds())*step.Seconds()
	if last := ms.Points[len(ms.Points)-1][0]; last < lastStep-step.Seconds()/2 {
		ms.EndedAt = &last
	}
}

// traceClusters are the clusters of the trace's looked-up resources the Scope may see, sorted.
func traceClusters(s Scope, looked []*Resource) []string {
	var out []string
	for _, r := range looked {
		if r.Cluster != "" && s.ClusterVisible(r.Cluster) && !slices.Contains(out, r.Cluster) {
			out = append(out, r.Cluster)
		}
	}
	slices.Sort(out)
	return out
}

// silentClusters are the clusters that sent no metrics at the end of the window, from FUSION's record of each cluster's newest
// sample (ikhnos:cluster_last_sample:max, a recording rule of the chart's Prometheus). When the record has nothing for any of
// them (a Prometheus without the rule), nothing can be said and none is named.
func (r *fuseRun) silentClusters(clusters []string) []SilentCluster {
	release, err := acquire(r.ctx, r.sem)
	if err != nil {
		return nil
	}
	defer release()
	expr := `max by (ikhnos_cluster_id) (last_over_time(ikhnos:cluster_last_sample:max{ikhnos_cluster_id` + matchAny(clusters) + `}[1d]))`
	// At the window's end, or now when that is still to come.
	at := r.c.readEnd(r.window)
	end := TimeRange{From: at, To: at}
	series, _, err := r.c.promRange(r.ctx, r.s, expr, end, time.Minute, len(clusters)+1)
	if err != nil {
		r.note("measures: whether the trace's clusters were still sending at the end of the window could not be read: %v", err)
		return nil
	}
	if len(series) == 0 {
		return nil
	}
	last := map[string]float64{}
	for _, m := range series {
		if len(m.Points) > 0 {
			last[m.Labels[lblCluster]] = m.Points[len(m.Points)-1][1]
		}
	}
	var out []SilentCluster
	for _, c := range clusters {
		ts, ok := last[c]
		if !ok {
			out = append(out, SilentCluster{Cluster: c})
			continue
		}
		if last := time.Unix(int64(ts), 0); last.Before(at.Add(-silentAfter)) {
			out = append(out, SilentCluster{Cluster: c, LastData: &last})
		}
	}
	return out
}

// linksUnseen says, as a clause to add to the skip reason ("; ..."), why some of the trace's calls could not tell which link
// they crossed: a call between two of the trace's resources of which one carries a cluster id and the other none (when
// neither does, nothing says the call left its cluster), and an unanswered call whose callee could not be named
// (fuse_inferred.go). "" when there are none.
func linksUnseen(tr *Trace, looked []*Resource) string {
	in := map[string]*Resource{}
	for _, r := range looked {
		in[r.Key] = r
	}
	spans := map[string]*Span{}
	for _, sp := range tr.Spans {
		spans[sp.SpanID] = sp
	}
	noCluster := 0
	for _, sp := range tr.Spans {
		parent := spans[sp.ParentSpanID]
		if parent == nil || in[sp.Resource] == nil || in[parent.Resource] == nil || sp.Resource == parent.Resource {
			continue
		}
		if (in[sp.Resource].Cluster == "") != (in[parent.Resource].Cluster == "") {
			noCluster++
		}
	}
	unnamed := 0
	for _, sp := range unansweredCalls(tr) {
		if len(sp.Callees) == 0 {
			unnamed++
		}
	}
	var why []string
	if noCluster > 0 {
		why = append(why, fmt.Sprintf("%d %s between two of its services where a side carries no cluster id", noCluster, plural(noCluster, "call", "calls")))
	}
	if unnamed > 0 {
		why = append(why, fmt.Sprintf("%d unanswered %s whose callee could not be named, so whether %s crossed clusters is unknown", unnamed, plural(unnamed, "call", "calls"), plural(unnamed, "it", "they")))
	}
	if len(why) == 0 {
		return ""
	}
	return "; " + strings.Join(why, ", and ")
}

// linkDisagreements are warnings for the links whose figures contradict the trace: calls of the trace crossed the link, but
// the agents' traffic figures for it are all zero over the window (no byte either way, and no new connection). One of them is
// wrong or stale: the traffic figures stopped, or the calls went another way than the one measured. It needs the bytes: a
// collector that counts connections only (conntrack without accounting) sees no new connection while long-lived ones carry
// the calls, which is no contradiction. A link with no traffic figures at all is not flagged (measures.missing says so).
func linkDisagreements(links []LinkMeasures) []string {
	var out []string
	for _, l := range links {
		if l.Calls == 0 {
			continue
		}
		seen, moved := false, false
		for _, m := range l.Measures {
			if m.ID != "link.connections" && m.ID != "link.sent" && m.ID != "link.received" {
				continue
			}
			for _, s := range m.Series {
				for _, p := range s.Points {
					seen = seen || m.ID != "link.connections"
					moved = moved || p[1] > 0
				}
			}
		}
		if seen && !moved {
			up := ""
			for _, m := range l.Measures {
				if m.ID == "link.probe_up" {
					for _, s := range m.Series {
						if s.Max != nil && *s.Max == 1 {
							up = ", while its probe completed"
						}
					}
				}
			}
			out = append(out, fmt.Sprintf("measures links %s↔%s: %d of the trace's calls crossed it, but the agents saw no connection and no byte on it over the window%s: "+
				"the traffic figures are stale, or the calls went another way than the one measured", l.A, l.B, l.Calls, up))
		}
	}
	return out
}

// plural is one or many, by n.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
