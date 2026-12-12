//go:build edge

// Package edge tests the edge proxy (deploy/caddy) against the whole stack,
// with two copies of holler and Centrifugo. Run it with `just test-edge`,
// which starts the stack under its own project name.
package edge

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type env struct {
	url     string // https://localhost:<port>
	origin  string // HOLLER_PUBLIC_URL: the Origin Centrifugo accepts
	project string
	files   []string
	repo    string
	tls     *tls.Config
}

// loadEnv reads what scripts/test-edge.sh sets. It fails rather than skips,
// so a misconfigured run can't pass quietly.
func loadEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		url:     os.Getenv("EDGE_URL"),
		origin:  os.Getenv("HOLLER_PUBLIC_URL"),
		project: os.Getenv("EDGE_PROJECT"),
		files:   strings.Split(os.Getenv("EDGE_COMPOSE_FILES"), ":"),
		repo:    os.Getenv("EDGE_REPO"),
	}
	if e.url == "" || e.origin == "" || e.project == "" || e.repo == "" {
		t.Fatal("EDGE_URL, HOLLER_PUBLIC_URL, EDGE_PROJECT and EDGE_REPO must be set; run `just test-edge`")
	}
	// Trust Caddy's local CA, the way a browser that installed it would.
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(e.compose(t, "exec", "-T", "caddy", "cat", "/data/caddy/pki/authorities/local/root.crt"))) {
		t.Fatal("can't read Caddy's local root certificate")
	}
	e.tls = &tls.Config{RootCAs: pool, ServerName: "localhost"}
	return e
}

// compose runs docker compose for the test project and returns its output.
func (e *env) compose(t *testing.T, args ...string) string {
	t.Helper()
	full := []string{"compose", "-p", e.project}
	for _, f := range e.files {
		full = append(full, "-f", f)
	}
	return e.docker(t, append(full, args...)...)
}

func (e *env) docker(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", args...)
	cmd.Dir = e.repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// containers returns the IDs of a service's running copies.
func (e *env) containers(t *testing.T, service string) []string {
	t.Helper()
	ids := strings.Fields(e.compose(t, "ps", "-q", service))
	if len(ids) < 2 {
		t.Fatalf("%s has %d copies running, want 2: run with --scale", service, len(ids))
	}
	return ids
}

// waitHealthy waits until a container reports healthy.
func (e *env) waitHealthy(t *testing.T, id string) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if strings.TrimSpace(e.docker(t, "inspect", "-f", "{{.State.Health.Status}}", id)) == "healthy" {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("container %.12s not healthy in time", id)
}

// restore makes sure a stopped or paused container is running and healthy
// again when the test ends, so later tests see both copies.
func (e *env) restore(t *testing.T, id string) {
	t.Cleanup(func() {
		state := strings.TrimSpace(e.docker(t, "inspect", "-f", "{{.State.Status}}", id))
		switch state {
		case "paused":
			e.docker(t, "unpause", id)
		case "exited", "created":
			e.docker(t, "start", id)
		}
		e.waitHealthy(t, id)
		// Let Caddy's DNS refresh and failure window pass.
		time.Sleep(6 * time.Second)
	})
}

func (e *env) client() *http.Client {
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: e.tls},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// get sends a GET through Caddy and returns the status and headers.
func (e *env) get(t *testing.T, path string, header http.Header) (int, http.Header) {
	t.Helper()
	return e.do(t, "GET", path, header)
}

func (e *env) do(t *testing.T, method, path string, header http.Header) (int, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, e.url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	resp, err := e.client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header
}

// ws connects to Centrifugo through Caddy and completes Centrifugo's connect
// command. It returns the connection and the connect reply.
func (e *env) ws(t *testing.T) (*websocket.Conn, string) {
	t.Helper()
	c, err := e.tryWS()
	if err != nil {
		t.Fatalf("websocket: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	_, reply, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("connect reply: %v", err)
	}
	return c, string(reply)
}

func (e *env) tryWS() (*websocket.Conn, error) {
	d := websocket.Dialer{TLSClientConfig: e.tls, HandshakeTimeout: 20 * time.Second}
	wsURL := "wss" + strings.TrimPrefix(e.url, "https") + "/connection/websocket"
	c, resp, err := d.Dial(wsURL, http.Header{"Origin": {e.origin}})
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("%w (HTTP %d)", err, resp.StatusCode)
		}
		return nil, err
	}
	if err := c.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"connect":{}}`)); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// centrifugoAPI calls Centrifugo's server API from inside a Centrifugo
// container, as holler does over the internal network.
func (e *env) centrifugoAPI(t *testing.T, method, body string) string {
	t.Helper()
	return e.compose(t, "exec", "-T", "centrifugo", "sh", "-c",
		`wget -q -O- --header "X-API-Key: $CENTRIFUGO_HTTP_API_KEY" --post-data "$1" "http://127.0.0.1:9000/api/$0"`,
		method, body)
}

// clientsPerNode returns the number of connections on each Centrifugo node.
func (e *env) clientsPerNode(t *testing.T) map[string]int {
	t.Helper()
	var info struct {
		Result struct {
			Nodes []struct {
				Name       string `json:"name"`
				NumClients int    `json:"num_clients"`
			} `json:"nodes"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(e.centrifugoAPI(t, "info", "{}")), &info); err != nil {
		t.Fatalf("info: %v", err)
	}
	out := map[string]int{}
	for _, n := range info.Result.Nodes {
		out[n.Name] = n.NumClients
	}
	return out
}

// nonce returns a random marker to find this test's requests in the logs.
func nonce(t *testing.T) string {
	t.Helper()
	b := make([]byte, 9)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
