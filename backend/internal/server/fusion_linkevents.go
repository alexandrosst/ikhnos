package server

// Link events: when the one-way probe between two clusters goes down or comes back, stops reporting, or the traffic between
// them goes quiet or comes back, the server records it as a change of each of the two clusters, like the change of a
// dependency that went quiet. So a link that fails is visible in the timeline, and in a fused trace's changes, even when no
// trace crosses it any more: the fused trace's link figures exist only for links its calls crossed.
//
// It is read from FUSION's Prometheus (fusionapi.LinkStates) every linkEventsEvery, while FUSION is running. What it last saw
// is kept in memory: the first reading after the server starts, or after FUSION comes back, is a baseline and records
// nothing, so a restart never reads as every link changing at once.

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"ikhnos/internal/fusionapi"
	"ikhnos/internal/store"
)

// linkEventsEvery is how often the link states are read. A probe runs about once a minute per direction.
const linkEventsEvery = time.Minute

// The readings a change must hold for before it is recorded: one failed run is not a link down (the next often completes),
// a probe that skips a report has not stopped, and traffic that pauses between two requests has not gone quiet (the
// traffic reading is already a 10-minute rate).
const (
	linkDownAfter       = 2
	linkUnmeasuredAfter = 3
	linkQuietAfter      = 2
)

// trafficRateWindow is the window of the rate the traffic reading is (fusionapi.LinkStates).
const trafficRateWindow = 10 * time.Minute

// The kinds of link event.
const (
	evLinkDown       = "link-down"
	evLinkUp         = "link-up"
	evLinkUnmeasured = "link-unmeasured"
	evLinkQuiet      = "link-quiet"
	evLinkTraffic    = "link-traffic"
)

// linkPair is what the watch knows of one pair of clusters (A before B): its state, and how many readings in a row have said
// otherwise.
type linkPair struct {
	a, b string
	// probe is "up", "down" or "unmeasured" ("" before the probe ever reported); downFor and goneFor count the readings in a
	// row with a direction down, and with no direction reporting.
	probe            string
	downFor, goneFor int
	// traffic is "busy", "quiet" or "idle" (none since the watch began; "" before the pair's bytes were ever read); quietFor
	// counts the readings in a row with none.
	traffic  string
	quietFor int
	// downSince, goneSince and quietSince are the readings that began each streak: an event that waits for its streak is
	// dated when its condition began, not when the streak was long enough to record it.
	downSince, goneSince, quietSince time.Time
}

// linkWatch is the server's memory of the pairs between readings.
type linkWatch struct {
	primed bool
	pairs  map[string]*linkPair
}

func pairKey(x, y string) (a, b string) {
	if y < x {
		return y, x
	}
	return x, y
}

