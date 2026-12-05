package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A database of version 21 has no column for the last authenticator step used. Opening it adds one, at 0 for every account, which
// every real step is above.
func TestSchemaTwentyOneGetsTheLastTOTPStep(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "s.db")
	st, err := OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx, now := context.Background(), time.UnixMilli(1_700_000_000_000).UTC()
	mustUser(t, st, "u1", "quinn", now)
	for _, q := range []string{`ALTER TABLE users DROP COLUMN totp_last_step`, `PRAGMA user_version = 21`} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	st.Close()

	up, err := OpenSQLite(dbPath)
	if err != nil {
		t.Fatalf("opening a version 21 database: %v", err)
	}
	defer up.Close()
	var v int
	if err := up.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != SchemaVersion || SchemaVersion != 22 {
		t.Fatalf("user_version = %d (%v), want SchemaVersion 22", v, err)
	}
	if ok, err := up.UseTOTPStep(ctx, "u1", 1); err != nil || !ok {
		t.Fatalf("the first step an existing account uses: %v %v", ok, err)
	}
}

func TestATOTPStepIsUsedOnceAndForgottenWithTheSecret(t *testing.T) {
	st, ctx, now := openAccounts(t)
	mustUser(t, st, "u1", "quinn", now)
	if err := st.SetTOTP(ctx, "u1", "SECRET", &now, []string{"h1"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		step int64
		ok   bool
	}{{100, true}, {100, false}, {99, false}, {101, true}} {
		if ok, err := st.UseTOTPStep(ctx, "u1", c.step); err != nil || ok != c.ok {
			t.Fatalf("step %d: %v %v, want %v", c.step, ok, err, c.ok)
		}
	}
	// Turning it on again (a confirmed setup) keeps the step its confirming code recorded.
	if err := st.SetTOTP(ctx, "u1", "SECRET", &now, nil); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.UseTOTPStep(ctx, "u1", 101); ok {
		t.Fatal("turning two-factor on forgot the step just used")
	}
	// Turning it off (or a new setup) forgets it: what follows is another secret.
	if err := st.SetTOTP(ctx, "u1", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.UseTOTPStep(ctx, "u1", 50); !ok {
		t.Fatal("the last step outlived the secret it was used with")
	}
	if _, err := st.UseTOTPStep(ctx, "nobody", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no such account: %v", err)
	}
}

// Every recovery code is spent exactly once, however many sign-ins try it at the same time, and spending different codes at the same
// time spends all of them.
func TestRecoveryCodesAreConsumedAtomically(t *testing.T) {
	st, ctx, now := openAccounts(t)
	mustUser(t, st, "u1", "quinn", now)
	var hashes []string
	for i := range 8 {
		hashes = append(hashes, fmt.Sprint("h", i))
	}
	if err := st.SetTOTP(ctx, "u1", "SECRET", &now, hashes); err != nil {
		t.Fatal(err)
	}
	var spent atomic.Int32
	var wg sync.WaitGroup
	for i := range 4 * len(hashes) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok, err := st.ConsumeTOTPRecovery(ctx, "u1", hashes[i%len(hashes)]); err != nil {
				t.Error(err)
			} else if ok {
				spent.Add(1)
			}
		}()
	}
	wg.Wait()
	if spent.Load() != int32(len(hashes)) {
		t.Fatalf("%d codes were spent, want %d", spent.Load(), len(hashes))
	}
	u, err := st.GetUser(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(u.TOTPRecovery) != 0 {
		t.Fatalf("codes left after all were spent: %v", u.TOTPRecovery)
	}
	if left, ok, err := st.ConsumeTOTPRecovery(ctx, "u1", "h0"); ok || left != 0 || err != nil {
		t.Fatalf("a spent code: %d %v %v", left, ok, err)
	}
	if _, _, err := st.ConsumeTOTPRecovery(ctx, "nobody", "h0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no such account: %v", err)
	}
}
