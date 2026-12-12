// Package centrifugo calls Centrifugo's server HTTP API. holler is the only
// caller: the API listens on Centrifugo's internal port, which the edge
// proxy never routes to, and needs a key that only holler and Centrifugo
// hold.
package centrifugo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Timeout bounds each API call.
const Timeout = 5 * time.Second

// Client calls the server API at URL with Key.
type Client struct {
	url  *url.URL
	key  string
	http *http.Client
}

// New returns a client for the API at base, such as http://centrifugo:9000.
func New(base *url.URL, key string) *Client {
	return &Client{
		url: base,
		key: key,
		http: &http.Client{
			Timeout: Timeout,
			// Never send the key anywhere but the configured address.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Error is an error the API answered with.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("centrifugo error %d: %s", e.Code, e.Message) }

// Publish sends data, a JSON value, to everyone subscribed to channel.
func (c *Client) Publish(ctx context.Context, channel string, data []byte) error {
	req := struct {
		Channel string          `json:"channel"`
		Data    json.RawMessage `json:"data"`
	}{channel, data}
	return c.call(ctx, "publish", req, nil)
}

// PresenceStats returns the number of connections subscribed to channel.
func (c *Client) PresenceStats(ctx context.Context, channel string) (int, error) {
	var res struct {
		NumClients int `json:"num_clients"`
	}
	if err := c.call(ctx, "presence_stats", map[string]string{"channel": channel}, &res); err != nil {
		return 0, err
	}
	return res.NumClients, nil
}

func (c *Client) call(ctx context.Context, method string, params, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("centrifugo %s: encode: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url.JoinPath("api", method).String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("centrifugo %s: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", c.key)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("centrifugo %s: %w", method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("centrifugo %s: HTTP %d", method, resp.StatusCode)
	}
	var out struct {
		Error  *Error          `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return fmt.Errorf("centrifugo %s: decode reply: %w", method, err)
	}
	if out.Error != nil {
		return fmt.Errorf("centrifugo %s: %w", method, out.Error)
	}
	if result != nil {
		if len(out.Result) == 0 {
			return fmt.Errorf("centrifugo %s: %w", method, errors.New("reply has no result"))
		}
		if err := json.Unmarshal(out.Result, result); err != nil {
			return fmt.Errorf("centrifugo %s: decode result: %w", method, err)
		}
	}
	return nil
}
