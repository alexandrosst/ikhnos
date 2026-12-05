package server

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ikhnos/internal/accounts"
	"ikhnos/internal/kernel"
)

// mustTOTPCode computes the code the secret would show at now, the same way an authenticator app does.
func mustTOTPCode(t *testing.T, secret string, now time.Time) string {
	t.Helper()
	step := uint64(now.Unix()) / uint64(accounts.TOTPStep.Seconds())
	code, err := accounts.TOTPAt(secret, step)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// doLogin posts a login attempt from ip and returns the decoded body (a session on success, an error - and
// a "pending" token when two-factor is required - otherwise).
func (a *adminRig) doLogin(t *testing.T, ip, name, pw string) (resp, map[string]any) {
	t.Helper()
	r := a.do("POST", "/api/v1/auth/login", map[string]string{"username": name, "password": pw}, fromIP(ip))
	return r, r.json(t)
}

func (a *adminRig) doLogin2FA(t *testing.T, ip, pending, code string) (resp, map[string]any) {
	t.Helper()
	r := a.do("POST", "/api/v1/auth/login/2fa", map[string]string{"pending": pending, "code": code}, fromIP(ip))
	return r, r.json(t)
}

func TestTwoFactorRequiresASessionToSetUp(t *testing.T) {
	a := newAdminRig(t)
	if r := a.do("POST", "/api/v1/auth/2fa/setup", nil); r.Code != 401 {
		t.Fatalf("setup without a session: %d %s", r.Code, r.Body.String())
	}
}

func TestTwoFactorSetupEnableLoginAndDisable(t *testing.T) {
	a := newAdminRig(t)
	a.account(t, "alice")
	// Every login-style call below is given its own source address: each is logically a separate sign-in
	// attempt (a person does not fire five of them back to back), and giving them distinct addresses keeps
	// this test about two-factor behaviour rather than about the per-address sign-in throttle, which has its
	// own tests.
	cookie := a.login(t, "alice", goodPW) // uses the default test address

	// A fresh account shows no 2FA and can sign in with just a password.
	if me := a.do("GET", "/api/v1/auth/me", nil, withCookie(cookie)).json(t); me["user"].(map[string]any)["twoFactorEnabled"] != false {
		t.Fatalf("fresh account already shows 2FA on: %v", me)
	}

	r := a.do("POST", "/api/v1/auth/2fa/setup", nil, withCookie(cookie))
	if r.Code != 200 {
		t.Fatalf("setup: %d %s", r.Code, r.Body.String())
	}
	body := r.json(t)
	secret, _ := body["secret"].(string)
	if secret == "" {
		t.Fatalf("no secret in %v", body)
	}
	if uri, _ := body["otpauthUrl"].(string); !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, secret) {
		t.Fatalf("otpauthUrl = %q", uri)
	}

	// A setup nobody finished does not block sign-in.
	if r, _ := a.doLogin(t, "10.9.0.1", "alice", goodPW); r.Code != 200 {
		t.Fatalf("login with an unconfirmed setup: %d %s", r.Code, r.Body.String())
	}

	// The wrong code refuses to confirm it.
	if r := a.do("POST", "/api/v1/auth/2fa/enable", map[string]string{"code": "000000"}, withCookie(cookie)); r.Code != 400 {
		t.Fatalf("enable with a wrong code: %d %s", r.Code, r.Body.String())
	}

	// The right code turns it on and hands back recovery codes, once.
	r = a.do("POST", "/api/v1/auth/2fa/enable", map[string]string{"code": mustTOTPCode(t, secret, *a.now)}, withCookie(cookie))
	if r.Code != 200 {
		t.Fatalf("enable: %d %s", r.Code, r.Body.String())
	}
	recovery, _ := r.json(t)["recoveryCodes"].([]any)
	if len(recovery) != accounts.RecoveryCodeCount {
		t.Fatalf("got %d recovery codes, want %d", len(recovery), accounts.RecoveryCodeCount)
	}
	if me := a.do("GET", "/api/v1/auth/me", nil, withCookie(cookie)).json(t); me["user"].(map[string]any)["twoFactorEnabled"] != true {
		t.Fatalf("me does not show 2FA on: %v", me)
	}

	// Signing in now stops at a pending token instead of a session.
	loginIP := "10.9.0.2"
	r, body = a.doLogin(t, loginIP, "alice", goodPW)
	if r.Code != 401 {
		t.Fatalf("login with 2FA on: %d %s", r.Code, r.Body.String())
	}
	if r.cookie() != "" {
		t.Fatal("a session cookie was set before the code was checked")
	}
	pending, _ := body["pending"].(string)
	if pending == "" {
		t.Fatalf("no pending token in %v", body)
	}

	// The wrong code at that step does not open a session either.
	if r, _ := a.doLogin2FA(t, loginIP, pending, "000000"); r.Code != 401 {
		t.Fatalf("login/2fa with a wrong code: %d %s", r.Code, r.Body.String())
	}

	// The right code finishes the sign-in: the next one the app shows, since the one that confirmed the setup is spent.
	*a.now = a.now.Add(accounts.TOTPStep)
	r, _ = a.doLogin2FA(t, loginIP, pending, mustTOTPCode(t, secret, *a.now))
	if r.Code != 200 {
		t.Fatalf("login/2fa: %d %s", r.Code, r.Body.String())
	}
	sessionCookie := r.cookie()
	if sessionCookie == "" {
		t.Fatal("no session cookie after a successful 2FA login")
	}

	// A pending token is one-time: it cannot be replayed even with a fresh, correct code.
	if r, _ := a.doLogin2FA(t, loginIP, pending, mustTOTPCode(t, secret, *a.now)); r.Code != 401 {
		t.Fatalf("replayed pending token: %d %s", r.Code, r.Body.String())
	}

	// Disabling needs the current password.
	if r := a.do("POST", "/api/v1/auth/2fa/disable", map[string]string{"password": "wrong password"}, withCookie(sessionCookie)); r.Code != 400 {
		t.Fatalf("disable with the wrong password: %d %s", r.Code, r.Body.String())
	}
	r = a.do("POST", "/api/v1/auth/2fa/disable", map[string]string{"password": goodPW}, withCookie(sessionCookie))
	if r.Code != 200 {
		t.Fatalf("disable: %d %s", r.Code, r.Body.String())
	}

	// Signing in no longer asks for a code.
	if r, _ := a.doLogin(t, "10.9.0.3", "alice", goodPW); r.Code != 200 {
		t.Fatalf("login after disable: %d %s", r.Code, r.Body.String())
	}
}

