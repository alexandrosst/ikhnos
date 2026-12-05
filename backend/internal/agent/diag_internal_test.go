package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	ikhnosv1 "ikhnos/gen/ikhnosv1"
	"ikhnos/internal/agent/collect"
	"ikhnos/internal/flow"
	"ikhnos/internal/probe"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestSplitSyncKeepsSmallPicturesWholeAndChunksLargeOnes(t *testing.T) {
	small := &ikhnosv1.Sync{Seq: 3, Full: true, Cluster: &ikhnosv1.ClusterFacts{Uid: "u"}, Workloads: []*ikhnosv1.WorkloadFacts{{Key: "a"}}}
	if got := splitSync(small, 1<<20); len(got) != 1 || got[0] != small || got[0].ChunkTotal != 0 || got[0].SyncId != "" {
		t.Fatalf("a small picture must be sent as it is: %+v", got)
	}

	big := &ikhnosv1.Sync{Seq: 7, Full: true, Cluster: &ikhnosv1.ClusterFacts{Uid: "u", Version: "v1.30"}, Modules: []*ikhnosv1.ModuleStatus{{Name: "m"}}}
	for i := 0; i < 20; i++ {
		big.Nodes = append(big.Nodes, &ikhnosv1.NodeFacts{Key: fmt.Sprint("n", i), Name: fmt.Sprint("n", i)})
	}
	for i := 0; i < 60000; i++ {
		big.Workloads = append(big.Workloads, &ikhnosv1.WorkloadFacts{Key: fmt.Sprintf("ns%d/Deployment/w%d", i%50, i), Name: fmt.Sprint("w", i), Namespace: fmt.Sprint("ns", i%50), Kind: "Deployment",
			Labels: map[string]string{"app": fmt.Sprint("w", i), "tier": "backend"}})
	}
	for i := 0; i < 500; i++ {
		big.DeletedWorkloads = append(big.DeletedWorkloads, fmt.Sprint("gone", i))
	}
	chunks := splitSync(big, ChunkBytes)
	if len(chunks) < 3 || len(chunks) > maxChunks {
		t.Fatalf("%d chunks", len(chunks))
	}
	var nodes, workloads, deleted int
	for i, c := range chunks {
		if int(c.ChunkIndex) != i || int(c.ChunkTotal) != len(chunks) || c.SyncId == "" || c.SyncId != chunks[0].SyncId || c.Seq != 7 || !c.Full {
			t.Fatalf("chunk %d: index %d total %d id %q seq %d full %v", i, c.ChunkIndex, c.ChunkTotal, c.SyncId, c.Seq, c.Full)
		}
		if (i == 0) != (c.Cluster != nil) || (i > 0 && len(c.Modules) > 0) {
			t.Fatalf("chunk %d: cluster facts and modules belong in the first chunk only", i)
		}
		if n := proto.Size(c); n > ChunkBytes+64<<10 {
			t.Fatalf("chunk %d is %d bytes for a limit of %d", i, n, ChunkBytes)
		}
		nodes, workloads, deleted = nodes+len(c.Nodes), workloads+len(c.Workloads), deleted+len(c.DeletedWorkloads)
	}
	if nodes != 20 || workloads != 60000 || deleted != 500 {
		t.Fatalf("the chunks carry %d nodes, %d workloads, %d deletions", nodes, workloads, deleted)
	}
	if len(splitSync(big, 0)) != 1 {
		t.Fatal("a zero limit means no chunking")
	}
	// A second picture gets a different id, so the server cannot mix the two.
	if again := splitSync(big, ChunkBytes); again[0].SyncId == chunks[0].SyncId {
		t.Fatal("two pictures share an id")
	}
}

