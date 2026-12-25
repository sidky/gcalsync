package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"golang.org/x/oauth2"
	cal "google.golang.org/api/calendar/v3"
	"google.golang.org/api/option"
)

func TestPlanner(t *testing.T) {
	cut := time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC)
	d := &cal.EventDateTime{Date: "2026-03-08"}
	x, e := start(d, "America/New_York")
	check(t, e)
	if !x.Equal(cut) {
		t.Fatal(x)
	}
	d.Date = "2026-03-09"
	y, e := start(d, "America/New_York")
	check(t, e)
	if y.Sub(x) != 23*time.Hour {
		t.Fatal(y)
	}
	old := state{Hash: "a", Start: y}
	p := pair{Primary: old, Secondary: old}
	edited := state{Hash: "b", Start: y}
	other := state{Hash: "c", Start: y}
	for _, tc := range []struct {
		x, y state
		want decision
	}{
		{old, old, skip}, {old, edited, toPrimary}, {edited, old, toSecondary}, {edited, other, toPrimary}, {state{}, edited, toPrimary}, {edited, state{}, toPrimary}, {state{}, old, toSecondary}, {old, state{}, toPrimary}, {state{Hash: "b", Start: cut}, old, skip},
	} {
		if got := plan(p, tc.x, tc.y, cut); got != tc.want {
			t.Errorf("%+v got %v", tc, got)
		}
	}
	p.Primary.Start = cut
	if plan(p, state{}, old, cut) != skip {
		t.Fatal("historical cancellation")
	}
}
func TestGuards(t *testing.T) {
	a := &app{}
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), "Sign in with Google") {
		t.Fatal(w.Body.String())
	}
	if !errors.Is(a.callback(w, httptest.NewRequest("GET", "/callback?code=bad", nil)), invalid) {
		t.Fatal("bad callback")
	}
	if !revoked(&oauth2.RetrieveError{ErrorCode: "invalid_grant"}) {
		t.Fatal("revoked")
	}
	v := watch{Token: "ok", Until: time.Now().Add(time.Hour)}
	h := http.Header{}
	h.Set("X-Goog-Channel-Token", "ok")
	h.Set("X-Goog-Resource-ID", "abc")
	h.Set("X-Goog-Resource-State", "sync")
	if !validPush(h, v) {
		t.Fatal("early notification")
	}
	v.Resource = "abc"
	if !validPush(h, v) || !validPush(h, v) {
		t.Fatal("duplicate")
	}
	h.Set("X-Goog-Channel-Token", "bad")
	if validPush(h, v) {
		t.Fatal("forged")
	}
	v.Until = time.Now().Add(-time.Minute)
	h.Set("X-Goog-Channel-Token", "ok")
	if validPush(h, v) {
		t.Fatal("expired")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func service(t *testing.T, f transport) *cal.Service {
	c, e := cal.NewService(t.Context(), option.WithHTTPClient(&http.Client{Transport: f}))
	check(t, e)
	return c
}
func response(code int, v any) (*http.Response, error) {
	b, e := json.Marshal(v)
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(b)))}, e
}
func event(id string) *cal.Event {
	return &cal.Event{Id: id, Etag: "v1", Summary: "test", Start: &cal.EventDateTime{Date: "2027-01-02"}, End: &cal.EventDateTime{Date: "2027-01-03"}}
}

type fake struct {
	events       map[string]*cal.Event
	crash, stale bool
	writes       int
}