func TestTwoFactorRecoveryCodeLoginIsOneTimeUse(t *testing.T) {
	a := newAdminRig(t)
	a.account(t, "bob")
	cookie := a.login(t, "bob", goodPW)

	secret := a.do("POST", "/api/v1/auth/2fa/setup", nil, withCookie(cookie)).json(t)["secret"].(string)
	enable := a.do("POST", "/api/v1/auth/2fa/enable", map[string]string{"code": mustTOTPCode(t, secret, *a.now)}, withCookie(cookie))
	codes := enable.json(t)["recoveryCodes"].([]any)
	recovery := codes[0].(string)

	// Each round below is its own address, the same reasoning as in the setup/enable test above.
	_, body := a.doLogin(t, "10.9.1.1", "bob", goodPW)
	pending, _ := body["pending"].(string)
	if r, _ := a.doLogin2FA(t, "10.9.1.1", pending, recovery); r.Code != 200 {
		t.Fatalf("login with a recovery code: %d %s", r.Code, r.Body.String())
	}

	// The same code, freshly typed, is spent.
	_, body = a.doLogin(t, "10.9.1.2", "bob", goodPW)
	pending, _ = body["pending"].(string)
	if r, _ := a.doLogin2FA(t, "10.9.1.2", pending, recovery); r.Code != 401 {
		t.Fatalf("reused recovery code: %d %s", r.Code, r.Body.String())
	}

	// A recovery code retyped with different case, spaces and dashes still matches one that is left.
	other := codes[1].(string)
	messy := strings.ToUpper(strings.ReplaceAll(other, "-", " "))
	_, body = a.doLogin(t, "10.9.1.3", "bob", goodPW)
	pending, _ = body["pending"].(string)
	if r, _ := a.doLogin2FA(t, "10.9.1.3", pending, messy); r.Code != 200 {
		t.Fatalf("login with a reformatted recovery code: %d %s", r.Code, r.Body.String())
	}
}

func TestTwoFactorPendingLoginExpires(t *testing.T) {
	a := newAdminRig(t)
	a.account(t, "carol")
	cookie := a.login(t, "carol", goodPW)

	secret := a.do("POST", "/api/v1/auth/2fa/setup", nil, withCookie(cookie)).json(t)["secret"].(string)
	a.do("POST", "/api/v1/auth/2fa/enable", map[string]string{"code": mustTOTPCode(t, secret, *a.now)}, withCookie(cookie))

	_, body := a.doLogin(t, "10.9.2.1", "carol", goodPW)
	pending, _ := body["pending"].(string)
	*a.now = a.now.Add(accounts.PendingLoginTTL + time.Minute)

	if r, _ := a.doLogin2FA(t, "10.9.2.1", pending, mustTOTPCode(t, secret, *a.now)); r.Code != 401 {
		t.Fatalf("expired pending token: %d %s", r.Code, r.Body.String())
	}
}

