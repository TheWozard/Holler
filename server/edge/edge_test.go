//go:build edge

package edge

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// holler sets these on every response, so they show holler answered.
func fromHoller(h http.Header) bool {
	return h.Get("Content-Security-Policy") != "" && h.Get("X-Content-Type-Options") == "nosniff"
}

// Each path reaches the right service, and nothing else is exposed.
func TestRoutes(t *testing.T) {
	e := loadEnv(t)

	if status, h := e.get(t, "/healthz", nil); status != http.StatusOK || !fromHoller(h) {
		t.Errorf("/healthz: %d, from holler %v", status, fromHoller(h))
	}
	if status, h := e.get(t, "/", nil); status != http.StatusOK || !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		t.Errorf("/: %d %s", status, h.Get("Content-Type"))
	}

	_, reply := e.ws(t)
	if !strings.Contains(reply, `"connect":{"client":`) {
		t.Errorf("/connection/websocket: connect reply %s, want Centrifugo's", reply)
	}

	// Centrifugo's other endpoints, including its server API and health
	// check, are never routed: holler answers these paths with its own 404.
	for _, p := range []string{"/api/publish", "/api/info", "/health", "/metrics", "/connection/http_stream",
		"/connection/sse", "/connection/uni_websocket", "/connection/websocket/x", "/connection"} {
		for _, method := range []string{"GET", "POST"} {
			status, h := e.do(t, method, p, http.Header{"Origin": {e.origin}})
			if !fromHoller(h) || status < 400 {
				t.Errorf("%s %s: %d, from holler %v; want holler's error", method, p, status, fromHoller(h))
			}
		}
	}

	// Only Caddy publishes a port.
	for _, svc := range []string{"holler", "centrifugo", "redis"} {
		sc := bufio.NewScanner(strings.NewReader(e.compose(t, "ps", "--format", "json", svc)))
		for sc.Scan() {
			var c struct {
				Name       string
				Publishers []struct{ TargetPort, PublishedPort int }
			}
			if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
				t.Fatalf("compose ps: %v: %s", err, sc.Text())
			}
			for _, p := range c.Publishers {
				if p.PublishedPort != 0 {
					t.Errorf("%s publishes port %d on the host", c.Name, p.TargetPort)
				}
			}
		}
	}
}

// Requests are spread over every copy of holler and Centrifugo.
func TestEveryCopyServes(t *testing.T) {
	e := loadEnv(t)

	mark := nonce(t)
	for i := range 20 {
		e.get(t, "/edge-probe-"+mark+"-"+string(rune('a'+i)), nil)
	}
	for _, id := range e.containers(t, "holler") {
		if n := strings.Count(e.docker(t, "logs", id), mark); n == 0 {
			t.Errorf("holler copy %.12s served none of 20 requests", id)
		}
	}

	before := e.clientsPerNode(t)
	for range 10 {
		e.ws(t)
	}
	// Nodes share their stats every few seconds, so wait for them.
	var after map[string]int
	everyNodeGotSome := func() bool {
		after = e.clientsPerNode(t)
		if len(after) < 2 {
			return false
		}
		for node, n := range after {
			if n <= before[node] {
				return false
			}
		}
		return true
	}
	deadline := time.Now().Add(20 * time.Second)
	for !everyNodeGotSome() {
		if time.Now().After(deadline) {
			t.Fatalf("connections per Centrifugo node: %v before, %v after 10 connections; want every node to get some", before, after)
		}
		time.Sleep(time.Second)
	}
}

// A stopped copy gets no traffic: every request still succeeds.
func TestStoppedCopy(t *testing.T) {
	e := loadEnv(t)

	t.Run("holler", func(t *testing.T) {
		id := e.containers(t, "holler")[0]
		e.restore(t, id)
		e.docker(t, "stop", id)
		for i := range 20 {
			if status, _ := e.get(t, "/healthz", nil); status != http.StatusOK {
				t.Errorf("request %d with a holler copy stopped: %d", i, status)
			}
		}
	})

	t.Run("centrifugo", func(t *testing.T) {
		id := e.containers(t, "centrifugo")[0]
		e.restore(t, id)
		e.docker(t, "stop", id)
		for i := range 10 {
			c, err := e.tryWS()
			if err != nil {
				t.Errorf("connection %d with a Centrifugo copy stopped: %v", i, err)
				continue
			}
			if _, reply, err := c.ReadMessage(); err != nil || !strings.Contains(string(reply), `"connect"`) {
				t.Errorf("connection %d: %s %v", i, reply, err)
			}
			c.Close()
		}
	})
}

