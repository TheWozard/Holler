package session

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"github.com/TheWozard/holler/server/internal/auth"
)

const (
	// IVBytes is the AES-GCM nonce size the host uses.
	IVBytes = 12
	// TagBytes is the AES-GCM tag size: the shortest possible ciphertext.
	TagBytes = 16
	// MaxCiphertextChars caps a message's ct field (base64url characters).
	// A segment is a few hundred bytes of text, so this leaves plenty of
	// room while keeping one publish small.
	MaxCiphertextChars = 16 << 10
)

// Relay is what the API needs from Centrifugo's server API.
type Relay interface {
	Publish(ctx context.Context, channel string, data []byte) error
	PresenceStats(ctx context.Context, channel string) (int, error)
}

// API serves the session endpoints. All of them need a signed-in host, and
// all but create need that host's secret for the session.
type API struct {
	// User returns the signed-in host, if any.
	User func(*http.Request) (auth.User, bool)
	// SessionKey is the HMAC key for host secrets.
	SessionKey []byte
	Relay      Relay
	Logger     *slog.Logger
}

// CreateResponse is POST /api/sessions's answer. The host builds the rest
// of the Session (title, language, start time) on its own device, so holler
// never sees them.
type CreateResponse struct {
	SessionID  string `json:"sessionId"`
	HostSecret string `json:"hostSecret"`
}

// WireMessage is an encrypted HostMessage, as web/src/lib/protocol defines
// it. holler checks its shape and passes it on; it can't read it.
type WireMessage struct {
	V  int64  `json:"v"`
	IV string `json:"iv"`
	CT string `json:"ct"`
}

// PublishRequest is POST /api/sessions/{id}/messages's body.
type PublishRequest struct {
	HostSecret string `json:"hostSecret"`
	// Channel is "meta" for session messages or "seg" for segments.
	Channel string      `json:"channel"`
	Message WireMessage `json:"message"`
}

// HostRequest is POST /api/sessions/{id}/viewers's body.
type HostRequest struct {
	HostSecret string `json:"hostSecret"`
}

// ViewersResponse is POST /api/sessions/{id}/viewers's answer.
type ViewersResponse struct {
	// Viewers is the number of connections reading the transcript. The host
	// doesn't connect to Centrifugo, so it isn't one of them.
	Viewers int `json:"viewers"`
}

// Register adds the session routes to mux.
func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/sessions", a.create)
	mux.HandleFunc("POST /api/sessions/{id}/messages", a.publish)
	mux.HandleFunc("POST /api/sessions/{id}/viewers", a.viewers)
}

func (a *API) create(w http.ResponseWriter, r *http.Request) {
	u, ok := a.user(w, r)
	if !ok {
		return
	}
	id := NewID()
	writeJSON(w, http.StatusCreated, CreateResponse{
		SessionID:  id,
		HostSecret: HostSecret(a.SessionKey, id, u.ID),
	})
}

// publish passes one encrypted message from the session's host to its
// viewers. This is the only way anything reaches a session's channels:
// Centrifugo lets no client publish.
func (a *API) publish(w http.ResponseWriter, r *http.Request) {
	var req PublishRequest
	id, ok := a.host(w, r, &req, func() string { return req.HostSecret })
	if !ok {
		return
	}
	var channel string
	switch req.Channel {
	case "meta":
		channel = MetaChannel(id)
	case "seg":
		channel = SegChannel(id)
	default:
		writeJSON(w, http.StatusBadRequest, errorBody(`channel: want "meta" or "seg"`))
		return
	}
	if msg := req.Message.check(); msg != "" {
		writeJSON(w, http.StatusBadRequest, errorBody("message: "+msg))
		return
	}
	// Re-encode, so only the three known fields are passed on.
	data, err := json.Marshal(req.Message)
	if err != nil {
		a.serverError(w, err)
		return
	}
	if err := a.Relay.Publish(r.Context(), channel, data); err != nil {
		a.relayError(w, "publish", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) viewers(w http.ResponseWriter, r *http.Request) {
	var req HostRequest
	id, ok := a.host(w, r, &req, func() string { return req.HostSecret })
	if !ok {
		return
	}
	n, err := a.Relay.PresenceStats(r.Context(), SegChannel(id))
	if err != nil {
		a.relayError(w, "presence stats", err)
		return
	}
	writeJSON(w, http.StatusOK, ViewersResponse{Viewers: n})
}

// host checks that the request comes from the session's host: the same
// signed-in user that created it, holding the secret it was given. It
// decodes the body into req first; secret reads the secret from it.
func (a *API) host(w http.ResponseWriter, r *http.Request, req any, secret func() string) (string, bool) {
	u, ok := a.user(w, r)
	if !ok {
		return "", false
	}
	if status, msg := readJSON(r, req); status != 0 {
		writeJSON(w, status, errorBody(msg))
		return "", false
	}
	id := r.PathValue("id")
	s := secret()
	if !IsID(id) || s == "" || !CheckHostSecret(a.SessionKey, id, u.ID, s) {
		// One answer for every mismatch, so it reveals nothing about which.
		writeJSON(w, http.StatusForbidden, errorBody("not this session's host"))
		return "", false
	}
	return id, true
}

// check returns what's wrong with the message's shape, or "".
func (m WireMessage) check() string {
	if m.V < 1 {
		return "v: want a protocol version"
	}
	if iv, err := b64.DecodeString(m.IV); err != nil || len(iv) != IVBytes {
		return "iv: want 12 bytes, base64url"
	}
	if len(m.CT) > MaxCiphertextChars {
		return "ct: too long"
	}
	if ct, err := b64.DecodeString(m.CT); err != nil || len(ct) < TagBytes {
		return "ct: want AES-GCM ciphertext, base64url"
	}
	return ""
}

// b64 is unpadded, strict base64url, as web/src/lib/crypto/base64url.ts.
var b64 = base64.RawURLEncoding.Strict()

func (a *API) user(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	w.Header().Set("Cache-Control", "no-store")
	u, ok := a.User(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, errorBody("sign in first"))
	}
	return u, ok
}

func (a *API) serverError(w http.ResponseWriter, err error) {
	a.Logger.Error("session API", "err", err)
	writeJSON(w, http.StatusInternalServerError, errorBody("something went wrong"))
}

// relayError answers when Centrifugo can't be reached or refuses. The host
// retries; the log says why without the message itself.
func (a *API) relayError(w http.ResponseWriter, op string, err error) {
	a.Logger.Error("relay", "op", op, "err", err)
	writeJSON(w, http.StatusBadGateway, errorBody("relay unavailable"))
}

// readJSON decodes a JSON body into v. It returns 0 on success, or the
// status and message to answer with.
func readJSON(r *http.Request, v any) (int, string) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return http.StatusUnsupportedMediaType, "want Content-Type: application/json"
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return http.StatusRequestEntityTooLarge, "request body too large"
		}
		return http.StatusBadRequest, "want a JSON object"
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return http.StatusBadRequest, "want a single JSON object"
	}
	return 0, ""
}

func errorBody(msg string) map[string]string { return map[string]string{"error": msg} }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
