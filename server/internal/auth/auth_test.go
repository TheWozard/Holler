package auth

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TheWozard/holler/server/internal/config"
)

const publicURL = "https://holler.example.com"

func newKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 64)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

type setup struct {
	keys   [][]byte
	now    func() time.Time
	logger *slog.Logger
}

// newAuth returns an Auth for op, with its routes on a mux.
func newAuth(t *testing.T, op *fakeOP, s setup) (*Auth, http.Handler) {
	t.Helper()
	pub, _ := url.Parse(publicURL)
	var oidcCfg *config.OIDC
	if op != nil {
		oidcCfg = &config.OIDC{IssuerURL: op.issuer(), ClientID: op.clientID, ClientSecret: op.secret}
	}
	a, err := New(Options{PublicURL: pub, CookieKeys: s.keys, OIDC: oidcCfg, Now: s.now, Logger: s.logger})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.Register(mux)
	return a, mux
}

// browser keeps cookies across requests, as a browser would.
type browser struct {
	t       *testing.T
	cookies map[string]*http.Cookie
}

func newBrowser(t *testing.T) *browser { return &browser{t: t, cookies: map[string]*http.Cookie{}} }

func (b *browser) do(h http.Handler, method, target string) *http.Response {
	b.t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for _, c := range b.cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	resp := rec.Result()
	for _, c := range resp.Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return resp
}

// signIn runs the whole flow: login on start, callback on finish.
func (b *browser) signIn(op *fakeOP, start, finish http.Handler, sub, name string) *http.Response {
	b.t.Helper()
	resp := b.do(start, "GET", "/auth/login")
	if resp.StatusCode != http.StatusFound {
		b.t.Fatalf("login: status %d", resp.StatusCode)
	}
	cb := op.approve(resp.Header.Get("Location"), sub, name)
	return b.do(finish, "GET", cb.RequestURI())
}

func (b *browser) me(h http.Handler) (int, User) {
	b.t.Helper()
	resp := b.do(h, "GET", "/api/me")
	var u User
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
			b.t.Fatal(err)
		}
	}
	return resp.StatusCode, u
}

func TestSignIn(t *testing.T) {
	op := newFakeOP(t)
	_, h := newAuth(t, op, setup{keys: [][]byte{newKey(t)}})
	b := newBrowser(t)

	if status, _ := b.me(h); status != http.StatusUnauthorized {
		t.Fatalf("/api/me before sign-in: %d, want 401", status)
	}

	resp := b.signIn(op, h, h, "user-1", "Ada Lovelace")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("callback: status %d, location %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	c := b.cookies[LoginCookie]
	if c == nil {
		t.Fatal("no login cookie")
	}
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
		t.Errorf("login cookie attributes: %+v", c)
	}
	if c.MaxAge != int((12 * time.Hour).Seconds()) {
		t.Errorf("login cookie MaxAge = %d, want 12 h", c.MaxAge)
	}
	if !strings.HasPrefix(c.Name, "__Host-") {
		t.Errorf("login cookie name %q lacks __Host-", c.Name)
	}
	if strings.Contains(c.Value, "user-1") || strings.Contains(c.Value, "Ada") {
		t.Error("login cookie isn't encrypted")
	}
	if _, ok := b.cookies[flowCookie]; ok {
		t.Error("flow cookie still set after the callback")
	}

	status, u := b.me(h)
	if status != http.StatusOK {
		t.Fatalf("/api/me: %d", status)
	}
	if want := (User{ID: op.issuer() + "#user-1", Name: "Ada Lovelace"}); u != want {
		t.Errorf("/api/me = %+v, want %+v", u, want)
	}

	resp = b.do(h, "POST", "/auth/logout")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if status, _ := b.me(h); status != http.StatusUnauthorized {
		t.Errorf("/api/me after logout: %d, want 401", status)
	}
}

