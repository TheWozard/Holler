//go:build integration

package integration

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/TheWozard/holler/server/internal/centrifugo"
	"github.com/TheWozard/holler/server/internal/session"
)

// Centrifugo's permission denied error code
// (https://centrifugal.dev/docs/server/codes).
const codePermissionDenied = 103

// --- Refused ---

// No client publishes, not even one subscribed to the channel: only holler
// does, through the server API.
func TestClientsCannotPublish(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()
	v := e.viewer(t, 0)
	mustSubscribe(t, v, session.SegChannel(id))

	for _, ch := range []string{session.MetaChannel(id), session.SegChannel(id), "plain-channel"} {
		_, err := v.Publish(ctx(t), ch, msg(1))
		if err == nil {
			t.Errorf("client publish to %s succeeded", ch)
		} else if errCode(err) != codePermissionDenied {
			t.Errorf("client publish to %s: %v, want permission denied", ch, err)
		}
	}
}

// Viewers can't see who else is reading, or read past messages beyond the
// last one they get on joining.
func TestViewerCannotReadPresenceOrHistory(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()
	v := e.viewer(t, 0)
	s := mustSubscribe(t, v, session.SegChannel(id))

	checks := map[string]error{}
	_, checks["client presence"] = v.Presence(ctx(t), session.SegChannel(id))
	_, checks["client presence stats"] = v.PresenceStats(ctx(t), session.SegChannel(id))
	_, checks["subscription presence"] = s.sub.Presence(ctx(t))
	_, checks["subscription presence stats"] = s.sub.PresenceStats(ctx(t))
	_, checks["history"] = v.History(ctx(t), session.SegChannel(id))
	for name, err := range checks {
		if err == nil {
			t.Errorf("viewer %s allowed", name)
		} else if errCode(err) != codePermissionDenied {
			t.Errorf("viewer %s: %v, want permission denied", name, err)
		}
	}
}