func TestOverridesCanOnlyNarrow(t *testing.T) {
	for installed := 0; installed <= 2; installed++ {
		for approved := 0; approved <= 4; approved++ {
			o := resolveOverrides(&ikhnosv1.Config{ApprovedAccessTier: uint32(approved)}, installed)
			if o.tier > installed || o.tier > approved {
				t.Fatalf("installed %d, approved %d: collects at %d", installed, approved, o.tier)
			}
			if (approved > installed) != (len(o.ignored) > 0) {
				t.Fatalf("installed %d, approved %d: ignored %v", installed, approved, o.ignored)
			}
		}
	}
	o := resolveOverrides(&ikhnosv1.Config{ApprovedAccessTier: 2,
		PausedCollectors:   []string{"flow", "cameras", "flow", "measure"},
		ExcludedNamespaces: []string{"shop", "Bad_Name", "kube-system", "batch", "shop"}}, 2)
	if o.tier != 2 || len(o.paused) != 2 || !o.paused["flow"] || !o.paused["measure"] || strings.Join(o.excluded, ",") != "batch,shop" {
		t.Fatalf("resolved: %+v", o)
	}
	if len(o.ignored) != 3 { // cameras, Bad_Name, kube-system
		t.Fatalf("ignored: %v", o.ignored)
	}
	// Nothing pushed means nothing paused and nothing excluded: an empty Config restores what the install allows.
	if o := resolveOverrides(&ikhnosv1.Config{ApprovedAccessTier: 1}, 2); len(o.paused) != 0 || len(o.excluded) != 0 || len(o.ignored) != 0 {
		t.Fatalf("empty overrides: %+v", o)
	}
}

func newTestRunner() *runner {
	return &runner{log: slog.Default(), probs: newProblemSet(), dg: newDiagState(), started: time.Now()}
}

func codesOf(r *runner) map[string]*ikhnosv1.Problem {
	out := map[string]*ikhnosv1.Problem{}
	for _, p := range r.probs.list() {
		out[p.Code] = p
	}
	return out
}

func TestDiagnosticsReportInstalledTelemetrySignals(t *testing.T) {
	r := newTestRunner()
	r.cfg.TelemetrySignals = []string{"traces", "energy"}
	d := r.diagnostics()
	if got := strings.Join(d.InstalledTelemetrySignals, ","); got != "energy,traces" {
		t.Fatalf("InstalledTelemetrySignals = %q, want sorted \"energy,traces\"", got)
	}

	// No telemetry configured: nil, not an empty-but-present slice, matching an agent older than this field.
	r2 := newTestRunner()
	if d2 := r2.diagnostics(); len(d2.InstalledTelemetrySignals) != 0 {
		t.Fatalf("InstalledTelemetrySignals = %v, want empty when no telemetry is configured", d2.InstalledTelemetrySignals)
	}
}

func TestDiagnosticsReportInstalledTelemetryConfig(t *testing.T) {
	r := newTestRunner()
	tracesPct := uint32(20)
	energySource := "bundle-kepler"
	r.cfg.TelemetryConfig = &TelemetryConfig{
		Destination:              "otel-collector.example:4317",
		RedactionEnabled:         true,
		ResourceDetectionEnabled: false,
		TracesSamplingPercentage: &tracesPct,
		EnergySource:             &energySource,
		// AcceleratorsSource left nil: accelerators is not enabled on this install.
	}
	d := r.diagnostics()
	cfg := d.InstalledTelemetryConfig
	if cfg == nil {
		t.Fatal("InstalledTelemetryConfig is nil, want it set from r.cfg.TelemetryConfig")
	}
	if cfg.ExportEndpoint != "otel-collector.example:4317" {
		t.Errorf("ExportEndpoint = %q, want the configured destination", cfg.ExportEndpoint)
	}
	if !cfg.RedactionEnabled {
		t.Error("RedactionEnabled = false, want true")
	}
	if cfg.ResourceDetectionEnabled {
		t.Error("ResourceDetectionEnabled = true, want false")
	}
	if cfg.TracesSamplingPercentage == nil || *cfg.TracesSamplingPercentage != 20 {
		t.Errorf("TracesSamplingPercentage = %v, want 20", cfg.TracesSamplingPercentage)
	}
	if cfg.EnergySource == nil || *cfg.EnergySource != "bundle-kepler" {
		t.Errorf("EnergySource = %v, want \"bundle-kepler\"", cfg.EnergySource)
	}
	if cfg.AcceleratorsSource != nil {
		t.Errorf("AcceleratorsSource = %v, want nil (accelerators not enabled)", *cfg.AcceleratorsSource)
	}

	// No telemetry configured at all: the whole sub-message is absent, not present with zero values.
	r2 := newTestRunner()
	if d2 := r2.diagnostics(); d2.InstalledTelemetryConfig != nil {
		t.Fatalf("InstalledTelemetryConfig = %v, want nil when no telemetry is configured", d2.InstalledTelemetryConfig)
	}
}

