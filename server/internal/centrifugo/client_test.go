package centrifugo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const testKey = "test-api-key"

// fakeAPI answers like Centrifugo's server API and records each call.
type fakeAPI struct {
	t      *testing.T
	calls  []call
	answer func(method string) (int, string)
}

type call struct {
	method string
	key    string
	ctype  string
	body   map[string]any
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method, ok := strings.CutPrefix(r.URL.Path, "/api/")
	if r.Method != http.MethodPost || !ok {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
		return
	}
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	if err := json.Unmarshal(b, &body); err != nil {
		f.t.Errorf("body is not JSON: %s", b)
	}
	f.calls = append(f.calls, call{method, r.Header.Get("X-API-Key"), r.Header.Get("Content-Type"), body})
	status, reply := http.StatusOK, `{"result":{}}`
	if f.answer != nil {
		status, reply = f.answer(method)
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, reply)
}

func newClient(t *testing.T, f *fakeAPI) *Client {
	t.Helper()
	f.t = t
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return New(u, testKey)
}

func TestPublish(t *testing.T) {
	f := &fakeAPI{}
	c := newClient(t, f)
	if err := c.Publish(context.Background(), "seg:abc", []byte(`{"v":1,"iv":"a","ct":"b"}`)); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("%d calls", len(f.calls))
	}
	got := f.calls[0]
	if got.method != "publish" || got.key != testKey || got.ctype != "application/json" {
		t.Errorf("call %+v", got)
	}
	if got.body["channel"] != "seg:abc" {
		t.Errorf("channel %v", got.body["channel"])
	}
	data, _ := json.Marshal(got.body["data"])
	if string(data) != `{"ct":"b","iv":"a","v":1}` {
		t.Errorf("data %s: want the JSON object itself, not a string", data)
	}
}

func TestPresenceStats(t *testing.T) {
	f := &fakeAPI{answer: func(string) (int, string) {
		return http.StatusOK, `{"result":{"num_clients":7,"num_users":1}}`
	}}
	c := newClient(t, f)
	n, err := c.PresenceStats(context.Background(), "seg:abc")
	if err != nil {
		t.Fatal(err)
	}
	if n != 7 {
		t.Errorf("got %d, want 7 connections", n)
	}
	if f.calls[0].method != "presence_stats" || f.calls[0].body["channel"] != "seg:abc" || f.calls[0].key != testKey {
		t.Errorf("call %+v", f.calls[0])
	}
}

func TestErrors(t *testing.T) {
	cases := []struct {
		name, reply string
		status      int
	}{
		{"api error", `{"error":{"code":102,"message":"unknown channel"}}`, http.StatusOK},
		{"wrong key", ``, http.StatusUnauthorized},
		{"server error", `oops`, http.StatusInternalServerError},
		{"not JSON", `oops`, http.StatusOK},
		{"no result", `{}`, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, &fakeAPI{answer: func(string) (int, string) { return tc.status, tc.reply }})
			_, err := c.PresenceStats(context.Background(), "seg:abc")
			if err == nil {
				t.Fatal("no error")
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("error shows the key: %v", err)
			}
		})
	}

	c := newClient(t, &fakeAPI{answer: func(string) (int, string) {
		return http.StatusOK, `{"error":{"code":102,"message":"unknown channel"}}`
	}})
	err := c.Publish(context.Background(), "x", []byte(`{}`))
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != 102 {
		t.Errorf("got %v, want a *Error with code 102", err)
	}
}

func TestNoRedirects(t *testing.T) {
	var leaked bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("X-API-Key") != ""
	}))
	t.Cleanup(elsewhere.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/api/publish", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)
	u, _ := url.Parse(redirect.URL)
	if err := New(u, testKey).Publish(context.Background(), "x", []byte(`{}`)); err == nil {
		t.Error("redirect treated as success")
	}
	if leaked {
		t.Error("key sent to the redirect target")
	}
}

func TestUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	u, _ := url.Parse(srv.URL)
	srv.Close()
	err := New(u, testKey).Publish(context.Background(), "x", []byte(`{}`))
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("got %v", err)
	}
}
