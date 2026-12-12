//go:build integration

// Package integration tests Centrifugo's config (deploy/centrifugo) against
// real Centrifugo and Redis, publishing through holler's Centrifugo client
// as holler does. Run it with `just test-centrifugo`, which starts two
// Centrifugo nodes and Redis.
package integration

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge-go"

	"github.com/TheWozard/holler/server/internal/centrifugo"
)

const wait = 5 * time.Second

type env struct {
	// nodes are the Centrifugo nodes' WebSocket URLs.
	nodes []string
	// apis are the same nodes' server API clients, as holler uses them.
	apis      []*centrifugo.Client
	apiURLs   []*url.URL
	apiKey    string
	redisAddr string
	origin    string
}

// loadEnv reads what `just test-centrifugo` sets. It fails rather than
// skips, so a misconfigured run can't pass quietly.
func loadEnv(t *testing.T) env {
	t.Helper()
	e := env{
		nodes:     strings.Split(os.Getenv("CENTRIFUGO_WS_URLS"), ","),
		apiKey:    os.Getenv("HOLLER_CENTRIFUGO_API_KEY"),
		redisAddr: os.Getenv("REDIS_ADDR"),
		origin:    os.Getenv("HOLLER_PUBLIC_URL"),
	}
	if len(e.nodes) < 2 || e.nodes[0] == "" {
		t.Fatal("CENTRIFUGO_WS_URLS must list two Centrifugo nodes; run `just test-centrifugo`")
	}
	for _, raw := range strings.Split(os.Getenv("CENTRIFUGO_API_URLS"), ",") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			t.Fatal("CENTRIFUGO_API_URLS must list the nodes' API URLs; run `just test-centrifugo`")
		}
		e.apiURLs = append(e.apiURLs, u)
		e.apis = append(e.apis, centrifugo.New(u, e.apiKey))
	}
	if len(e.apis) != len(e.nodes) {
		t.Fatal("CENTRIFUGO_API_URLS and CENTRIFUGO_WS_URLS must list the same nodes")
	}
	if e.apiKey == "" || e.redisAddr == "" || e.origin == "" {
		t.Fatal("HOLLER_CENTRIFUGO_API_KEY, REDIS_ADDR and HOLLER_PUBLIC_URL must be set; run `just test-centrifugo`")
	}
	return e
}

// publish sends data through node's server API, as holler does.
func (e env) publish(t *testing.T, node int, channel string, data []byte) {
	t.Helper()
	if err := e.apis[node].Publish(ctx(t), channel, data); err != nil {
		t.Fatalf("publish to %s: %v", channel, err)
	}
}

type dialOpts struct {
	node   string
	token  string
	origin string
}

// dial connects and waits until the client is connected. It returns an
// error if the server refuses the connection.
func dial(t *testing.T, o dialOpts) (*centrifuge.Client, error) {
	t.Helper()
	c := centrifuge.NewJsonClient(o.node, centrifuge.Config{
		Token:  o.token,
		Header: http.Header{"Origin": []string{o.origin}},
	})
	connected := make(chan struct{}, 1)
	failed := make(chan error, 1)
	c.OnConnected(func(centrifuge.ConnectedEvent) {
		select {
		case connected <- struct{}{}:
		default:
		}
	})
	c.OnDisconnected(func(e centrifuge.DisconnectedEvent) {
		select {
		case failed <- fmt.Errorf("disconnected: %d %s", e.Code, e.Reason):
		default:
		}
	})
	c.OnError(func(e centrifuge.ErrorEvent) {
		select {
		case failed <- e.Error:
		default:
		}
	})
	if err := c.Connect(); err != nil {
		c.Close()
		return nil, err
	}
	select {
	case <-connected:
		t.Cleanup(c.Close)
		return c, nil
	case err := <-failed:
		c.Close()
		return nil, err
	case <-time.After(wait):
		c.Close()
		return nil, errors.New("not connected in time")
	}
}

func mustDial(t *testing.T, o dialOpts) *centrifuge.Client {
	t.Helper()
	c, err := dial(t, o)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	return c
}

func (e env) viewer(t *testing.T, node int) *centrifuge.Client {
	return mustDial(t, dialOpts{node: e.nodes[node], origin: e.origin})
}

// subscription collects what a subscriber receives.
type subscription struct {
	sub  *centrifuge.Subscription
	pubs chan []byte
}

// subscribe subscribes and waits for the outcome.
func subscribe(t *testing.T, c *centrifuge.Client, channel string) (*subscription, error) {
	t.Helper()
	// A viewer has nothing yet, so it asks to recover from the start of the
	// stream: with cache recovery, Centrifugo answers with the channel's
	// last message. A plain first subscribe gets only the stream position.
	sub, err := c.NewSubscription(channel, centrifuge.SubscriptionConfig{
		GetState: func(centrifuge.SubscriptionGetStateEvent) (centrifuge.StreamPosition, error) {
			return centrifuge.StreamPosition{}, nil
		},
	})
	if err != nil {
		return nil, err
	}
	s := &subscription{sub: sub, pubs: make(chan []byte, 256)}
	done := make(chan error, 1)
	sub.OnPublication(func(e centrifuge.PublicationEvent) { s.pubs <- e.Data })
	sub.OnSubscribed(func(centrifuge.SubscribedEvent) {
		select {
		case done <- nil:
		default:
		}
	})
	sub.OnUnsubscribed(func(e centrifuge.UnsubscribedEvent) {
		select {
		case done <- fmt.Errorf("unsubscribed: %d %s", e.Code, e.Reason):
		default:
		}
	})
	sub.OnError(func(e centrifuge.SubscriptionErrorEvent) {
		select {
		case done <- e.Error:
		default:
		}
	})
	if err := sub.Subscribe(); err != nil {
		return nil, err
	}
	select {
	case err := <-done:
		return s, err
	case <-time.After(wait):
		return nil, errors.New("not subscribed in time")
	}
}

func mustSubscribe(t *testing.T, c *centrifuge.Client, channel string) *subscription {
	t.Helper()
	s, err := subscribe(t, c, channel)
	if err != nil {
		t.Fatalf("subscribe %s: %v", channel, err)
	}
	return s
}

// next returns the next publication, or fails after a timeout.
func (s *subscription) next(t *testing.T) []byte {
	t.Helper()
	select {
	case d := <-s.pubs:
		return d
	case <-time.After(wait):
		t.Fatal("no publication in time")
		return nil
	}
}

// none checks that nothing arrives for a short while.
func (s *subscription) none(t *testing.T) {
	t.Helper()
	select {
	case d := <-s.pubs:
		t.Fatalf("unexpected publication: %s", d)
	case <-time.After(300 * time.Millisecond):
	}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), wait)
	t.Cleanup(cancel)
	return c
}

// errCode returns a Centrifugo error's code, or 0.
func errCode(err error) uint32 {
	var e *centrifuge.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

// seal makes a WireMessage the way the host's browser does: AES-256-GCM
// with the AAD holler:1:<sessionId> (web/src/lib/crypto).
func seal(t *testing.T, key []byte, sessionID, plaintext string) []byte {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		t.Fatal(err)
	}
	ct := gcm.Seal(nil, iv, []byte(plaintext), []byte("holler:1:"+sessionID))
	b, err := json.Marshal(map[string]any{
		"v":  1,
		"iv": base64.RawURLEncoding.EncodeToString(iv),
		"ct": base64.RawURLEncoding.EncodeToString(ct),
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func msg(n int) []byte { return []byte(fmt.Sprintf(`{"v":1,"iv":"x","ct":"m%d"}`, n)) }
