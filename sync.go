package main

import (
	"context"
	"errors"
	"time"

	"cloud.google.com/go/firestore"
	cal "google.golang.org/api/calendar/v3"
)

type calendar struct {
	api    *cal.Service
	events map[string]*cal.Event
	zone   string
}

const marker = "gcalSyncPair"

// Split at the occurrence boundary. Google expands the source rules and
// exceptions so a write can target a single instance without changing history.
func scan(ctx context.Context, c *cal.Service, cut time.Time) (*calendar, error) {
	v := &calendar{api: c, events: map[string]*cal.Event{}}
	var masters []*cal.Event
	collect := func(page *cal.Events) error {
		if page.TimeZone != "" {
			v.zone = page.TimeZone
		}
		for _, ev := range page.Items {
			if ev.Status == "cancelled" || ev.EventType != "" && ev.EventType != "default" && ev.EventType != "fromGmail" {
				continue
			}
			if len(ev.Recurrence) > 0 {
				masters = append(masters, ev)
				continue
			}
			v.events[ev.Id] = ev
		}
		return nil
	}
	since := cut.UTC().Format(time.RFC3339)
	if e := c.Events.List("primary").TimeMin(since).MaxResults(2500).Pages(ctx, collect); e != nil {
		return nil, e
	}
	for _, m := range masters {
		q := c.Events.Instances("primary", m.Id).TimeMin(since).MaxResults(2500)
		// Finite rules can be fully paged. Bound open-ended rules even when
		// the first occurrence is beyond the next year.
		if unbounded(m.Recurrence) {
			first, e := start(m.Start, v.zone)
			if e != nil {
				return nil, e
			}
			anchor := cut.Add(168 * time.Hour)
			if first.After(anchor) {
				anchor = first
			}
			q.TimeMax(anchor.AddDate(1, 0, 0).UTC().Format(time.RFC3339))
		}
		if e := q.Pages(ctx, collect); e != nil {
			return nil, e
		}
	}
	return v, nil
}

func (c *calendar) get(ctx context.Context, id string) (*cal.Event, error) {
	if v := c.events[id]; v != nil {
		return v, nil
	}
	v, e := c.api.Events.Get("primary", id).Context(ctx).Do()
	if apiCode(e, 410) {
		return nil, nil
	}
	if apiCode(e, 404) {
		// Confirm calendar access independently before treating a missing ID as deleted.
		_, e = c.api.Events.List("primary").MaxResults(1).Context(ctx).Do()
		return nil, e
	}
	if e != nil {
		return nil, e
	}
	if v.Status == "cancelled" {
		return nil, nil
	}
	if len(v.Recurrence) > 0 {
		return nil, errors.New("series master requires review")
	}
	return v, nil
}
func provenance(v *cal.Event) string {
	if v != nil && v.ExtendedProperties != nil {
		return v.ExtendedProperties.Private[marker]
	}
	return ""
}
func (c *calendar) remove(ctx context.Context, v *cal.Event) error {
	if v == nil {
		return nil
	}
	if v.Etag == "" {
		return invalid
	}
	q := c.api.Events.Delete("primary", v.Id).SendUpdates("none").Context(ctx)
	q.Header().Set("If-Match", v.Etag)
	return q.Do()
}
func (c *calendar) write(ctx context.Context, src, dst *cal.Event, id, key string) (*cal.Event, error) {
	if src == nil {
		return nil, c.remove(ctx, dst)
	}
	v := fields(src)
	if dst == nil {
		v.Id = id
		v.ExtendedProperties = &cal.EventExtendedProperties{Private: map[string]string{marker: key}}
		return c.api.Events.Insert("primary", v).SendUpdates("none").Context(ctx).Do()
	}
	if dst.Etag == "" {
		return nil, invalid
	}
	q := c.api.Events.Patch("primary", dst.Id, v).SendUpdates("none").Context(ctx)
	q.Header().Set("If-Match", dst.Etag)
	return q.Do()
}

type job struct {
	app       *app
	id        string
	cut       time.Time
	calendars map[string]*calendar
	pairs     *firestore.CollectionRef
	seen      map[string]map[string]bool
}

