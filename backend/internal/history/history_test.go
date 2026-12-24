package history

import (
	"strings"
	"testing"
	"time"

	"ikhnos/internal/model"
	"ikhnos/internal/store"
)

var t0 = time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)

func cluster(id, name string) model.Cluster {
	return model.Cluster{ID: id, Name: name, Status: "healthy", Version: "v1.30.5"}
}
func node(id, cl, name, status string) model.Node {
	return model.Node{ID: id, ClusterID: cl, Name: name, Status: model.Status(status), Role: "worker", Kind: "vm"}
}
func svc(id, cl, name string, replicas int32, nodes ...string) model.Service {
	return model.Service{ID: id, ClusterID: cl, Name: name, Namespace: "shop", Kind: "Deployment", Replicas: replicas, ReadyReplicas: replicas, Status: "healthy", Image: "img:1", NodeIDs: nodes}
}
func topo(cs []model.Cluster, ns []model.Node, ss []model.Service, ds ...model.Dependency) model.Topology {
	return model.Topology{Clusters: cs, Nodes: ns, Services: ss, Dependencies: ds}
}
func kinds(evs []store.Event) string {
	var k []string
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

func TestNoPreviousSnapshotMeansNoEvents(t *testing.T) {
	d := NewDiffer()
	if evs := d.Diff(nil, topo([]model.Cluster{cluster("c1", "a")}, nil, nil), t0); len(evs) != 0 {
		t.Fatalf("the first snapshot has nothing to compare with: %v", evs)
	}
}

func TestIdenticalTopologiesProduceNothing(t *testing.T) {
	a := topo([]model.Cluster{cluster("c1", "a")}, []model.Node{node("n1", "c1", "n1", "healthy")}, []model.Service{svc("s1", "c1", "api", 2, "n1")})
	if evs := NewDiffer().Diff(&a, a, t0); len(evs) != 0 {
		t.Fatalf("unexpected events: %v", kinds(evs))
	}
}

func TestScalingNamesTheCause(t *testing.T) {
	a := topo([]model.Cluster{cluster("c1", "a")}, nil, []model.Service{svc("s1", "c1", "api", 2), svc("s2", "c1", "db", 1)})
	b := topo([]model.Cluster{cluster("c1", "a")}, nil, []model.Service{svc("s1", "c1", "api", 4), svc("s2", "c1", "db", 3)})
	b.Services[0].Autoscaler = &model.Autoscaler{Min: 2, Max: 8}
	evs := NewDiffer().Diff(&a, b, t0)
	if len(evs) != 2 || evs[0].Kind != "service-scaled" {
		t.Fatalf("got %v", kinds(evs))
	}
	if !strings.Contains(evs[0].Detail, "2 → 4") || !strings.Contains(evs[0].Cause, "autoscaler (2–8)") {
		t.Fatalf("autoscaled: %+v", evs[0])
	}
	if !strings.Contains(evs[1].Cause, "no autoscaler") {
		t.Fatalf("a manual scale must not be blamed on an autoscaler: %+v", evs[1])
	}
}

func TestMigrationBetweenClustersIsOneEventNotTwo(t *testing.T) {
	cs := []model.Cluster{cluster("c1", "athens"), cluster("c2", "patras")}
	a := topo(cs, nil, []model.Service{svc("s-a", "c1", "mqtt", 1)})
	b := topo(cs, nil, []model.Service{svc("s-b", "c2", "mqtt", 1)})
	evs := NewDiffer().Diff(&a, b, t0)
	if len(evs) != 1 || evs[0].Kind != "service-migrated" || !strings.Contains(evs[0].Detail, "from athens to patras") {
		t.Fatalf("got %v %+v", kinds(evs), evs)
	}
}

func TestMigrationSpanningTwoComparisonsIsStillRecognised(t *testing.T) {
	cs := []model.Cluster{cluster("c1", "athens"), cluster("c2", "patras")}
	d := NewDiffer()
	a := topo(cs, nil, []model.Service{svc("s-a", "c1", "mqtt", 1)})
	mid := topo(cs, nil, nil)
	end := topo(cs, nil, []model.Service{svc("s-b", "c2", "mqtt", 1)})
	if evs := d.Diff(&a, mid, t0); kinds(evs) != "service-removed" {
		t.Fatalf("removal: %v", kinds(evs))
	}
	evs := d.Diff(&mid, end, t0.Add(10*time.Minute))
	if len(evs) != 1 || evs[0].Kind != "service-migrated" {
		t.Fatalf("the arrival is the second half of a move: %v", kinds(evs))
	}
	// an hour and a half later it is a fresh start, not a move
	d2 := NewDiffer()
	d2.Diff(&a, mid, t0)
	if evs := d2.Diff(&mid, end, t0.Add(90*time.Minute)); kinds(evs) != "service-added" {
		t.Fatalf("too old to be a move: %v", kinds(evs))
	}
}

// The same namespace/name/kind is a different service in each cluster. Two clusters losing theirs in one interval used to be one
// removal, because what disappeared was kept by namespace/name/kind alone and the second overwrote the first.
func TestTheSameServiceGoneFromTwoClustersIsTwoRemovals(t *testing.T) {
	cs := []model.Cluster{cluster("c1", "athens"), cluster("c2", "patras"), cluster("c3", "volos")}
	a := topo(cs, nil, []model.Service{svc("s-a", "c1", "api", 1), svc("s-b", "c2", "api", 1)})
	none := topo(cs, nil, nil)
	evs := NewDiffer().Diff(&a, none, t0)
	if kinds(evs) != "service-removed,service-removed" || evs[0].ClusterID != "c1" || evs[1].ClusterID != "c2" {
		t.Fatalf("got %v %+v", kinds(evs), evs)
	}

	// One of the two arriving in a third cluster is a move from one of them, and the other is still a removal.
	moved := topo(cs, nil, []model.Service{svc("s-c", "c3", "api", 1)})
	evs = NewDiffer().Diff(&a, moved, t0)
	if kinds(evs) != "service-migrated,service-removed" || evs[0].ClusterID != "c3" || !strings.Contains(evs[0].Detail, "from athens to volos") || evs[1].ClusterID != "c2" {
		t.Fatalf("got %v %+v", kinds(evs), evs)
	}

	// Across two comparisons, each removal is the first half of at most one move.
	d := NewDiffer()
	d.Diff(&a, none, t0)
	one := topo(cs, nil, []model.Service{svc("s-c", "c3", "api", 1)})
	if evs := d.Diff(&none, one, t0.Add(10*time.Minute)); kinds(evs) != "service-migrated" || !strings.Contains(evs[0].Detail, "from athens to volos") {
		t.Fatalf("first arrival: %v %+v", kinds(evs), evs)
	}
	// The second removal is still remembered, so the service coming back to patras is a return, not a move from athens.
	two := topo(cs, nil, []model.Service{svc("s-c", "c3", "api", 1), svc("s-b", "c2", "api", 1)})
	if evs := d.Diff(&one, two, t0.Add(20*time.Minute)); kinds(evs) != "service-added" {
		t.Fatalf("a return to the cluster it left: %v %+v", kinds(evs), evs)
	}
	if len(d.recent) != 0 {
		t.Fatalf("both removals were accounted for, but %v is still remembered", d.recent)
	}
}

func TestReschedulingBlamesTheNodeThatLeft(t *testing.T) {
	cs := []model.Cluster{cluster("c1", "a")}
	a := topo(cs, []model.Node{node("n1", "c1", "worker-1", "healthy"), node("n2", "c1", "worker-2", "healthy")}, []model.Service{svc("s1", "c1", "api", 1, "n1")})
	b := topo(cs, []model.Node{node("n1", "c1", "worker-1", "degraded"), node("n2", "c1", "worker-2", "healthy")}, []model.Service{svc("s1", "c1", "api", 1, "n2")})
	evs := NewDiffer().Diff(&a, b, t0)
	if kinds(evs) != "node-status,service-rescheduled" {
		t.Fatalf("got %v", kinds(evs))
	}
	if !strings.Contains(evs[1].Cause, "worker-1") || evs[0].Severity != "warning" {
		t.Fatalf("%+v %+v", evs[0], evs[1])
	}
}

func TestNewClusterIsOneEventNotOnePerChild(t *testing.T) {
	a := topo([]model.Cluster{cluster("c1", "a")}, nil, nil)
	b := topo([]model.Cluster{cluster("c1", "a"), cluster("c2", "edge-volos")},
		[]model.Node{node("n1", "c2", "n1", "healthy")}, []model.Service{svc("s1", "c2", "api", 1), svc("s2", "c2", "db", 1)})
	evs := NewDiffer().Diff(&a, b, t0)
	if len(evs) != 1 || evs[0].Kind != "cluster-added" || !strings.Contains(evs[0].Detail, "1 node and 2 services") {
		t.Fatalf("%v %+v", kinds(evs), evs)
	}
	c := topo([]model.Cluster{cluster("c1", "a")}, nil, nil)
	evs = NewDiffer().Diff(&b, c, t0)
	if len(evs) != 1 || evs[0].Kind != "cluster-removed" || evs[0].Severity != "warning" {
		t.Fatalf("%v", kinds(evs))
	}
}

func TestAgentGoingQuietIsReportedOnceAtClusterLevel(t *testing.T) {
	a := topo([]model.Cluster{cluster("c1", "a")}, []model.Node{node("n1", "c1", "n1", "healthy")}, []model.Service{svc("s1", "c1", "api", 1)})
	b := topo([]model.Cluster{cluster("c1", "a")}, []model.Node{node("n1", "c1", "n1", "healthy")}, []model.Service{svc("s1", "c1", "api", 1)})
	b.Clusters[0].Stale, b.Nodes[0].Stale, b.Services[0].Stale = true, true, true
	evs := NewDiffer().Diff(&a, b, t0)
	if kinds(evs) != "cluster-unreachable" {
		t.Fatalf("stale records are not changes: %v", kinds(evs))
	}
	if kinds(NewDiffer().Diff(&b, a, t0)) != "cluster-reachable" {
		t.Fatal("recovery")
	}
}

func TestObservedDependenciesAppearAndGoQuiet(t *testing.T) {
	cs := []model.Cluster{cluster("c1", "a"), cluster("c2", "b")}
	ss := []model.Service{svc("s1", "c1", "web", 1), svc("s2", "c2", "api", 1)}
	dep := model.Dependency{ID: "d1", From: "s1", FromKind: "service", To: "s2", ToKind: "service", Sources: []model.DependencySource{"observed"}, Protocol: "TCP", Port: 8080, CrossCluster: true}
	a := topo(cs, nil, ss)
	b := topo(cs, nil, ss, dep)
	evs := NewDiffer().Diff(&a, b, t0)
	if len(evs) != 1 || evs[0].Kind != "dependency-seen" || evs[0].Severity != "notice" || !strings.Contains(evs[0].Detail, "web → api (TCP 8080)") {
		t.Fatalf("%+v", evs)
	}
	stale := dep
	stale.Stale = true
	c := topo(cs, nil, ss, stale)
	if kinds(NewDiffer().Diff(&b, c, t0)) != "dependency-quiet" {
		t.Fatal("quiet")
	}
	// Dated when its traffic was last seen, with when it was noticed.
	stale.LastSeen = t0.Add(-12 * time.Minute).Format(time.RFC3339)
	if evs := NewDiffer().Diff(&b, topo(cs, nil, ss, stale), t0); len(evs) != 1 || !evs[0].At.Equal(t0.Add(-12*time.Minute)) ||
		!strings.Contains(evs[0].Detail, "(12m0s later)") {
		t.Fatalf("quiet, dated: %+v", evs)
	}
	// noise and declared-only links are not news
	noisy := dep
	noisy.Noise = "dns"
	if evs := NewDiffer().Diff(&a, topo(cs, nil, ss, noisy), t0); len(evs) != 0 {
		t.Fatalf("noise: %v", kinds(evs))
	}
}

func TestImageAndRestartsAndStatus(t *testing.T) {
	cs := []model.Cluster{cluster("c1", "a")}
	a := topo(cs, nil, []model.Service{svc("s1", "c1", "api", 2)})
	s := svc("s1", "c1", "api", 2)
	s.Image, s.Restarts, s.Status, s.ReadyReplicas = "img:2", 5, "degraded", 1
	evs := NewDiffer().Diff(&a, topo(cs, nil, []model.Service{s}), t0)
	if kinds(evs) != "service-image,service-status,service-restarts" {
		t.Fatalf("%v", kinds(evs))
	}
}

func TestAFloodOfChangesIsCapped(t *testing.T) {
	cs := []model.Cluster{cluster("c1", "a")}
	var many []model.Service
	for i := 0; i < 500; i++ {
		many = append(many, svc("s"+string(rune('a'+i%26))+strings.Repeat("x", i/26), "c1", "w", 1))
	}
	a := topo(cs, nil, nil)
	b := topo(cs, nil, many)
	evs := NewDiffer().Diff(&a, b, t0)
	if len(evs) != maxEventsPerDiff+1 || evs[len(evs)-1].Kind != "many-changes" {
		t.Fatalf("got %d events, last %s", len(evs), evs[len(evs)-1].Kind)
	}
}

func TestEncodeDecodeAndFingerprint(t *testing.T) {
	a := topo([]model.Cluster{cluster("c1", "a")}, nil, []model.Service{svc("s1", "c1", "api", 2)})
	a.Services[0].Labels = map[string]string{"big": "label"}
	a.Services[0].Evidence = map[string]model.Evidence{"x": {Signal: "y"}}
	c := Compact(a)
	if c.Services[0].Labels != nil || c.Services[0].Evidence != nil {
		t.Fatal("compact keeps only what a snapshot needs")
	}
	data, fp, err := Encode(c)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(data)
	if err != nil || len(back.Services) != 1 || back.Services[0].Name != "api" {
		t.Fatalf("%v %+v", err, back)
	}
	// volatile fields do not change the fingerprint; real changes do
	b := c
	b.Services = append([]model.Service{}, c.Services...)
	b.Services[0].LastSeen = "later"
	if Fingerprint(b) != fp {
		t.Fatal("a newer last-seen stamp is not a change")
	}
	b.Services[0].Replicas = 9
	if Fingerprint(b) == fp {
		t.Fatal("a scale is a change")
	}
	if _, err := Decode([]byte("not gzip")); err == nil {
		t.Fatal("garbage must not decode")
	}
}

func TestRetentionThinsOldSnapshots(t *testing.T) {
	now := t0
	var pts []store.HistoryPoint
	// every 10 minutes for 10 days
	for i := 0; i < 10*24*6; i++ {
		pts = append(pts, store.HistoryPoint{At: now.Add(-time.Duration(i) * 10 * time.Minute), Bytes: 100})
	}
	// oldest first as the store returns them
	for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
		pts[i], pts[j] = pts[j], pts[i]
	}
	del := Retention(pts, now, 30, 0)
	gone := map[time.Time]bool{}
	for _, d := range del {
		gone[d] = true
	}
	last24, hourly := 0, map[string]int{}
	for _, p := range pts {
		if gone[p.At] {
			continue
		}
		age := now.Sub(p.At)
		if age <= 24*time.Hour {
			last24++
		} else if age <= 7*24*time.Hour {
			hourly[p.At.Format("2006-01-02T15")]++
		}
	}
	if last24 != 24*6+1 && last24 != 24*6 {
		t.Fatalf("everything from the last day is kept, got %d", last24)
	}
	for h, n := range hourly {
		if n != 1 {
			t.Fatalf("hour %s keeps %d snapshots", h, n)
		}
	}
	if gone[pts[len(pts)-1].At] {
		t.Fatal("the newest snapshot is never deleted")
	}
	// beyond retention everything goes
	old := []store.HistoryPoint{{At: now.Add(-40 * 24 * time.Hour), Bytes: 1}, {At: now, Bytes: 1}}
	if d := Retention(old, now, 30, 0); len(d) != 1 || !d[0].Equal(old[0].At) {
		t.Fatalf("%v", d)
	}
	// a size cap deletes the oldest first, never the newest
	small := []store.HistoryPoint{{At: now.Add(-3 * time.Hour), Bytes: 60}, {At: now.Add(-2 * time.Hour), Bytes: 60}, {At: now, Bytes: 60}}
	if d := Retention(small, now, 30, 100); len(d) != 2 || !d[0].Equal(small[0].At) || !d[1].Equal(small[1].At) {
		t.Fatalf("%v", d)
	}
}

