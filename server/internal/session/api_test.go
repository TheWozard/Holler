package session

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/TheWozard/holler/server/internal/auth"
)

const issuer = "https://holler.example.com"

var (
	alice = auth.User{ID: "https://auth.example.com#alice", Name: "Alice"}
	bob   = auth.User{ID: "https://auth.example.com#bob", Name: "Bob"}
)

type harness struct {
	api *API
	mux *http.ServeMux
	key *ecdsa.PrivateKey
}

func newHarness(t *testing.T, sessionKey []byte, signingKey *ecdsa.PrivateKey) *harness {
	t.Helper()
	api := &API{
		// Tests sign in by naming the user in a header.
		User: func(r *http.Request) (auth.User, bool) {
			switch r.Header.Get("X-Test-User") {
			case "alice":
				return alice, true
			case "bob":
				return bob, true
			}
			return auth.User{}, false
		},
		SessionKey: sessionKey,
		Signer:     Signer{Key: signingKey, Issuer: issuer},
		Logger:     slog.New(slog.DiscardHandler),
	}
	mux := http.NewServeMux()
	api.Register(mux)
	return &harness{api: api, mux: mux, key: signingKey}
}

func newSigningKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (h *harness) post(user, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func (h *harness) create(t *testing.T, user string) CreateResponse {
	t.Helper()
	rec := h.post(user, "/api/sessions", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: status %d, body %s", rec.Code, rec.Body)
	}
	var cr CreateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cr); err != nil {
		t.Fatal(err)
	}
	return cr
}

func (h *harness) renew(user, id, secret string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"hostSecret": secret})
	return h.post(user, "/api/sessions/"+id+"/token", string(body))
}

// parseToken checks the signature with the public key, as Centrifugo does.
func (h *harness) parseToken(t *testing.T, raw string) *Claims {
	t.Helper()
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return &h.key.PublicKey, nil },
		jwt.WithValidMethods([]string{"ES256"}), jwt.WithIssuer(issuer), jwt.WithAudience(Audience),
		jwt.WithExpirationRequired())
	if err != nil {
		t.Fatalf("token doesn't verify: %v", err)
	}
	return claims
}

func TestEndpointsNeedSignIn(t *testing.T) {
	h := newHarness(t, key(t), newSigningKey(t))
	cr := h.create(t, "alice")
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"create": h.post("", "/api/sessions", ""),
		"renew":  h.renew("", cr.SessionID, cr.HostSecret),
	} {
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s signed out: %d, want 401", name, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "token") && strings.Contains(rec.Body.String(), "ey") {
			t.Errorf("%s signed out returned a token", name)
		}
	}
}

func TestCreate(t *testing.T) {
	h := newHarness(t, key(t), newSigningKey(t))
	rec := h.post("alice", "/api/sessions", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("response may be cached")
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"hostSecret", "sessionId", "token"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("response fields %v, want %v", keys, want)
	}

	cr := h.create(t, "alice")
	if !IsID(cr.SessionID) || len(cr.SessionID) != IDLength {
		t.Errorf("session ID %q: want %d base64url characters", cr.SessionID, IDLength)
	}
	if !CheckHostSecret(h.api.SessionKey, cr.SessionID, alice.ID, cr.HostSecret) {
		t.Error("host secret doesn't belong to this session and user")
	}
	if other := h.create(t, "alice"); other.SessionID == cr.SessionID {
		t.Error("two sessions got the same ID")
	}
}

// The token allows exactly: publishing to meta:<id> and seg:<id>, and
// presence stats on seg:<id>. No other channel, right or claim.
func TestTokenCoversOnlyThisSession(t *testing.T) {
	h := newHarness(t, key(t), newSigningKey(t))
	before := time.Now()
	cr := h.create(t, "alice")
	claims := h.parseToken(t, cr.Token)

	if claims.Subject != alice.ID {
		t.Errorf("sub = %q, want %q", claims.Subject, alice.ID)
	}
	exp := claims.ExpiresAt.Time
	if exp.Before(before.Add(TokenTTL-time.Minute)) || exp.After(time.Now().Add(TokenTTL+time.Second)) {
		t.Errorf("exp = %v, want about 1 h from now", exp)
	}
	want := []Capability{
		{Channels: []string{"meta:" + cr.SessionID, "seg:" + cr.SessionID}, Allow: []string{"pub"}},
		{Channels: []string{"seg:" + cr.SessionID}, Allow: []string{"prs"}},
	}
	if !reflect.DeepEqual(claims.Caps, want) {
		t.Errorf("caps = %+v, want %+v", claims.Caps, want)
	}

	// No claim beyond these: Centrifugo also reads claims such as
	// "channels", "subs" and "info", which would grant more.
	payload, err := base64.RawURLEncoding.DecodeString(strings.Split(cr.Token, ".")[1])
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(payload, &all); err != nil {
		t.Fatal(err)
	}
	var names []string
	for k := range all {
		names = append(names, k)
	}
	sort.Strings(names)
	if want := []string{"aud", "caps", "exp", "iat", "iss", "sub"}; !reflect.DeepEqual(names, want) {
		t.Errorf("claims %v, want exactly %v", names, want)
	}
}

