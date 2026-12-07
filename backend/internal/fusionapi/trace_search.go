package fusionapi

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"time"
)

// TraceSummary is one hit of a trace search.
type TraceSummary struct {
	TraceID string `json:"traceId"`
	// RootService and RootName are the service and the name of the trace's root span, absent when that span is not known (yet).
	RootService string    `json:"rootService,omitempty"`
	RootName    string    `json:"rootName,omitempty"`
	Start       time.Time `json:"start"`
	DurationMs  float64   `json:"durationMs"`
	// Services are the services of the spans that matched the search; MatchedSpans how many matched.
	Services     []string `json:"services,omitempty"`
	MatchedSpans int      `json:"matchedSpans"`
}

type tempoSearch struct {
	Traces []tempoHit `json:"traces"`
}

// tempoNoRoot is what Tempo puts in place of the root's service while the trace's root span is not among what it has read (in a block
// still being written, or not sent yet). It is not a service: the answer leaves the root out, which is how it says "not known".
const tempoNoRoot = "<root span not yet received>"

type tempoHit struct {
	TraceID    string         `json:"traceID"`
	RootSvc    string         `json:"rootServiceName"`
	RootName   string         `json:"rootTraceName"`
	Start      json.Number    `json:"startTimeUnixNano"`
	DurationMs float64        `json:"durationMs"`
	SpanSet    *tempoSpanSet  `json:"spanSet"`
	SpanSets   []tempoSpanSet `json:"spanSets"`
}

// sets are the hit's span sets. spanSet is the older form of spanSets, which Tempo still fills with a copy of the first
// set: it is read only when there are no sets, or every span it matched would count twice.
func (h tempoHit) sets() []tempoSpanSet {
	if len(h.SpanSets) == 0 && h.SpanSet != nil {
		return []tempoSpanSet{*h.SpanSet}
	}
	return h.SpanSets
}

type tempoSpanSet struct {
	Matched int `json:"matched"`
	Spans   []struct {
		Start      json.Number `json:"startTimeUnixNano"`
		Duration   json.Number `json:"durationNanos"`
		Attributes []otlpKV    `json:"attributes"`
	} `json:"spans"`
}

// SearchTraces lists traces with spans matching the filter that started in the range, newest first, at most limit of them.
// truncated says there were more.
func (c *Client) SearchTraces(ctx context.Context, s Scope, f TraceFilter, tr TimeRange, limit int) ([]TraceSummary, bool, error) {
	if err := s.needSignal(SignalTraces); err != nil {
		return nil, false, err
	}
	qs, err := f.traceQLs(s)
	if err != nil {
		return nil, false, err
	}
	if err := tr.within(storeTempo, MaxSearchWindow); err != nil {
		return nil, false, err
	}
	// A search too long for one query is several (see maxTraceQL), asked one after another: each has the newest limit+1
	// of its hits, so the newest limit+1 of all of them are among theirs. A trace two of them found is one hit, with the
	// span sets of both.
	var hits []tempoHit
	at := map[string]int{}
	for _, q := range qs {
		got, err := c.tempoHits(ctx, q+selectServices, tr, limit)
		if err != nil {
			return nil, false, err
		}
		for _, h := range got {
			id := normID(h.TraceID, 32)
			if i, ok := at[id]; ok {
				hits[i].SpanSets, hits[i].SpanSet = append(hits[i].sets(), h.sets()...), nil
				continue
			}
			at[id] = len(hits)
			hits = append(hits, h)
		}
	}
	if len(qs) > 1 {
		sort.SliceStable(hits, func(i, j int) bool { return nanos(hits[i].Start).After(nanos(hits[j].Start)) })
	}
	return summarize(s, hits, limit)
}

// TraceSearchReads is how many Tempo reads SearchTraces makes for a caller with Scope s and filter f: one, or the queries a
// search too long for one becomes (traceQLs). A filter that cannot be built is refused before any read, and counts one.
func TraceSearchReads(s Scope, f TraceFilter) int {
	qs, err := f.traceQLs(s)
	if err != nil {
		return 1
	}
	return max(len(qs), 1)
}

// RawTraceSearch runs a TraceQL query exactly as written. Only a Scope with no namespace or cluster limit may.
func (c *Client) RawTraceSearch(ctx context.Context, s Scope, query string, tr TimeRange, limit int) ([]TraceSummary, bool, error) {
	if err := s.needSignal(SignalTraces); err != nil {
		return nil, false, err
	}
	if err := s.needUnrestricted("a TraceQL query"); err != nil {
		return nil, false, err
	}
	// (Tempo misreads a longer one: see maxTraceQL.)
	if query == "" || len(query) > maxTraceQL {
		return nil, false, badRequest("q is required and at most %d bytes: Tempo cannot parse a longer TraceQL query", maxTraceQL)
	}
	return c.tempoSearch(ctx, s, query, tr, limit)
}

