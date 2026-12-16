package fusionapi

// Coverage says, for each part of a fused read, which of four things an empty or short part means: that nothing happened
// (read in full, nothing there), that it was not read at all, that what was read was cut, or that a source stopped
// reporting inside the window. An empty list never has to stand for all four.

// The values of Fused.Coverage, beside the Sources values a part that was not read has (not requested, not allowed,
// unavailable, error).
const (
	// CoverageComplete: read in full over its window; what is there is all there was.
	CoverageComplete = "complete"
	// CoverageNothing: read in full over its window, and there was nothing: nothing happened, as far as the store knows.
	CoverageNothing = "nothing_found"
	// CoverageCut: what is there is part of what there was: a cap left some out, or the store had more further back
	// (the part says where and how much).
	CoverageCut = "cut"
	// CoverageStopped: a source of the part stopped reporting inside the window (the part says which and when), so the
	// absence of anything after that proves nothing.
	CoverageStopped = "stopped"
)

// coverage fills f.Coverage for the parts that were asked for.
func coverage(f *Fused) {
	cov := map[string]string{}
	state := func(key string, read bool, found, cut, stopped bool) {
		if st := f.Sources[key]; st != "" && st != SourceOK {
			cov[key] = st
			return
		}
		if !read {
			return
		}
		switch {
		case stopped:
			cov[key] = CoverageStopped
		case cut:
			cov[key] = CoverageCut
		case found:
			cov[key] = CoverageComplete
		default:
			cov[key] = CoverageNothing
		}
	}
	if _, asked := f.Sources[SignalLogs]; asked {
		state(SignalLogs, true, f.Logs.Total > 0, f.Logs.Truncated, false)
	}
	if _, asked := f.Sources[SourceContextLogs]; asked {
		found, cut, stopped := false, false, false
		for _, r := range f.Resources {
			if s := r.LogsSource; s != nil {
				found = found || s.Read > 0
				cut = cut || s.More || s.Dropped > 0
				stopped = stopped || s.SilentSince != nil
			}
		}
		state(SourceContextLogs, true, found, cut, stopped)
	}
	if sl := f.SystemLogs; sl != nil || f.Sources[SourceSystemLogs] != "" {
		found, cut, stopped := false, false, false
		if sl != nil {
			found, cut = len(sl.Entries) > 0 || len(sl.Kernel) > 0, sl.Truncated || sl.KernelTruncated
			for _, s := range sl.Sources {
				stopped = stopped || s.SilentSince != nil
			}
		}
		state(SourceSystemLogs, sl != nil, found, cut, stopped)
	}
	if ev := f.K8sEvents; ev != nil || f.Sources[SourceK8sEvents] != "" {
		found, cut := false, false
		if ev != nil {
			found, cut = len(ev.Entries) > 0, ev.Truncated || ev.Scope.ReadFrom != nil
		}
		state(SourceK8sEvents, ev != nil, found, cut, false)
	}
	if m := f.Measures; m != nil || f.Sources[SourceMeasures] != "" {
		found, cut, stopped := false, false, false
		if m != nil {
			cut, stopped = len(m.Truncated) > 0, len(m.Silent) > 0
			for _, ms := range m.all() {
				for _, s := range ms.Series {
					found = true
					stopped = stopped || s.EndedAt != nil
				}
			}
		}
		state(SourceMeasures, m != nil, found, cut, stopped)
	}
	if len(cov) > 0 {
		f.Coverage = cov
	}
}

// all is every measure of every place.
func (m *FusedMeasures) all() []Measure {
	var out []Measure
	for _, p := range m.Services {
		out = append(out, p.Measures...)
	}
	for _, p := range m.Pods {
		out = append(out, p.Measures...)
	}
	for _, p := range m.Workloads {
		out = append(out, p.Measures...)
	}
	for _, p := range m.Nodes {
		out = append(out, p.Measures...)
	}
	for _, p := range m.Clusters {
		out = append(out, p.Measures...)
	}
	for _, p := range m.Links {
		out = append(out, p.Measures...)
	}
	return out
}