func TestTwoFactorCannotBeSetUpTwice(t *testing.T) {
	a := newAdminRig(t)
	a.account(t, "dana")
	cookie := a.login(t, "dana", goodPW)

	secret := a.do("POST", "/api/v1/auth/2fa/setup", nil, withCookie(cookie)).json(t)["secret"].(string)
	a.do("POST", "/api/v1/auth/2fa/enable", map[string]string{"code": mustTOTPCode(t, secret, *a.now)}, withCookie(cookie))

	if r := a.do("POST", "/api/v1/auth/2fa/setup", nil, withCookie(cookie)); r.Code != 409 {
		t.Fatalf("setup while already on: %d %s", r.Code, r.Body.String())
	}
	if r := a.do("POST", "/api/v1/auth/2fa/enable", map[string]string{"code": mustTOTPCode(t, secret, *a.now)}, withCookie(cookie)); r.Code != 409 {
		t.Fatalf("enable while already on: %d %s", r.Code, r.Body.String())
	}
}

// A correct password is only the first half of a sign-in, so it must not clear the account's backoff for wrong
// second-factor codes. Otherwise someone who knows the password could start a fresh pending sign-in after every
// few wrong guesses and the per-account wait would never grow.
func TestTwoFactorCorrectPasswordDoesNotClearTheBackoff(t *testing.T) {
	a := newAdminRig(t)
	a.account(t, "carol")
	cookie := a.login(t, "carol", goodPW)
	secret := a.do("POST", "/api/v1/auth/2fa/setup", nil, withCookie(cookie)).json(t)["secret"].(string)
	if r := a.do("POST", "/api/v1/auth/2fa/enable", map[string]string{"code": mustTOTPCode(t, secret, *a.now)}, withCookie(cookie)); r.Code != 200 {
		t.Fatalf("enable: %d %s", r.Code, r.Body.String())
	}

	// FailFree wrong codes are free; the one after earns a wait. Every call has its own address so the
	// per-address limits stay out of it.
	_, body := a.doLogin(t, "10.9.3.1", "carol", goodPW)
	pending, _ := body["pending"].(string)
	for i := 0; i <= kernel.FailFree; i++ {
		ip := "10.9.3." + string(rune('2'+i))
		if r, _ := a.doLogin2FA(t, ip, pending, "000000"); r.Code != 401 {
			t.Fatalf("wrong code %d: %d %s", i, r.Code, r.Body.String())
		}
	}
	if r, _ := a.doLogin2FA(t, "10.9.3.20", pending, "000000"); r.Code != 429 {
		t.Fatalf("the wait after %d wrong codes did not apply: %d %s", kernel.FailFree+1, r.Code, r.Body.String())
	}

	// Once it has passed, entering the right password again starts a new pending sign-in...
	*a.now = a.now.Add(kernel.FailBaseInterval + time.Second)
	r, body := a.doLogin(t, "10.9.3.21", "carol", goodPW)
	if r.Code != 401 {
		t.Fatalf("login after the wait: %d %s", r.Code, r.Body.String())
	}
	pending, _ = body["pending"].(string)
	// ...but the next wrong code carries on from the old count (a longer wait) instead of starting from zero.
	if r, _ := a.doLogin2FA(t, "10.9.3.22", pending, "000000"); r.Code != 401 {
		t.Fatalf("wrong code after the password: %d %s", r.Code, r.Body.String())
	}
	if r, _ := a.doLogin2FA(t, "10.9.3.23", pending, "000000"); r.Code != 429 {
		t.Fatalf("a correct password cleared the second-factor backoff: %d %s", r.Code, r.Body.String())
	}
}

// signIn2FA starts a sign-in for name from ip and finishes it with code, returning the status of the second step.
func (a *adminRig) signIn2FA(t *testing.T, ip, name, code string) int {
	t.Helper()
	_, body := a.doLogin(t, ip, name, goodPW)
	pending, _ := body["pending"].(string)
	if pending == "" {
		t.Fatalf("no pending token for %s from %s: %v", name, ip, body)
	}
	r, _ := a.doLogin2FA(t, ip, pending, code)
	return r.Code
}

