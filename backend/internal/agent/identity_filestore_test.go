package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func testIdentity(t *testing.T, agentID string) *Identity {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &Identity{AgentID: agentID, PollSecret: "ps", Key: k, CertDER: []byte("cert-" + agentID), CADER: []byte("ca")}
}

// The identity is one file written in one atomic step, so a crash can never pair the key of one save with the certificate of
// another; and it is private even when a crash left a temporary file behind with a wider mode.
func TestTheFileStoreKeepsTheIdentityInOnePrivateFileWrittenAtOnce(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "id")
	fs := FileStore{Dir: dir}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, identityFile+".tmp"), []byte("left by a crash"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, identityFile+".tmp"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := testIdentity(t, "a-1")
	if err := fs.Save(ctx, want); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != identityFile {
		t.Fatalf("the directory holds %v, want only %s", entries, identityFile)
	}
	if st, err := os.Stat(filepath.Join(dir, identityFile)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("identity file: %v %v", st, err)
	}
	got, err := fs.Load(ctx)
	if err != nil || got.AgentID != "a-1" || string(got.CertDER) != "cert-a-1" || !got.Key.Equal(want.Key) {
		t.Fatalf("loaded %+v, %v", got, err)
	}
}

// An agent upgraded in place still finds the identity an older version wrote one file per entry; the next save replaces those
// files (one of them a private key) with the single identity file.
func TestTheFileStoreReadsTheOlderLayoutAndReplacesItAtTheNextSave(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	old := testIdentity(t, "a-old")
	d, err := marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	for n, b := range d {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fs := FileStore{Dir: dir}
	got, err := fs.Load(ctx)
	if err != nil || got.AgentID != "a-old" || !got.Key.Equal(old.Key) {
		t.Fatalf("older layout: %+v, %v", got, err)
	}
	if err := fs.Save(ctx, testIdentity(t, "a-new")); err != nil {
		t.Fatal(err)
	}
	for _, n := range stored {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			t.Errorf("%s of the older layout survived the save", n)
		}
	}
	if got, err := fs.Load(ctx); err != nil || got.AgentID != "a-new" {
		t.Fatalf("after the save: %+v, %v", got, err)
	}
}

// A damaged identity file is an error, not "nothing stored": the latter would make the agent enrol again as a new agent.
func TestADamagedIdentityFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, identityFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, err := (FileStore{Dir: dir}).Load(context.Background()); err == nil {
		t.Fatalf("a damaged file loaded as %+v", id)
	}
}
