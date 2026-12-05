package fusionapi

import "strings"

// What a series is, as its name says (MetricSeries.Kind).
const (
	KindCounter   = "counter"
	KindGauge     = "gauge"
	KindHistogram = "histogram"
	KindSummary   = "summary"
	KindUnknown   = "unknown"
)

// unitSuffixes are the units Prometheus' translation of OTLP names writes at the end of a name, before _total.
var unitSuffixes = []struct{ suffix, unit string }{
	{"_milliseconds", "milliseconds"}, {"_seconds", "seconds"}, {"_bytes", "bytes"}, {"_ratio", "ratio"}, {"_percent", "percent"},
}

// metricKind infers what a series is and the unit of its values from its name, as Prometheus' translation of OTLP names
// writes them: _total is a counter, a histogram's _bucket, _sum and _count series are its buckets (each a count) and two
// counters, a series with a quantile label is a summary's, and anything else is taken for a gauge. The unit is the suffix
// before those, where it is one Prometheus writes (a _count and a _bucket count observations, whatever the histogram
// measures). It is read from the name only, never from the store's metadata, so a name that does not follow the convention
// is told wrong; a series with no name (what a PromQL aggregation returns) is unknown.
func metricKind(name string, labels map[string]string) (kind, unit string) {
	if name == "" {
		return KindUnknown, ""
	}
	base := name
	switch {
	case strings.HasSuffix(name, "_bucket"):
		return KindHistogram, ""
	case strings.HasSuffix(name, "_count"):
		return KindCounter, ""
	case strings.HasSuffix(name, "_total"):
		kind, base = KindCounter, strings.TrimSuffix(name, "_total")
	case strings.HasSuffix(name, "_sum"):
		kind, base = KindCounter, strings.TrimSuffix(name, "_sum")
	case labels["quantile"] != "":
		kind = KindSummary
	default:
		kind = KindGauge
	}
	for _, u := range unitSuffixes {
		if strings.HasSuffix(base, u.suffix) {
			return kind, u.unit
		}
	}
	return kind, ""
}

// increase is how much a counter's points rose over them, a fall being taken for a restart from zero (as PromQL's increase
// does, without its extrapolation to the edges of the range). It is nil with fewer than two points.
func increase(points []Point) *float64 {
	if len(points) < 2 {
		return nil
	}
	var sum float64
	for i := 1; i < len(points); i++ {
		d := points[i][1] - points[i-1][1]
		if d < 0 {
			d = points[i][1]
		}
		sum += d
	}
	return &sum
}