func TestSelfStatsReportsEffectiveIntervalsAndTheLastFlowBatch(t *testing.T) {
	r := newTestRunner()
	// Neither interval set: the chart's own defaults, exactly as collectorDiagnostics resolves them.
	s := r.selfStats()
	if s.ProbeIntervalSeconds != uint32(defaultProbeEvery.Seconds()) || s.FlowIntervalSeconds != uint32(defaultFlowEvery.Seconds()) {
		t.Fatalf("defaults: probe=%d flow=%d", s.ProbeIntervalSeconds, s.FlowIntervalSeconds)
	}
	if s.LastFlowBatchFlows != 0 || s.LastFlowBatchBytes != 0 {
		t.Fatalf("no batch sent yet: %+v", s)
	}
	if s.Goroutines == 0 {
		t.Fatalf("goroutines must be a real, nonzero count")
	}
	if s.RssBytes == 0 {
		t.Fatalf("rss_bytes must be a real, nonzero figure for a running process")
	}

	// Both intervals set by the chart: read straight through, never re-derived.
	r.cfg.ProbeInterval, r.cfg.FlowInterval = 90*time.Second, 10*time.Second
	s = r.selfStats()
	if s.ProbeIntervalSeconds != 90 || s.FlowIntervalSeconds != 10 {
		t.Fatalf("configured: probe=%d flow=%d", s.ProbeIntervalSeconds, s.FlowIntervalSeconds)
	}

	// The last flow batch this connection actually sent is read straight from dg, the same place
	// stream.go's flowTick case writes it.
	r.dg.mu.Lock()
	r.dg.lastFlowBatchFlows, r.dg.lastFlowBatchBytes = 42, 1337
	r.dg.mu.Unlock()
	s = r.selfStats()
	if s.LastFlowBatchFlows != 42 || s.LastFlowBatchBytes != 1337 {
		t.Fatalf("last flow batch: %+v", s)
	}
}

func TestProcessCPUSecondsIsPositiveAndMonotonicallyNonDecreasing(t *testing.T) {
	first := processCPUSeconds()
	if first < 0 {
		t.Fatalf("cpu seconds must never be negative: %v", first)
	}
	// Burn a little real CPU so the second reading is not just noise-level equal to the first.
	sum := 0
	for i := 0; i < 20_000_000; i++ {
		sum += i
	}
	_ = sum
	second := processCPUSeconds()
	if second < first {
		t.Fatalf("cpu seconds is a cumulative counter, it must never go backwards: %v then %v", first, second)
	}
}

func TestOverridesIgnoredAreReportedAndClearedWhenPutRight(t *testing.T) {
	r := newTestRunner()
	r.enforce(resolveOverrides(&ikhnosv1.Config{ApprovedAccessTier: 2}, 1))
	p := codesOf(r)[CodeOverrideIgnored]
	if p == nil || !strings.Contains(p.Message, "helm upgrade --reset-then-reuse-values") || p.Severity != ikhnosv1.Problem_INFO {
		t.Fatalf("problem = %v", p)
	}
	r.enforce(resolveOverrides(&ikhnosv1.Config{ApprovedAccessTier: 1}, 1))
	if codesOf(r)[CodeOverrideIgnored] != nil {
		t.Fatal("the problem stayed after the server pushed something the agent can honour")
	}
}