func (f *fake) request(r *http.Request) (*http.Response, error) {
	id := path.Base(r.URL.Path)
	if r.Method == "GET" {
		if id == "events" {
			page := cal.Events{TimeZone: "UTC"}
			for _, v := range f.events {
				page.Items = append(page.Items, v)
			}
			return response(200, page)
		}
		if v := f.events[id]; v != nil {
			return response(200, v)
		}
		return response(404, nil)
	}
	if r.Method != "POST" && (f.stale || r.Header.Get("If-Match") != "v1") {
		return response(412, nil)
	}
	f.writes++
	if r.Method == "DELETE" {
		delete(f.events, id)
		return response(204, nil)
	}
	var v cal.Event
	if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
		return nil, e
	}
	if r.Method == "PATCH" {
		v.Id = id
		v.ExtendedProperties = f.events[id].ExtendedProperties
	}
	v.Etag = "v1"
	f.events[v.Id] = &v
	if f.crash {
		f.crash = false
		return nil, io.ErrUnexpectedEOF
	}
	return response(200, v)
}
func TestRoundTrip(t *testing.T) {
	a, id := emulator(t)
	ctx := t.Context()
	one, two := randomID(), randomID()
	for _, k := range []string{one, two} {
		check(t, a.attach(ctx, id, k, account{Grant: "fake"}))
	}
	o, e := a.acquire(ctx, id, "lease")
	check(t, e)
	primary := &fake{events: map[string]*cal.Event{"original": event("original")}, crash: true}
	first := &fake{events: map[string]*cal.Event{"same": event("same")}}
	second := &fake{events: map[string]*cal.Event{"same": event("same")}}
	cs := map[string]*cal.Service{id: service(t, primary.request), one: service(t, first.request), two: service(t, second.request)}
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	run := func() error { return a.reconcile(ctx, id, o, cs, now) }
	o.Lease = "stale"
	if !errors.Is(run(), busy) {
		t.Fatal("stale job accepted")
	}
	o.Lease = "lease"
	if run() == nil {
		t.Fatal("expected interrupted insert")
	}
	check(t, run())
	check(t, run())
	if len(primary.events) != 3 || len(first.events) != 2 || len(second.events) != 1 || primary.writes != 2 {
		t.Fatal("duplicate or misrouted event")
	}
	check(t, o.change("default", two))
	primary.events["original"].Summary = "changed"
	first.stale = true
	if !apiCode(run(), 412) {
		t.Fatal("expected stale ETag")
	}
	first.stale = false
	check(t, run())
	for k, v := range first.events {
		if k != "same" && v.Summary != "changed" {
			t.Fatal("default changed old routing")
		}
	}
	second.events["same"].Summary = "updated"
	check(t, run())
	for k, v := range primary.events {
		if v.Summary == "updated" {
			delete(primary.events, k)
		}
	}
	second.events["same"].Summary = "conflict"
	check(t, run())
	if len(primary.events) != 3 {
		t.Fatal("missing recreated event")
	}
	check(t, o.change("unlink", one))
	// Commit removal and simulate a later cleanup job.
	_, e = a.ref(id).Set(ctx, map[string]any{"Links": o.Links, "Default": o.Default}, firestore.MergeAll)
	check(t, e)
	now = now.AddDate(1, 0, 0)
	check(t, run())
	if len(primary.events) != 1 || len(first.events) != 2 || len(second.events) != 1 {
		t.Fatal("cleanup")
	}
}
func TestRecurringExceptionAndPagination(t *testing.T) {
	c := service(t, func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if strings.HasSuffix(r.URL.Path, "/instances") {
			if q.Get("timeMax") == "" {
				t.Fatal("unbounded series query")
			}
			v := event("exception")
			v.RecurringEventId = "series"
			v.OriginalStartTime = &cal.EventDateTime{Date: "2027-01-01"}
			return response(200, cal.Events{Items: []*cal.Event{v}})
		}
		if q.Get("pageToken") == "" {
			return response(200, cal.Events{NextPageToken: "more"})
		}
		return response(200, cal.Events{Items: []*cal.Event{{Id: "series", Start: event("series").Start, Recurrence: []string{"RRULE:FREQ=DAILY"}}}})
	})
	v, e := scan(t.Context(), c, time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
	check(t, e)
	if len(v.events) != 1 || v.events["exception"] == nil {
		t.Fatal(v.events)
	}
}

func TestWatchLifecycle(t *testing.T) {
	a, id := emulator(t)
	ctx := t.Context()
	l := account{Generation: randomID()}
	opened, closed := 0, 0
	c := service(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/stop") {
			closed++
			return response(204, nil)
		}
		var ch cal.Channel
		check(t, json.NewDecoder(r.Body).Decode(&ch))
		var pending watch
		check(t, read(ctx, a.db.Collection("channels").Doc(ch.Id), &pending))
		if pending.Token != ch.Token || pending.Resource != "" {
			t.Fatal("missing reservation")
		}
		opened++
		ch.ResourceId = "resource"
		if opened == 1 {
			ch.Expiration = time.Now().Add(time.Hour).UnixMilli()
		}
		return response(200, ch)
	})
	for _, stop := range []bool{false, false, false, true} {
		check(t, a.watch(ctx, id, id, l, c, stop))
	}
	if opened != 2 || closed != 2 {
		t.Fatal(opened, closed)
	}
}

