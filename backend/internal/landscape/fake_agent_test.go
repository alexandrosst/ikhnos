package landscape

import (
	"testing"
	"time"

	ikhnosv1 "ikhnos/gen/ikhnosv1"
	"ikhnos/internal/testkit"
)

func TestAnAgentThatSaysNothingAboutItsConfigIsNeverSentOneAgain(t *testing.T) {
	r := newHubRig(t)
	f := r.newFakeAgent(t, fakeAgentCtx(t))
	f.changeTier()
	r.hub.Mu.Lock()
	r.hub.Views[f.ID].CfgSentAt = time.Now().Add(-time.Hour) // long past the grace
	r.hub.Mu.Unlock()
	for i := 0; i < 5; i++ {
		f.Beat("") // an agent from before the echo
	}
	f.Beat("") // the last one is only a marker: when this one is seen the earlier ones were handled too
	if c := f.NextConfig(500 * time.Millisecond); c != nil {
		t.Fatalf("an agent that echoes nothing was sent a Config again: %v", c.Digest)
	}
	if _, applied, _ := f.inForce(); applied != "" {
		t.Fatalf("an empty echo was recorded as %q", applied)
	}
}

func TestANewConnectionEndsTheOldOne(t *testing.T) {
	r := newHubRig(t)
	f := r.newFakeAgent(t, fakeAgentCtx(t))
	oldCancel, oldIn := f.Cancel, f.Incoming
	defer oldCancel()
	f.Connect() // no drop: the old stream is still open when the new one arrives
	deadline := time.After(5 * time.Second)
	for ended := false; !ended; {
		select {
		case in := <-oldIn:
			ended = in.Err != nil
		case <-deadline:
			t.Fatal("the server kept the old stream open after a newer one connected")
		}
	}
	r.hub.Mu.Lock()
	n := len(r.hub.Sessions)
	r.hub.Mu.Unlock()
	if n != 1 {
		t.Fatalf("%d sessions for one agent", n)
	}
}

// Deleting an organisation used to write part of it back: the stream of each of its agents, ending because the hub dropped it, saved the
// agent's facts and flow table on its way out, after their rows had been deleted. A retired hub saves nothing, and what was saved in
// between is deleted again.
func TestARetiredHubWritesNothingOfItsDeletedOrganisationBack(t *testing.T) {
	r := newHubRig(t)
	f := r.newFakeAgent(t, fakeAgentCtx(t))
	defer f.Cancel()
	if err := f.Send(&ikhnosv1.AgentMessage{Msg: &ikhnosv1.AgentMessage_Sync{Sync: &ikhnosv1.Sync{Seq: 1, Full: true,
		Cluster: &ikhnosv1.ClusterFacts{Uid: testkit.FP}, Nodes: []*ikhnosv1.NodeFacts{{Key: "n1", Name: "n1"}}}}}); err != nil {
		t.Fatal(err)
	}
	f.WaitUntil("the full picture to be saved", func() bool {
		_, _, err := r.st.LoadSnapshot(r.ctx, f.ID)
		return err == nil
	})
	// The flow table has changed since it was last saved, so the stream's end would save it too.
	r.hub.Mu.Lock()
	r.hub.Views[f.ID].flowsDirty = true
	r.hub.Mu.Unlock()

	if err := r.st.DeleteOrg(r.ctx, "org-1"); err != nil {
		t.Fatal(err)
	}
	r.hub.Retire("the organisation was deleted")
	if err := f.Ended(5 * time.Second); err == nil {
		t.Fatal("the stream was still open after the hub was retired")
	}
	f.WaitUntil("the server to notice the stream ended", func() bool {
		r.hub.Mu.Lock()
		defer r.hub.Mu.Unlock()
		return r.hub.Sessions[f.ID] == nil
	})
	// The stream's own cleanup runs just after its session is removed: give it time to save, if it is going to.
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		for _, k := range agentSnapshotKeys(f.ID) {
			if _, _, err := r.st.LoadSnapshot(r.ctx, k); err == nil {
				t.Fatalf("snapshot %q was written back after its organisation was deleted", k)
			}
		}
	}
	// A recorder tick or a flush after this point writes nothing either.
	r.hub.ScanNow(r.ctx)
	r.hub.Flush(r.ctx)
	if pts, _ := r.st.ListHistory(r.ctx, "org-1", time.Time{}, time.Time{}); len(pts) != 0 {
		t.Fatalf("%d history snapshots were recorded for a deleted organisation", len(pts))
	}
}

// Deleting an organisation ends its agents' streams, and tells each agent to stop for good, in the words given.
func TestDroppingAllEndsEveryStreamAndTellsTheAgentToStopForGood(t *testing.T) {
	r := newHubRig(t)
	f := r.newFakeAgent(t, fakeAgentCtx(t))
	defer f.Cancel()
	r.hub.DropAll("the organisation was deleted")
	deadline := time.After(5 * time.Second)
	var told, ended bool
	for !ended {
		select {
		case in := <-f.Incoming:
			if rv := in.M.GetRevoked(); rv != nil {
				told = rv.Reason == "the organisation was deleted"
			}
			ended = in.Err != nil
		case <-deadline:
			t.Fatal("the stream was still open after every stream was dropped")
		}
	}
	if !told {
		t.Fatal("the agent was not told to stop for good, with the reason")
	}
}
