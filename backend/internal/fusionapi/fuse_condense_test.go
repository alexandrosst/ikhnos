package fusionapi

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func line(pod, sev, text string, sec int) LogEntry {
	return LogEntry{Time: at(sec), Pod: pod, Namespace: "kube-system", Severity: sev, Line: text}
}

// Lines that fit their cap are kept as they are; lines that do not are collapsed (one entry per template, with its count)
// and the cap goes to errors, then warnings, then the rarer, then the newer.
func TestTheCapIsSpentOnDistinctLinesErrorsAndRareOnesFirst(t *testing.T) {
	var lines []LogEntry
	for i := 0; i < 50; i++ {
		lines = append(lines, line("a", "", fmt.Sprintf("GET /healthz 200 in %dms from 10.0.0.%d", i, i), 100+i))
	}
	lines = append(lines, line("a", "", "certificate rotated", 120), line("a", "error", "dial tcp 10.0.0.9:443: i/o timeout", 90),
		line("a", "", `level=warn msg="slow disk"`, 80))
	if c := condense(lines[:3], 3); c.Dropped != 0 || len(c.Entries) != 3 || c.Entries[0].Repeats != 0 {
		t.Fatalf("lines that fit: %+v", c)
	}
	c := condense(lines, 3)
	var got []string
	for _, e := range c.Entries {
		got = append(got, fmt.Sprintf("%s x%d", e.Line, max1(e.Repeats)))
	}
	want := []string{`level=warn msg="slow disk" x1`, "dial tcp 10.0.0.9:443: i/o timeout x1", "certificate rotated x1"}
	if !slices.Equal(got, want) || c.Dropped != 50 {
		t.Fatalf("kept %q, dropped %d", got, c.Dropped)
	}
	c = condense(lines, 4)
	if last := c.Entries[len(c.Entries)-1]; c.Dropped != 0 || last.Repeats != 50 || last.Line != "GET /healthz 200 in 49ms from 10.0.0.49" {
		t.Fatalf("the repeated line, once with its count and as its newest: %+v", c)
	}
}

// One pod that logs a thousand times as much as the others takes no more of the cap than they do, and each source says
// what it gave and lost.
func TestANoisySourceDoesNotTakeTheRoomOfTheOthers(t *testing.T) {
	var lines []LogEntry
	for i := 0; i < 1000; i++ {
		lines = append(lines, line("noisy", "", fmt.Sprintf("tick %d %s", i, strings.Repeat("x", i%7)), 1000+i))
	}
	lines = append(lines, line("quiet", "", "lease renewed", 500), line("quiet", "", "leader elected", 400),
		line("dns", "error", "SERVFAIL upstream", 300))
	got, sources := fairShare(lines, 6, at(2000), func(k LogSource) bool { return k.Pod == "noisy" }, true)
	by := map[string]LogSource{}
	for _, s := range sources {
		by[s.Pod] = s
	}
	if len(got) != 6 || by["quiet"].Shown != 2 || by["dns"].Shown != 1 || by["noisy"].Shown != 3 || by["noisy"].Read != 1000 ||
		by["noisy"].Dropped != 1000-by["noisy"].Shown*0-sumRepeats(got, "noisy") || !by["noisy"].More || by["quiet"].More {
		t.Fatalf("kept %d, sources %+v", len(got), sources)
	}
	if got2, _ := fairShare(lines[len(lines)-3:], 6, at(2000), nil, true); len(got2) != 3 || got2[0].Line != "SERVFAIL upstream" {
		t.Fatalf("lines that fit, oldest first: %+v", got2)
	}
}

func sumRepeats(es []LogEntry, pod string) int {
	n := 0
	for _, e := range es {
		if e.Pod == pod {
			n += max1(e.Repeats)
		}
	}
	return n
}

// A source that logged every few seconds and then stopped well before the window's end has stopped; one that logs now
// and then, or went on to the end, has not.
func TestAStreamThatStopsIsSaid(t *testing.T) {
	var steady []LogEntry
	for i := 0; i < 20; i++ {
		steady = append(steady, line("p", "", "x", 100+5*i))
	}
	if s := silentSince(steady, at(100+5*19+600)); s == nil || !s.Equal(at(195)) {
		t.Fatalf("stopped: %v", s)
	}
	if s := silentSince(steady, at(195+30)); s != nil {
		t.Fatalf("went on to the end: %v", s)
	}
	if s := silentSince(steady[:3], at(5000)); s != nil {
		t.Fatalf("too few lines to tell: %v", s)
	}
	// A burst, then quiet: no pace to have stopped from.
	var burst []LogEntry
	for i := 0; i < 20; i++ {
		burst = append(burst, line("p", "", "x", 100))
	}
	if s := silentSince(burst, at(1000)); s != nil {
		t.Fatalf("one burst: %v", s)
	}
	// Bursts every five minutes, and five minutes and a half since the last: not stopped.
	var periodic []LogEntry
	for b := 0; b < 3; b++ {
		for i := 0; i < 5; i++ {
			periodic = append(periodic, line("p", "", "x", 100+300*b+i))
		}
	}
	if s := silentSince(periodic, at(100+600+4+330)); s != nil {
		t.Fatalf("bursts: %v", s)
	}
}

