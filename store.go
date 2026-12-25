package main

import (
	"cloud.google.com/go/firestore"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"strconv"
	"strings"
	"time"
)

type account struct {
	Email, Grant, Generation string
	Removing, Reauth         bool
}
type owner struct {
	Dirty          bool
	Primary        account
	Links          map[string]account
	Default, Lease string
	Until          time.Time
	Limit          int   `firestore:"logRetention"`
	Sequence       int64 `firestore:"lastLogSequence"`
}
type entry struct {
	Sequence int64
	At       time.Time
	Message  string
}

var busy = errors.New("sync in progress")
var invalid = errors.New("invalid action")

func randomID() string { b := make([]byte, 20); rand.Read(b); return hex.EncodeToString(b) }
func read(ctx context.Context, d *firestore.DocumentRef, v any) error {
	s, e := d.Get(ctx)
	if e != nil {
		return e
	}
	return s.DataTo(v)
}
func (a *app) ref(id string) *firestore.DocumentRef { return a.db.Collection("owners").Doc(id) }
func (o *owner) active() map[string]account {
	m := map[string]account{}
	for k, l := range o.Links {
		if !l.Removing {
			m[k] = l
		}
	}
	return m
}
func (o *owner) change(action, id string) error {
	l, ok := o.active()[id]
	if !ok {
		return invalid
	}
	switch action {
	case "default":
		o.Default = id
	case "unlink":
		l.Removing = true
		o.Links[id] = l
		if id == o.Default {
			o.Default = ""
			for k := range o.active() {
				o.Default = k
				break
			}
		}
	default:
		return invalid
	}
	return nil
}

// A transaction serializes link changes with lease acquisition and log sequencing.
func (a *app) edit(ctx context.Context, id string, fn func(*firestore.Transaction, *owner) error) error {
	ref := a.ref(id)
	return a.db.RunTransaction(ctx, func(ctx context.Context, t *firestore.Transaction) error {
		o := owner{Limit: 100, Links: map[string]account{}}
		s, e := t.Get(ref)
		if e == nil {
			if e = s.DataTo(&o); e != nil {
				return e
			}
		} else if status.Code(e) != codes.NotFound {
			return e
		}
		if e = fn(t, &o); e != nil {
			return e
		}
		return t.Set(ref, o)
	})
}

var (
	secondaryLogin = fmt.Errorf("secondary login: %w", invalid)
	claimedAccount = fmt.Errorf("claimed account: %w", invalid)
	duplicateLink  = fmt.Errorf("duplicate link: %w", invalid)
	pendingRemoval = fmt.Errorf("pending removal: %w", invalid)
	missingGrant   = fmt.Errorf("missing grant: %w", invalid)
)

func (a *app) attach(ctx context.Context, id, sub string, l account) error {
	return a.edit(ctx, id, func(t *firestore.Transaction, o *owner) error {
		if o.Until.After(time.Now()) {
			return busy
		}
		claim := a.db.Collection("identities").Doc(sub)
		s, e := t.Get(claim)
		if e == nil && s.Data()["owner"] != id {
			if sub == id {
				return secondaryLogin
			}
			return claimedAccount
		}
		if e != nil && status.Code(e) != codes.NotFound {
			return e
		}
		old, found := o.Links[sub]
		if found && old.Removing {
			return pendingRemoval
		}
		if found && !old.Reauth {
			return duplicateLink
		}
		if sub == id {
			old = o.Primary
		}
		if l.Grant == "" {
			l.Grant = old.Grant
		}
		if l.Grant == "" {
			return missingGrant
		}
		l.Generation = old.Generation
		if l.Generation == "" {
			l.Generation = randomID()
		}
		if sub == id {
			o.Primary = l
		} else {
			o.Links[sub] = l
			if o.Default == "" {
				o.Default = sub
			}
		}
		return t.Set(claim, map[string]string{"owner": id})
	})
}
func (a *app) record(ctx context.Context, id, msg string, n int) error {
	col := a.ref(id).Collection("activity")
	err := a.edit(ctx, id, func(t *firestore.Transaction, o *owner) error {
		if n > 0 {
			o.Limit = n
		}
		o.Sequence++
		if o.Sequence > int64(o.Limit) {
			if e := t.Delete(col.Doc(strconv.FormatInt(o.Sequence-int64(o.Limit), 10))); e != nil {
				return e
			}
		}
		return t.Create(col.Doc(strconv.FormatInt(o.Sequence, 10)), entry{o.Sequence, time.Now().UTC(), msg})
	})
	if err != nil {
		return err
	}
	return a.trim(ctx, id)
}
func (a *app) trim(ctx context.Context, id string) error {
	var o owner
	if e := read(ctx, a.ref(id), &o); e != nil {
		return e
	}
	q := a.ref(id).Collection("activity").Where("Sequence", "<=", o.Sequence-int64(o.Limit)).Limit(400)
	for {
		rows, e := q.Documents(ctx).GetAll()
		if e != nil || len(rows) == 0 {
			return e
		}
		b := a.db.Batch()
		for _, r := range rows {
			b.Delete(r.Ref)
		}
		if _, e = b.Commit(ctx); e != nil {
			return e
		}
	}
}
func (a *app) history(ctx context.Context, id string, n int) (string, error) {
	rows, e := a.ref(id).Collection("activity").OrderBy("Sequence", firestore.Desc).Limit(n).Documents(ctx).GetAll()
	if e != nil {
		return "", e
	}
	var result strings.Builder
	for _, s := range rows {
		var v entry
		if e = s.DataTo(&v); e != nil {
			return "", e
		}
		fmt.Fprintf(&result, "%s  %s\n", v.At.Format(time.RFC3339), v.Message)
	}
	return result.String(), nil
}
