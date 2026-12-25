package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	cal "google.golang.org/api/calendar/v3"
)

type state struct {
	ID, Hash, ETag string
	Start          time.Time
}
type pair struct {
	Link, Generation   string
	Primary, Secondary state
	Pending            string
	Deleted            bool
	FromGmail          bool
}
type decision int

const (
	skip decision = iota
	checkpoint
	toPrimary
	toSecondary
)

func plan(p pair, x, y state, cut time.Time) decision {
	if p.Deleted {
		return skip
	}
	if x.Hash != "" && !x.Start.After(cut) || y.Hash != "" && !y.Start.After(cut) {
		return skip
	}
	if x.Hash == "" && !p.Primary.Start.After(cut) || y.Hash == "" && !p.Secondary.Start.After(cut) {
		return skip
	}
	if x.Hash == y.Hash {
		if x.Hash == "" || x.Hash != p.Primary.Hash || y.Hash != p.Secondary.Hash {
			return checkpoint
		}
		return skip
	}
	if y.Hash != p.Secondary.Hash {
		return toPrimary
	}
	if x.Hash != p.Primary.Hash {
		if p.FromGmail {
			return toPrimary
		}
		return toSecondary
	}
	return skip
}
func start(d *cal.EventDateTime, zone string) (time.Time, error) {
	if d == nil {
		return time.Time{}, invalid
	}
	if d.DateTime != "" {
		return time.Parse(time.RFC3339, d.DateTime)
	}
	loc, e := time.LoadLocation(zone)
	if e != nil {
		return time.Time{}, e
	}
	return time.ParseInLocation("2006-01-02", d.Date, loc)
}
func fields(v *cal.Event) *cal.Event {
	copy := &cal.Event{Summary: v.Summary, Description: v.Description, Location: v.Location, Start: v.Start, End: v.End, ForceSendFields: []string{"Summary", "Description", "Location"}}
	if v.EventType == "fromGmail" {
		copy.Visibility = "private"
	}
	return copy
}
func describe(v *cal.Event, zone string) (state, error) {
	if v == nil || v.Status == "cancelled" {
		return state{}, nil
	}
	t, e := start(v.Start, zone)
	if e != nil {
		return state{}, e
	}
	b, e := json.Marshal(fields(v))
	if e != nil {
		return state{}, e
	}
	return state{v.Id, fmt.Sprintf("%x", sha256.Sum256(b)), v.Etag, t}, nil
}

func unbounded(rules []string) bool {
	for _, rule := range rules {
		r := strings.ToUpper(rule)
		if strings.HasPrefix(r, "RRULE:") && !strings.Contains(r, "COUNT=") && !strings.Contains(r, "UNTIL=") {
			return true
		}
	}
	return false
}