// Centrifugo has no token key, so every connection is anonymous and a
// token, however it's made, is refused rather than granting anything.
func TestTokensRefused(t *testing.T) {
	e := loadEnv(t)
	enc := base64.RawURLEncoding.EncodeToString
	claims := enc([]byte(`{"sub":"host","channels":["seg:x"],"caps":[{"channels":["seg:x"],"allow":["pub","prs"]}]}`))
	tokens := map[string]string{
		"alg none": enc([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + claims + ".",
		"HS256":    enc([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + claims + "." + enc(make([]byte, 32)),
		"garbage":  "not.a.token",
	}
	for name, tok := range tokens {
		if _, err := dial(t, dialOpts{node: e.nodes[0], origin: e.origin, token: tok}); err == nil {
			t.Errorf("connected with a %s token", name)
		}
	}
}

func TestOtherOriginRefused(t *testing.T) {
	e := loadEnv(t)
	others := []string{"https://evil.example.com", e.origin + ".evil.com", "null"}
	if strings.HasPrefix(e.origin, "https://") {
		others = append(others, "http://"+strings.TrimPrefix(e.origin, "https://"))
	}
	for _, origin := range others {
		if _, err := dial(t, dialOpts{node: e.nodes[0], origin: origin}); err == nil {
			t.Errorf("viewer from %s connected", origin)
		}
	}
}

func TestChannelLimit(t *testing.T) {
	e := loadEnv(t)
	id, other := session.NewID(), session.NewID()
	v := e.viewer(t, 0)
	mustSubscribe(t, v, session.MetaChannel(id))
	mustSubscribe(t, v, session.SegChannel(id))
	if _, err := subscribe(t, v, session.SegChannel(other)); err == nil {
		t.Fatal("third subscription allowed")
	}
}

func TestUnknownNamespaceRefused(t *testing.T) {
	e := loadEnv(t)
	v := e.viewer(t, 0)
	for _, ch := range []string{"plain-channel", "admin:" + session.NewID(), "#" + session.NewID()} {
		if _, err := subscribe(t, v, ch); err == nil {
			t.Errorf("viewer subscribed to %s", ch)
		}
	}
}

// A client frame over 16 KiB closes the connection before Centrifugo reads
// it. A smaller one gets an answer (here, a refusal to publish).
func TestFrameSizeLimit(t *testing.T) {
	e := loadEnv(t)
	send := func(size int) ([]byte, error) {
		c, _, err := websocket.DefaultDialer.Dial(e.nodes[0], http.Header{"Origin": {e.origin}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"connect":{}}`)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.ReadMessage(); err != nil {
			t.Fatal(err)
		}
		frame := `{"id":2,"publish":{"channel":"seg:x","data":{"p":"` + strings.Repeat("a", size) + `"}}}`
		if err := c.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
			return nil, err
		}
		_, m, err := c.ReadMessage()
		return m, err
	}
	if m, err := send(8 << 10); err != nil || !strings.Contains(string(m), `"code":103`) {
		t.Errorf("8 KiB frame: %s, %v; want a permission denied answer", m, err)
	}
	_, err := send(20 << 10)
	var closed *websocket.CloseError
	if !errors.As(err, &closed) || closed.Code != websocket.CloseMessageTooBig {
		t.Errorf("20 KiB frame: %v, want the connection closed as too big", err)
	}
}

// The server API wants the key, and isn't served on the public port at all.
func TestServerAPIProtected(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()
	s := mustSubscribe(t, e.viewer(t, 1), session.SegChannel(id))

	if err := centrifugo.New(e.apiURLs[0], strings.Repeat("x", 43)).Publish(ctx(t), session.SegChannel(id), msg(1)); err == nil {
		t.Error("publish with a wrong key succeeded")
	}
	if err := centrifugo.New(e.apiURLs[0], "").Publish(ctx(t), session.SegChannel(id), msg(1)); err == nil {
		t.Error("publish with no key succeeded")
	}

	// The public port is the one the edge proxy routes to.
	public, err := url.Parse(e.nodes[0])
	if err != nil {
		t.Fatal(err)
	}
	public.Scheme, public.Path = "http", ""
	if err := centrifugo.New(public, e.apiKey).Publish(ctx(t), session.SegChannel(id), msg(1)); err == nil {
		t.Error("server API answered on the public port")
	}
	for _, path := range []string{"/api/publish", "/api", "/health", "/metrics", "/debug/pprof/"} {
		resp, err := http.Post(public.JoinPath(path).String(), "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("public port %s: %d, want 404", path, resp.StatusCode)
		}
	}
	s.none(t)
}

// --- Allowed ---

// holler publishes to a session's two channels, and counts viewers with
// presence stats. The host isn't connected, so every connection on seg:<id>
// is a viewer.
func TestPublishAndCountViewers(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()

	const viewers = 3
	var subs []*subscription
	for i := range viewers {
		subs = append(subs, mustSubscribe(t, e.viewer(t, i%2), session.SegChannel(id)))
	}
	meta := mustSubscribe(t, e.viewer(t, 1), session.MetaChannel(id))

	e.publish(t, 0, session.SegChannel(id), msg(1))
	e.publish(t, 0, session.MetaChannel(id), msg(2))
	for _, s := range subs {
		if got := s.next(t); !bytes.Equal(got, msg(1)) {
			t.Errorf("seg viewer got %s", got)
		}
	}
	if got := meta.next(t); !bytes.Equal(got, msg(2)) {
		t.Errorf("meta viewer got %s", got)
	}

	// Either node counts viewers on both.
	for node := range e.apis {
		n, err := e.apis[node].PresenceStats(ctx(t), session.SegChannel(id))
		if err != nil {
			t.Fatalf("presence stats on node %d: %v", node, err)
		}
		if n != viewers {
			t.Errorf("presence stats on node %d: %d, want %d", node, n, viewers)
		}
	}
}

func TestViewerCountDropsWhenViewerLeaves(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()
	mustSubscribe(t, e.viewer(t, 0), session.SegChannel(id))
	leave := e.viewer(t, 1)
	mustSubscribe(t, leave, session.SegChannel(id))

	count := func() int {
		n, err := e.apis[0].PresenceStats(ctx(t), session.SegChannel(id))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 2 {
		t.Fatalf("before: %d, want 2", n)
	}
	leave.Close()
	deadline := time.Now().Add(wait)
	for count() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("after a viewer left: still %d", count())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestNewSubscriberGetsLastMessageFirst(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()
	for i := 1; i <= 3; i++ {
		e.publish(t, 0, session.MetaChannel(id), msg(i))
		e.publish(t, 0, session.SegChannel(id), msg(i))
	}

	v := e.viewer(t, 0)
	for _, ch := range []string{session.MetaChannel(id), session.SegChannel(id)} {
		s := mustSubscribe(t, v, ch)
		if got := s.next(t); !bytes.Equal(got, msg(3)) {
			t.Errorf("%s: first message %s, want the latest, %s", ch, got, msg(3))
		}
		s.none(t)
		e.publish(t, 0, ch, msg(4))
		if got := s.next(t); !bytes.Equal(got, msg(4)) {
			t.Errorf("%s: live message %s, want %s", ch, got, msg(4))
		}
	}
}

func TestEmptyChannelSendsNothingOnJoin(t *testing.T) {
	e := loadEnv(t)
	mustSubscribe(t, e.viewer(t, 0), session.SegChannel(session.NewID())).none(t)
}

func TestMessagesArriveInOrder(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()
	s := mustSubscribe(t, e.viewer(t, 1), session.SegChannel(id))
	const n = 100
	for i := range n {
		e.publish(t, 0, session.SegChannel(id), msg(i))
	}
	for i := range n {
		if got := s.next(t); !bytes.Equal(got, msg(i)) {
			t.Fatalf("message %d: got %s", i, got)
		}
	}
}

// A message published through node A reaches viewers on node B, and a
// viewer joining on node B later still gets it.
func TestAcrossNodes(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()
	onB := mustSubscribe(t, e.viewer(t, 1), session.SegChannel(id))

	e.publish(t, 0, session.SegChannel(id), msg(1))
	if got := onB.next(t); !bytes.Equal(got, msg(1)) {
		t.Errorf("viewer on node B got %s", got)
	}
	late := mustSubscribe(t, e.viewer(t, 1), session.SegChannel(id))
	if got := late.next(t); !bytes.Equal(got, msg(1)) {
		t.Errorf("late viewer on node B got %s", got)
	}
}

// Redis only ever holds what the host published: ciphertext.
func TestRedisHoldsOnlyCiphertext(t *testing.T) {
	e := loadEnv(t)
	id := session.NewID()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	marker := "PLAINTEXT-MARKER-" + session.NewID()
	plaintext := `{"type":"segment","segment":{"id":0,"text":"` + marker + `","final":true,"startMs":0,"endMs":1,"rev":0}}`

	sealed := seal(t, key, id, plaintext)
	e.publish(t, 0, session.MetaChannel(id), sealed)
	e.publish(t, 0, session.SegChannel(id), sealed)
	mustSubscribe(t, e.viewer(t, 1), session.SegChannel(id))

	dump := dialRedis(t, e.redisAddr).dumpAll(t)
	if !strings.Contains(dump, id) {
		t.Fatal("no keys for the session in Redis: the scan isn't seeing Centrifugo's data")
	}
	if strings.Contains(dump, marker) || strings.Contains(dump, `"text"`) {
		t.Error("Redis holds plain text")
	}
	if !strings.Contains(dump, `"ct"`) {
		t.Error("Redis doesn't hold the ciphertext: the scan missed the history")
	}
}