func TestRates(t *testing.T) {
	s := []Sample{
		{At: t0, Bytes: map[string]uint64{"d1": 1000}},
		{At: t0.Add(60 * time.Second), Bytes: map[string]uint64{"d1": 7000}},          // 100 B/s
		{At: t0.Add(61 * time.Second), Bytes: map[string]uint64{"d1": 7000 + 5000}},   // a burst right after an event snapshot: not a peak
		{At: t0.Add(121 * time.Second), Bytes: map[string]uint64{"d1": 3, "d2": 600}}, // counter reset for d1; d2 is new
	}
	got := map[string]Rate{}
	for _, r := range Rates(s) {
		got[r.ID] = r
	}
	d1 := got["d1"]
	// 6000 + 5000 + 3 bytes over 121 s
	if d1.AvgBps < 90 || d1.AvgBps > 92 {
		t.Fatalf("avg %v", d1.AvgBps)
	}
	if d1.PeakBps < 99 || d1.PeakBps > 101 {
		t.Fatalf("peak %v (the 1 s interval must not count)", d1.PeakBps)
	}
	if got["d2"].AvgBps < 4.9 || got["d2"].AvgBps > 5.1 {
		t.Fatalf("d2 %v", got["d2"])
	}
	if len(Rates(nil)) != 0 || len(Rates(s[:1])) != 0 {
		t.Fatal("fewer than two samples has no rate")
	}
}

