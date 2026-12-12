package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/TheWozard/holler/server/internal/auth"
)

var (
	alice = auth.User{ID: "https://auth.example.com#alice", Name: "Alice"}
	bob   = auth.User{ID: "https://auth.example.com#bob", Name: "Bob"}
)

// fakeRelay records what reaches Centrifugo.
type fakeRelay struct {
	mu        sync.Mutex
	published []published
	asked     []string
	viewers   int
	err       error
}

type published struct {
	channel string
	data    string
}

func (f *fakeRelay) Publish(_ context.Context, channel string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.published = append(f.published, published{channel, string(data)})
	return nil
}

func (f *fakeRelay) PresenceStats(_ context.Context, channel string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, channel)
	return f.viewers, f.err
}

type harness struct {
	api   *API
	mux   *http.ServeMux
	relay *fakeRelay
	logs  *bytes.Buffer
}

func newHarness(t *testing.T, sessionKey []byte) *harness {
	t.Helper()
	relay := &fakeRelay{}
	logs := &bytes.Buffer{}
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
		Relay:      relay,
		Logger:     slog.New(slog.NewTextHandler(logs, nil)),
	}
	mux := http.NewServeMux()
	api.Register(mux)
	return &harness{api: api, mux: mux, relay: relay, logs: logs}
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

// wire makes a well-formed WireMessage. holler can't tell real ciphertext
// from random bytes, so random bytes do.
func wire(ctBytes int) WireMessage {
	return WireMessage{
		V:  1,
		IV: b64.EncodeToString(bytes.Repeat([]byte{7}, IVBytes)),
		CT: b64.EncodeToString(bytes.Repeat([]byte{9}, ctBytes)),
	}
}

func (h *harness) publish(user, id, secret, channel string, m WireMessage) *httptest.ResponseRecorder {
	body, _ := json.Marshal(PublishRequest{HostSecret: secret, Channel: channel, Message: m})
	return h.post(user, "/api/sessions/"+id+"/messages", string(body))
}

func (h *harness) viewers(user, id, secret string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(HostRequest{HostSecret: secret})
	return h.post(user, "/api/sessions/"+id+"/viewers", string(body))
}

func TestEndpointsNeedSignIn(t *testing.T) {
	h := newHarness(t, key(t))
	cr := h.create(t, "alice")
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"create":  h.post("", "/api/sessions", ""),
		"publish": h.publish("", cr.SessionID, cr.HostSecret, "seg", wire(32)),
		"viewers": h.viewers("", cr.SessionID, cr.HostSecret),
	} {
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s signed out: %d, want 401", name, rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: response may be cached", name)
		}
	}
	if len(h.relay.published) != 0 || len(h.relay.asked) != 0 {
		t.Error("a signed-out request reached the relay")
	}
}

func TestCreate(t *testing.T) {
	h := newHarness(t, key(t))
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
	if want := []string{"hostSecret", "sessionId"}; !reflect.DeepEqual(keys, want) {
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

func TestPublish(t *testing.T) {
	h := newHarness(t, key(t))
	cr := h.create(t, "alice")
	m := wire(64)

	for channel, want := range map[string]string{"seg": SegChannel(cr.SessionID), "meta": MetaChannel(cr.SessionID)} {
		h.relay.published = nil
		rec := h.publish("alice", cr.SessionID, cr.HostSecret, channel, m)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("%s: status %d, body %s", channel, rec.Code, rec.Body)
		}
		if len(h.relay.published) != 1 || h.relay.published[0].channel != want {
			t.Fatalf("%s: published %+v, want one message on %s", channel, h.relay.published, want)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(h.relay.published[0].data), &got); err != nil {
			t.Fatal(err)
		}
		wantData := map[string]any{"v": float64(1), "iv": m.IV, "ct": m.CT}
		if !reflect.DeepEqual(got, wantData) {
			t.Errorf("%s: relayed %v, want exactly %v", channel, got, wantData)
		}
	}
	if strings.Contains(h.logs.String(), m.CT) {
		t.Error("the message was logged")
	}
}

// Newer protocol versions pass: viewers decide what they can read.
func TestPublishNewerVersion(t *testing.T) {
	h := newHarness(t, key(t))
	cr := h.create(t, "alice")
	m := wire(32)
	m.V = 2
	if rec := h.publish("alice", cr.SessionID, cr.HostSecret, "seg", m); rec.Code != http.StatusNoContent {
		t.Errorf("v2: status %d", rec.Code)
	}
}

// Works on any holler instance that shares the session key.
func TestPublishOnAnotherInstance(t *testing.T) {
	sk := key(t)
	a, b := newHarness(t, sk), newHarness(t, sk)
	cr := a.create(t, "alice")
	if rec := b.publish("alice", cr.SessionID, cr.HostSecret, "seg", wire(32)); rec.Code != http.StatusNoContent {
		t.Errorf("publish on another instance: %d", rec.Code)
	}
	if rec := b.viewers("alice", cr.SessionID, cr.HostSecret); rec.Code != http.StatusOK {
		t.Errorf("viewers on another instance: %d", rec.Code)
	}
}

// Only the host publishes or counts viewers: everyone else is refused, and
// nothing reaches the relay.
func TestOnlyTheHost(t *testing.T) {
	h := newHarness(t, key(t))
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
			if rec := h.publish(tt.user, tt.id, tt.secret, "seg", wire(32)); rec.Code != tt.status {
				t.Errorf("publish: status %d, want %d", rec.Code, tt.status)
			}
			if rec := h.viewers(tt.user, tt.id, tt.secret); rec.Code != tt.status {
				t.Errorf("viewers: status %d, want %d", rec.Code, tt.status)
			} else if strings.Contains(rec.Body.String(), "viewers") {
				t.Error("refused request got a viewer count")
			}
		})
	}
	if len(h.relay.published) != 0 || len(h.relay.asked) != 0 {
		t.Errorf("refused requests reached the relay: %+v %+v", h.relay.published, h.relay.asked)
	}
}

