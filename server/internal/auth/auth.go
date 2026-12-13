// Package auth signs hosts in with OpenID Connect (docs/architecture.md,
// "Host sign-in"). holler runs the whole login ("backend for frontend"):
// provider tokens never reach the browser, which only holds an HttpOnly
// cookie. Nothing is kept in memory between requests except the provider's
// discovery document and keys, so any holler instance can handle any step.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gorilla/securecookie"
	"golang.org/x/oauth2"

	"github.com/TheWozard/holler/server/internal/config"
)

const (
	// LoginCookie holds the signed-in host. The __Host- prefix makes the
	// browser insist on Secure, Path=/ and no Domain.
	LoginCookie = "__Host-holler-login"
	// LoginTTL is how long a sign-in lasts.
	LoginTTL = 12 * time.Hour

	// flowCookie holds a login in progress: state, nonce and PKCE verifier.
	flowCookie = "__Host-holler-flow"
	flowTTL    = 10 * time.Minute

	maxNameLen = 200
)

// User is a signed-in host.
type User struct {
	// ID is the provider's issuer and subject, "<iss>#<sub>". An issuer is a
	// URL with no fragment, so the first "#" always separates the two.
	ID   string `json:"userId"`
	Name string `json:"name"`
}

// Options configures Auth.
type Options struct {
	PublicURL  *url.URL
	CookieKeys [][]byte
	// OIDC is nil when no provider is configured: sign-in is then off.
	OIDC   *config.OIDC
	Logger *slog.Logger
	// HTTPClient makes requests to the provider. Default: a 10 s timeout.
	HTTPClient *http.Client
	// Now is the clock. Default: time.Now.
	Now func() time.Time
}

// Auth handles host sign-in.
type Auth struct {
	opts        Options
	loginCodecs []securecookie.Codec
	flowCodecs  []securecookie.Codec
	redirectURL string

	mu       sync.Mutex
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

// New returns an Auth. The provider is contacted on first use, not here, so
// holler starts even while the provider is down.
func New(o Options) (*Auth, error) {
	if len(o.CookieKeys) == 0 {
		return nil, errors.New("auth: no cookie keys")
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if o.OIDC != nil && o.OIDC.InternalURL != "" {
		c, err := internalClient(o.HTTPClient, o.OIDC.IssuerURL, o.OIDC.InternalURL)
		if err != nil {
			return nil, err
		}
		o.HTTPClient = c
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	a := &Auth{
		opts:        o,
		loginCodecs: codecs(o.CookieKeys, LoginTTL),
		flowCodecs:  codecs(o.CookieKeys, flowTTL),
		redirectURL: o.PublicURL.JoinPath("/auth/callback").String(),
	}
	return a, nil
}

// codecs builds one codec per key, newest first: new cookies use the first,
// and any of them can read one. Each 64-byte key is 32 bytes to sign
// (HMAC-SHA256) and 32 to encrypt (AES-256). maxAge is a backstop for the
// expiry inside each cookie.
func codecs(keys [][]byte, maxAge time.Duration) []securecookie.Codec {
	out := make([]securecookie.Codec, 0, len(keys))
	for _, k := range keys {
		c := securecookie.New(k[:32], k[32:64])
		c.MaxAge(int(maxAge.Seconds()))
		c.SetSerializer(securecookie.JSONEncoder{})
		out = append(out, c)
	}
	return out
}

// Register adds the sign-in routes to mux.
func (a *Auth) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", a.login)
	mux.HandleFunc("GET /auth/callback", a.callback)
	mux.HandleFunc("POST /auth/logout", a.logout)
	mux.HandleFunc("GET /api/me", a.me)
}

// User returns the signed-in host, if the request has a valid login cookie.
func (a *Auth) User(r *http.Request) (User, bool) {
	c, err := r.Cookie(LoginCookie)
	if err != nil {
		return User{}, false
	}
	var l loginValue
	if err := securecookie.DecodeMulti(LoginCookie, c.Value, &l, a.loginCodecs...); err != nil {
		return User{}, false
	}
	if l.UserID == "" || !a.opts.Now().Before(time.Unix(l.Expires, 0)) {
		return User{}, false
	}
	return User{ID: l.UserID, Name: l.Name}, true
}

// RequireUser runs h only for a signed-in host, and answers 401 otherwise.
func (a *Auth) RequireUser(h func(http.ResponseWriter, *http.Request, User)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := a.User(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
			return
		}
		h(w, r, u)
	})
}

// EncodeLogin returns the value of a login cookie for u, exactly as sign-in
// sets it. Only the integration tests use it, to sign a host in without a
// provider (server/integration/mintlogin); anyone holding the cookie keys can
// do the same, so it grants nothing new.
func (a *Auth) EncodeLogin(u User) (string, error) {
	if u.ID == "" {
		return "", errors.New("auth: no user ID")
	}
	v, err := securecookie.EncodeMulti(LoginCookie, a.loginFor(u), a.loginCodecs...)
	if err != nil {
		return "", fmt.Errorf("encode login: %w", err)
	}
	return v, nil
}

func (a *Auth) loginFor(u User) loginValue {
	return loginValue{UserID: u.ID, Name: u.Name, Expires: a.opts.Now().Add(LoginTTL).Unix()}
}

type loginValue struct {
	UserID  string `json:"u"`
	Name    string `json:"n"`
	Expires int64  `json:"e"`
}

type flowValue struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Expires  int64  `json:"e"`
}