// enable2FA turns two-factor on for a signed-in account and returns its secret and recovery codes.
func (a *adminRig) enable2FA(t *testing.T, name string) (secret string, recovery []string) {
	t.Helper()
	a.account(t, name)
	cookie := a.login(t, name, goodPW)
	secret = a.do("POST", "/api/v1/auth/2fa/setup", nil, withCookie(cookie)).json(t)["secret"].(string)
	r := a.do("POST", "/api/v1/auth/2fa/enable", map[string]string{"code": mustTOTPCode(t, secret, *a.now)}, withCookie(cookie))
	if r.Code != 200 {
		t.Fatalf("enable: %d %s", r.Code, r.Body.String())
	}
	for _, c := range r.json(t)["recoveryCodes"].([]any) {
		recovery = append(recovery, c.(string))
	}
	return secret, recovery
}

// An authenticator code is good for its own 30-second step and the one on either side, so it used to sign in again, by whoever saw
// it typed, for up to a minute and a half. It now works once: neither it nor a code of an earlier step is accepted after it.
func TestAnAuthenticatorCodeSignsInOnce(t *testing.T) {
	a := newAdminRig(t)
	secret, _ := a.enable2FA(t, "dana")

	// The code that confirmed the setup is spent already.
	if code := a.signIn2FA(t, "10.9.4.1", "dana", mustTOTPCode(t, secret, *a.now)); code != 401 {
		t.Fatalf("the code that turned two-factor on signed in: %d", code)
	}
	*a.now = a.now.Add(accounts.TOTPStep)
	code := mustTOTPCode(t, secret, *a.now)
	if c := a.signIn2FA(t, "10.9.4.2", "dana", code); c != 200 {
		t.Fatalf("a fresh code: %d", c)
	}
	if c := a.signIn2FA(t, "10.9.4.3", "dana", code); c != 401 {
		t.Fatalf("the same code again: %d", c)
	}
	// The code of the step before is still within the clock skew allowed, but older than the one used.
	if c := a.signIn2FA(t, "10.9.4.4", "dana", mustTOTPCode(t, secret, a.now.Add(-accounts.TOTPStep))); c != 401 {
		t.Fatalf("an earlier step's code after a later one was used: %d", c)
	}
	*a.now = a.now.Add(accounts.TOTPStep)
	if c := a.signIn2FA(t, "10.9.4.5", "dana", mustTOTPCode(t, secret, *a.now)); c != 200 {
		t.Fatalf("the next step's code: %d", c)
	}
}

// Sign-ins sent at the same moment with the same code (an authenticator code, or a recovery code) used to be able to all succeed:
// each read the account, found the code good, and only then wrote. Only one of them may sign in now.
func TestTheSameCodeSentAtOnceSignsInOnce(t *testing.T) {
	a := newAdminRig(t)
	const n = 8
	for round, name := range []string{"erin", "gale"} {
		// Each kind of code on its own account, so the failures of one round do not hold the next one back.
		secret, recovery := a.enable2FA(t, name)
		*a.now = a.now.Add(accounts.TOTPStep)
		code := mustTOTPCode(t, secret, *a.now)
		if round == 1 {
			code = recovery[0]
		}
		pendings := make([]string, n)
		for i := range pendings {
			_, body := a.doLogin(t, fmt.Sprintf("10.9.5.%d", round*n+i+1), name, goodPW)
			pendings[i], _ = body["pending"].(string)
		}
		var ok atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, p := range pendings {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if _, _, err := a.base.Accounts.Login2FA(a.ctx, fmt.Sprintf("10.9.5.%d", round*n+i+1), p, code); err == nil {
					ok.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if ok.Load() != 1 {
			t.Fatalf("%d sign-ins succeeded with one code (%q), want 1", ok.Load(), code)
		}
	}
}

// Two recovery codes spent at the same moment are both spent. Each sign-in used to write back the whole list less its own code, so the
// later write brought back the code the earlier one had spent.
func TestRecoveryCodesSpentAtOnceAreAllSpent(t *testing.T) {
	a := newAdminRig(t)
	_, recovery := a.enable2FA(t, "fran")
	pendings := make([]string, len(recovery))
	for i := range pendings {
		_, body := a.doLogin(t, fmt.Sprintf("10.9.6.%d", i+1), "fran", goodPW)
		pendings[i], _ = body["pending"].(string)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, len(recovery))
	for i := range recovery {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, errs[i] = a.base.Accounts.Login2FA(a.ctx, fmt.Sprintf("10.9.6.%d", i+1), pendings[i], recovery[i])
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("recovery code %d was refused: %v", i, err)
		}
	}
	u, err := a.st.GetUserByName(a.ctx, "fran")
	if err != nil {
		t.Fatal(err)
	}
	if len(u.TOTPRecovery) != 0 {
		t.Fatalf("%d of %d spent recovery codes are usable again", len(u.TOTPRecovery), len(recovery))
	}
}