func TestPublishRefusesBadMessages(t *testing.T) {
	h := newHarness(t, key(t))
	cr := h.create(t, "alice")
	path := "/api/sessions/" + cr.SessionID + "/messages"
	good := wire(32)
	edit := func(f func(*WireMessage)) WireMessage { m := good; f(&m); return m }

	messages := map[string]WireMessage{
		"no version":          edit(func(m *WireMessage) { m.V = 0 }),
		"negative version":    edit(func(m *WireMessage) { m.V = -1 }),
		"short iv":            edit(func(m *WireMessage) { m.IV = b64.EncodeToString(make([]byte, 11)) }),
		"long iv":             edit(func(m *WireMessage) { m.IV = b64.EncodeToString(make([]byte, 13)) }),
		"padded iv":           edit(func(m *WireMessage) { m.IV += "=" }),
		"standard base64 ct":  edit(func(m *WireMessage) { m.CT = base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{0xfb}, 32)) }),
		"empty ct":            edit(func(m *WireMessage) { m.CT = "" }),
		"ct shorter than tag": edit(func(m *WireMessage) { m.CT = b64.EncodeToString(make([]byte, TagBytes-1)) }),
		"non-canonical ct":    edit(func(m *WireMessage) { m.CT = good.CT[:len(good.CT)-1] + "B" }),
		"ct too long":         wire(MaxCiphertextChars), // ~21 KiB of base64
	}
	for name, m := range messages {
		if rec := h.publish("alice", cr.SessionID, cr.HostSecret, "seg", m); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
	for _, channel := range []string{"", "segs", "SEG", "seg:" + cr.SessionID, "admin"} {
		if rec := h.publish("alice", cr.SessionID, cr.HostSecret, channel, good); rec.Code != http.StatusBadRequest {
			t.Errorf("channel %q: status %d, want 400", channel, rec.Code)
		}
	}

	secret := `"hostSecret":"` + cr.HostSecret + `"`
	msg := `"message":{"v":1,"iv":"` + good.IV + `","ct":"` + good.CT + `"}`
	for name, body := range map[string]string{
		"not JSON":            "hostSecret=" + cr.HostSecret,
		"array":               `["` + cr.HostSecret + `"]`,
		"unknown field":       `{` + secret + `,"channel":"seg",` + msg + `,"admin":true}`,
		"unknown msg field":   `{` + secret + `,"channel":"seg","message":{"v":1,"iv":"` + good.IV + `","ct":"` + good.CT + `","text":"hi"}}`,
		"fractional version":  `{` + secret + `,"channel":"seg","message":{"v":1.5,"iv":"` + good.IV + `","ct":"` + good.CT + `"}}`,
		"message as a string": `{` + secret + `,"channel":"seg","message":"hello"}`,
		"two objects":         `{` + secret + `}{` + secret + `}`,
		"trailing garbage":    `{` + secret + `,"channel":"seg",` + msg + `} x`,
	} {
		if rec := h.post("alice", path, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
	if len(h.relay.published) != 0 {
		t.Errorf("bad messages reached the relay: %+v", h.relay.published)
	}

	req := httptest.NewRequest("POST", path, strings.NewReader(`{`+secret+`,"channel":"seg",`+msg+`}`))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("X-Test-User", "alice")
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain body: status %d, want 415", rec.Code)
	}

	req = httptest.NewRequest("POST", path, strings.NewReader(`{`+secret+`,"channel":"seg",`+msg+`}`))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("X-Test-User", "alice")
	rec = httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("JSON with charset: status %d, want 204", rec.Code)
	}
}

// The largest message allowed passes.
func TestPublishLargestMessage(t *testing.T) {
	h := newHarness(t, key(t))
	cr := h.create(t, "alice")
	m := wire(MaxCiphertextChars * 3 / 4) // exactly MaxCiphertextChars characters
	if len(m.CT) != MaxCiphertextChars {
		t.Fatalf("ct is %d characters", len(m.CT))
	}
	if rec := h.publish("alice", cr.SessionID, cr.HostSecret, "seg", m); rec.Code != http.StatusNoContent {
		t.Errorf("status %d", rec.Code)
	}
}

func TestViewers(t *testing.T) {
	h := newHarness(t, key(t))
	cr := h.create(t, "alice")
	h.relay.viewers = 42
	rec := h.viewers("alice", cr.SessionID, cr.HostSecret)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var vr ViewersResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &vr); err != nil {
		t.Fatal(err)
	}
	if vr.Viewers != 42 {
		t.Errorf("viewers = %d, want 42", vr.Viewers)
	}
	if want := []string{SegChannel(cr.SessionID)}; !reflect.DeepEqual(h.relay.asked, want) {
		t.Errorf("asked about %v, want %v", h.relay.asked, want)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("response may be cached")
	}
}

func TestRelayDown(t *testing.T) {
	h := newHarness(t, key(t))
	cr := h.create(t, "alice")
	h.relay.err = errors.New("connection refused")
	if rec := h.publish("alice", cr.SessionID, cr.HostSecret, "seg", wire(32)); rec.Code != http.StatusBadGateway {
		t.Errorf("publish: status %d, want 502", rec.Code)
	}
	rec := h.viewers("alice", cr.SessionID, cr.HostSecret)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("viewers: status %d, want 502", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "connection refused") {
		t.Error("relay error shown to the client")
	}
	if !strings.Contains(h.logs.String(), "connection refused") {
		t.Error("relay error not logged")
	}
}
