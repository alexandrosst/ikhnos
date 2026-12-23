package fusionapi

// How the log lines of a source are fitted into its cap: repeats (the same line, or the same template with other numbers,
// ids or addresses in it) are collapsed into one entry with their count before the cap is spent, and when entries must be
// dropped the frequent low-severity ones go first. A line that occurs once in a window of a thousand repeats is the one
// worth reading. What a source lost to the cap, and a source that stopped logging inside the window, are said.

import (
	"cmp"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// The parts of a line that make a template of it: ids, addresses, durations and numbers vary between repeats of one line.
var (
	templateUUID = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	templateHex  = regexp.MustCompile(`\b(?:0x)?[0-9a-fA-F]{12,}\b`)
	templateIP   = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
	templateNum  = regexp.MustCompile(`\d+(?:[.,]\d+)*`)
	templateWS   = regexp.MustCompile(`\s+`)
)

// lineTemplate is the line with what varies between its repeats replaced: two lines with one template are one line said
// again.
func lineTemplate(line string) string {
	t := templateUUID.ReplaceAllString(line, "<id>")
	t = templateHex.ReplaceAllString(t, "<id>")
	t = templateIP.ReplaceAllString(t, "<ip>")
	t = templateNum.ReplaceAllString(t, "<n>")
	return strings.TrimSpace(templateWS.ReplaceAllString(t, " "))
}

// lineRank is a line's severity for the cap: its own severity, or, when the store has none for it, the level the line
// itself names (level=error, "level":"warn", a klog E or W prefix, an ERROR or WARN word, or syslog's ALERT, EMERG or CRIT,
// as HAProxy writes them).
func lineRank(l LogEntry) int {
	if knownSeverity(l.Severity) {
		return severityRank(l.Severity)
	}
	if m := lineLevel.FindStringSubmatch(l.Line); m != nil {
		for _, g := range m[1:] {
			if g != "" {
				return severityRank(g)
			}
		}
	}
	if m := klogLevel.FindStringSubmatch(l.Line); m != nil {
		return map[string]int{"F": 3, "E": 2, "W": 1}[m[1]]
	}
	return 0
}

var (
	// (syslog's words only in capitals, as a level is written: "an alert was sent" names none)
	lineLevel = regexp.MustCompile(`(?i:\blevel"?\s*[=:]\s*"?(fatal|panic|crit\w*|error|err|warn\w*)\b|\b(FATAL|PANIC|ERROR|WARN|WARNING)\b)|` +
		`\b(EMERG|ALERT|CRIT|CRITICAL)\b`)
	klogLevel = regexp.MustCompile(`^([FEW])\d{4} \d{2}:\d{2}:\d{2}`)
)

// knownSeverity says whether a line's severity was given (the store says "unknown" for a line that names none).
func knownSeverity(sev string) bool {
	switch strings.ToLower(sev) {
	case "", "unknown", "unspecified":
		return false
	}
	return true
}

// severityRank orders severities for the cap: errors first, then warnings, then the rest.
func severityRank(sev string) int {
	switch s := strings.ToLower(sev); {
	case strings.HasPrefix(s, "fatal"), strings.HasPrefix(s, "crit"), strings.HasPrefix(s, "emerg"), strings.HasPrefix(s, "alert"), strings.HasPrefix(s, "panic"):
		return 3
	case strings.HasPrefix(s, "err"):
		return 2
	case strings.HasPrefix(s, "warn"):
		return 1
	}
	return 0
}

// condensed is one source's lines fitted into its cap.
type condensed struct {
	// Entries are the kept lines, oldest first, each the newest of its repeats with Repeats set when it stands for more.
	Entries []LogEntry
	// Dropped is how many of the lines read were left out (their template had no room under the cap); repeats a kept
	// entry stands for are not counted.
	Dropped int
}

// collapse makes one entry of the lines of each template (of one pod and severity): the newest of them, with Repeats set
// when it stands for more than one. The entries are in the order their templates first occur.
func collapse(lines []LogEntry) []LogEntry {
	by := map[string]int{}
	var out []LogEntry
	for _, l := range lines {
		k := l.Cluster + "\x00" + l.Service + "\x00" + l.Namespace + "\x00" + l.Pod + "\x00" + l.Severity + "\x00" + lineTemplate(l.Line)
		i, ok := by[k]
		if !ok {
			by[k] = len(out)
			l.Repeats = 1
			out = append(out, l)
			continue
		}
		n := out[i].Repeats + 1
		if l.Time.After(out[i].Time) {
			out[i] = l
		}
		out[i].Repeats = n
	}
	for i := range out {
		if out[i].Repeats == 1 {
			out[i].Repeats = 0
		}
	}
	return out
}

// rankForCap orders entries best first for a cap: errors before warnings before the rest, then the rarer, then the newer.
func rankForCap(es []LogEntry) {
	sort.SliceStable(es, func(i, j int) bool {
		a, b := es[i], es[j]
		return cmp.Or(cmp.Compare(lineRank(b), lineRank(a)), cmp.Compare(max1(a.Repeats), max1(b.Repeats)), b.Time.Compare(a.Time)) < 0
	})
}

func oldestFirst(es []LogEntry) {
	sort.SliceStable(es, func(i, j int) bool { return es[i].Time.Before(es[j].Time) })
}

// condense keeps at most max entries of the lines, oldest first. Lines that fit are kept as they are. Lines that do not are
// collapsed first (the same line, or the same with other numbers, ids or addresses, of one pod and severity, is one entry
// with its count), and the entries kept are errors before warnings before the rest, then the rarer, then the newer.
func condense(lines []LogEntry, max int) condensed {
	if len(lines) <= max {
		out := slices.Clone(lines)
		oldestFirst(out)
		return condensed{Entries: out}
	}
	es := collapse(lines)
	dropped := 0
	if len(es) > max {
		rankForCap(es)
		for _, e := range es[max:] {
			dropped += max1(e.Repeats)
		}
		es = es[:max]
	}
	oldestFirst(es)
	return condensed{Entries: es, Dropped: dropped}
}

// silentSince is when a source that logged regularly stopped, inside the window: the time of its last line. Regularly: at
// least minLinesForSilence lines over at least a minute, no gap between them a third as long as the quiet that followed,
// and that quiet more than a minute and more than silenceGaps of their usual (median) gap. Nil otherwise: a source that
// logs in bursts now and then, logged once in a burst, or went on to the end, did not stop.
func silentSince(lines []LogEntry, end time.Time) *time.Time {
	if len(lines) < minLinesForSilence {
		return nil
	}
	ts := make([]time.Time, len(lines))
	for i, l := range lines {
		ts[i] = l.Time
	}
	slices.SortFunc(ts, func(a, b time.Time) int { return a.Compare(b) })
	first, last := ts[0], ts[len(ts)-1]
	quiet := end.Sub(last)
	if last.Sub(first) < time.Minute || quiet <= time.Minute {
		return nil
	}
	gaps := make([]time.Duration, 0, len(ts)-1)
	for i := 1; i < len(ts); i++ {
		gaps = append(gaps, ts[i].Sub(ts[i-1]))
	}
	slices.Sort(gaps)
	usual, longest := gaps[len(gaps)/2], gaps[len(gaps)-1]
	if quiet <= silenceGaps*max(usual, time.Second) || quiet <= 3*longest {
		return nil
	}
	return &last
}

const (
	minLinesForSilence = 5
	silenceGaps        = 10
)

// LogSource is what one source of lines (a pod, or a node's journal) gave a part of a fused read: how many lines it had in
// the window as far as they were read, how many are shown and how many the cap left out, and when it stopped logging.
type LogSource struct {
	Cluster   string `json:"cluster,omitempty"`
	Node      string `json:"node,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Pod       string `json:"pod,omitempty"`
	Service   string `json:"service,omitempty"`
	// Read is the lines read of it; Shown the entries kept (each may stand for repeats); Dropped the lines the cap left out.
	// More says the store had lines of it further back than were read.
	Read    int  `json:"read"`
	Shown   int  `json:"shown"`
	Dropped int  `json:"dropped"`
	More    bool `json:"more,omitempty"`
	// SilentSince is the time of its last line, when it had logged at a steady pace and then stopped inside the window.
	SilentSince *time.Time `json:"silentSince,omitempty"`
}

// sourceKey is the source a line came from.
func sourceKey(l LogEntry) LogSource {
	return LogSource{Cluster: l.Cluster, Node: firstNonEmpty(l.Labels[lblNode], l.Metadata[lblNode]), Namespace: l.Namespace, Pod: l.Pod, Service: l.Service}
}

// fairShare fits the lines of several sources into one cap. When they fit, every line is kept as it is. When they do not,
// each source's lines are collapsed on their own and the cap is shared out in turns, one entry of each source at a time,
// each source giving first what it ranks first, so that one noisy source cannot take the room of the others. It returns
// the kept entries (oldest first) and what each source gave, in a stable order. more says, for a source, whether the store
// had more of its lines than were read.
//
// collapsing says whether repeats are collapsed when the lines do not fit: not for lines that each sit on their span (the
// trace's own), whose repeats are different spans' lines.
func fairShare(lines []LogEntry, max int, end time.Time, more func(LogSource) bool, collapsing bool) ([]LogEntry, []LogSource) {
	type src struct {
		key    LogSource
		lines  []LogEntry
		ranked []LogEntry
		take   int
	}
	by := map[LogSource]*src{}
	var order []*src
	for _, l := range lines {
		k := sourceKey(l)
		s := by[k]
		if s == nil {
			s = &src{key: k}
			by[k] = s
			order = append(order, s)
		}
		s.lines = append(s.lines, l)
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i].key, order[j].key
		return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Node, b.Node), cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Pod, b.Pod), cmp.Compare(a.Service, b.Service)) < 0
	})
	fits := len(lines) <= max
	for _, s := range order {
		if fits {
			s.ranked, s.take = s.lines, len(s.lines)
			continue
		}
		if collapsing {
			s.ranked = collapse(s.lines)
		} else {
			s.ranked = slices.Clone(s.lines)
		}
		rankForCap(s.ranked)
	}
	for left := max; !fits && left > 0; {
		moved := false
		for _, s := range order {
			if left > 0 && s.take < len(s.ranked) {
				s.take++
				left--
				moved = true
			}
		}
		if !moved {
			break
		}
	}
	out := []LogEntry{}
	sources := make([]LogSource, 0, len(order))
	for _, s := range order {
		out = append(out, s.ranked[:s.take]...)
		ls := s.key
		ls.Read, ls.Shown = len(s.lines), s.take
		for _, e := range s.ranked[s.take:] {
			ls.Dropped += max1(e.Repeats)
		}
		if more != nil {
			ls.More = more(s.key)
		}
		ls.SilentSince = silentSince(s.lines, end)
		sources = append(sources, ls)
	}
	oldestFirst(out)
	return out, sources
}

func max1(n int) int { return max(n, 1) }
