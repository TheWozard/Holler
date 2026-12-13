package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// fakeOP is a minimal OpenID provider for tests. Like a real one, it lets a
// code be used once, checks PKCE, the client's credentials and the redirect
// URI, and signs ID tokens (ES256) that holler must verify.
type fakeOP struct {
	t        *testing.T
	srv      *httptest.Server
	key      *ecdsa.PrivateKey
	clientID string
	secret   string

	mu     sync.Mutex
	grants map[string]*grant
	// tamper, if set, changes the next ID token's claims before signing.
	tamper func(claims map[string]any)
	// signWith, if set, signs ID tokens with another key.
	signWith *ecdsa.PrivateKey
	// public, if set, is the issuer the provider claims: an address holler
	// can only reach through OIDC_INTERNAL_URL.
	public string
	// hosts records the Host header of every request.
	hosts []string
}

type grant struct {
	nonce, challenge, redirect, sub, name string
	used                                  bool
}

func newFakeOP(t *testing.T) *fakeOP {
	t.Helper()
	op := &fakeOP{
		t:        t,
		key:      newECKey(t),
		clientID: "holler-test",
		secret:   "client-secret-value",
		grants:   map[string]*grant{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", op.discovery)
	mux.HandleFunc("GET /jwks", op.jwks)
	mux.HandleFunc("POST /token", op.token)
	op.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op.mu.Lock()
		op.hosts = append(op.hosts, r.Host)
		op.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(op.srv.Close)
	return op
}

func newECKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (op *fakeOP) issuer() string {
	if op.public != "" {
		return op.public
	}
	return op.srv.URL
}

func (op *fakeOP) discovery(w http.ResponseWriter, _ *http.Request) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                op.issuer(),
		"authorization_endpoint":                op.issuer() + "/authorize",
		"token_endpoint":                        op.issuer() + "/token",
		"jwks_uri":                              op.issuer() + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"ES256"},
		"code_challenge_methods_supported":      []string{"S256"},
	})
}

func (op *fakeOP) jwks(w http.ResponseWriter, _ *http.Request) {
	_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key: &op.key.PublicKey, KeyID: "k1", Algorithm: "ES256", Use: "sig",
	}}})
}

// approve plays the user signing in at the provider: it checks the
// authorization request holler redirected to and returns the callback URL
// the browser would be sent back to.
func (op *fakeOP) approve(authURL, sub, name string) *url.URL {
	op.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		op.t.Fatal(err)
	}
	if !strings.HasPrefix(authURL, op.issuer()+"/authorize?") {
		op.t.Fatalf("redirected to %s, not the provider", authURL)
	}
	q := u.Query()
	for k, want := range map[string]string{
		"response_type": "code", "client_id": op.clientID, "code_challenge_method": "S256",
	} {
		if got := q.Get(k); got != want {
			op.t.Fatalf("authorization request %s = %q, want %q", k, got, want)
		}
	}
	if !strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		op.t.Fatalf("scope %q lacks openid", q.Get("scope"))
	}
	for _, k := range []string{"state", "nonce", "code_challenge", "redirect_uri"} {
		if q.Get(k) == "" {
			op.t.Fatalf("authorization request has no %s", k)
		}
	}

	code := randomString()
	op.mu.Lock()
	op.grants[code] = &grant{
		nonce: q.Get("nonce"), challenge: q.Get("code_challenge"),
		redirect: q.Get("redirect_uri"), sub: sub, name: name,
	}
	op.mu.Unlock()

	cb, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		op.t.Fatal(err)
	}
	cq := cb.Query()
	cq.Set("code", code)
	cq.Set("state", q.Get("state"))
	cb.RawQuery = cq.Encode()
	return cb
}

func (op *fakeOP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		tokenError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != op.clientID || secret != op.secret {
		tokenError(w, http.StatusUnauthorized, "invalid_client")
		return
	}

	op.mu.Lock()
	g := op.grants[r.PostForm.Get("code")]
	reused := g != nil && g.used
	if g != nil {
		g.used = true
	}
	tamper, signWith := op.tamper, op.signWith
	op.mu.Unlock()

	if r.PostForm.Get("grant_type") != "authorization_code" || g == nil || reused ||
		r.PostForm.Get("redirect_uri") != g.redirect {
		tokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		tokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}

	now := time.Now()
	claims := map[string]any{
		"iss": op.issuer(), "sub": g.sub, "aud": op.clientID,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"nonce": g.nonce, "name": g.name,
	}
	if tamper != nil {
		tamper(claims)
	}
	key := op.key
	if signWith != nil {
		key = signWith
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "access-token-value", "token_type": "Bearer", "expires_in": 300,
		"id_token": op.sign(key, claims),
	})
}

func (op *fakeOP) sign(key *ecdsa.PrivateKey, claims map[string]any) string {
	op.t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	if err != nil {
		op.t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		op.t.Fatal(err)
	}
	obj, err := signer.Sign(payload)
	if err != nil {
		op.t.Fatal(err)
	}
	s, err := obj.CompactSerialize()
	if err != nil {
		op.t.Fatal(err)
	}
	return s
}

func tokenError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}