func (j *job) save(ctx context.Context, ref *firestore.DocumentRef, p pair, msg string) error {
	if _, e := ref.Set(ctx, p); e != nil {
		return e
	}
	if msg != "" {
		return j.app.record(ctx, j.id, msg, 0)
	}
	return nil
}
func (j *job) apply(ctx context.Context, ref *firestore.DocumentRef, p pair, fresh bool) error {
	a, b := j.calendars[j.id], j.calendars[p.Link]
	j.seen[j.id][p.Primary.ID] = true
	j.seen[p.Link][p.Secondary.ID] = true
	if p.Deleted || (p.Pending == "" && !p.Primary.Start.After(j.cut) && !p.Secondary.Start.After(j.cut) && a.events[p.Primary.ID] == nil && b.events[p.Secondary.ID] == nil) {
		return nil
	}
	var x, y *cal.Event
	var e error
	if !fresh || p.Pending != "primary" {
		x, e = a.get(ctx, p.Primary.ID)
	}
	if e != nil {
		return e
	}
	if !fresh || p.Pending != "secondary" {
		y, e = b.get(ctx, p.Secondary.ID)
	}
	if e != nil {
		return e
	}
	xs, e := describe(x, a.zone)
	if e != nil {
		return e
	}
	ys, e := describe(y, b.zone)
	if e != nil {
		return e
	}
	var d decision
	switch p.Pending {
	case "primary":
		if x == nil {
			d = toPrimary
		} else if provenance(x) != ref.ID {
			return invalid
		} else {
			d = checkpoint
		}
	case "secondary":
		if y == nil {
			d = toSecondary
		} else if provenance(y) != ref.ID {
			return invalid
		} else {
			d = checkpoint
		}
	default:
		d = plan(p, xs, ys, j.cut)
	}
	if d == skip {
		return nil
	}
	msg := ""
	if d == toPrimary || d == toSecondary {
		dst, src, old, target, side := a, y, x, &p.Primary, "primary"
		if d == toSecondary {
			dst, src, old, target, side = b, x, y, &p.Secondary, "secondary"
		}
		source := ys
		if d == toSecondary {
			source = xs
		}
		if src != nil && !source.Start.After(j.cut) {
			return nil
		}
		if old == nil && src != nil && p.Pending == "" {
			target.ID = randomID()
			p.Pending = side
			if e = j.save(ctx, ref, p, ""); e != nil {
				return e
			}
		}
		var res *cal.Event
		if src != nil || old != nil {
			res, e = dst.write(ctx, src, old, target.ID, ref.ID)
			if e != nil {
				return e
			}
			msg = "Updated " + side + " event"
			if src == nil {
				msg = "Deleted " + side + " event"
			} else if old == nil {
				msg = "Created " + side + " event"
			}
		}
		if d == toPrimary {
			xs, e = describe(res, a.zone)
		} else {
			ys, e = describe(res, b.zone)
		}
		if e != nil {
			return e
		}
	}
	if xs.Hash == "" && ys.Hash == "" {
		p.Deleted = true
	} else if xs.Hash != "" && ys.Hash != "" {
		// On recovery, keep the reserved source snapshot so a concurrent edit
		// remains visible on the next pass.
		if d == checkpoint && p.Pending == "primary" {
			ys = p.Secondary
		}
		if d == checkpoint && p.Pending == "secondary" {
			xs = p.Primary
		}
		p.Primary, p.Secondary = xs, ys
	} else if d == checkpoint {
		p.Pending = ""
		return j.save(ctx, ref, p, "")
	}
	p.Pending = ""
	return j.save(ctx, ref, p, msg)
}
func (j *job) fresh(ctx context.Context, sub, link string, l account) error {
	c := j.calendars[sub]
	for id, v := range c.events {
		if j.seen[sub][id] || provenance(v) != "" || (sub == j.id && v.EventType == "fromGmail") {
			continue
		}
		s, e := describe(v, c.zone)
		if e != nil {
			return e
		}
		if !s.Start.After(j.cut) {
			continue
		}
		p := pair{Link: link, Generation: l.Generation, FromGmail: v.EventType == "fromGmail"}
		if sub == j.id {
			p.Primary = s
			p.Secondary.ID = randomID()
			p.Pending = "secondary"
		} else {
			p.Secondary = s
			p.Primary.ID = randomID()
			p.Pending = "primary"
		}
		ref := j.pairs.Doc(randomID())
		if _, e = ref.Create(ctx, p); e != nil {
			return e
		}
		if e = j.apply(ctx, ref, p, true); e != nil {
			return e
		}
	}
	return nil
}
func (a *app) reconcile(ctx context.Context, id string, o owner, clients map[string]*cal.Service, now time.Time) error {
	var current owner
	if err := read(ctx, a.ref(id), &current); err != nil {
		return err
	}
	if current.Lease != o.Lease || !current.Until.After(time.Now()) {
		return busy
	}
	if len(o.Links) == 0 {
		return nil
	}
	j := job{a, id, now.Add(-168 * time.Hour), map[string]*calendar{}, a.ref(id).Collection("pairs"), map[string]map[string]bool{}}
	for sub, c := range clients {
		if o.Links[sub].Removing {
			continue
		}
		v, e := scan(ctx, c, j.cut)
		if e != nil {
			return e
		}
		j.calendars[sub] = v
		j.seen[sub] = map[string]bool{}
	}
	rows, e := j.pairs.Documents(ctx).GetAll()
	if e != nil {
		return e
	}
	for _, s := range rows {
		var p pair
		if e = s.DataTo(&p); e != nil {
			return e
		}
		l, ok := o.Links[p.Link]
		if !ok || l.Generation != p.Generation {
			continue
		}
		if l.Removing {
			c := j.calendars[id]
			j.seen[id][p.Primary.ID] = true
			if !p.Deleted {
				v, e := c.get(ctx, p.Primary.ID)
				if e != nil {
					return e
				}
				if p.Pending == "primary" && v != nil && provenance(v) != s.Ref.ID {
					return invalid
				}
				if e = c.remove(ctx, v); e != nil {
					return e
				}
				p.Deleted = true
				if e = j.save(ctx, s.Ref, p, "Removed paired primary event"); e != nil {
					return e
				}
			}
			continue
		}
		if e = j.apply(ctx, s.Ref, p, false); e != nil {
			return e
		}
	}
	for sub, l := range o.Links {
		if l.Removing {
			e = a.edit(ctx, id, func(t *firestore.Transaction, v *owner) error {
				if v.Lease != o.Lease || v.Links[sub].Generation != l.Generation {
					return busy
				}
				delete(v.Links, sub)
				return t.Delete(a.db.Collection("identities").Doc(sub))
			})
			if e != nil {
				return e
			}
		} else if e = j.fresh(ctx, sub, sub, l); e != nil {
			return e
		}
	}
	if o.Default != "" {
		return j.fresh(ctx, id, o.Default, o.Links[o.Default])
	}
	return nil
}