// Observed traffic is workload-level information. Below tier 2 the pipeline answers the collectors and takes nothing in, as when the server pauses
// it, so that nothing is held for a flush that never comes and the collectors slow down.
func TestTrafficIsNotTakenInBelowTierTwo(t *testing.T) {
	r := newTestRunner()
	r.cfg.Flows = flow.NewPipeline([]byte("flow-secret-0123456789abcdef0123"), func() *collect.Index { return nil }, nil)
	for _, c := range []struct {
		name   string
		cfg    *ikhnosv1.Config
		tier   int
		paused bool
	}{
		{"tier 1", &ikhnosv1.Config{ApprovedAccessTier: 1}, 2, true},
		{"tier 2", &ikhnosv1.Config{ApprovedAccessTier: 2}, 2, false},
		{"tier 2 narrowed by the chart to 1", &ikhnosv1.Config{ApprovedAccessTier: 2}, 1, true},
		{"tier 2, paused by the server", &ikhnosv1.Config{ApprovedAccessTier: 2, PausedCollectors: []string{collectorFlow}}, 2, true},
		{"tier 2 again", &ikhnosv1.Config{ApprovedAccessTier: 2}, 2, false},
	} {
		r.enforce(resolveOverrides(c.cfg, c.tier))
		if got := r.cfg.Flows.Aggregator.Paused(); got != c.paused {
			t.Errorf("%s: paused = %v, want %v", c.name, got, c.paused)
		}
	}
}

func TestStreamErrorsBecomeTypedProblems(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{status.Error(codes.ResourceExhausted, "this cluster's facts would exceed the server's limit for workloads (60000, at most 50000)"), CodeSyncTooLarge},
		{status.Error(codes.InvalidArgument, "a single sync may carry at most 5000 nodes"), CodeSyncTooLarge},
		{status.Error(codes.ResourceExhausted, "sending too fast"), CodeServerLimitsRefused},
		{status.Error(codes.InvalidArgument, "workload facts are malformed"), CodeServerLimitsRefused},
	}
	for _, c := range cases {
		r := newTestRunner()
		r.noteStreamError(c.err)
		if p := codesOf(r)[c.code]; p == nil || p.Severity != ikhnosv1.Problem_ERROR {
			t.Errorf("%v: %v", c.err, codesOf(r))
		}
	}
	r := newTestRunner()
	r.noteStreamError(status.Error(codes.Unavailable, "connection refused"))
	r.noteStreamError(fmt.Errorf("plain error"))
	if len(r.probs.list()) != 0 {
		t.Fatal("an ordinary connection failure is not a server refusal")
	}
}

func TestPanicsAreRecoveredCountedAndReported(t *testing.T) {
	r := newTestRunner()
	r.safely("worker", func() { panic("kaboom") })
	if r.panics.Load() != 1 {
		t.Fatal("not counted")
	}
	p := codesOf(r)[CodeInternalError]
	if p == nil || !strings.Contains(p.Message, "worker") || !strings.Contains(p.Message, "kaboom") || p.Severity != ikhnosv1.Problem_ERROR {
		t.Fatalf("problem = %v", p)
	}
}

// safelyReconnect exists because plain safely (above) was once used for stream()'s receive loop, certificate
// renewal, and connection-timing goroutines: a panic there was recovered and logged, same as here, but the
// goroutine then simply ended - leaving the agent looking healthy while quietly deaf to the server (receive
// loop), never renewing an expiring certificate again (certificate renewal), or stuck forever refusing to run
// another measurement round (connection timing, fixed separately in stream.go by unsticking measureBusy rather
// than reconnecting - a panic there doesn't need the whole connection torn down). This test is the regression
// guard for the mechanism itself: a panic must both raise the usual problem AND push an error other code can act
// on, not just be logged and forgotten.
func TestSafelyReconnectPushesAnErrorInsteadOfJustLoggingIt(t *testing.T) {
	r := newTestRunner()
	errs := make(chan error, 1)
	r.safelyReconnect("receive loop", func() { panic("kaboom") }, errs)

	if r.panics.Load() != 1 {
		t.Fatal("not counted")
	}
	p := codesOf(r)[CodeInternalError]
	if p == nil || !strings.Contains(p.Message, "receive loop") || !strings.Contains(p.Message, "kaboom") || p.Severity != ikhnosv1.Problem_ERROR {
		t.Fatalf("problem = %v", p)
	}
	select {
	case err := <-errs:
		if err == nil || !strings.Contains(err.Error(), "receive loop") || !strings.Contains(err.Error(), "kaboom") {
			t.Fatalf("error = %v", err)
		}
	default:
		t.Fatal("a panic must push an error for the caller to reconnect on, not just log one")
	}

	// A second panic while the channel from the first still hasn't been drained must not block forever: the
	// goroutine's own defer would hang, and nothing would ever drain it from outside a real connection either.
	done := make(chan struct{})
	go func() {
		r.safelyReconnect("receive loop", func() { panic("again") }, errs)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("safelyReconnect must not block when errs is already full")
	}
}

