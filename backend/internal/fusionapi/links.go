package fusionapi

import (
	"context"
	"errors"
	"sync"
	"time"
)

// The latest figures of the cluster-link series (internal/link), read for the Sites screen. They are fixed queries, not the
// caller's PromQL, so the screen needs no more access than to see its own organisation's pairs.

// LinkReading is one number of one series: what cluster measured it towards which peer, and in which direction when the series
// has one ("forward" is from the cluster to the peer, "reverse" the other way). Reason is set only on the failure readings
// (LinkReadings.ProbeFailure and ConnectFailure), where it is the failure reason label, and Kind only on LinkReadings.KindUp.
type LinkReading struct {
	Cluster, Peer, Direction string
	Reason, Kind             string
	Value                    float64
}

// LinkReadings are the latest figures, by what they measure. Each list holds every series the store has; the caller keeps the
// ones it wants.
type LinkReadings struct {
	// Loss is the fraction of test packets lost in the latest one-way probe run, per direction.
	Loss []LinkReading
	// Jitter is the median delay variation of that run, in seconds, per direction.
	Jitter []LinkReading
	// RTT is the mean time to open a connection to the peer over the last minutes, in seconds.
	RTT []LinkReading
	// MTU is the path MTU the routers reported, in bytes.
	MTU []LinkReading
	// Throughput is the best TCP throughput of the latest tests (any stream count, unmarked packets), in bits per second, per
	// direction.
	Throughput []LinkReading
	// ThroughputBest is the best TCP throughput any test reached in the last linkBestWindow (any stream count, unmarked packets),
	// per direction: one run can come out low, so this is the figure for the link's capacity. ThroughputFloor is 1 where the
	// latest tests of a direction all came up to their rate cap, so what the link carries is at least the figure. PortSpeed is the
	// speed in bits per second of the interface the tests leave through, per pair (absent where it reports none).
	ThroughputBest, ThroughputFloor, PortSpeed []LinkReading
	// Probed is when a probe run last finished (unix seconds), per direction; Tested when a throughput test last did.
	Probed, Tested []LinkReading
	// Up is 1 where the latest probe run of a direction completed and 0 where it failed; a direction that was never tried has no
	// reading. Loss and Jitter hold only the directions that are up, so a direction that broke does not keep its last good run.
	Up []LinkReading
	// ProbeFailure is, per direction that failed lately, the reason that failed most often and how often (Value) in the last
	// linkFailureWindow. ConnectFailure is the same for the connect timing of a peer (no direction).
	ProbeFailure, ConnectFailure []LinkReading
	// TestsSkipped and TestsFailed are, per pair, the reason a throughput test was held back (link_busy, budget, server_busy) or failed
	// most often in the last linkTestsWindow, and how often (Value): what the pair's tests have been doing when no result comes.
	TestsSkipped, TestsFailed []LinkReading
	// KindUp is, per kind of address of the peer (Kind: mesh, private or public), 1 where a connection to one of that kind opened
	// in the latest rounds of the connect timing and 0 where every one that was tried stayed silent.
	KindUp []LinkReading
}

// NeedLinks says whether the Scope may read the link figures at all. They are metrics, so a token without that signal may not.
// They are also measured between clusters and belong to no namespace, and a Scope that limits namespaces sees no telemetry that
// carries none (as for every other metric read), so it may not read them either, rather than be told that there are none.
func (s Scope) NeedLinks() error {
	if err := s.needSignal(SignalMetrics); err != nil {
		return err
	}
	if s.AppLimited {
		return denied("link figures are measured between clusters and belong to no service, so a token limited to ikhnos applications cannot read them")
	}
	if len(s.Namespaces) > 0 {
		return denied("link figures are measured between clusters and belong to no namespace, so a token limited to namespaces cannot read them; use a token that limits clusters (or nothing) instead")
	}
	return nil
}

// LinkPairVisible is whether the Scope may see the link between two clusters: only when it may see both of them, since the
// figures are as much about one as about the other.
func (s Scope) LinkPairVisible(a, b string) bool { return s.ClusterVisible(a) && s.ClusterVisible(b) }