func (a *Auth) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	oc, _, err := a.provider()
	if err != nil {
		a.fail(w, http.StatusServiceUnavailable, "provider unavailable", err)
		return
	}
	flow := flowValue{
		State:    randomString(),
		Nonce:    randomString(),
		Verifier: oauth2.GenerateVerifier(),
		Expires:  a.opts.Now().Add(flowTTL).Unix(),
	}
	if err := a.setCookie(w, flowCookie, flow, a.flowCodecs, flowTTL); err != nil {
		a.fail(w, http.StatusInternalServerError, "can't start sign-in", err)
		return
	}
	target := oc.AuthCodeURL(flow.State, oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier))
	http.Redirect(w, r, target, http.StatusFound)
}

func (a *Auth) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	// A login in progress is used once, whatever happens next.
	flow, ok := a.readFlow(r)
	clearCookie(w, flowCookie)
	if !ok {
		a.fail(w, http.StatusBadRequest, "no sign-in in progress", nil)
		return
	}

	q := r.URL.Query()
	if q.Get("error") != "" {
		a.fail(w, http.StatusUnauthorized, "provider refused sign-in", nil)
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(flow.State)) != 1 {
		a.fail(w, http.StatusBadRequest, "state doesn't match", nil)
		return
	}
	code := q.Get("code")
	if code == "" {
		a.fail(w, http.StatusBadRequest, "no code", nil)
		return
	}

	oc, verifier, err := a.provider()
	if err != nil {
		a.fail(w, http.StatusServiceUnavailable, "provider unavailable", err)
		return
	}
	ctx := oidc.ClientContext(r.Context(), a.opts.HTTPClient)
	tok, err := oc.Exchange(ctx, code, oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		a.fail(w, http.StatusUnauthorized, "code exchange failed", err)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		a.fail(w, http.StatusUnauthorized, "no ID token", nil)
		return
	}
	idToken, err := verifier.Verify(ctx, raw)
	if err != nil {
		a.fail(w, http.StatusUnauthorized, "ID token refused", err)
		return
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(flow.Nonce)) != 1 {
		a.fail(w, http.StatusUnauthorized, "nonce doesn't match", nil)
		return
	}
	var claims struct {
		Name              string `json:"name"`
		PreferredUsername string `json:"preferred_username"`
		Email             string `json:"email"`
	}
	if err := idToken.Claims(&claims); err != nil {
		a.fail(w, http.StatusUnauthorized, "bad ID token claims", err)
		return
	}
	if idToken.Subject == "" {
		a.fail(w, http.StatusUnauthorized, "ID token has no subject", nil)
		return
	}

	login := a.loginFor(User{
		ID:   idToken.Issuer + "#" + idToken.Subject,
		Name: truncate(firstNonEmpty(claims.Name, claims.PreferredUsername, claims.Email), maxNameLen),
	})
	if err := a.setCookie(w, LoginCookie, login, a.loginCodecs, LoginTTL); err != nil {
		a.fail(w, http.StatusInternalServerError, "can't finish sign-in", err)
		return
	}
	a.opts.Logger.Info("host signed in")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *Auth) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	clearCookie(w, LoginCookie)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *Auth) me(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u, ok := a.User(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	writeJSON(w, http.StatusOK, u)
}

// provider returns the OAuth2 config and ID token verifier, fetching the
// provider's discovery document the first time. A failed fetch is retried on
// the next request.
func (a *Auth) provider() (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	if a.opts.OIDC == nil {
		return nil, nil, errors.New("sign-in is not configured (set OIDC_*)")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.oauth != nil {
		return a.oauth, a.verifier, nil
	}
	// Not the request's context: the provider keeps it to fetch new signing
	// keys later, after this request is long gone.
	ctx := oidc.ClientContext(context.Background(), a.opts.HTTPClient)
	p, err := oidc.NewProvider(ctx, a.opts.OIDC.IssuerURL)
	if err != nil {
		return nil, nil, fmt.Errorf("discover provider: %w", err)
	}
	a.oauth = &oauth2.Config{
		ClientID:     a.opts.OIDC.ClientID,
		ClientSecret: a.opts.OIDC.ClientSecret,
		Endpoint:     p.Endpoint(),
		RedirectURL:  a.redirectURL,
		Scopes:       []string{oidc.ScopeOpenID, "profile"},
	}
	a.verifier = p.VerifierContext(ctx, &oidc.Config{ClientID: a.opts.OIDC.ClientID, Now: a.opts.Now})
	return a.oauth, a.verifier, nil
}

func (a *Auth) readFlow(r *http.Request) (flowValue, bool) {
	c, err := r.Cookie(flowCookie)
	if err != nil {
		return flowValue{}, false
	}
	var f flowValue
	if err := securecookie.DecodeMulti(flowCookie, c.Value, &f, a.flowCodecs...); err != nil {
		return flowValue{}, false
	}
	if f.State == "" || !a.opts.Now().Before(time.Unix(f.Expires, 0)) {
		return flowValue{}, false
	}
	return f, true
}

func (a *Auth) setCookie(w http.ResponseWriter, name string, v any, cs []securecookie.Codec, ttl time.Duration) error {
	encoded, err := securecookie.EncodeMulti(name, v, cs...)
	if err != nil {
		return fmt.Errorf("encode %s: %w", name, err)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    encoded,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		Secure:   true,
		HttpOnly: true,
		// Lax, so the cookie comes along on the provider's redirect back.
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// fail answers a failed sign-in step. The reason is logged; the browser only
// gets a generic message, and nothing from the request is echoed back.
func (a *Auth) fail(w http.ResponseWriter, status int, reason string, err error) {
	attrs := []any{"reason", reason, "status", status}
	if err != nil {
		attrs = append(attrs, "err", err)
	}
	a.opts.Logger.Warn("sign-in failed", attrs...)
	http.Error(w, "Sign-in failed. Go back to Holler and try again.", status)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomString() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