func TestCompactDoesNotKeepWhetherALinkIsMovingRightNow(t *testing.T) {
	a := topo(nil, nil, nil)
	a.Dependencies = []model.Dependency{{ID: "d1", Idle: true}}
	if !a.Dependencies[0].Idle {
		t.Fatal("setup")
	}
	if Compact(a).Dependencies[0].Idle {
		t.Fatal("idle is the clock's, like state: recording it would make a new version every half minute")
	}
	if !a.Dependencies[0].Idle {
		t.Fatal("compacting must not change what it was given")
	}
}

func revised(edit func(p, s *model.Service)) []store.Event {
	cs := []model.Cluster{cluster("c1", "a")}
	p, s := svc("s1", "c1", "cart", 2), svc("s1", "c1", "cart", 2)
	p.Images, s.Images = []string{"img:1", "envoy:1"}, []string{"img:1", "envoy:1"}
	p.CPURequestM, s.CPURequestM, p.MemLimitMi, s.MemLimitMi = 100, 100, 512, 512
	tr := model.TemplateRevision{Generation: 3, KeyID: "k1", EnvNames: "en", EnvValues: "ev", EnvCount: 4, ConfigSources: "cs", ConfigCount: 1, Annotations: "an", Other: "ot"}
	pt, st := tr, tr
	p.Template, s.Template = &pt, &st
	edit(&p, &s)
	a, b := topo(cs, nil, []model.Service{p}), topo(cs, nil, []model.Service{s})
	return NewDiffer().Diff(&a, b, t0)
}