// A copy that is running but hung (paused: it accepts connections and never
// answers, as a stuck process failing its health check would) costs at most
// one slow request; then traffic avoids it.
func TestHungCopy(t *testing.T) {
	e := loadEnv(t)

	t.Run("holler", func(t *testing.T) {
		id := e.containers(t, "holler")[0]
		e.restore(t, id)
		e.docker(t, "pause", id)
		slow := 0
		for i := range 10 {
			start := time.Now()
			if status, _ := e.get(t, "/healthz", nil); status != http.StatusOK {
				t.Errorf("request %d with a holler copy hung: %d", i, status)
			}
			if time.Since(start) > 2*time.Second {
				slow++
			}
		}
		if slow > 1 {
			t.Errorf("%d of 10 requests were slow; want at most 1 before Caddy skips the hung copy", slow)
		}
	})

	t.Run("centrifugo", func(t *testing.T) {
		id := e.containers(t, "centrifugo")[0]
		e.restore(t, id)
		e.docker(t, "pause", id)
		slow := 0
		for i := range 6 {
			start := time.Now()
			c, err := e.tryWS()
			if err != nil {
				t.Errorf("connection %d with a Centrifugo copy hung: %v", i, err)
				continue
			}
			if _, _, err := c.ReadMessage(); err != nil {
				t.Errorf("connection %d: %v", i, err)
			}
			c.Close()
			if time.Since(start) > 2*time.Second {
				slow++
			}
		}
		if slow > 1 {
			t.Errorf("%d of 6 connections were slow; want at most 1", slow)
		}
	})
}

// holler sees the client's address as Caddy saw it, not one a client sends,
// and not Caddy's own.
func TestClientIP(t *testing.T) {
	e := loadEnv(t)
	const spoofed = "203.0.113.9"
	mark := nonce(t)
	e.get(t, "/edge-ip-"+mark, http.Header{"X-Forwarded-For": {spoofed}, "X-Real-Ip": {spoofed}})

	caddyIPs := map[string]bool{}
	for _, id := range strings.Fields(e.compose(t, "ps", "-q", "caddy")) {
		for _, ip := range strings.Fields(e.docker(t, "inspect", "-f",
			"{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", id)) {
			caddyIPs[ip] = true
		}
	}

	var ip string
	for _, id := range e.containers(t, "holler") {
		sc := bufio.NewScanner(strings.NewReader(e.docker(t, "logs", id)))
		for sc.Scan() {
			if !strings.Contains(sc.Text(), mark) {
				continue
			}
			var line struct {
				IP string `json:"ip"`
			}
			if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
				t.Fatalf("log line isn't JSON: %s", sc.Text())
			}
			ip = line.IP
		}
	}
	switch {
	case ip == "":
		t.Fatal("no log line with the client IP for the request")
	case ip == spoofed:
		t.Error("holler took the X-Forwarded-For the client sent")
	case caddyIPs[ip]:
		t.Errorf("holler saw Caddy's address %s, not the client's", ip)
	}
	t.Logf("holler saw the client as %s", ip)
}

// A WebSocket with no messages for 10 minutes stays open, and still gets the
// next message. Opt in with EDGE_LONG=1.
func TestIdleWebSocket(t *testing.T) {
	if os.Getenv("EDGE_LONG") != "1" {
		t.Skip("set EDGE_LONG=1 to run the 10-minute idle test")
	}
	e := loadEnv(t)
	c, _ := e.ws(t)
	channel := "seg:edgeidle" + strings.ReplaceAll(nonce(t), "-", "")
	if err := c.WriteMessage(websocket.TextMessage, []byte(`{"id":2,"subscribe":{"channel":"`+channel+`"}}`)); err != nil {
		t.Fatal(err)
	}

	// Read until the deadline, answering Centrifugo's pings (empty frames)
	// as a client must. Any close or error fails the test.
	idle := 10 * time.Minute
	got := make(chan string, 16)
	failed := make(chan error, 1)
	go func() {
		for {
			_, m, err := c.ReadMessage()
			if err != nil {
				failed <- err
				return
			}
			if string(m) == "{}" {
				if err := c.WriteMessage(websocket.TextMessage, []byte("{}")); err != nil {
					failed <- err
					return
				}
				continue
			}
			got <- string(m)
		}
	}()

	select {
	case err := <-failed:
		t.Fatalf("connection closed while idle: %v", err)
	case <-time.After(idle):
	}

	e.centrifugoAPI(t, "publish", `{"channel":"`+channel+`","data":{"v":1,"iv":"x","ct":"after-idle"}}`)
	deadline := time.After(10 * time.Second)
	for {
		select {
		case m := <-got:
			if strings.Contains(m, "after-idle") {
				return
			}
		case err := <-failed:
			t.Fatalf("connection closed: %v", err)
		case <-deadline:
			t.Fatal("no message after the idle period")
		}
	}
}
