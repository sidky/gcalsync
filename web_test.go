package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestGoogleOAuth(t *testing.T) {
	a := app{oauth: googleOAuth("https://app.example.test", "test-client", "test-secret")}
	s := session{State: "test-state", Nonce: "test-nonce", Verifier: oauth2.GenerateVerifier()}
	u, err := url.Parse(a.authorizationURL(s))
	check(t, err)
	if u.Scheme != "https" || u.Host != "accounts.google.com" {
		t.Fatal("unexpected consent endpoint")
	}
	q := u.Query()
	for key, want := range map[string]string{
		"client_id": "test-client", "response_type": "code", "redirect_uri": "https://app.example.test/callback",
		"access_type": "offline", "scope": "openid email https://www.googleapis.com/auth/calendar.events",
		"state": s.State, "nonce": s.Nonce, "prompt": "consent select_account",
		"code_challenge_method": "S256", "code_challenge": oauth2.S256ChallengeFromVerifier(s.Verifier),
	} {
		if q.Get(key) != want {
			t.Errorf("incorrect %s", key)
		}
	}
	if q.Has("client_secret") || q.Has("code_verifier") {
		t.Fatal("private value in browser URL")
	}

	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != a.oauth.Endpoint.TokenURL {
			t.Fatal("unexpected exchange endpoint")
		}
		check(t, r.ParseForm())
		if r.PostForm.Get("code") != "test-code" || r.PostForm.Get("code_verifier") != s.Verifier || r.PostForm.Get("redirect_uri") != q.Get("redirect_uri") {
			t.Fatal("incorrect exchange parameters")
		}
		return response(200, map[string]string{"access_token": "synthetic", "refresh_token": "offline-test", "token_type": "Bearer"})
	})}
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, client)
	tok, err := a.oauth.Exchange(ctx, "test-code", oauth2.VerifierOption(s.Verifier))
	check(t, err)
	if tok.RefreshToken != "offline-test" {
		t.Fatal("missing refresh token")
	}
}

func TestClientSecretFormats(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{" raw-secret\n", "raw-secret"},
		{`{"web":{"client_id":"client","client_secret":"only-this","token_uri":"https://ignored.invalid"}}`, "only-this"},
		{`{"web":{"client_id":"other","client_secret":"wrong"}}`, ""},
		{`{"installed":{"client_id":"client","client_secret":"wrong"}}`, ""},
		{`{"web":{"client_id":"client"}}`, ""},
		{"{", ""}, {" ", ""},
	} {
		got, err := parseClientSecret([]byte(tc.input), "client")
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Error("unexpected credential parsing result")
		}
	}
}

func TestAccountErrorsExplainRecovery(t *testing.T) {
	for err, hint := range map[error]string{
		secondaryLogin: "Sign in with your primary", claimedAccount: "another sync setup",
		primaryLink: "different account", duplicateLink: "dashboard", pendingRemoval: "after removal", missingGrant: "offline access",
	} {
		if !errors.Is(err, invalid) || !strings.Contains(invalidMessage(err), hint) {
			t.Errorf("%v: expected guidance containing %q", err, hint)
		}
	}
}

func TestOnlyListedPrimariesCanSignIn(t *testing.T) {
	var a app
	if a.allowsPrimary("123") {
		t.Fatal("missing configuration allowed access")
	}
	for _, data := range []string{"", "{}", `{"primary":[]}`, `{"primary":[""]}`, `{"primary":["test@example.com"]}`, `{"primary":["123"],"secondary":[]}`} {
		if _, err := parsePrimaries([]byte(data)); err == nil {
			t.Fatal("accepted invalid configuration")
		}
	}
	ids, err := parsePrimaries([]byte(`{"primary":["123","456"]}`))
	check(t, err)
	a.primaries = ids
	if !a.allowsPrimary("123") || !a.allowsPrimary("456") || a.allowsPrimary("789") {
		t.Fatal("wrong primary access")
	}
}