func TestSignInAcrossInstances(t *testing.T) {
	op := newFakeOP(t)
	keys := [][]byte{newKey(t)}
	_, a := newAuth(t, op, setup{keys: keys})
	_, b := newAuth(t, op, setup{keys: keys})
	br := newBrowser(t)

	if resp := br.signIn(op, a, b, "user-2", "Grace"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login on A, callback on B: status %d", resp.StatusCode)
	}
	for name, h := range map[string]http.Handler{"A": a, "B": b} {
		if status, u := br.me(h); status != http.StatusOK || u.Name != "Grace" {
			t.Errorf("/api/me on %s: %d %+v", name, status, u)
		}
	}
}

// Each of these must be refused, and leave the browser signed out.
func TestCallbackRefused(t *testing.T) {
	tests := []struct {
		name string
		// arrange changes the provider before sign-in.
		arrange func(op *fakeOP)
		// callback changes the callback URL the browser returns with.
		callback func(cb *url.URL)
	}{
		{name: "wrong state", callback: func(cb *url.URL) { setQuery(cb, "state", "forged") }},
		{name: "missing state", callback: func(cb *url.URL) { setQuery(cb, "state", "") }},
		{name: "missing code", callback: func(cb *url.URL) { setQuery(cb, "code", "") }},
		{name: "unknown code", callback: func(cb *url.URL) { setQuery(cb, "code", "made-up") }},
		{name: "provider error", callback: func(cb *url.URL) { setQuery(cb, "error", "access_denied") }},
		{name: "wrong nonce", arrange: func(op *fakeOP) {
			op.tamper = func(c map[string]any) { c["nonce"] = "other-nonce" }
		}},
		{name: "no nonce", arrange: func(op *fakeOP) {
			op.tamper = func(c map[string]any) { delete(c, "nonce") }
		}},
		{name: "ID token from another issuer", arrange: func(op *fakeOP) {
			op.tamper = func(c map[string]any) { c["iss"] = "https://evil.example.com" }
		}},
		{name: "ID token for another audience", arrange: func(op *fakeOP) {
			op.tamper = func(c map[string]any) { c["aud"] = "another-client" }
		}},
		{name: "expired ID token", arrange: func(op *fakeOP) {
			op.tamper = func(c map[string]any) {
				c["iat"] = time.Now().Add(-2 * time.Hour).Unix()
				c["exp"] = time.Now().Add(-time.Hour).Unix()
			}
		}},
		{name: "ID token signed with another key", arrange: func(op *fakeOP) {
			op.signWith = newECKey(t)
		}},
		{name: "ID token with no subject", arrange: func(op *fakeOP) {
			op.tamper = func(c map[string]any) { delete(c, "sub") }
		}},
		{name: "wrong client secret", arrange: func(op *fakeOP) { op.secret = "rotated" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			op := newFakeOP(t)
			keys := [][]byte{newKey(t)}
			// The Auth is built before arrange, so a changed secret only
			// affects the provider.
			_, h := newAuth(t, op, setup{keys: keys})
			if tt.arrange != nil {
				tt.arrange(op)
			}
			b := newBrowser(t)
			resp := b.do(h, "GET", "/auth/login")
			cb := op.approve(resp.Header.Get("Location"), "user-1", "Ada")
			if tt.callback != nil {
				tt.callback(cb)
			}
			resp = b.do(h, "GET", cb.RequestURI())
			if resp.StatusCode < 400 {
				t.Errorf("callback: status %d, want an error", resp.StatusCode)
			}
			if _, ok := b.cookies[LoginCookie]; ok {
				t.Error("login cookie set")
			}
			if _, ok := b.cookies[flowCookie]; ok {
				t.Error("flow cookie not cleared")
			}
			if status, _ := b.me(h); status != http.StatusUnauthorized {
				t.Errorf("/api/me: %d, want 401", status)
			}
		})
	}
}

