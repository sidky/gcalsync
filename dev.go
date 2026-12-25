package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"cloud.google.com/go/firestore"
	"golang.org/x/oauth2"
	cal "google.golang.org/api/calendar/v3"
	"google.golang.org/api/option"
)

// Local sessions use a fresh emulator namespace. Neither Google credentials
// nor real calendar content are saved in the emulator.
func localApp(ctx context.Context, mode, port string) (*app, error) {
	if os.Getenv("GAE_ENV") != "" || os.Getenv("BASE_URL") != "" || os.Getenv("FIRESTORE_EMULATOR_HOST") != "127.0.0.1:8787" {
		return nil, errors.New("local mode requires the loopback Firestore emulator and no deployed configuration")
	}
	a := &app{local: mode, origin: "http://localhost:" + port}
	switch mode {
	case "demo":
	case "google":
		b, e := os.ReadFile(os.Getenv("GOOGLE_OAUTH_FILE"))
		if e != nil {
			return nil, errors.New("provide GOOGLE_OAUTH_FILE pointing to your downloaded Google Web client JSON")
		}
		var config struct {
			Web struct {
				ID        string   `json:"client_id"`
				Secret    string   `json:"client_secret"`
				Redirects []string `json:"redirect_uris"`
			} `json:"web"`
		}
		if json.Unmarshal(b, &config) != nil || config.Web.ID == "" || config.Web.Secret == "" {
			return nil, errors.New("expected a Google Web OAuth client JSON file")
		}
		a.oauth = googleOAuth(a.origin, config.Web.ID, config.Web.Secret)
		a.oauth.Scopes = []string{"openid", "email", cal.CalendarEventsReadonlyScope}
	default:
		return nil, errors.New("expected demo or google")
	}
	db, e := firestore.NewClient(ctx, "demo-gcal-"+randomID()[:12])
	if e != nil {
		return nil, e
	}
	a.db = db
	return a, nil
}

func (a *app) localHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != strings.TrimPrefix(a.origin, "http://") || r.Method == "POST" && r.Header.Get("Origin") != a.origin {
			http.Error(w, "Open "+a.origin, 403)
			return
		}
		switch r.URL.Path {
		case "/worker", "/maintenance", "/push":
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *app) demoLogin(w http.ResponseWriter, r *http.Request, s session) error {
	id, sub, email := "demo", "demo", "primary@example.test"
	if s.Link {
		id = s.ID
		sub = randomID()
		email = "secondary-" + sub[:5] + "@example.test"
	}
	if e := a.attach(r.Context(), id, sub, account{Email: email, Grant: "demo"}); e != nil {
		return e
	}
	if !s.Link {
		if _, _, e := a.newSession(w, r, id); e != nil {
			return e
		}
	}
	return a.localSuccess(w, r, id, "Demo account connected")
}

func (a *app) localSuccess(w http.ResponseWriter, r *http.Request, id, msg string) error {
	if e := a.record(r.Context(), id, msg, 0); e != nil {
		return e
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return nil
}

func checkCalendar(ctx context.Context, token *oauth2.Token) error {
	c, e := cal.NewService(ctx, option.WithTokenSource(oauth2.StaticTokenSource(token)))
	if e != nil {
		return e
	}
	_, e = c.Events.List("primary").MaxResults(1).Fields("kind").Context(ctx).Do()
	if e != nil {
		return fmt.Errorf("calendar read failed: %w", e)
	}
	return nil
}
