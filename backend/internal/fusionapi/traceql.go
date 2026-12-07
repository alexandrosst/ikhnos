package fusionapi

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// TraceFilter picks traces. Every field is optional and combines with AND; the conditions are about spans, so a trace
// matches when some span of it does.
type TraceFilter struct {
	Service   string `json:"service,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	// Pod and Node keep traces with a span of a resource on this pod, or this node.
	Pod        string   `json:"pod,omitempty"`
	Node       string   `json:"node,omitempty"`
	Categories []string `json:"categories,omitempty"` // kubernetes or application, by namespace (see traceCategoryCond)
	Name       string   `json:"name,omitempty"`       // span name
	Status     string   `json:"status,omitempty"`     // error | ok | unset
	// MinDuration and MaxDuration bound the length of the trace; for a caller whose Scope is limited, of a span the caller may see.
	MinDuration time.Duration `json:"minDuration,omitempty"`
	MaxDuration time.Duration `json:"maxDuration,omitempty"`
}

func (f TraceFilter) traceQL(s Scope) (string, error) {
	base, err := f.traceConds(s)
	if err != nil {
		return "", err
	}
	c := base
	p := s.places()
	c = append(c, p.cutConds(traceSyntax)...)
	if len(p.exact) > 0 { // exact: a member's name only where that member runs
		c = append(c, "("+traceSyntax.either(p.placeConds(traceSyntax))+")")
	}
	return traceQuery(c), nil
}

// traceQuery is the TraceQL of conditions that must all hold.
func traceQuery(c []string) string {
	if len(c) == 0 {
		return "{ true }"
	}
	return "{ " + strings.Join(c, " && ") + " }"
}

// traceConds are the filter's own conditions: everything in the query but the places.
func (f TraceFilter) traceConds(s Scope) ([]string, error) {
	c, err := eqMatchers([]eqFilter{
		{"service", "resource." + attrService, f.Service}, {"namespace", "resource." + attrNamespace, f.Namespace},
		{"cluster", "resource." + attrCluster, f.Cluster}, {"pod", "resource." + attrPod, f.Pod}, {"node", "resource." + attrNode, f.Node},
		{"name", "name", f.Name},
	}, func(l, v string) string { return l + " = " + v })
	if err != nil {
		return nil, err
	}
	switch f.Status {
	case "":
	case "error", "ok", "unset":
		c = append(c, "status = "+f.Status)
	default:
		return nil, badRequest("status must be error, ok or unset")
	}
	// The length of a whole trace covers spans a limited caller may not see, and a threshold moved up and down would measure them.
	// A limited caller's threshold is on the spans it may see (a span at least this long), which is also all it is told the extent of.
	dur := "traceDuration"
	if !s.Unrestricted() {
		dur = "duration"
	}
	if f.MinDuration > 0 {
		c = append(c, dur+" >= "+f.MinDuration.String())
	}
	if f.MaxDuration > 0 {
		c = append(c, dur+" <= "+f.MaxDuration.String())
	}
	cat, err := traceCategoryCond("resource."+attrNamespace, f.Categories)
	if err != nil {
		return nil, err
	}
	if cat != "" {
		c = append(c, cat)
	}
	return c, nil
}

// maxTraceQL is the longest TraceQL query sent to Tempo, in bytes. Tempo's lexer looks ahead (is this "resource." a scope,
// is this number a duration?) with a copy of its text/scanner, and the copy shares the reader under the scanner: a look
// past the 1024 bytes the scanner has buffered takes the next bytes from the reader for the copy alone, and the parser
// then meets the end of the query there ("syntax error: unexpected $end" at column 1025). A query that fits in the first
// buffer is never read twice, so a longer one is asked as several (traceQLs).
const maxTraceQL = 1024

// mostRecentHint makes Tempo's search answer with the newest traces of the range. Without it Tempo stops at the first `limit` traces it
// finds, in whichever block it reads first, so a search over the last hour can answer with traces from its first minutes while newer ones
// keep arriving. It is a TraceQL hint (Tempo 2.5 and later), not a parameter of the search: a `most_recent` parameter is ignored.
const mostRecentHint = " with (most_recent=true)"

// selectServices has Tempo give the service of every span a search matched. Tempo returns with a matched span only the attributes the
// query names, so without it a search that does not filter on the service says nothing of which services its traces touch (a trace's
// serviceStats would, but they count every span of the trace, including those a limited caller may not see).
var selectServices = " | select(resource." + attrService + ")"

// maxBuiltTraceQL is how long a query built here may be, so that it is still at most maxTraceQL with selectServices and mostRecentHint
// after it.
var maxBuiltTraceQL = maxTraceQL - len(selectServices) - len(mostRecentHint)

// hasHints says whether a TraceQL query already ends with hints of its own (`with (...)`), after which another cannot be added.
var hasHints = regexp.MustCompile(`(?i)\bwith\s*\([^()]*\)\s*$`)

// newestFirst is q asking for the newest traces (mostRecentHint), unless it carries hints of its own or would be too long for Tempo with it.
func newestFirst(q string) string {
	if hasHints.MatchString(q) || len(q)+len(mostRecentHint) > maxTraceQL {
		return q
	}
	return q + mostRecentHint
}

// maxTraceQueries bounds how many queries one search may become. An application's places are bounded (maxFocusPlaces, and
// MaxTokenPlaces for a caller limited to applications), so this is only reached by places with very long lists of names.
const maxTraceQueries = 24

// traceQLs is the search as TraceQL Tempo can read: the one query of traceQL when it is short enough, else the same search
// as several queries, each short enough, whose hits together are its hits. The places are written as alternatives, each
// a place with the cut folded into it ((a in A) && (a = v || ...) is (a = v, where v is in A) || ...), and a list too long
// for one query is halved into two alternatives; then as many alternatives go into each query as fit.
func (f TraceFilter) traceQLs(s Scope) ([]string, error) {
	q, err := f.traceQL(s)
	if err != nil || len(q) <= maxBuiltTraceQL {
		return []string{q}, err
	}
	base, err := f.traceConds(s)
	if err != nil {
		return nil, err
	}
	render := func(alts []traceAlt) string {
		if len(alts) == 1 {
			return traceQuery(append(slices.Clone(base), alts[0].conds()...))
		}
		cs := make([][]string, len(alts))
		for i, a := range alts {
			cs[i] = a.conds()
		}
		return traceQuery(append(slices.Clone(base), "("+traceSyntax.either(cs)+")"))
	}
	tooLong := badRequest("this search is too long for Tempo to read (it cannot parse a query over %d bytes): narrow it to fewer services or places", maxBuiltTraceQL)
	var alts []traceAlt
	var fit func(a traceAlt) error
	fit = func(a traceAlt) error {
		if len(render([]traceAlt{a})) <= maxBuiltTraceQL {
			alts = append(alts, a)
			return nil
		}
		x, y, ok := a.split()
		if !ok {
			return tooLong
		}
		if err := fit(x); err != nil {
			return err
		}
		return fit(y)
	}
	for _, a := range s.places().traceAlts() {
		if err := fit(a); err != nil {
			return nil, err
		}
	}
	var out []string
	for i := 0; i < len(alts); {
		n := 1
		for i+n < len(alts) && len(render(alts[i:i+n+1])) <= maxBuiltTraceQL {
			n++
		}
		out = append(out, render(alts[i:i+n]))
		i += n
	}
	if len(out) > maxTraceQueries {
		return nil, tooLong
	}
	return out, nil
}

// traceAlt is one alternative of where a span may be from: its namespace, cluster and name each one of the values of its
// list, or anything when the list is empty.
type traceAlt struct{ ns, cl, names []string }

func (a traceAlt) conds() []string {
	var c []string
	for _, d := range []struct {
		attr string
		vals []string
	}{{traceSyntax.namespace, a.ns}, {traceSyntax.cluster, a.cl}, {traceSyntax.name, a.names}} {
		if len(d.vals) > 0 {
			c = append(c, anyOf(d.attr, d.vals))
		}
	}
	return c
}

// split is the alternative as two whose union it is, its longest list halved; ok is false when no list has two values.
func (a traceAlt) split() (traceAlt, traceAlt, bool) {
	longest := &a.names
	for _, l := range []*[]string{&a.ns, &a.cl} {
		if len(*l) > len(*longest) {
			longest = l
		}
	}
	vals := *longest
	if len(vals) < 2 {
		return a, a, false
	}
	*longest = vals[:len(vals)/2]
	x := a
	*longest = vals[len(vals)/2:]
	return x, a, true
}

// traceAlts is the place set as alternatives that together match what cutConds and placeConds match together: with no exact
// places, the cut alone; with them, each place with the cut folded into it. A place the cut leaves nothing of is dropped;
// when that leaves none, the alternative is nowhere's, which matches nothing (never no condition, which would match all).
func (p placeSet) traceAlts() []traceAlt {
	if len(p.exact) == 0 {
		if len(p.namespaces) == 0 && len(p.clusters) == 0 && len(p.names) == 0 {
			return nil
		}
		return []traceAlt{{p.namespaces, p.clusters, p.names}}
	}
	pin := func(v string, cut []string) ([]string, bool) {
		switch {
		case v == "":
			return cut, true // the place leaves it open: the cut decides
		case len(cut) == 0 || slices.Contains(cut, v):
			return []string{v}, true
		}
		return nil, false
	}
	var out []traceAlt
	for _, f := range p.exact {
		ns, ok1 := pin(f.Namespace, p.namespaces)
		cl, ok2 := pin(f.Cluster, p.clusters)
		names := f.Names
		if len(p.names) > 0 {
			names = slices.DeleteFunc(slices.Clone(f.Names), func(n string) bool { return !slices.Contains(p.names, n) })
		}
		if ok1 && ok2 && len(names) > 0 {
			out = append(out, traceAlt{ns, cl, names})
		}
	}
	if len(out) == 0 {
		no := []string{noPlace}
		return []traceAlt{{no, no, no}}
	}
	return out
}

// anyOf is the TraceQL condition that attr is one of vals: attr = "v" for one value, else one regular expression of the
// values, each escaped (regexAny), attr =~ "^(?:a|b|c)$". One expression instead of an "or" of each keeps the query
// short: the cut and the exact places of an application can list hundreds of names.
//
// It must match the listed values and nothing more, or a caller's rights would let through a namespace that merely
// contains an allowed one. Tempo anchors a TraceQL regular expression at both ends since 2.7 (#4329: "All regular
// expression matchers will now be fully anchored"; it is compiled by Prometheus' labels.NewFastRegexMatcher as
// ^(?s:...)$), and the chart deploys 2.8; before that it matched anywhere in the value. The expression carries its own
// anchors so that it is exact on either, and they cost nothing on the newer: the matcher drops them before turning the
// alternation into a set lookup. A list with the empty value keeps the "or" of each: an empty attribute and a missing
// one are told apart by =, and a regular expression that matches "" is not promised to keep them apart.
func anyOf(attr string, vals []string) string {
	if len(vals) == 1 {
		return attr + " = " + quote(vals[0])
	}
	if !slices.Contains(vals, "") {
		return attr + " =~ " + quote("^(?:"+regexAny(vals)+")$")
	}
	p := make([]string, len(vals))
	for i, v := range vals {
		p[i] = attr + " = " + quote(v)
	}
	return "(" + strings.Join(p, " || ") + ")"
}