func setQuery(u *url.URL, k, v string) {
	q := u.Query()
	if v == "" {
		q.Del(k)
	} else {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
}

func TestCodeCanOnlyBeUsedOnce(t *testing.T) {
	op := newFakeOP(t)
	_, h := newAuth(t, op, setup{keys: [][]byte{newKey(t)}})

	// An attacker who saw the callback URL and copied the flow cookie
	// replays both after the real sign-in.
	b := newBrowser(t)
	resp := b.do(h, "GET", "/auth/login")
	flow := *b.cookies[flowCookie]
	cb := op.approve(resp.Header.Get("Location"), "user-1", "Ada")
	if resp := b.do(h, "GET", cb.RequestURI()); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("first use: status %d", resp.StatusCode)
	}

	replay := newBrowser(t)
	replay.cookies[flowCookie] = &flow
	if resp := replay.do(h, "GET", cb.RequestURI()); resp.StatusCode < 400 {
		t.Errorf("replayed code: status %d, want an error", resp.StatusCode)
	}
	if _, ok := replay.cookies[LoginCookie]; ok {
		t.Error("replayed code signed in")
	}

	// Replaying the callback alone fails too: the flow cookie is gone.
	if resp := b.do(h, "GET", cb.RequestURI()); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("callback without a flow: status %d, want 400", resp.StatusCode)
	}
}

func TestCallbackWithoutLoginRefused(t *testing.T) {
	op := newFakeOP(t)
	_, h := newAuth(t, op, setup{keys: [][]byte{newKey(t)}})
	b := newBrowser(t)
	if resp := b.do(h, "GET", "/auth/callback?code=x&state=y"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status %d, want 400", resp.StatusCode)
	}
}

func TestExpiredFlowRefused(t *testing.T) {
	op := newFakeOP(t)
	keys := [][]byte{newKey(t)}
	_, past := newAuth(t, op, setup{keys: keys, now: func() time.Time { return time.Now().Add(-11 * time.Minute) }})
	_, h := newAuth(t, op, setup{keys: keys})
	b := newBrowser(t)
	resp := b.do(past, "GET", "/auth/login")
	cb := op.approve(resp.Header.Get("Location"), "user-1", "Ada")
	if resp := b.do(h, "GET", cb.RequestURI()); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status %d, want 400", resp.StatusCode)
	}
}

func signedIn(t *testing.T, op *fakeOP, s setup) *browser {
	t.Helper()
	_, h := newAuth(t, op, s)
	b := newBrowser(t)
	if resp := b.signIn(op, h, h, "user-1", "Ada"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in: status %d", resp.StatusCode)
	}
	return b
}

func TestLoginCookieRefused(t *testing.T) {
	op := newFakeOP(t)
	key := newKey(t)
	_, h := newAuth(t, op, setup{keys: [][]byte{key}})

	t.Run("tampered", func(t *testing.T) {
		b := signedIn(t, op, setup{keys: [][]byte{key}})
		c := b.cookies[LoginCookie]
		v := []byte(c.Value)
		v[len(v)/2] ^= 0x01
		c.Value = string(v)
		if status, _ := b.me(h); status != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", status)
		}
	})

	t.Run("expired", func(t *testing.T) {
		b := signedIn(t, op, setup{keys: [][]byte{key}, now: func() time.Time { return time.Now().Add(-13 * time.Hour) }})
		if status, _ := b.me(h); status != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", status)
		}
	})

	t.Run("unknown key", func(t *testing.T) {
		b := signedIn(t, op, setup{keys: [][]byte{newKey(t)}})
		if status, _ := b.me(h); status != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", status)
		}
	})

	t.Run("flow cookie passed off as login", func(t *testing.T) {
		b := newBrowser(t)
		b.do(h, "GET", "/auth/login")
		flow := b.cookies[flowCookie]
		b.cookies[LoginCookie] = &http.Cookie{Name: LoginCookie, Value: flow.Value}
		if status, _ := b.me(h); status != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", status)
		}
	})

	t.Run("garbage", func(t *testing.T) {
		b := newBrowser(t)
		b.cookies[LoginCookie] = &http.Cookie{Name: LoginCookie, Value: "not-a-cookie"}
		if status, _ := b.me(h); status != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", status)
		}
	})
}

