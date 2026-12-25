package main

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	cal "google.golang.org/api/calendar/v3"
	"google.golang.org/api/cloudkms/v1"
	"google.golang.org/api/cloudtasks/v2"
	"google.golang.org/api/idtoken"
	"google.golang.org/api/secretmanager/v1"
)

//go:embed home.html
var page string
var home = template.Must(template.New("home").Parse(page))

type app struct {
	local                      string
	db                         *firestore.Client
	oauth                      oauth2.Config
	kms                        *cloudkms.Service
	tasks                      *cloudtasks.Service
	origin, key, queue, caller string
	writes                     bool
	primaries                  map[string]bool
}

func parsePrimaries(data []byte) (map[string]bool, error) {
	var config map[string][]string
	if json.Unmarshal(data, &config) != nil || len(config) != 1 || len(config["primary"]) == 0 {
		return nil, invalid
	}
	ids := make(map[string]bool)
	for _, id := range config["primary"] {
		if id == "" || len(id) > 255 || strings.ContainsAny(id, "/ \t\r\n@") {
			return nil, invalid
		}
		ids[id] = true
	}
	return ids, nil
}

func (a *app) allowsPrimary(id string) bool {
	return id != "" && (a.local != "" || a.primaries[id])
}

func configure(ctx context.Context) (*app, error) {
	a := &app{origin: os.Getenv("BASE_URL"), key: os.Getenv("KMS_KEY"), queue: os.Getenv("TASK_QUEUE"), caller: os.Getenv("TASK_CALLER"), writes: os.Getenv("ENABLE_WRITES") == "true"}
	if a.origin == "" {
		return a, nil
	}
	if !strings.HasPrefix(a.origin, "https://") || os.Getenv("ALLOWLIST_SECRET_VERSION") == "" || a.key == "" || a.queue == "" || a.caller == "" || os.Getenv("CLIENT_ID") == "" {
		return nil, invalid
	}
	var e error
	a.db, e = firestore.NewClient(ctx, os.Getenv("GOOGLE_CLOUD_PROJECT"))
	if e != nil {
		return nil, e
	}
	a.kms, e = cloudkms.NewService(ctx)
	if e != nil {
		return nil, e
	}
	a.tasks, e = cloudtasks.NewService(ctx)
	if e != nil {
		return nil, e
	}
	sm, e := secretmanager.NewService(ctx)
	if e != nil {
		return nil, e
	}
	loadSecret := func(name string) ([]byte, error) {
		secret, e := sm.Projects.Secrets.Versions.Access(os.Getenv(name)).Context(ctx).Do()
		if e != nil {
			return nil, e
		}
		return base64.StdEncoding.DecodeString(secret.Payload.Data)
	}
	data, e := loadSecret("ALLOWLIST_SECRET_VERSION")
	if e != nil {
		return nil, e
	}
	a.primaries, e = parsePrimaries(data)
	if e != nil {
		return nil, e
	}
	b, e := loadSecret("CLIENT_SECRET_VERSION")
	if e != nil {
		return nil, e
	}
	clientID := os.Getenv("CLIENT_ID")
	clientSecret, e := parseClientSecret(b, clientID)
	if e != nil {
		return nil, e
	}
	a.oauth = googleOAuth(a.origin, clientID, clientSecret)
	return a, nil
}

// Only extract credentials. The server controls the callback and Google endpoints.
func parseClientSecret(data []byte, clientID string) (string, error) {
	value := strings.TrimSpace(string(data))
	if strings.HasPrefix(value, "{") {
		var doc struct {
			Web struct {
				ID     string `json:"client_id"`
				Secret string `json:"client_secret"`
			} `json:"web"`
		}
		if json.Unmarshal(data, &doc) != nil || doc.Web.ID != clientID {
			return "", errors.New("invalid or mismatched Google Web client")
		}
		value = strings.TrimSpace(doc.Web.Secret)
	}
	if value == "" {
		return "", errors.New("missing Google client secret")
	}
	return value, nil
}

func googleOAuth(origin, clientID, secret string) oauth2.Config {
	return oauth2.Config{
		ClientID: clientID, ClientSecret: secret,
		Endpoint: google.Endpoint, RedirectURL: origin + "/callback",
		Scopes: []string{"openid", "email", cal.CalendarEventsScope},
	}
}

func (a *app) authorizationURL(s session) string {
	access := oauth2.AccessTypeOffline
	if a.local != "" {
		access = oauth2.AccessTypeOnline
	}
	return a.oauth.AuthCodeURL(s.State, access,
		oauth2.S256ChallengeOption(s.Verifier),
		oauth2.SetAuthURLParam("nonce", s.Nonce),
		oauth2.SetAuthURLParam("prompt", "consent select_account"))
}