// How far back each figure is looked for. The probe runs every minute or so; the route trace every ten minutes; throughput
// tests as rarely as once in a week.
const (
	linkProbeLookback = "10m"
	linkMTULookback   = "1h"
	linkTestLookback  = "8d"
	linkBestWindow    = "7d"
	linkRTTWindow     = "5m"
	// A probe that last finished a day ago is still told apart from one that never did.
	linkProbedLookback = "1d"
	// How far back the failure reasons are counted: many runs, so the commonest reason is the current one.
	linkFailureWindow = "15m"
	// How far back the kinds of address that answered are looked for: a round is every few seconds, so a reading older than this
	// is of a prober that has gone.
	linkKindLookback = "2m"
	// How far back the throughput tests that were held back or failed are counted: they run once in hours, so a shorter window would
	// see nothing between two tests.
	linkTestsWindow = "6h"
)

// LinkReadings asks the metrics store for the latest link figures of every cluster that reports them. Only a Scope that may
// run PromQL is allowed (see RawMetricQuery).
func (c *Client) LinkReadings(ctx context.Context, s Scope) (LinkReadings, error) {
	var out LinkReadings
	type job struct {
		query string
		into  *[]LinkReading
	}
	// The series of one pair can exist twice for a while (a rolled pod's last samples beside its successor's), and the order of
	// a store's answer is not defined, so every query aggregates by the labels the caller reads: the worse loss and the smaller
	// MTU win, which is what the dashboard shows too.
	up := `(ikhnos_link_probe_up == 1)`
	jobs := []job{
		{`max by (cluster, peer, direction) (last_over_time(ikhnos_link_probe_loss_ratio[` + linkProbeLookback + `]) and on (cluster, peer, direction) ` + up + `)`, &out.Loss},
		{`max by (cluster, peer, direction) (last_over_time(ikhnos_link_probe_delay_variation_seconds{stat="median"}[` + linkProbeLookback + `]) and on (cluster, peer, direction) ` + up + `)`, &out.Jitter},
		{`sum by (cluster, peer) (rate(ikhnos_link_tcp_connect_seconds_sum[` + linkRTTWindow + `])) / sum by (cluster, peer) (rate(ikhnos_link_tcp_connect_seconds_count[` + linkRTTWindow + `]))`, &out.RTT},
		{`min by (cluster, peer) (last_over_time(ikhnos_link_path_mtu_bytes[` + linkMTULookback + `]))`, &out.MTU},
		{`max by (cluster, peer, direction) (last_over_time(ikhnos_link_throughput_bits_per_second{protocol="tcp",dscp="0"}[` + linkTestLookback + `]))`, &out.Throughput},
		{`max by (cluster, peer, direction) (max_over_time(ikhnos_link_throughput_bits_per_second{protocol="tcp",dscp="0"}[` + linkBestWindow + `]))`, &out.ThroughputBest},
		{`min by (cluster, peer, direction) (last_over_time(ikhnos_link_throughput_bounded{protocol="tcp",dscp="0"}[` + linkTestLookback + `]))`, &out.ThroughputFloor},
		{`max by (cluster, peer) (last_over_time(ikhnos_link_throughput_port_bits_per_second[` + linkTestLookback + `]))`, &out.PortSpeed},
		{`max by (cluster, peer, direction) (last_over_time(ikhnos_link_probe_last_success_timestamp_seconds[` + linkProbedLookback + `]))`, &out.Probed},
		{`max by (cluster, peer) (last_over_time(ikhnos_link_throughput_last_success_timestamp_seconds[` + linkTestLookback + `]))`, &out.Tested},
		{`max by (cluster, peer, direction) (ikhnos_link_probe_up)`, &out.Up},
		{`topk by (cluster, peer, direction) (1, sum by (cluster, peer, direction, reason) (increase(ikhnos_link_probe_failures_total[` + linkFailureWindow + `])) > 0)`, &out.ProbeFailure},
		{`topk by (cluster, peer) (1, sum by (cluster, peer, reason) (increase(ikhnos_link_tcp_connect_failures_total[` + linkFailureWindow + `])) > 0)`, &out.ConnectFailure},
		{`topk by (cluster, peer) (1, sum by (cluster, peer, reason) (increase(ikhnos_link_throughput_tests_skipped_total[` + linkTestsWindow + `])) > 0)`, &out.TestsSkipped},
		{`topk by (cluster, peer) (1, sum by (cluster, peer, reason) (increase(ikhnos_link_throughput_test_failures_total[` + linkTestsWindow + `])) > 0)`, &out.TestsFailed},
		{`min by (cluster, peer, kind) (last_over_time(ikhnos_link_tcp_connect_kind_up[` + linkKindLookback + `]))`, &out.KindUp},
	}
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = c.linkQuery(ctx, s, j.query, j.into)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return LinkReadings{}, err
		}
	}
	return out, nil
}