func TestCookieKeyRotation(t *testing.T) {
	op := newFakeOP(t)
	oldKey, newKeyV := newKey(t), newKey(t)

	b := signedIn(t, op, setup{keys: [][]byte{oldKey}})

	_, rotated := newAuth(t, op, setup{keys: [][]byte{newKeyV, oldKey}})
	if status, _ := b.me(rotated); status != http.StatusOK {
		t.Errorf("old cookie during rotation: %d, want 200", status)
	}

	_, removed := newAuth(t, op, setup{keys: [][]byte{newKeyV}})
	if status, _ := b.me(removed); status != http.StatusUnauthorized {
		t.Errorf("old cookie after its key is removed: %d, want 401", status)
	}

	// New cookies use the newest key, so they survive the old key's removal.
	fresh := newBrowser(t)
	fresh.signIn(op, rotated, rotated, "user-1", "Ada")
	if status, _ := fresh.me(removed); status != http.StatusOK {
		t.Errorf("cookie made during rotation, after the old key is removed: %d, want 200", status)
	}
}

func TestSignInNotConfigured(t *testing.T) {
	_, h := newAuth(t, nil, setup{keys: [][]byte{newKey(t)}})
	b := newBrowser(t)
	if resp := b.do(h, "GET", "/auth/login"); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("login: status %d, want 503", resp.StatusCode)
	}
	if status, _ := b.me(h); status != http.StatusUnauthorized {
		t.Errorf("/api/me: %d, want 401", status)
	}
}

func TestProviderDownThenUp(t *testing.T) {
	op := newFakeOP(t)
	issuer := op.issuer()
	op.srv.Close()

	pub, _ := url.Parse(publicURL)
	a, err := New(Options{PublicURL: pub, CookieKeys: [][]byte{newKey(t)},
		OIDC: &config.OIDC{IssuerURL: issuer, ClientID: op.clientID, ClientSecret: op.secret}})
	if err != nil {
		t.Fatalf("New with the provider down: %v", err)
	}
	mux := http.NewServeMux()
	a.Register(mux)
	if resp := newBrowser(t).do(mux, "GET", "/auth/login"); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("login while the provider is down: %d, want 503", resp.StatusCode)
	}
}

// Sign-in logs never hold codes, tokens, cookies or secrets.
func TestSignInLogsHoldNoSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	op := newFakeOP(t)
	_, h := newAuth(t, op, setup{keys: [][]byte{newKey(t)}, logger: logger})

	b := newBrowser(t)
	resp := b.signIn(op, h, h, "user-1", "Ada")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in: %d", resp.StatusCode)
	}
	login := b.cookies[LoginCookie].Value

	// And a refused one.
	op.tamper = func(c map[string]any) { c["aud"] = "other" }
	b2 := newBrowser(t)
	resp = b2.do(h, "GET", "/auth/login")
	flow := b2.cookies[flowCookie].Value
	cb := op.approve(resp.Header.Get("Location"), "user-1", "Ada")
	b2.do(h, "GET", cb.RequestURI())

	out := buf.String()
	for name, secret := range map[string]string{
		"code": cb.Query().Get("code"), "state": cb.Query().Get("state"),
		"login cookie": login, "flow cookie": flow, "client secret": op.secret,
		"access token": "access-token-value",
	} {
		if strings.Contains(out, secret) {
			t.Errorf("logs contain the %s", name)
		}
	}
	if !strings.Contains(out, "sign-in failed") {
		t.Errorf("refused sign-in not logged: %s", out)
	}
}