func revisionDetail(t *testing.T, evs []store.Event) string {
	t.Helper()
	for _, e := range evs {
		if e.Kind == "service-revision" {
			return e.Detail
		}
	}
	return ""
}

func TestARevisionSaysWhatChanged(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(p, s *model.Service)
		want string // the detail of the service-revision event, "" for none
	}{
		{"nothing", func(p, s *model.Service) {}, ""},
		{"resources", func(p, s *model.Service) { s.CPURequestM, s.MemLimitMi = 1500, 256 }, "cart: CPU request 100m → 1500m; memory limit 512Mi → 256Mi"},
		{"a limit removed", func(p, s *model.Service) { s.MemLimitMi = 0 }, "cart: memory limit 512Mi → none"},
		{"a sidecar's image", func(p, s *model.Service) { s.Images = []string{"img:1", "envoy:2"} }, "cart: other container images envoy:1 → envoy:2"},
		// The first image is the service-image event's, never told twice.
		{"the first image", func(p, s *model.Service) { s.Image, s.Images = "img:2", []string{"img:2", "envoy:1"} }, ""},
		{"readings from before the images were kept", func(p, s *model.Service) { p.Images = nil }, ""},
		{"the node selector", func(p, s *model.Service) { s.NodeSelector = map[string]string{"zone": "b"} }, "cart: node selector none → zone=b"},
		{"tolerations", func(p, s *model.Service) { p.Tolerations = []string{"gpu"} }, "cart: tolerations gpu → none"},
		{"a value", func(p, s *model.Service) { s.Template.Generation, s.Template.EnvValues = 4, "ev2" }, "cart: an environment variable's value or source changed"},
		{"a variable added", func(p, s *model.Service) {
			s.Template.Generation, s.Template.EnvNames, s.Template.EnvValues, s.Template.EnvCount = 4, "en2", "ev2", 5
		}, "cart: environment variables added or removed (4 → 5)"},
		{"config and the rest", func(p, s *model.Service) {
			s.Template.Generation, s.Template.ConfigSources, s.Template.ConfigCount, s.Template.Other = 4, "cs2", 2, "ot2"
		}, "cart: the ConfigMaps and Secrets it reads changed (1 → 2); another part of its pod template changed (a command, a probe, a port, a volume, an init container or similar)"},
		{"an annotation", func(p, s *model.Service) { s.Template.Generation, s.Template.Annotations = 4, "an2" },
			"cart: a pod-template annotation changed (Helm and similar tools change one when a config file the pods read changes)"},
		// A hash that changes while the generation does not is the same template read differently.
		{"a hash alone", func(p, s *model.Service) { s.Template.Other, s.Template.EnvValues = "ot2", "ev2" }, ""},
		{"the agent restarted", func(p, s *model.Service) { s.Template.KeyID, s.Template.Other = "k2", "ot2" }, ""},
		{"the agent restarted while the spec changed", func(p, s *model.Service) { s.Template.KeyID, s.Template.Generation, s.Template.Other = "k2", 4, "ot2" },
			"cart: its definition changed, and what changed cannot be told: its agent restarted with a new key in between"},
		{"the agent restarted while it scaled", func(p, s *model.Service) { s.Template.KeyID, s.Template.Generation, s.Replicas = "k2", 4, 3 }, ""},
		// A version read back from the graph keeps no hashes.
		{"no hashes before", func(p, s *model.Service) {
			p.Template.KeyID, p.Template.Other, s.Template.Generation, s.Template.Other = "", "", 4, "ot2"
		}, "cart: its definition changed, and what changed cannot be told: the reading before is the server's own record (the server restarted), which keeps no details"},
		// A rollout that brings back a template the cluster had before (a rollback, or the same change applied again) brings
		// its own restart time: earlier, or none. It is no restart.
		{"a rollback", func(p, s *model.Service) {
			p.Template.RestartedAt, p.Template.EnvCount, p.Template.EnvNames = "2026-12-20T10:00:00Z", 10, "en10"
			s.Template.Generation, s.Template.RestartedAt, s.Template.EnvCount, s.Template.EnvNames, s.Template.EnvValues = 4, "2026-12-20T09:00:00Z", 7, "en7", "ev7"
		}, "cart: " + backPart + "; environment variables added or removed (10 → 7)"},
		{"an earlier template that had no restart time", func(p, s *model.Service) {
			p.Template.RestartedAt = "2026-12-20T10:00:00Z"
			s.Template.Generation, s.Template.EnvValues = 4, "ev2"
		}, "cart: " + backPart + "; an environment variable's value or source changed"},
		// A later restart time with other changes is an earlier template brought back again (it was restarted then): what
		// changed is said, and no restart.
		{"a template brought back again", func(p, s *model.Service) {
			p.Template.RestartedAt = "2026-12-20T09:00:00Z"
			s.Template.Generation, s.Template.RestartedAt, s.Template.EnvCount, s.Template.EnvNames, s.Template.EnvValues = 4, "2026-12-20T10:00:00Z", 7, "en7", "ev7"
		}, "cart: environment variables added or removed (4 → 7)"},
		{"a restart time across an agent restart", func(p, s *model.Service) {
			s.Template.Generation, s.Template.KeyID, s.Template.EnvNames, s.Template.RestartedAt = 4, "k2", "x", "2026-12-20T10:00:00Z"
		}, "cart: its pods were replaced: a kubectl rollout restart, or an earlier pod template brought back again; " +
			"what else changed in its pod template cannot be told: its agent restarted with a new key in between"},
		// Scaled to zero: its generation moves for its replicas, and nothing of its template.
		{"scaled to zero", func(p, s *model.Service) { s.Replicas, s.Template.Generation = 0, 4 }, ""},
		{"scaled to zero across an agent restart", func(p, s *model.Service) { s.Replicas, s.Template.Generation, s.Template.KeyID = 0, 4, "k2" }, ""},
		{"an agent that predates it", func(p, s *model.Service) { p.Template = nil; s.Template.Generation = 4 }, ""},
		{"a rollout restart", func(p, s *model.Service) { s.Template.Generation, s.Template.RestartedAt = 4, "2026-12-20T10:00:00Z" }, "cart: " + restartedPart},
	} {
		evs := revised(tc.edit)
		if got := revisionDetail(t, evs); got != tc.want {
			t.Errorf("%s: detail %q, want %q (events %s)", tc.name, got, tc.want, kinds(evs))
		}
	}
	evs := revised(func(p, s *model.Service) { s.Template.Generation, s.Template.RestartedAt = 4, "2026-12-20T10:00:00Z" })
	if len(evs) != 1 || evs[0].Cause != "rollout restart" || evs[0].Severity != store.SeverityNotice || evs[0].TargetID != "s1" {
		t.Errorf("a rollout restart: %+v", evs)
	}
	evs = revised(func(p, s *model.Service) {
		s.Image, s.Images, s.CPURequestM = "img:2", []string{"img:2", "envoy:1"}, 200
	})
	if kinds(evs) != "service-image,service-revision" || evs[1].Cause != "rollout" {
		t.Errorf("a new image with new resources: %s %+v", kinds(evs), evs)
	}
}
