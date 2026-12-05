package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestDecodeColumnRefusesWhatDoesNotParseAndNull(t *testing.T) {
	if v, err := DecodeColumn[[]string](`["a","b"]`); err != nil || len(v) != 2 {
		t.Fatalf("a good list: %v %v", v, err)
	}
	if v, err := DecodeColumn[[]string](`[]`); err != nil || v == nil || len(v) != 0 {
		t.Fatalf("an empty list: %#v %v", v, err)
	}
	for _, bad := range []string{`null`, ` null `, ``, `["a"`, `{"a":1}`} {
		if _, err := DecodeColumn[[]string](bad); !errors.Is(err, ErrDamaged) {
			t.Errorf("%q: %v, want ErrDamaged", bad, err)
		}
	}
	// A struct decodes null to its zero value without complaint; DecodeColumn still refuses it.
	if _, err := DecodeColumn[Destination](`null`); !errors.Is(err, ErrDamaged) {
		t.Errorf("a null object: %v", err)
	}
}

func openDamageRig(t *testing.T) (*SQLite, context.Context) {
	t.Helper()
	st, err := OpenSQLite(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, context.Background()
}

// Every scope column of a telemetry intent is read strictly: read as empty, a damaged Namespaces would mean every namespace,
// Exclude nothing left out, Routes everything to the default destination. Get refuses the intent instead, the lists give
// it marked damaged with no scope at all, and it can still be revoked and deleted by its id.
func TestADamagedTelemetryIntentIsRefusedNotReadAsUnrestricted(t *testing.T) {
	for _, col := range []string{"namespaces", "exclude", "signals", "destination", "routes"} {
		for _, damage := range []string{"null", "[broken"} {
			st, ctx := openDamageRig(t)
			ti := TelemetryIntent{ID: "ti-1", OrgID: "o", AgentID: "ag-1", Name: "edge", Status: TelemetryIntentActive,
				Namespaces: []string{"checkout"}, Exclude: []string{"canary"}, Signals: []SignalGrant{{ID: "traces", Source: "builtin"}},
				Destination: extTestDest("collector.example:4317"), CreatedBy: "alex", CreatedAt: time.Now()}
			if err := st.CreateTelemetryIntent(ctx, ti); err != nil {
				t.Fatal(err)
			}
			if _, err := st.db.Exec(`UPDATE telemetry_intents SET `+col+`=? WHERE id='ti-1'`, damage); err != nil {
				t.Fatal(err)
			}
			if got, err := st.GetTelemetryIntent(ctx, "o", "ti-1"); !errors.Is(err, ErrDamaged) {
				t.Errorf("%s=%s: Get read it as %+v, %v", col, damage, got, err)
			}
			// The lists give it, marked damaged and with no scope, so that one damaged row does not fail every list of the
			// organisation, and its id can still be seen to revoke or delete it.
			for name, list := range map[string]func() ([]TelemetryIntent, error){
				"the organisation's list": func() ([]TelemetryIntent, error) { return st.ListTelemetryIntents(ctx, "o") },
				"the agent's list":        func() ([]TelemetryIntent, error) { return st.ListTelemetryIntentsByAgent(ctx, "o", "ag-1") },
			} {
				got, err := list()
				if err != nil || len(got) != 1 || got[0].ID != "ti-1" || !errors.Is(got[0].Damaged, ErrDamaged) ||
					len(got[0].Namespaces)+len(got[0].Exclude)+len(got[0].Signals)+len(got[0].Routes) != 0 ||
					got[0].Destination != (Destination{}) {
					t.Errorf("%s=%s: %s read it as %+v, %v", col, damage, name, got, err)
				}
			}
			if err := st.RevokeTelemetryIntent(ctx, "o", "ti-1", "damaged", time.Now()); err != nil {
				t.Errorf("%s=%s: a damaged intent could not be revoked: %v", col, damage, err)
			}
			if err := st.DeleteTelemetryIntent(ctx, "o", "ti-1"); err != nil {
				t.Errorf("%s=%s: a damaged intent could not be deleted: %v", col, damage, err)
			}
		}
	}
}

// An operator's accepted modalities read as "everything" when empty, so a damaged column, null included, reads as
// ModalityUnreadable, which accepts nothing.
func TestAnOperatorsDamagedOrNullModalitiesAcceptNothing(t *testing.T) {
	for _, damage := range []string{"null", "[broken", ""} {
		st, ctx := openDamageRig(t)
		op := Operator{ID: "op-1", OrgID: "o", Name: "regional", SiteID: "s", Status: OperatorActive, SourceClusterIDs: []string{"cl-a"},
			Destination: Destination{Kind: DestinationExternal, Endpoint: "collector.example:4317"}, CreatedBy: "alex", CreatedAt: time.Now()}
		if err := st.CreateOperator(ctx, op, []byte("h")); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`UPDATE operators SET accepted_modalities=? WHERE id='op-1'`, damage); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetOperator(ctx, "o", "op-1")
		if err != nil || len(got.AcceptedModalities) != 1 || got.AcceptedModalities[0] != ModalityUnreadable {
			t.Errorf("%q: %v, %v; want only %s", damage, got.AcceptedModalities, err, ModalityUnreadable)
		}
	}
}

// A damaged passkey list does not hide the account (it can still be found and administered), but it is marked so that sign-in
// refuses it, and it is never written over: adding a passkey to it would silently drop every passkey it holds.
func TestADamagedPasskeyListIsMarkedAndNeverWrittenOver(t *testing.T) {
	for _, damage := range []string{"null", "[broken", `[{"credentialId":"!!","publicKey":"cGs","name":"x","createdAt":1}]`} {
		st, ctx, now := openAccounts(t)
		mustUser(t, st, "u1", "quinn", now)
		if _, err := st.db.Exec(`UPDATE users SET webauthn_credentials=? WHERE id='u1'`, damage); err != nil {
			t.Fatal(err)
		}
		u, err := st.GetUser(ctx, "u1")
		if err != nil || !u.WebAuthnUnreadable || len(u.WebAuthnCredentials) != 0 {
			t.Fatalf("%q: %+v, %v; want the user, marked unreadable", damage, u, err)
		}
		c := WebAuthnCredential{CredentialID: []byte("cred-new"), PublicKey: []byte("pub"), Name: "new", CreatedAt: now}
		if err := st.AddWebAuthnCredential(ctx, "u1", c); !errors.Is(err, ErrDamaged) {
			t.Fatalf("%q: adding a passkey over a damaged list: %v, want ErrDamaged", damage, err)
		}
		var raw string
		st.db.QueryRow(`SELECT webauthn_credentials FROM users WHERE id='u1'`).Scan(&raw)
		if raw != damage {
			t.Fatalf("%q: the damaged list was written over with %q", damage, raw)
		}
	}
	// A good list is not marked.
	st, ctx, now := openAccounts(t)
	mustUser(t, st, "u2", "rae", now)
	if u, err := st.GetUser(ctx, "u2"); err != nil || u.WebAuthnUnreadable {
		t.Fatalf("a fresh account is marked unreadable: %+v %v", u, err)
	}
}

// The columns for which empty is the safe reading stay lenient: damaged recovery codes read as none (they open nothing; the
// person only loses one way to recover their factor) and damaged labels as none (they grant nothing).
func TestDamagedRecoveryCodesAndLabelsReadAsNone(t *testing.T) {
	if got := parseTOTPRecovery("[broken"); len(got) != 0 {
		t.Fatalf("recovery codes: %v", got)
	}
	if got := parseOperatorLabels("null"); len(got) != 0 {
		t.Fatalf("labels: %v", got)
	}
}