// When a few pods fill the read of the system lines, the others are read again without them, so their lines are there.
func TestThePodsThatFillTheSystemReadAreLeftOutOfASecondRead(t *testing.T) {
	defer func(p int) { systemPool = p }(systemPool)
	systemPool = 2
	f := newFake(t)
	st := &lokiStore{}
	stream := func(pod string) map[string]string {
		return map[string]string{"service_name": pod, "k8s_namespace_name": "kube-system", "k8s_pod_name": pod, "ikhnos_cluster_id": "cl-1"}
	}
	meta := map[string]string{"k8s_node_name": "n1"}
	for i := 0; i < 60; i++ {
		st.lines = append(st.lines, storedLine{stream: stream("kube-proxy-x"), meta: meta, at: at(200 - i), text: "sync " + word(i)})
	}
	st.lines = append(st.lines, storedLine{stream: stream("coredns-1"), meta: meta, at: at(50), text: "plugin/errors: SERVFAIL"})
	f.loki = st.handler(t)
	opts := FuseOptions{SystemLogs: true, MaxSystemLogs: 5}
	if err := opts.defaults(); err != nil {
		t.Fatal(err)
	}
	sl, warns, err := f.client().systemLogs(context.Background(), AllSignals(), []*Resource{{Node: "n1", Cluster: "cl-1"}}, opts,
		rangeAll, make(chan struct{}, 2))
	if err != nil || len(warns) != 0 {
		t.Fatal(err, warns)
	}
	if q := st.asked(); len(q) != 2 || !strings.Contains(q[1], `k8s_pod_name!~"kube-proxy-x"`) {
		t.Fatalf("reads %v", q)
	}
	if !slices.ContainsFunc(sl.Entries, func(e LogEntry) bool { return e.Pod == "coredns-1" }) || !sl.Truncated || len(sl.Entries) != 5 {
		t.Fatalf("entries %+v", sl.Entries)
	}
	for _, s := range sl.Sources {
		if (s.Pod == "kube-proxy-x") != s.More {
			t.Fatalf("sources %+v", sl.Sources)
		}
	}
	_ = time.Second
}

// When the events do not fit, those inside the trace's own time are kept first, then warnings, then the newest; the list
// is never empty and marked cut.
func TestTheEventsKeptAreTheTracesOwnThenWarningsThenTheNewest(t *testing.T) {
	ev := func(sec int, typ, reason string) K8sEvent { return K8sEvent{Time: at(sec), Type: typ, Reason: reason} }
	es := []K8sEvent{ev(900, "Normal", "late"), ev(500, "Normal", "during"), ev(300, "Warning", "before-warn"), ev(200, "Normal", "before")}
	got, dropped := keepEvents(es, 2, at(400), at(600))
	if dropped != 2 || len(got) != 2 || got[0].Reason != "before-warn" || got[1].Reason != "during" {
		t.Fatalf("kept %+v, dropped %d", got, dropped)
	}
	if got, dropped := keepEvents(es[:1], 2, at(400), at(600)); dropped != 0 || len(got) != 1 {
		t.Fatalf("%+v %d", got, dropped)
	}
}

// Coverage tells nothing found from not read, cut and stopped.
func TestCoverageSaysWhatAnEmptyPartMeans(t *testing.T) {
	stopped := at(100)
	f := &Fused{Trace: &Trace{Resources: []*Resource{{Key: "r1", LogsSource: &LogSource{Read: 0}}}}, Sources: map[string]string{
		SignalLogs: SourceOK, SourceContextLogs: SourceOK, SourceSystemLogs: SourceError, SourceK8sEvents: SourceOK, SourceMeasures: SourceNotAllowed}}
	f.Logs.Total, f.Logs.Truncated = 3, true
	f.K8sEvents = &K8sEvents{Entries: []K8sEvent{}}
	coverage(f)
	want := map[string]string{SignalLogs: CoverageCut, SourceContextLogs: CoverageNothing, SourceSystemLogs: SourceError,
		SourceK8sEvents: CoverageNothing, SourceMeasures: SourceNotAllowed}
	if !maps.Equal(f.Coverage, want) {
		t.Fatalf("%v", f.Coverage)
	}
	f.Resources[0].LogsSource = &LogSource{Read: 9, Shown: 9, SilentSince: &stopped}
	f.SystemLogs, f.Sources[SourceSystemLogs] = &SystemLogs{Entries: []LogEntry{{}}}, SourceOK
	coverage(f)
	if f.Coverage[SourceContextLogs] != CoverageStopped || f.Coverage[SourceSystemLogs] != CoverageComplete {
		t.Fatalf("%v", f.Coverage)
	}
}

// A line with no level the store knows is ranked by the level it names, syslog's as HAProxy writes them included.
func TestALineIsRankedByTheLevelItNames(t *testing.T) {
	for line, want := range map[string]int{
		"[ALERT]    (8) : backend 'redis' has no server available!":                                                  3,
		"[EMERG]    (1) : out of memory":                                                                             3,
		"[WARNING]  (8) : Server redis/redis1 is going DOWN for maintenance (DNS NX status). 0 active servers left.": 1,
		"[NOTICE]   (1) : New worker (8) forked":                                                                     0,
		`level=error msg="dial tcp: lookup redis-cart: no such host"`:                                                2,
		"an alert was sent to the on-call":                                                                           0,
	} {
		if got := lineRank(LogEntry{Line: line, Severity: "unknown"}); got != want {
			t.Errorf("%q ranks %d, want %d", line, got, want)
		}
	}
}