func TestQuotaDuringSecondPageAbortsScan(t *testing.T) {
	c := service(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("pageToken") == "" {
			return response(200, cal.Events{Items: []*cal.Event{event("partial")}, NextPageToken: "more"})
		}
		return response(429, nil)
	})
	v, e := scan(t.Context(), c, time.Now())
	if v != nil || !apiCode(e, 429) {
		t.Fatal("accepted incomplete snapshot", e)
	}
}

func TestTimeZoneEdit(t *testing.T) {
	v := event("v")
	v.Start = &cal.EventDateTime{DateTime: "2027-01-01T08:00:00-05:00", TimeZone: "America/New_York"}
	x, e := describe(v, "UTC")
	check(t, e)
	v.Start.TimeZone = "America/Toronto"
	y, e := describe(v, "UTC")
	check(t, e)
	if x.Hash == y.Hash {
		t.Fatal("zone change ignored")
	}
}

func TestFiniteSeriesPreservesHistory(t *testing.T) {
	if unbounded([]string{"RRULE:FREQ=DAILY;COUNT=10"}) || unbounded([]string{"RRULE:FREQ=DAILY;UNTIL=20300101"}) {
		t.Fatal("finite rule truncated")
	}
	cut := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	c := service(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/instances") {
			if r.URL.Query().Get("timeMax") != "" {
				t.Fatal("truncated finite series")
			}
			old := event("past")
			old.Start.Date = "2026-12-31"
			future := event("future")
			future.Start.Date = "2029-01-01"
			return response(200, cal.Events{Items: []*cal.Event{old, future}, TimeZone: "UTC"})
		}
		return response(200, cal.Events{Items: []*cal.Event{{Id: "series", Recurrence: []string{"RRULE:FREQ=YEARLY;COUNT=4"}}}})
	})
	v, e := scan(t.Context(), c, cut)
	check(t, e)
	for id, ev := range v.events {
		s, e := describe(ev, v.zone)
		check(t, e)
		if s.Start.After(cut) != (id == "future") {
			t.Fatal(id)
		}
	}
	if len(v.events) != 2 {
		t.Fatal("missing occurrences")
	}
}

func TestGmailReservationsMirrorPrivatelyFromSecondary(t *testing.T) {
	a, id := emulator(t)
	ctx := t.Context()
	sub := randomID()
	check(t, a.attach(ctx, id, sub, account{Grant: "fake"}))
	o, e := a.acquire(ctx, id, "lease")
	check(t, e)
	reservation := event("reservation")
	reservation.EventType = "fromGmail"
	own := event("own")
	own.EventType = "fromGmail"
	primary := &fake{events: map[string]*cal.Event{"own": own}}
	secondary := &fake{events: map[string]*cal.Event{"reservation": reservation}}
	clients := map[string]*cal.Service{id: service(t, primary.request), sub: service(t, secondary.request)}
	run := func() { check(t, a.reconcile(ctx, id, o, clients, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))) }
	run()
	run()
	if primary.writes != 1 || len(primary.events) != 2 || secondary.writes != 0 {
		t.Fatal("expected one import and no exports")
	}
	for k, v := range primary.events {
		if k == "own" {
			continue
		}
		if v.Visibility != "private" || v.EventType != "" || v.Summary != reservation.Summary {
			t.Fatal("expected a private ordinary copy")
		}
		v.Summary = "edit"
		run()
		if primary.events[k].Summary != reservation.Summary || secondary.writes != 0 {
			t.Fatal("edited Gmail original")
		}
		delete(primary.events, k)
		run()
		if len(primary.events) != 2 || secondary.writes != 0 {
			t.Fatal("deleted Gmail original")
		}
		break
	}
	reservation.Summary = "rescheduled"
	run()
	for k, v := range primary.events {
		if k != "own" && v.Summary != reservation.Summary {
			t.Fatal("missing update")
		}
	}
	reservation.Status = "cancelled"
	run()
	if len(primary.events) != 1 || secondary.writes != 0 {
		t.Fatal("failed to remove cancelled copy")
	}
}
