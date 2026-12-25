package main

import (
	"cloud.google.com/go/firestore"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func emulator(t *testing.T) (*app, string) {
	t.Helper()
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("requires local Firestore emulator")
	}
	db, e := firestore.NewClient(t.Context(), "demo-gcalsync")
	check(t, e)
	t.Cleanup(func() { db.Close() })
	a := &app{db: db}
	id := randomID()
	a.primaries = map[string]bool{id: true}
	check(t, a.attach(t.Context(), id, id, account{Grant: "fake", Email: "primary@example.test"}))
	return a, id
}
func TestAccounts(t *testing.T) {
	a, id := emulator(t)
	ctx := t.Context()
	one, two := randomID(), randomID()
	link := account{Email: "linked@example.test", Grant: "test"}
	check(t, a.attach(ctx, id, one, link))
	if !errors.Is(a.attach(ctx, id, one, link), duplicateLink) || !errors.Is(a.attach(ctx, randomID(), one, link), claimedAccount) {
		t.Fatal("duplicate")
	}
	if !errors.Is(a.attach(ctx, one, one, link), secondaryLogin) {
		t.Fatal("secondary account cannot sign in as primary")
	}
	if !errors.Is(a.attach(ctx, id, two, account{}), missingGrant) {
		t.Fatal("new link requires offline access")
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	_, s, e := a.newSession(w, req, id)
	check(t, e)
	cookie := w.Result().Cookies()[0]
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	a.handler().ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "checked disabled") {
		t.Fatal(w.Body.String())
	}
	check(t, a.attach(ctx, id, two, link))
	done := make(chan error, 2)
	for _, sub := range []string{one, two} {
		go func() {
			done <- a.edit(ctx, id, func(_ *firestore.Transaction, o *owner) error { return o.change("default", sub) })
		}()
	}
	check(t, <-done)
	check(t, <-done)
	o, e := a.acquire(ctx, id, "a")
	check(t, e)
	if _, ok := o.active()[o.Default]; !ok {
		t.Fatal("bad default")
	}
	if _, e = a.acquire(ctx, id, "b"); !errors.Is(e, busy) {
		t.Fatal(e)
	}
	check(t, a.edit(ctx, id, func(_ *firestore.Transaction, o *owner) error {
		o.Until = time.Now().Add(-time.Minute)
		return o.change("unlink", o.Default)
	}))
	next, e := a.acquire(ctx, id, "b")
	check(t, e)
	if next.Default == "" || next.Default == o.Default {
		t.Fatal("missing replacement")
	}
	check(t, next.change("unlink", next.Default))
	if next.Default != "" {
		t.Fatal("last account")
	}
	for _, tc := range []struct {
		action, csrf string
		code         int
	}{{"limit", s.CSRF, 403}, {"logout", "wrong", 403}, {"logout", s.CSRF, 303}} {
		r := httptest.NewRequest("POST", "/action", strings.NewReader(url.Values{"action": {tc.action}, "csrf": {tc.csrf}, "limit": {"0"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(cookie)
		w = httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatal(w.Code)
		}
	}
	if _, _, e = a.session(req); e == nil {
		t.Fatal("logout failed")
	}
}
func TestRetention(t *testing.T) {
	a, id := emulator(t)
	ctx := t.Context()
	for i := 0; i < 101; i++ {
		check(t, a.record(ctx, id, "event", 0))
	}
	count := func(want int) {
		t.Helper()
		d, e := a.ref(id).Collection("activity").Documents(ctx).GetAll()
		check(t, e)
		if len(d) != want {
			t.Fatal(len(d))
		}
	}
	count(100)
	check(t, a.record(ctx, id, "Retention set to 3", 3))
	count(3)
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- a.record(ctx, id, "more", 0) }()
	}
	check(t, <-done)
	check(t, <-done)
	count(3)
	other := &app{db: a.db}
	logs, e := other.history(ctx, id, 3)
	check(t, e)
	if !strings.Contains(logs, "Retention set to 3") {
		t.Fatal(logs)
	}
	logs, e = a.history(ctx, randomID(), 3)
	check(t, e)
	if logs != "" {
		t.Fatal("cross-owner read")
	}
}

func TestCancelledLinkConsumesState(t *testing.T) {
	a, id := emulator(t)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	ref, s, e := a.newSession(w, r, id)
	check(t, e)
	cookie := w.Result().Cookies()[0]
	check(t, a.start(httptest.NewRecorder(), r, ref, s, true))
	check(t, read(r.Context(), ref, &s))
	r = httptest.NewRequest("GET", "/callback?error=access_denied&state="+s.State, nil)
	r.AddCookie(cookie)
	check(t, a.callback(httptest.NewRecorder(), r))
	if !errors.Is(a.callback(httptest.NewRecorder(), r), invalid) {
		t.Fatal("state reused")
	}
	var o owner
	check(t, read(r.Context(), a.ref(id), &o))
	if len(o.Links) != 0 {
		t.Fatal("cancel created a link")
	}
}

func TestRemovedPrimaryLosesSessionAndQueuedWork(t *testing.T) {
	a, id := emulator(t)
	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	_, _, err := a.newSession(w, req, id)
	check(t, err)
	req.AddCookie(w.Result().Cookies()[0])
	delete(a.primaries, id)
	if _, _, err = a.session(req); err == nil {
		t.Fatal("session remained valid")
	}
	check(t, a.work(t.Context(), id))
	check(t, a.enqueue(t.Context(), id))
}