// The receive loop's failure used to be sent on recvErr with a blocking send. When the renewal goroutine's panic had already filled its
// one slot and stream() returned another way, nothing read it again, the loop never returned, and stream() waited for it for ever.
func TestTheReceiveLoopReturnsWhenAnErrorIsAlreadyWaiting(t *testing.T) {
	recvErr := make(chan error, 1)
	recvErr <- errors.New("internal error in certificate renewal (reconnecting)")
	srv := make(chan *ikhnosv1.ServerMessage)
	stop := make(chan struct{})
	returned := make(chan struct{})
	go func() {
		receiveLoop(func() (*ikhnosv1.ServerMessage, error) { return nil, context.Canceled }, srv, recvErr, stop)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		close(stop)
		<-recvErr // unblocks the loop so the test process is not left with it
		t.Fatal("the receive loop blocked reporting its failure while another error was waiting")
	}
	if err := <-recvErr; err == nil || !strings.Contains(err.Error(), "certificate renewal") {
		t.Fatalf("the error already waiting was replaced: %v", err)
	}

	// With the slot free its own failure is what it reports.
	go receiveLoop(func() (*ikhnosv1.ServerMessage, error) { return nil, io.EOF }, srv, recvErr, stop)
	select {
	case err := <-recvErr:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("reported %v, want EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the receive loop did not report its failure")
	}
}

func TestProblemsKeepTheirSinceAndExpire(t *testing.T) {
	ps := newProblemSet()
	ps.raise("k", "x", ikhnosv1.Problem_WARN, "first", 0)
	first := ps.list()[0].Since.AsTime()
	time.Sleep(10 * time.Millisecond)
	ps.raise("k", "x", ikhnosv1.Problem_WARN, "again", 0)
	if got := ps.list(); len(got) != 1 || !got[0].Since.AsTime().Equal(first) || got[0].Message != "again" {
		t.Fatalf("raising again must keep since: %v", got)
	}
	ps.raise("t", "y", ikhnosv1.Problem_INFO, "brief", 20*time.Millisecond)
	time.Sleep(40 * time.Millisecond)
	if len(ps.list()) != 1 {
		t.Fatal("an expired problem is still listed")
	}
	ps.replaceDerived([]*prob{{code: "d", sev: ikhnosv1.Problem_ERROR, msg: "m", since: time.Now()}})
	before := ps.list()[0]
	if before.Code != "d" { // worst first
		t.Fatalf("order: %v", ps.list())
	}
	since := before.Since.AsTime()
	time.Sleep(5 * time.Millisecond)
	ps.replaceDerived([]*prob{{code: "d", sev: ikhnosv1.Problem_ERROR, msg: "m", since: time.Now()}})
	if !ps.list()[0].Since.AsTime().Equal(since) {
		t.Fatal("a derived problem that still holds lost its since")
	}
	ps.replaceDerived(nil)
	if len(ps.list()) != 1 {
		t.Fatalf("a derived problem that stopped holding is still listed: %v", ps.list())
	}
}

