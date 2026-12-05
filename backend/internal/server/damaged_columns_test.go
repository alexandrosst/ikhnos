package server

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"ikhnos/internal/accounts"
	"ikhnos/internal/store"
	"ikhnos/internal/testkit"
)

// damage writes value into one column of one row behind the store's back, the way a damaged database would hold it.
func (e *env) damage(t *testing.T, table, column, id, value string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE `+table+` SET `+column+`=? WHERE id=?`, value, id); err != nil {
		t.Fatal(err)
	}
}

// A telemetry intent whose exclusions cannot be read is refused, not read as excluding nothing; the lists mark it instead of
// failing; and it can still be revoked and deleted, which is how an administrator gets rid of it.
func TestADamagedTelemetryIntentIsRefusedAndCanStillBeRevokedAndDeleted(t *testing.T) {
	e := newEnv(t)
	agentID := e.approvedAgentID(t, testkit.FP)
	ti, err := e.core.Telemetry.CreateTelemetryIntent(e.ctx, "alex", agentID, "edge", nil, []string{"payments"},
		[]store.SignalGrant{{ID: "resourceUsage", Source: "builtin"}}, extDest("collector.example:4317"))
	if err != nil {
		t.Fatal(err)
	}
	e.damage(t, "telemetry_intents", "exclude", ti.ID, "null")
	if got, err := e.core.Telemetry.GetTelemetryIntent(e.ctx, ti.ID); !errors.Is(err, store.ErrDamaged) {
		t.Fatalf("a damaged intent was read as %+v, %v", got, err)
	}
	// The list gives it marked damaged and with no scope, so the organisation's other intents stay readable; a new intent for
	// the agent is refused with a message that says what to do.
	if got, err := e.core.Telemetry.ListTelemetryIntents(e.ctx); err != nil || len(got) != 1 || !errors.Is(got[0].Damaged, store.ErrDamaged) ||
		len(got[0].Exclude) != 0 {
		t.Fatalf("the list read a damaged intent as %+v, %v", got, err)
	}
	if _, err := e.core.Telemetry.CreateTelemetryIntent(e.ctx, "alex", agentID, "again", nil, nil,
		[]store.SignalGrant{{ID: "resourceUsage", Source: "builtin"}}, extDest("collector.example:4317")); err == nil ||
		!strings.Contains(err.Error(), "cannot be read; revoke or delete it") {
		t.Fatalf("a second intent next to a damaged one: %v", err)
	}
	if err := e.core.Telemetry.RevokeTelemetryIntent(e.ctx, "alex", ti.ID, "damaged"); err != nil {
		t.Fatalf("revoking a damaged intent: %v", err)
	}
	if err := e.core.Telemetry.DeleteTelemetryIntent(e.ctx, "alex", ti.ID); err != nil {
		t.Fatalf("deleting a damaged intent: %v", err)
	}
	if got, err := e.core.Telemetry.ListTelemetryIntents(e.ctx); err != nil || len(got) != 0 {
		t.Fatalf("after the delete: %+v, %v", got, err)
	}
}

// An account whose stored passkeys cannot be read may be one that signs in with a passkey: the right password alone does not
// open it, and the refusal says why. A wrong password is still just a wrong password, so the refusal tells nothing to someone
// who does not know it.
func TestAnAccountWithUnreadablePasskeysCannotSignInWithThePasswordAlone(t *testing.T) {
	a := newAdminRig(t)
	id, _ := a.user(t, "quinn", accounts.RoleAdmin)
	a.env.damage(t, "users", "webauthn_credentials", id, "[broken")
	r := a.do("POST", "/api/v1/auth/login", map[string]string{"username": "quinn", "password": goodPW}, fromIP("10.9.8.1"))
	if r.Code != 403 || !strings.Contains(r.Body.String(), "passkeys cannot be read") {
		t.Fatalf("the right password: %d %s, want 403 saying the passkeys cannot be read", r.Code, r.Body.String())
	}
	if len(r.Result().Cookies()) != 0 {
		t.Fatal("a session cookie was set")
	}
	if r := a.do("POST", "/api/v1/auth/login", map[string]string{"username": "quinn", "password": "wrong-password-1"}, fromIP("10.9.8.2")); r.Code != 401 {
		t.Fatalf("a wrong password: %d %s, want the usual 401", r.Code, r.Body.String())
	}
}
