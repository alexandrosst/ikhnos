package fusionapi

// What is done to a fused read once everything is read: each resource's series cut to each span's own time, from one point
// budget, and the options that only narrow the answer applied.

import (
	"fmt"
	"strings"
	"time"
)

// windowAround is the trace's time widened by pad either side: at least a second long, and at most max (its newest part, with
// cut set).
func windowAround(tr *Trace, pad, max time.Duration) (w TimeRange, cut bool) {
	w = TimeRange{From: tr.Start.Add(-pad), To: tr.End.Add(pad)}
	if !w.From.Before(w.To) {
		w.To = w.From.Add(time.Second)
	}
	if w.To.Sub(w.From) > max {
		return w.newest(max), true
	}
	return w, false
}

// shape applies the options that only narrow the answer: the span filter and the attributes and events left out.
func shape(f *Fused, opts FuseOptions) {
	if opts.Spans.active() {
		kept := f.Spans[:0:0]
		for _, sp := range f.Spans {
			if opts.Spans.keeps(sp) {
				kept = append(kept, sp)
				continue
			}
			f.SpansOmitted++
			f.Logs.OnFilteredSpans += len(sp.Logs)
		}
		f.Spans = kept
	}
	for _, sp := range f.Spans {
		if opts.OmitAttributes {
			sp.Attributes = nil
		}
		if opts.OmitEvents {
			sp.Events = nil
		}
		if opts.Compact {
			// The span's resource says these once for all its spans; a trace of thousands of spans would repeat them in each.
			sp.Service, sp.Namespace, sp.Pod, sp.Node, sp.Cluster = "", "", "", "", ""
		}
	}
	if opts.OmitAttributes {
		for _, r := range f.Resources {
			r.Attributes = nil
		}
	}
}

// cutSeries is the part of a series inside [from, to] (unix seconds), summarised; ok is false when no point falls inside.
func cutSeries(m MetricSeries, from, to float64) (out MetricSeries, ok bool) {
	var in []Point
	for _, p := range m.Points {
		if p[0] >= from && p[0] <= to {
			in = append(in, p)
		}
	}
	if len(in) == 0 {
		return MetricSeries{}, false
	}
	out = MetricSeries{Name: m.Name, Category: m.Category, Kind: m.Kind, Unit: m.Unit, Labels: m.Labels, Points: in}
	out.summarise()
	return out, true
}

// spanCuts says what attachToSpans cuts to the spans: the metrics, the caller's per-resource queries, and the margin either side
// of a span's own time that each is cut with.
type spanCuts struct {
	metrics, queries       bool
	metricsPad, queriesPad time.Duration
}

// attachToSpans gives each span the part of its resource's series that falls inside the span's own time widened by a margin
// either side: the metrics and the caller's per-resource queries (cuts). It reads nothing more from the stores - the resource's
// series, already read over the whole trace, are cut - and only the spans the span filter keeps are given any, so the points
// are not spent on spans the answer then leaves out. A resource whose read failed has nothing to cut; the others still are.
//
// All the spans of one read share maxSpanPoints, metrics and queries alike, in start order. The first span whose series would
// take more than is left gets none, and nor does any span after it: a series without its points would still be repeated on
// every one of thousands of spans, and the answer would grow with the trace however small the budget. omitted counts the spans
// that would have had series and were given none; their resources still carry the series whole.
// cutSignature tells two spans' cuts of the same resource's series apart: the same series, from the same first point to the
// same last, are the same points.
func cutSignature(ms []MetricSeries) string {
	var b strings.Builder
	for _, m := range ms {
		first, last := m.Points[0][0], m.Points[len(m.Points)-1][0]
		fmt.Fprintf(&b, "%s{%s}%v-%v;", m.Name, labelKey(m.Labels), first, last)
	}
	return b.String()
}

func metricPoints(ms []MetricSeries) int {
	n := 0
	for _, m := range ms {
		n += len(m.Points)
	}
	return n
}

func attachToSpans(f *Fused, opts FuseOptions, cuts spanCuts) (omitted int) {
	byKey := make(map[string]*Resource, len(f.Resources))
	for _, r := range f.Resources {
		byKey[r.Key] = r
	}
	left, spent := maxSpanPoints, false
	// The cut a resource's previous span got, and that span: the spans of a request a few seconds long all fall between the
	// same samples, and each would carry the same points again (most of a short trace's answer). A span whose cut is its
	// previous span's says so (metricsAsSpan) instead.
	lastCut, lastSpan := map[string]string{}, map[string]string{}
	for _, sp := range f.Spans {
		r := byKey[sp.Resource]
		if r == nil || (opts.Spans.active() && !opts.Spans.keeps(sp)) {
			continue
		}
		if sp.Start.IsZero() {
			// A span that does not say when it started has no time of its own to cut its resource's series to: from the year 1
			// it would be all of them, and the window, taken in unix nanoseconds, would not even fit.
			continue
		}
		window := func(pad time.Duration) (float64, float64) {
			return float64(sp.Start.Add(-pad).UnixNano()) / 1e9, float64(sp.End.Add(pad).UnixNano()) / 1e9
		}
		var metrics []MetricSeries
		var queries []QueryResult
		points := 0
		if cuts.metrics {
			from, to := window(cuts.metricsPad)
			for _, m := range r.Metrics {
				if cut, ok := cutSeries(m, from, to); ok {
					metrics, points = append(metrics, cut), points+len(cut.Points)
				}
			}
		}
		if cuts.queries {
			from, to := window(cuts.queriesPad)
			for _, qr := range r.Queries {
				out := QueryResult{Name: qr.Name, Error: qr.Error, Series: []MetricSeries{}}
				for _, m := range qr.Series {
					if cut, ok := cutSeries(m, from, to); ok {
						out.Series, points = append(out.Series, cut), points+len(cut.Points)
					}
				}
				if len(out.Series) > 0 || out.Error != "" {
					queries = append(queries, out)
				}
			}
		}
		if points == 0 && len(queries) == 0 {
			continue
		}
		if len(metrics) > 0 {
			sig := cutSignature(metrics)
			if lastCut[r.Key] == sig {
				sp.MetricsAsSpan = lastSpan[r.Key]
				points -= metricPoints(metrics)
				metrics = nil
				if points == 0 && len(queries) == 0 {
					continue
				}
			} else {
				lastCut[r.Key], lastSpan[r.Key] = sig, sp.SpanID
			}
		}
		if spent || points > left {
			spent = true
			if points > 0 {
				omitted++
			}
			continue
		}
		left -= points
		sp.Metrics, sp.Queries = append(sp.Metrics, metrics...), append(sp.Queries, queries...)
	}
	return omitted
}
