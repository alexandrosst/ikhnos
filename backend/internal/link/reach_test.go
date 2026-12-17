package link

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// A responder whose control port does not answer is a failed test in a few seconds per address, not half a minute of an
// owping stuck in its connect: so a cut link reads as down within a round, and its last good reading does not stay up.
func TestAResponderThatDoesNotAnswerFailsAtOnce(t *testing.T) {
	f := &fakeOwping{run: func([]string) ([]byte, []byte, error) {
		t.Fatal("owping run towards a responder that does not answer")
		return nil, nil, nil
	}}
	r := runnerFor(t, f, "10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4")
	var dialed []string
	r.Reach = func(_ context.Context, _ netip.Addr, dst netip.AddrPort, timeout time.Duration) error {
		dialed = append(dialed, dst.String())
		if timeout != 5*time.Second {
			t.Errorf("timeout %s", timeout)
		}
		return &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	}
	r.Meter.ObserveProbe("cl-a", Forward, OwampResult{Sent: 100})
	r.Round(context.Background())
	got := render(r.Meter)
	k := `{cluster="cl-me",peer="cl-a",direction="forward",method="owamp"}`
	if got["ikhnos_link_probe_up"+k] != "0" || got["ikhnos_link_probe_loss_ratio"+k] != "" {
		t.Fatalf("after a run towards a dead responder: up %q, loss %q", got["ikhnos_link_probe_up"+k], got["ikhnos_link_probe_loss_ratio"+k])
	}
	if len(dialed) != maxSlowFailures || !strings.HasSuffix(dialed[0], ":861") {
		t.Fatalf("dialed %v", dialed)
	}
	if got[`ikhnos_link_probe_failures_total{cluster="cl-me",peer="cl-a",direction="forward",method="owamp",reason="timeout"}`] != "1" {
		t.Fatalf("failures %v", got)
	}
}

// The control port check itself: a port that answers, and one that refuses.
func TestTheControlPortCheck(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	dst := netip.MustParseAddrPort(l.Addr().String())
	if err := dialControl(context.Background(), netip.MustParseAddr("127.0.0.1"), dst, time.Second); err != nil {
		t.Fatal(err)
	}
	l.Close()
	err = dialControl(context.Background(), netip.Addr{}, dst, time.Second)
	var ne net.Error
	if err == nil || classify(err.Error(), errors.As(err, &ne) && ne.Timeout()) != "refused" {
		t.Fatalf("a closed port: %v", err)
	}
}

// A test that runs past the time a healthy one takes (a link cut in the middle of it) leaves the direction's state
// unknown: the run before it no longer says how the link is.
func TestATestThatHangsWithdrawsTheLastReading(t *testing.T) {
	m := probeMeter(t)
	m.EnableProbes()
	now := time.Unix(1_700_000_000, 0)
	m.now = func() time.Time { return now }
	m.SetProbeOverdue(20 * time.Second)
	m.ObserveProbe("cl-a", Forward, OwampResult{Sent: 100})
	k := `{cluster="cl-me",peer="cl-a",direction="forward",method="owamp"}`
	m.ProbeStarted("cl-a", Forward)
	now = now.Add(15 * time.Second)
	if got := render(m); got["ikhnos_link_probe_up"+k] != "1" || got["ikhnos_link_probe_loss_ratio"+k] != "0" {
		t.Fatalf("a test under way keeps the last reading: %v", got)
	}
	now = now.Add(10 * time.Second)
	if got := render(m); got["ikhnos_link_probe_up"+k] != "" || got["ikhnos_link_probe_loss_ratio"+k] != "" || got["ikhnos_link_probe_last_success_timestamp_seconds"+k] == "" {
		t.Fatalf("a test past its time: %v", got)
	}
	m.ProbeFailed("cl-a", Forward, "timeout")
	if got := render(m); got["ikhnos_link_probe_up"+k] != "0" {
		t.Fatalf("then failed: %v", got)
	}
}