func (c *Client) tempoSearch(ctx context.Context, s Scope, q string, tr TimeRange, limit int) ([]TraceSummary, bool, error) {
	if err := tr.within(storeTempo, MaxSearchWindow); err != nil {
		return nil, false, err
	}
	hits, err := c.tempoHits(ctx, q, tr, limit)
	if err != nil {
		return nil, false, err
	}
	return summarize(s, hits, limit)
}

// tempoHits asks Tempo for the newest limit+1 traces the query finds in the range (one more: see MetricNames). A caller's own TraceQL with
// hints of its own is sent as written, and so is one too long to take the hint: Tempo then picks which traces it answers with.
func (c *Client) tempoHits(ctx context.Context, q string, tr TimeRange, limit int) ([]tempoHit, error) {
	var res tempoSearch
	// The hint, not a parameter, is what makes the limit take the newest traces (mostRecentHint); else it takes an arbitrary part of the
	// range, and "newest first" is only the order of what it took.
	if err := c.get(ctx, storeTempo, c.Tempo, "/api/search", url.Values{
		"q": {newestFirst(q)}, "start": {unixSec(tr.From)}, "end": {unixSec(tr.To)}, "limit": {strconv.Itoa(limit + 1)}, "spss": {"20"},
	}, nil, &res); err != nil {
		return nil, err
	}
	return res.Traces, nil
}

// summarize is the hits as the answer says them, at most limit of them (truncated: there were more), for a caller with Scope s.
func summarize(s Scope, hits []tempoHit, limit int) ([]TraceSummary, bool, error) {
	res := tempoSearch{Traces: hits}
	var truncated bool
	res.Traces, truncated = cutAt(res.Traces, limit)
	restricted := !s.Unrestricted()
	out := make([]TraceSummary, 0, len(res.Traces))
	for _, t := range res.Traces {
		sum := TraceSummary{TraceID: normID(t.TraceID, 32), Start: nanos(t.Start), DurationMs: t.DurationMs}
		sets := t.sets()
		var first, last time.Time
		kept := 0
		for _, ss := range sets {
			matched := ss.Matched
			for _, sp := range ss.Spans {
				attrs := kvMap(sp.Attributes)
				// The TraceQL carries the Scope's limits, but what comes back is checked once more, as a trace read whole is: a
				// span whose own namespace or cluster the Scope cannot see is not counted, and neither is its service named. The
				// query names those attributes, so Tempo gives them with every span it matched.
				if restricted && !s.attrsVisible(attrs) {
					matched--
					continue
				}
				kept++
				if st := nanos(sp.Start); !st.IsZero() {
					en := st
					if d, err := strconv.ParseInt(sp.Duration.String(), 10, 64); err == nil && d > 0 {
						en = st.Add(time.Duration(d))
					}
					if first.IsZero() || st.Before(first) {
						first = st
					}
					if en.After(last) {
						last = en
					}
				}
				if svc := strAttr(attrs, attrService); svc != "" {
					sum.Services = append(sum.Services, svc)
				}
			}
			sum.MatchedSpans += max(matched, 0)
		}
		// A limited caller is told of a trace only through spans it may see, so a hit left with none of them is dropped.
		if restricted && kept == 0 {
			continue
		}
		sum.Services = distinctSorted(sum.Services)
		// The root of a trace may belong to a namespace this Scope cannot see, and Tempo does not say which; only what
		// matched is its to know, so a limited caller is never told the root's service or name.
		if !restricted && t.RootSvc != tempoNoRoot {
			sum.RootService, sum.RootName = t.RootSvc, t.RootName
		} else if !first.IsZero() {
			// Likewise the trace's own start and length cover spans outside the Scope; give the matched spans' extent.
			sum.Start = first
			sum.DurationMs = float64(last.Sub(first)) / float64(time.Millisecond)
		} else {
			sum.Start, sum.DurationMs = time.Time{}, 0
		}
		out = append(out, sum)
	}
	// Tempo does not promise an order: the newest come first here, the ones whose start is not known (a limited caller's
	// trace whose visible spans carry no start) last.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Start.IsZero() != out[j].Start.IsZero() {
			return !out[i].Start.IsZero()
		}
		return out[i].Start.After(out[j].Start)
	})
	return out, truncated, nil
}