func routes() http.Handler {
	a, e := configure(context.Background())
	if e != nil {
		log.Fatal("check Google Cloud configuration")
	}
	return a.handler()
}
func (a *app) handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "gcalsync is running") })
	for path, h := range map[string]func(http.ResponseWriter, *http.Request) error{
		"GET /{$}": a.dashboard, "GET /login": a.login, "POST /action": a.action, "GET /callback": a.callback, "POST /push": a.push, "POST /worker": a.internal, "POST /maintenance": a.internal,
	} {
		m.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
			if a.db == nil && r.URL.Path != "/" {
				http.Error(w, "Configure Google Cloud to enable sync.", 503)
				return
			}
			if e := h(w, r); e != nil {
				switch {
				case errors.Is(e, expiredLogin):
					http.Error(w, "This sign-in link expired or was already used. Start again from the home page.", 403)
				case errors.Is(e, invalid):
					http.Error(w, invalidMessage(e), http.StatusForbidden)
				case errors.Is(e, busy):
					http.Error(w, "Sync running. Please retry shortly.", 409)
				default:
					log.Print("operation failed: ", r.URL.Path)
					http.Error(w, "Operation failed. Please retry.", 503)
				}
			}
		})
	}
	return m
}

var primaryLink = fmt.Errorf("primary link: %w", invalid)

func invalidMessage(err error) string {
	switch {
	case errors.Is(err, secondaryLogin):
		return "This Google account is linked as a secondary calendar. Sign in with your primary Google account."
	case errors.Is(err, claimedAccount):
		return "This Google account already belongs to another sync setup. Choose a different account."
	case errors.Is(err, primaryLink):
		return "This is your primary Google account. Choose a different account to link."
	case errors.Is(err, duplicateLink):
		return "This account is already linked. Return to the dashboard to manage it."
	case errors.Is(err, pendingRemoval):
		return "This account is being unlinked. Try again after removal finishes."
	case errors.Is(err, missingGrant):
		return "Google did not provide offline access. Start again and grant Calendar access."
	default:
		return "Invalid request. Return to the home page and try again."
	}
}

type session struct {
	ID, CSRF, State, Verifier, Nonce string
	Link                             bool
	Expires, Deadline                time.Time
}

func (a *app) cookieName() string {
	if a.local != "" {
		return "gcalsync-dev"
	}
	return "__Host-gcal"
}

func (a *app) session(r *http.Request) (*firestore.DocumentRef, session, error) {
	var s session
	c, e := r.Cookie(a.cookieName())
	if e != nil || len(c.Value) != 40 || strings.Contains(c.Value, "/") {
		return nil, s, invalid
	}
	ref := a.db.Collection("sessions").Doc(c.Value)
	if read(r.Context(), ref, &s) != nil || time.Now().After(s.Expires) || (s.ID != "" && !a.allowsPrimary(s.ID)) {
		return nil, s, invalid
	}
	return ref, s, nil
}
func (a *app) newSession(w http.ResponseWriter, r *http.Request, id string) (*firestore.DocumentRef, session, error) {
	s := session{ID: id, CSRF: randomID(), Expires: time.Now().Add(12 * time.Hour)}
	ref := a.db.Collection("sessions").Doc(randomID())
	_, e := ref.Create(r.Context(), s)
	if e == nil {
		http.SetCookie(w, &http.Cookie{Name: a.cookieName(), Value: ref.ID, Path: "/", HttpOnly: true, Secure: a.local == "", SameSite: http.SameSiteLaxMode, Expires: s.Expires})
	}
	return ref, s, e
}
func (a *app) dashboard(w http.ResponseWriter, r *http.Request) error {
	var data struct {
		session
		Owner  owner
		Logs   string
		Count  int
		Writes bool
		Local  string
	}
	data.Local = a.local
	if a.db != nil {
		_, s, e := a.session(r)
		if e == nil && s.ID != "" {
			data.Writes = a.writes
			data.session = s
			if e = read(r.Context(), a.ref(s.ID), &data.Owner); e != nil {
				return e
			}
			data.Count = len(data.Owner.active())
			data.Logs, e = a.history(r.Context(), s.ID, data.Owner.Limit)
			if e != nil {
				return e
			}
		}
	}
	return home.Execute(w, data)
}
func (a *app) login(w http.ResponseWriter, r *http.Request) error {
	if a.local == "demo" {
		return a.demoLogin(w, r, session{})
	}
	ref, s, e := a.newSession(w, r, "")
	if e != nil {
		return e
	}
	return a.start(w, r, ref, s, false)
}
func (a *app) start(w http.ResponseWriter, r *http.Request, ref *firestore.DocumentRef, s session, link bool) error {
	s.State = randomID()
	s.Nonce = randomID()
	s.Verifier = oauth2.GenerateVerifier()
	s.Link = link
	s.Deadline = time.Now().Add(10 * time.Minute)
	if _, e := ref.Update(r.Context(), []firestore.Update{{Path: "State", Value: s.State}, {Path: "Nonce", Value: s.Nonce}, {Path: "Verifier", Value: s.Verifier}, {Path: "Link", Value: link}, {Path: "Deadline", Value: s.Deadline}}); e != nil {
		return e
	}
	http.Redirect(w, r, a.authorizationURL(s), http.StatusSeeOther)
	return nil
}