func TestDiagnosticsAreSentWhenTheyChangeAndAtLeastEveryFiveMinutes(t *testing.T) {
	r := newTestRunner()
	if r.diagToSend(false) == nil {
		t.Fatal("the first account must be sent")
	}
	if r.diagToSend(false) != nil {
		t.Fatal("an unchanged account was sent again")
	}
	r.probs.raise("x", "internal_error", ikhnosv1.Problem_ERROR, "changed", 0)
	if d := r.diagToSend(false); d == nil || len(d.Problems) != 1 {
		t.Fatal("a changed account was not sent")
	}
	if r.diagToSend(false) != nil {
		t.Fatal("sent twice")
	}
	if r.diagToSend(true) == nil {
		t.Fatal("force did not send")
	}
	r.dg.mu.Lock()
	r.dg.sentAt = time.Now().Add(-diagRefreshEvery - time.Second)
	r.dg.mu.Unlock()
	if r.diagToSend(false) == nil {
		t.Fatal("an unchanged account must still be refreshed after five minutes")
	}
	// Numbers that always change do not count as a change.
	r.started = r.started.Add(-time.Hour)
	if r.diagToSend(false) != nil {
		t.Fatal("uptime alone made the account count as changed")
	}
}

// How long a collector has been silent is not in the message: it would be new text on every check, which makes every
// check a changed account (a message every few seconds instead of every five minutes) and, as the message is part of
// a derived problem's key, a new problem with a new `since` each time.
func TestASilentCollectorIsOneProblemWhoseMessageDoesNotTick(t *testing.T) {
	r := newTestRunner()
	r.cfg.Probes = probe.NewReceiver([]byte("secret"), nil)
	r.cfg.ProbeInterval = time.Second
	r.collTier = 1
	r.started = time.Now().Add(-time.Hour)
	first := r.diagnostics()
	var p1 *ikhnosv1.Problem
	for _, p := range first.Problems {
		if p.Code == CodeCollectorSilent {
			p1 = p
		}
	}
	if p1 == nil {
		t.Fatalf("a collector that never reported for an hour is not called silent: %v", first.Problems)
	}
	if strings.Contains(p1.Message, "1h") {
		t.Fatalf("the message carries how long the collector has been silent: %q", p1.Message)
	}
	if r.diagToSend(false) == nil {
		t.Fatal("the first account must be sent")
	}
	time.Sleep(1100 * time.Millisecond) // the age printed to the second would differ by now
	d := r.diagnostics()
	if d.Problems[0].Message != p1.Message || !d.Problems[0].Since.AsTime().Equal(p1.Since.AsTime()) {
		t.Fatalf("the problem changed while the collector stayed silent:\n%v\n%v", p1, d.Problems[0])
	}
	if r.diagToSend(false) != nil {
		t.Fatal("a collector staying silent made every check a changed account")
	}
}

func TestParseTelemetryToolsReadsTheChartsValueAndSkipsWhatItCannot(t *testing.T) {
	got := ParseTelemetryTools("collector=0.160.0, kepler=release-0.7.12/ebpf,dcgm=@")
	want := []ToolVersion{
		{Name: "collector", Version: "0.160.0"},
		{Name: "kepler", Version: "release-0.7.12", Variant: "ebpf"},
		{Name: "dcgm", DigestPinned: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("tool %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// Entries that are not name=version are left out; the rest still count.
	if got := ParseTelemetryTools("nonsense,=1,x=,collector=1.0"); len(got) != 1 || got[0].Name != "collector" {
		t.Errorf("got %+v, want only the collector", got)
	}
	if got := ParseTelemetryTools(""); len(got) != 0 {
		t.Errorf("got %+v from an empty value", got)
	}
	many := strings.Repeat("a=1,", 20)
	if got := ParseTelemetryTools(many); len(got) != MaxTelemetryTools {
		t.Errorf("read %d tools from a long value, want %d", len(got), MaxTelemetryTools)
	}
}

func TestDiagnosticsCarryTheToolVersionsOfTheInstall(t *testing.T) {
	r := newTestRunner()
	r.cfg.TelemetryConfig = &TelemetryConfig{Destination: "otel.example:4317", Tools: ParseTelemetryTools("collector=0.160.0,kepler=@/powercap")}
	tools := r.diagnostics().InstalledTelemetryConfig.Tools
	if len(tools) != 2 || tools[0].Name != "collector" || tools[0].Version != "0.160.0" || !tools[1].DigestPinned || tools[1].Version != "" || tools[1].Variant != "powercap" {
		t.Fatalf("tools = %v", tools)
	}
}
