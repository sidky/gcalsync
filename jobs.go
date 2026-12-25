package main

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"golang.org/x/oauth2"
	cal "google.golang.org/api/calendar/v3"
	"google.golang.org/api/cloudkms/v1"
	"google.golang.org/api/cloudtasks/v2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/idtoken"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

func (a *app) enqueue(ctx context.Context, id string) error {
	if !a.allowsPrimary(id) {
		return nil
	}
	req := &cloudtasks.HttpRequest{Url: a.origin + "/worker", HttpMethod: "POST", Body: encode(id), OidcToken: &cloudtasks.OidcToken{ServiceAccountEmail: a.caller, Audience: a.origin}}
	_, e := a.tasks.Projects.Locations.Queues.Tasks.Create(a.queue, &cloudtasks.CreateTaskRequest{Task: &cloudtasks.Task{HttpRequest: req, DispatchDeadline: "480s"}}).Context(ctx).Do()
	return e
}
func (a *app) internal(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	p, e := idtoken.Validate(ctx, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), a.origin)
	if e != nil || p.Issuer != "https://accounts.google.com" || p.Claims["email"] != a.caller || p.Claims["email_verified"] != true {
		return invalid
	}
	if r.URL.Path == "/maintenance" {
		it := a.db.Collection("owners").Documents(ctx)
		defer it.Stop()
		for {
			d, e := it.Next()
			if e == iterator.Done {
				return nil
			}
			if e != nil {
				return e
			}
			if e = a.enqueue(ctx, d.Ref.ID); e != nil {
				return e
			}
		}
	}
	b, e := io.ReadAll(io.LimitReader(r.Body, 256))
	if e != nil || len(b) == 0 || strings.Contains(string(b), "/") {
		return invalid
	}
	return a.work(ctx, string(b))
}

type watch struct {
	Owner, Subject, Generation, Token, Resource string
	Until                                       time.Time
}