// step takes a reading and returns the events it makes: for each pair whose state changed, the event once for each of its two
// clusters, as a change of that cluster whose target is the other (so a timeline or a fused trace of either cluster has it,
// and a reader limited to one cluster does not see a change that names one it may not see). The two share the time, kind and
// name. names gives a cluster's name for the event's words (its id when it has none).
func (w *linkWatch) step(st fusionapi.LinkStates, now time.Time, names map[string]string) []store.Event {
	if w.pairs == nil {
		w.pairs = map[string]*linkPair{}
	}
	name := func(id string) string {
		if n := names[id]; n != "" {
			return n
		}
		return id
	}
	type dir struct {
		from, to string
		up       float64
		reason   string
	}
	dirs := map[string][]dir{} // by pair key
	reason := map[string]string{}
	for _, r := range st.Failure {
		reason[r.Cluster+"\x00"+r.Peer+"\x00"+r.Direction] = r.Reason
	}
	for _, r := range st.Up {
		from, to := r.Cluster, r.Peer
		if r.Direction == "reverse" {
			from, to = r.Peer, r.Cluster
		}
		a, b := pairKey(r.Cluster, r.Peer)
		dirs[a+"\x00"+b] = append(dirs[a+"\x00"+b], dir{from: from, to: to, up: r.Value, reason: reason[r.Cluster+"\x00"+r.Peer+"\x00"+r.Direction]})
	}
	bytes := map[string]float64{}
	for _, r := range st.Traffic {
		a, b := pairKey(r.Cluster, r.Peer)
		bytes[a+"\x00"+b] += r.Value
	}
	for k := range dirs {
		if w.pairs[k] == nil {
			a, b, _ := strings.Cut(k, "\x00")
			w.pairs[k] = &linkPair{a: a, b: b}
		}
	}
	for k := range bytes {
		if w.pairs[k] == nil {
			a, b, _ := strings.Cut(k, "\x00")
			w.pairs[k] = &linkPair{a: a, b: b}
		}
	}
	keys := make([]string, 0, len(w.pairs))
	for k := range w.pairs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var out []store.Event
	// ev records an event that began at began (now for one recorded at the first reading that shows it); one recorded later
	// says when, so that a reader knows how long the detection lagged.
	ev := func(p *linkPair, kind, detail string, sev store.EventSeverity, began time.Time) {
		if began.IsZero() || began.After(now) {
			began = now
		}
		if lag := now.Sub(began); lag >= time.Second {
			detail += fmt.Sprintf(". Recorded at %s, %s after it began: the readings must hold before it is called", now.UTC().Format(time.TimeOnly+" UTC"), lag.Round(time.Second))
		}
		for _, c := range [][2]string{{p.a, p.b}, {p.b, p.a}} {
			out = append(out, store.Event{At: began, Kind: kind, TargetKind: store.TargetCluster, TargetID: c[1], Name: name(p.a) + " ↔ " + name(p.b),
				ClusterID: c[0], ClusterName: names[c[0]], Detail: detail, Severity: sev})
		}
	}
	primed := w.primed
	for _, k := range keys {
		p := w.pairs[k]
		ds := dirs[k]
		// The probe: down when a direction has failed for linkDownAfter readings in a row, up when every direction that
		// reports completed, unmeasured when none has reported for linkUnmeasuredAfter.
		var down []string
		for _, d := range ds {
			if d.up == 0 {
				s := name(d.from) + " → " + name(d.to)
				if d.reason != "" {
					s += " (" + d.reason + ")"
				}
				down = append(down, s)
			}
		}
		slices.Sort(down)
		switch {
		case len(ds) == 0:
			p.downFor = 0
			if p.probe != "" && p.probe != "unmeasured" {
				if p.goneFor == 0 {
					p.goneSince = now
				}
				if p.goneFor++; p.goneFor >= linkUnmeasuredAfter {
					if primed {
						ev(p, evLinkUnmeasured, fmt.Sprintf("the one-way probe between %s and %s stopped reporting: the cluster that runs it stopped sending, or the pair's probe was turned off. Whether the link works is not known from then on",
							name(p.a), name(p.b)), store.SeverityNotice, p.goneSince)
					}
					p.probe, p.goneFor = "unmeasured", 0
				}
			}
		case len(down) > 0:
			p.goneFor = 0
			if p.probe != "down" {
				if p.downFor == 0 {
					p.downSince = now
				}
				if p.downFor++; p.downFor >= linkDownAfter || p.probe == "" {
					if primed && p.probe != "" {
						ev(p, evLinkDown, fmt.Sprintf("the one-way probe between %s and %s fails: %s", name(p.a), name(p.b), strings.Join(down, ", ")), store.SeverityWarning, p.downSince)
					}
					p.probe, p.downFor = "down", 0
				}
			}
		default:
			p.goneFor, p.downFor = 0, 0
			if p.probe != "up" {
				if primed && p.probe != "" {
					was := "failed"
					if p.probe == "unmeasured" {
						was = "stopped reporting"
					}
					ev(p, evLinkUp, fmt.Sprintf("the one-way probe between %s and %s completes again, in every direction it measures (it had %s)", name(p.a), name(p.b), was), store.SeverityInfo, now)
				}
				p.probe = "up"
			}
		}
		// The traffic: quiet when the pair's bytes read zero for linkQuietAfter readings in a row after it carried some; busy
		// at the first reading with bytes ("idle" is a pair that carried none since the watch began). A pair with no byte
		// reading (no meter counts them for it) says nothing.
		v, read := bytes[k]
		switch {
		case !read:
			p.quietFor = 0
		case v > 0:
			p.quietFor = 0
			if primed && (p.traffic == "quiet" || p.traffic == "idle") {
				again := " again"
				if p.traffic == "idle" {
					again = ""
				}
				ev(p, evLinkTraffic, fmt.Sprintf("traffic between %s and %s is seen%s", name(p.a), name(p.b), again), store.SeverityInfo, now)
			}
			p.traffic = "busy"
		case p.traffic == "busy":
			if p.quietFor == 0 {
				// The reading is a rate over the last trafficRateWindow: the first that reads none means the traffic
				// stopped that long before it (and, the reading before having seen some, not much earlier).
				p.quietSince = now.Add(-trafficRateWindow)
			}
			if p.quietFor++; p.quietFor >= linkQuietAfter {
				if primed {
					ev(p, evLinkQuiet, fmt.Sprintf("no traffic between %s and %s since about %s, as their agents' flow meters see it", name(p.a), name(p.b),
						p.quietSince.UTC().Format(time.TimeOnly+" UTC")), store.SeverityNotice, p.quietSince)
				}
				p.traffic, p.quietFor = "quiet", 0
			}
		case p.traffic == "":
			p.traffic = "idle"
		}
	}
	w.primed = true
	return out
}