var expiredLogin = fmt.Errorf("expired login: %w", invalid)

func (a *app) callback(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	ref, s, e := a.session(r)
	if e != nil || s.State == "" || s.State != r.URL.Query().Get("state") || time.Now().After(s.Deadline) {
		return expiredLogin
	}
	e = a.db.RunTransaction(ctx, func(ctx context.Context, t *firestore.Transaction) error {
		snap, e := t.Get(ref)
		if e != nil || snap.Data()["State"] != s.State {
			return expiredLogin
		}
		return t.Update(ref, []firestore.Update{{Path: "State", Value: ""}, {Path: "Verifier", Value: ""}})
	})
	if e != nil {
		return e
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Redirect(w, r, "/", 303)
		return nil
	}
	token, e := a.oauth.Exchange(ctx, code, oauth2.VerifierOption(s.Verifier))
	if e != nil {
		log.Print("Google OAuth code exchange failed")
		http.Error(w, "Google authorization failed. Start a new sign-in from the home page.", http.StatusBadGateway)
		return nil
	}
	raw, _ := token.Extra("id_token").(string)
	p, e := idtoken.Validate(ctx, raw, a.oauth.ClientID)
	if e != nil || (p.Issuer != "https://accounts.google.com" && p.Issuer != "accounts.google.com") || p.Claims["nonce"] != s.Nonce || p.Subject == "" || p.Claims["email_verified"] != true {
		log.Print("Google identity verification failed")
		http.Error(w, "Could not verify your Google identity. Start a new sign-in from the home page.", 403)
		return nil
	}
	email, _ := p.Claims["email"].(string)
	id := p.Subject
	if s.Link {
		if s.ID == "" {
			return expiredLogin
		}
		if s.ID == id {
			return primaryLink
		}
		id = s.ID
	}
	// For links, id is the authenticated owner, not the new Google account.
	if !a.allowsPrimary(id) {
		http.Error(w, "This account is not authorized to sign in.", http.StatusForbidden)
		return nil
	}
	l := account{Email: email}
	if a.local == "google" {
		if e = checkCalendar(ctx, token); e != nil {
			http.Error(w, "Calendar access failed. Enable Google Calendar API and grant read access.", 403)
			return nil
		}
		l.Grant = "local-check-only"
	} else if token.RefreshToken != "" {
		cipher, e := a.kms.Projects.Locations.KeyRings.CryptoKeys.Encrypt(a.key, &cloudkms.EncryptRequest{Plaintext: encode(token.RefreshToken), AdditionalAuthenticatedData: encode(id + "/" + p.Subject)}).Context(ctx).Do()
		if e != nil {
			return e
		}
		l.Grant = cipher.Ciphertext
	}
	if e = a.attach(ctx, id, p.Subject, l); e != nil {
		return e
	}
	if !s.Link {
		if _, e = ref.Delete(ctx); e != nil {
			return e
		}
		if _, _, e = a.newSession(w, r, id); e != nil {
			return e
		}
	}
	if a.local != "" {
		return a.localSuccess(w, r, id, "Google sign-in and Calendar read access verified")
	}
	if e = a.enqueue(ctx, id); e != nil {
		return e
	}
	http.Redirect(w, r, "/", 303)
	return nil
}
func encode(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
func (a *app) action(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	ref, s, e := a.session(r)
	if e != nil || s.ID == "" || s.CSRF == "" || s.CSRF != r.PostFormValue("csrf") {
		return invalid
	}
	action := r.PostFormValue("action")
	switch action {
	case "logout":
		_, e = ref.Delete(ctx)
	case "link":
		if a.local == "demo" {
			s.Link = true
			return a.demoLogin(w, r, s)
		}
		return a.start(w, r, ref, s, true)
	case "limit":
		n, err := strconv.Atoi(r.PostFormValue("limit"))
		if err != nil || n < 1 || n > 2147483647 {
			return invalid
		}
		e = a.record(ctx, s.ID, fmt.Sprintf("Retention set to %d", n), n)
	case "default", "unlink", "refresh":
		if a.local != "" && action == "refresh" {
			return invalid
		}
		if action == "unlink" && !a.writes {
			return invalid
		}
		if action != "refresh" {
			e = a.edit(ctx, s.ID, func(t *firestore.Transaction, o *owner) error {
				if o.Until.After(time.Now()) {
					return busy
				}
				return o.change(action, r.PostFormValue("id"))
			})
		}
		if e == nil && action != "default" {
			e = a.enqueue(ctx, s.ID)
		}
	default:
		return invalid
	}
	if e == nil {
		http.Redirect(w, r, "/", 303)
	}
	return e
}