func validPush(h http.Header, v watch) bool {
	resource := h.Get("X-Goog-Resource-ID")
	return v.Token != "" && subtle.ConstantTimeCompare([]byte(h.Get("X-Goog-Channel-Token")), []byte(v.Token)) == 1 && time.Now().Before(v.Until) && resource != "" && (resource == v.Resource || v.Resource == "" && h.Get("X-Goog-Resource-State") == "sync")
}
func (a *app) push(w http.ResponseWriter, r *http.Request) error {
	id := r.Header.Get("X-Goog-Channel-ID")
	if len(id) != 40 || strings.Contains(id, "/") {
		return invalid
	}
	var v watch
	if read(r.Context(), a.db.Collection("channels").Doc(id), &v) != nil || !validPush(r.Header, v) {
		return invalid
	}
	if !a.allowsPrimary(v.Owner) || v.Resource == "" {
		return nil
	} // registration itself runs a full reconciliation
	queued := false
	e := a.edit(r.Context(), v.Owner, func(_ *firestore.Transaction, o *owner) error {
		l := o.Links[v.Subject]
		if v.Subject == v.Owner {
			l = o.Primary
		}
		if l.Generation != v.Generation || l.Removing {
			return invalid
		}
		queued = o.Until.After(time.Now())
		if queued {
			o.Dirty = true
		}
		return nil
	})
	if e != nil || queued {
		return e
	}
	return a.enqueue(r.Context(), v.Owner)
}
func apiCode(e error, n int) bool { var g *googleapi.Error; return errors.As(e, &g) && g.Code == n }
func (a *app) watch(ctx context.Context, id, sub string, l account, c *cal.Service, stop bool) error {
	col := a.db.Collection("channels")
	rows, e := col.Where("Generation", "==", l.Generation).Documents(ctx).GetAll()
	if e != nil {
		return e
	}
	var stale []*firestore.DocumentSnapshot
	current := false
	for _, s := range rows {
		var v watch
		if e = s.DataTo(&v); e != nil {
			return e
		}
		if !stop && v.Resource != "" && time.Until(v.Until) > 2*time.Hour {
			current = true
		} else {
			stale = append(stale, s)
		}
	}
	if !stop && !current {
		ref := col.Doc(randomID())
		v := watch{id, sub, l.Generation, randomID(), "", time.Now().Add(10 * time.Minute)}
		if _, e = ref.Create(ctx, v); e != nil {
			return e
		}
		res, e := c.Events.Watch("primary", &cal.Channel{Id: ref.ID, Address: a.origin + "/push", Type: "web_hook", Token: v.Token, Expiration: time.Now().Add(6 * 24 * time.Hour).UnixMilli()}).Context(ctx).Do()
		if e != nil {
			return e
		}
		v.Resource = res.ResourceId
		v.Until = time.UnixMilli(res.Expiration)
		if _, e = ref.Set(ctx, v); e != nil {
			return e
		}
	}
	for _, s := range stale {
		var v watch
		if e = s.DataTo(&v); e != nil {
			return e
		}
		if c != nil && v.Resource != "" && time.Now().Before(v.Until) {
			e = c.Channels.Stop(&cal.Channel{Id: s.Ref.ID, ResourceId: v.Resource}).Context(ctx).Do()
			if e != nil && !apiCode(e, 404) && !apiCode(e, 410) {
				return e
			}
		}
		if _, e = s.Ref.Delete(ctx); e != nil {
			return e
		}
	}
	return nil
}
func (a *app) client(ctx context.Context, id, sub string, l account) (*cal.Service, error) {
	v, e := a.kms.Projects.Locations.KeyRings.CryptoKeys.Decrypt(a.key, &cloudkms.DecryptRequest{Ciphertext: l.Grant, AdditionalAuthenticatedData: encode(id + "/" + sub)}).Context(ctx).Do()
	if e != nil {
		return nil, e
	}
	b, e := base64.StdEncoding.DecodeString(v.Plaintext)
	if e != nil {
		return nil, e
	}
	ts := a.oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: string(b)})
	if _, e = ts.Token(); e != nil {
		return nil, e
	}
	return cal.NewService(ctx, option.WithTokenSource(ts))
}
func revoked(e error) bool {
	var r *oauth2.RetrieveError
	return errors.As(e, &r) && r.ErrorCode == "invalid_grant" || apiCode(e, 401)
}
func (a *app) acquire(ctx context.Context, id, key string) (owner, error) {
	var snapshot owner
	e := a.edit(ctx, id, func(t *firestore.Transaction, o *owner) error {
		if o.Primary.Generation == "" {
			return invalid
		}
		if o.Until.After(time.Now()) {
			return busy
		}
		o.Dirty = false
		o.Lease = key
		o.Until = time.Now().Add(8 * time.Minute)
		snapshot = *o
		return nil
	})
	return snapshot, e
}
func (a *app) work(parent context.Context, id string) (result error) {
	if !a.allowsPrimary(id) {
		return nil
	}
	key := randomID()
	o, e := a.acquire(parent, id, key)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(parent, 6*time.Minute)
	defer cancel()
	defer func() {
		release, done := context.WithTimeout(context.WithoutCancel(parent), 10*time.Second)
		defer done()
		dirty := false
		err := a.edit(release, id, func(t *firestore.Transaction, v *owner) error {
			if v.Lease != key {
				return busy
			}
			dirty = v.Dirty
			v.Lease = ""
			v.Until = time.Time{}
			return nil
		})
		if err == nil && dirty {
			err = a.enqueue(release, id)
		}
		if result == nil {
			result = err
		}
	}()
	e = a.run(ctx, id, o)
	if e != nil {
		a.record(parent, id, "Refresh failed. Check account access and retry.", 0)
	}
	return e
}
func (a *app) run(ctx context.Context, id string, o owner) error {
	clients := map[string]*cal.Service{}
	all := map[string]account{id: o.Primary}
	for k, l := range o.Links {
		all[k] = l
	}
	var watchErr error
	for sub, l := range all {
		if l.Removing && l.Grant == "" {
			continue
		}
		c, e := a.client(ctx, id, sub, l)
		if e != nil {
			if !revoked(e) {
				return e
			}
			if !l.Removing {
				l.Reauth = true
				return a.edit(ctx, id, func(t *firestore.Transaction, v *owner) error {
					if sub == id {
						v.Primary = l
					} else {
						v.Links[sub] = l
					}
					return nil
				})
			}
		}
		clients[sub] = c
		if e = a.watch(ctx, id, sub, l, c, l.Removing || sub == id && len(o.active()) == 0); e != nil {
			if l.Removing {
				return e
			}
			watchErr = e
		}
		if l.Removing {
			if e = a.edit(ctx, id, func(_ *firestore.Transaction, v *owner) error {
				if v.Lease != o.Lease || v.Links[sub].Generation != l.Generation {
					return busy
				}
				l.Grant = ""
				v.Links[sub] = l
				return nil
			}); e != nil {
				return e
			}
		}
	}
	if a.writes {
		if e := a.reconcile(ctx, id, o, clients, time.Now()); e != nil {
			return e
		}
	}
	if watchErr != nil {
		return watchErr
	}
	return a.trim(ctx, id)
}
