package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"ikhnos/internal/accounts"
	"ikhnos/internal/store"
)

// failDeleteSession is a store whose session delete fails while fail is set, or sees an already cancelled context.
type failDeleteSession struct {
	store.Store
	fail      atomic.Bool
	cancelled atomic.Bool
}

func (f *failDeleteSession) DeleteSession(ctx context.Context, hash []byte) error {
	if ctx.Err() != nil {
		f.cancelled.Store(true)
	}
	if f.fail.Load() {
		return errors.New("disk I/O error")
	}
	return f.Store.DeleteSession(ctx, hash)
}

// A sign-out whose session could not be deleted leaves a session that still works: it is answered as a failure, and the cookie
// is kept so that signing out can be tried again, instead of telling the person they signed out.
func TestALogoutThatCouldNotEndTheSessionSaysSoAndKeepsTheCookie(t *testing.T) {
	a := newAdminRig(t)
	fs := &failDeleteSession{Store: a.st}
	a.base.Store = fs
	_, c := a.user(t, "boss", accounts.RoleAdmin)
	check := func() int { return a.do("GET", "/api/v1/info", nil, withCookie(c)).Code }

	fs.fail.Store(true)
	out := a.do("POST", "/api/v1/auth/logout", nil, withCookie(c))
	if out.Code != 500 {
		t.Fatalf("logout with a failing delete: %d %s", out.Code, out.Body.String())
	}
	if ck := out.Result().Cookies(); len(ck) != 0 {
		t.Errorf("the cookie was cleared although the session still works: %v", ck)
	}
	if check() != 200 {
		t.Fatal("the session should still be valid after a failed logout (otherwise this test proves nothing)")
	}

	fs.fail.Store(false)
	if out := a.do("POST", "/api/v1/auth/logout", nil, withCookie(c)); out.Code != 204 || check() != 401 {
		t.Fatalf("logout tried again: %d, then %d", out.Code, check())
	}
}

// The delete does not follow the request's cancellation: a client that closes the tab right after asking to sign out still
// signs out.
func TestALogoutWhoseRequestIsCancelledStillEndsTheSession(t *testing.T) {
	a := newAdminRig(t)
	fs := &failDeleteSession{Store: a.st}
	a.base.Store = fs
	_, c := a.user(t, "boss", accounts.RoleAdmin)
	p, err := a.base.Accounts.Authenticate(a.ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(a.ctx)
	cancel()
	if err := a.base.Accounts.Logout(ctx, p); err != nil {
		t.Fatal(err)
	}
	if fs.cancelled.Load() {
		t.Fatal("the session delete saw the request's cancellation")
	}
	if a.do("GET", "/api/v1/info", nil, withCookie(c)).Code != 401 {
		t.Fatal("the session survived a logout whose request was cancelled")
	}
}