func TestTokenFailsWithAnotherKey(t *testing.T) {
	h := newHarness(t, key(t), newSigningKey(t))
	other := newHarness(t, key(t), newSigningKey(t))
	cr := other.create(t, "alice")
	_, err := jwt.Parse(cr.Token, func(*jwt.Token) (any, error) { return &h.key.PublicKey, nil },
		jwt.WithValidMethods([]string{"ES256"}))
	if err == nil {
		t.Error("token signed with another key verified")
	}
}

func TestRenew(t *testing.T) {
	h := newHarness(t, key(t), newSigningKey(t))
	cr := h.create(t, "alice")
	rec := h.renew("alice", cr.SessionID, cr.HostSecret)
	if rec.Code != http.StatusOK {
		t.Fatalf("renew: status %d, body %s", rec.Code, rec.Body)
	}
	var tr tokenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil {
		t.Fatal(err)
	}
	claims := h.parseToken(t, tr.Token)
	if claims.Subject != alice.ID || claims.Caps[0].Channels[0] != "meta:"+cr.SessionID {
		t.Errorf("renewed token claims: %+v", claims)
	}
}

// Renewal works on any holler instance that shares the keys.
func TestRenewOnAnotherInstance(t *testing.T) {
	sk, tk := key(t), newSigningKey(t)
	a, b := newHarness(t, sk, tk), newHarness(t, sk, tk)
	cr := a.create(t, "alice")
	if rec := b.renew("alice", cr.SessionID, cr.HostSecret); rec.Code != http.StatusOK {
		t.Errorf("renew on another instance: %d", rec.Code)
	}
}

func TestRenewRefused(t *testing.T) {
	h := newHarness(t, key(t), newSigningKey(t))
	mine := h.create(t, "alice")
	other := h.create(t, "alice")
	bobs := h.create(t, "bob")

	flipped := []byte(mine.HostSecret)
	flipped[0] ^= 0x01

	tests := []struct {
		name, user, id, secret string
		status                 int
	}{
		{"signed out", "", mine.SessionID, mine.HostSecret, http.StatusUnauthorized},
		{"another user's session and secret", "alice", bobs.SessionID, bobs.HostSecret, http.StatusForbidden},
		{"another user with my secret", "bob", mine.SessionID, mine.HostSecret, http.StatusForbidden},
		{"changed secret", "alice", mine.SessionID, string(flipped), http.StatusForbidden},
		{"secret for another session", "alice", other.SessionID, mine.HostSecret, http.StatusForbidden},
		{"empty secret", "alice", mine.SessionID, "", http.StatusForbidden},
		{"malformed session ID", "alice", "not-a-session", mine.HostSecret, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := h.renew(tt.user, tt.id, tt.secret)
			if rec.Code != tt.status {
				t.Errorf("status %d, want %d", rec.Code, tt.status)
			}
			if strings.Contains(rec.Body.String(), `"token"`) {
				t.Error("refused request returned a token")
			}
		})
	}
}

func TestRenewBadRequests(t *testing.T) {
	h := newHarness(t, key(t), newSigningKey(t))
	cr := h.create(t, "alice")
	path := "/api/sessions/" + cr.SessionID + "/token"

	for name, body := range map[string]string{
		"not JSON":         "hostSecret=" + cr.HostSecret,
		"array":            `["` + cr.HostSecret + `"]`,
		"unknown field":    `{"hostSecret":"` + cr.HostSecret + `","admin":true}`,
		"two objects":      `{"hostSecret":"x"}{"hostSecret":"` + cr.HostSecret + `"}`,
		"wrong type":       `{"hostSecret":42}`,
		"trailing garbage": `{"hostSecret":"` + cr.HostSecret + `"} x`,
	} {
		if rec := h.post("alice", path, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}

	req := httptest.NewRequest("POST", path, strings.NewReader(`{"hostSecret":"`+cr.HostSecret+`"}`))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("X-Test-User", "alice")
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain body: status %d, want 415", rec.Code)
	}

	req = httptest.NewRequest("POST", path, strings.NewReader(`{"hostSecret":"`+cr.HostSecret+`"}`))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("X-Test-User", "alice")
	rec = httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("JSON with charset: status %d, want 200", rec.Code)
	}
}