// LinkEvents reads the link states once and records the changes since the last reading in FUSION's organisation. It records
// nothing, and forgets what it knew, while FUSION is not running: what changed meanwhile is not known.
func (a *Admin) LinkEvents(ctx context.Context, w *linkWatch, now time.Time) (int, error) {
	if a == nil || a.Fusion == nil || a.Fusion.Kube == nil {
		return 0, nil
	}
	if st := a.Fusion.TokenStatus(ctx); st.State != "running" {
		*w = linkWatch{}
		return 0, nil
	}
	ex := a.fusionExtras()
	if ex == nil {
		return 0, nil
	}
	fe, ok := ex.(fusionExtras)
	if !ok {
		return 0, nil
	}
	t, err := fe.tenant(ctx)
	if err != nil {
		return 0, err
	}
	st, err := a.Fusion.DataClient().LinkStates(ctx, now)
	if err != nil {
		return 0, err
	}
	if !st.Receiving {
		return 0, nil // (nothing arrives at all: the reading says nothing about the links)
	}
	names := map[string]string{}
	if cn, ok := ex.(clusterNamer); ok {
		if list, err := cn.ClusterNames(ctx); err == nil {
			for _, c := range list {
				names[c.ID] = c.Name
			}
		}
	}
	evs := w.step(st, now, names)
	if len(evs) == 0 {
		return 0, nil
	}
	return len(evs), t.C.Store.AddEvents(ctx, t.C.OrgID, evs)
}

// RunLinkEvents keeps watching the links until ctx ends. A failure is logged when it starts and when it ends.
func (a *Admin) RunLinkEvents(ctx context.Context, log *slog.Logger) {
	var w linkWatch
	failing := false
	for wait := 30 * time.Second; ; wait = linkEventsEvery {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, err := a.LinkEvents(c, &w, time.Now())
		cancel()
		switch {
		case err != nil && !failing:
			failing = true
			log.Warn("could not read the cluster links' states from FUSION; link events are not recorded until it can", "err", err)
		case err == nil && failing:
			failing = false
			log.Info("the cluster links' states are read from FUSION again")
		}
	}
}