func TestEncodeLogin(t *testing.T) {
	key := newKey(t)
	a, h := newAuth(t, nil, setup{keys: [][]byte{key}})
	v, err := a.EncodeLogin(User{ID: "https://id.example#user-1", Name: "Ada"})
	if err != nil {
		t.Fatal(err)
	}
	b := newBrowser(t)
	b.cookies[LoginCookie] = &http.Cookie{Name: LoginCookie, Value: v}
	status, u := b.me(h)
	if status != http.StatusOK || u.ID != "https://id.example#user-1" || u.Name != "Ada" {
		t.Errorf("got %d %+v, want 200 and the user", status, u)
	}

	// Only with the right keys.
	_, other := newAuth(t, nil, setup{keys: [][]byte{newKey(t)}})
	if status, _ := b.me(other); status != http.StatusUnauthorized {
		t.Errorf("other keys: %d, want 401", status)
	}

	if _, err := a.EncodeLogin(User{}); err == nil {
		t.Error("no user ID: want an error")
	}
}

// The provider's public address works only from browsers; holler reaches it
// through OIDC_INTERNAL_URL, as inside Docker.
func TestSignInThroughInternalURL(t *testing.T) {
	op := newFakeOP(t)
	op.public = "https://auth.unreachable.test:8443"
	pub, _ := url.Parse(publicURL)
	newHandler := func(internal string) http.Handler {
		a, err := New(Options{PublicURL: pub, CookieKeys: [][]byte{newKey(t)}, OIDC: &config.OIDC{
			IssuerURL: op.issuer(), ClientID: op.clientID, ClientSecret: op.secret, InternalURL: internal,
		}})
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		a.Register(mux)
		return mux
	}

	t.Run("without it, the provider can't be reached", func(t *testing.T) {
		b := newBrowser(t)
		if resp := b.do(newHandler(""), "GET", "/auth/login"); resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("login: status %d, want 503", resp.StatusCode)
		}
	})

	t.Run("with it, sign-in works and the provider sees its public host", func(t *testing.T) {
		h := newHandler(op.srv.URL)
		b := newBrowser(t)
		resp := b.signIn(op, h, h, "user-1", "Ada")
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("callback: status %d, want 303", resp.StatusCode)
		}
		if status, u := b.me(h); status != http.StatusOK || u.ID != op.public+"#user-1" {
			t.Errorf("me: %d %+v", status, u)
		}
		op.mu.Lock()
		defer op.mu.Unlock()
		if len(op.hosts) == 0 {
			t.Fatal("the provider got no requests")
		}
		for _, host := range op.hosts {
			if host != "auth.unreachable.test:8443" {
				t.Errorf("provider saw Host %q, want the public host", host)
			}
		}
	})

	t.Run("a provider at the internal URL claiming another issuer is refused", func(t *testing.T) {
		other := newFakeOP(t) // claims its own address as issuer
		a, err := New(Options{PublicURL: pub, CookieKeys: [][]byte{newKey(t)}, OIDC: &config.OIDC{
			IssuerURL: op.public, ClientID: other.clientID, ClientSecret: other.secret, InternalURL: other.srv.URL,
		}})
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		a.Register(mux)
		if resp := newBrowser(t).do(mux, "GET", "/auth/login"); resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("login: status %d, want 503", resp.StatusCode)
		}
	})
}

func TestInternalClientOnlyRedirectsTheIssuer(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Host+r.URL.Path)
	}))
	defer srv.Close()
	c, err := internalClient(&http.Client{}, "https://auth.example.test", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get("https://auth.example.test/.well-known/openid-configuration"); err != nil {
		t.Fatal(err)
	}
	// Another origin, or the issuer's host on another scheme or port, goes
	// where it says.
	for _, u := range []string{"http://auth.example.test/x", "https://auth.example.test:444/x", "https://other.example.test/x"} {
		if _, err := c.Get(u); err == nil {
			t.Errorf("%s: reached the internal server", u)
		}
	}
	if len(got) != 1 || got[0] != "auth.example.test/.well-known/openid-configuration" {
		t.Errorf("internal server got %v", got)
	}
}