func (c *Client) linkQuery(ctx context.Context, s Scope, q string, into *[]LinkReading) error {
	// A rate of a series with no new samples is NaN, which promVector leaves out; a series that holds nothing is not a reading.
	samples, err := c.promVector(ctx, s, q)
	if err != nil {
		return err
	}
	for _, r := range samples {
		if r.Metric["cluster"] == "" || r.Metric["peer"] == "" {
			continue
		}
		*into = append(*into, LinkReading{Cluster: r.Metric["cluster"], Peer: r.Metric["peer"], Direction: r.Metric["direction"], Reason: r.Metric["reason"], Kind: r.Metric["kind"], Value: r.Value})
	}
	return nil
}

// LinkStates are what the server's link events watch (server: fusion_linkevents.go), as of now: each direction's probe state,
// read with measureLookback so that a probe that stopped reporting has none rather than its last; the commonest reason the
// probe of a direction failed in the last 5 minutes; and each pair's bytes per second over the last 10 minutes, either way,
// as the agents' flow meters of both its clusters saw them (none where no meter counts bytes for the pair).
//
// Receiving says whether the store has received anything lately (some cluster's newest sample, from the chart's record of
// them, is under 3 minutes old): when nothing arrives at all (the store restarted, the central gateway is down), a reading
// with no link in it says nothing about the links, and the watch does not take it as every probe gone silent.
type LinkStates struct {
	Up, Failure, Traffic []LinkReading
	Receiving            bool
}

// LinkStates reads them, for every pair the store has, at now.
func (c *Client) LinkStates(ctx context.Context, now time.Time) (LinkStates, error) {
	var out LinkStates
	jobs := []struct {
		query string
		into  *[]LinkReading
	}{
		{`max by (cluster, peer, direction) (ikhnos_link_probe_up)`, &out.Up},
		{`topk by (cluster, peer, direction) (1, sum by (cluster, peer, direction, reason) (increase(ikhnos_link_probe_failures_total[5m])) > 0)`, &out.Failure},
		{`sum by (cluster, peer) (rate({__name__=~"ikhnos_link_(sent|received)_bytes_total"}[10m]))`, &out.Traffic},
	}
	at := TimeRange{From: now, To: now}
	errs := make([]error, len(jobs)+1)
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			series, _, err := c.promRangeLookback(ctx, AllSignals(), j.query, at, time.Minute, 100000, measureLookback)
			errs[i] = err
			for _, s := range series {
				if s.Labels["cluster"] == "" || s.Labels["peer"] == "" || len(s.Points) == 0 {
					continue
				}
				*j.into = append(*j.into, LinkReading{Cluster: s.Labels["cluster"], Peer: s.Labels["peer"], Direction: s.Labels["direction"], Reason: s.Labels["reason"],
					Value: s.Points[len(s.Points)-1][1]})
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		newest, _, err := c.promRangeLookback(ctx, AllSignals(), `max(ikhnos:cluster_last_sample:max)`, at, time.Minute, 1, measureLookback)
		errs[len(jobs)] = err
		for _, s := range newest {
			if len(s.Points) > 0 && s.Points[len(s.Points)-1][1] > float64(now.Add(-silentAfter).Unix()) {
				out.Receiving = true
			}
		}
	}()
	wg.Wait()
	return out, errors.Join(errs...)
}
