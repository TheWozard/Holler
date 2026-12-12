package session

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"github.com/TheWozard/holler/server/internal/auth"
)

// API serves the session endpoints. Both need a signed-in host.
type API struct {
	// User returns the signed-in host, if any.
	User func(*http.Request) (auth.User, bool)
	// SessionKey is the HMAC key for host secrets.
	SessionKey []byte
	Signer     Signer
	Logger     *slog.Logger
}

// CreateResponse is POST /api/sessions's answer. The host builds the rest
// of the Session (title, language, start time) on its own device, so holler
// never sees them.
type CreateResponse struct {
	SessionID  string `json:"sessionId"`
	HostSecret string `json:"hostSecret"`
	Token      string `json:"token"`
}

type tokenRequest struct {
	HostSecret string `json:"hostSecret"`
}

type tokenResponse struct {
	Token string `json:"token"`
}

// Register adds the session routes to mux.
func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/sessions", a.create)
	mux.HandleFunc("POST /api/sessions/{id}/token", a.renew)
}

func (a *API) create(w http.ResponseWriter, r *http.Request) {
	u, ok := a.user(w, r)
	if !ok {
		return
	}
	id := NewID()
	token, err := a.Signer.HostToken(u.ID, id)
	if err != nil {
		a.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, CreateResponse{
		SessionID:  id,
		HostSecret: HostSecret(a.SessionKey, id, u.ID),
		Token:      token,
	})
}

// renew gives a fresh token to the host that created the session: the same
// signed-in user, holding the secret it was given.
func (a *API) renew(w http.ResponseWriter, r *http.Request) {
	u, ok := a.user(w, r)
	if !ok {
		return
	}
	var req tokenRequest
	if status, msg := readJSON(r, &req); status != 0 {
		writeJSON(w, status, errorBody(msg))
		return
	}
	id := r.PathValue("id")
	if !IsID(id) || req.HostSecret == "" || !CheckHostSecret(a.SessionKey, id, u.ID, req.HostSecret) {
		// One answer for every mismatch, so it reveals nothing about which.
		writeJSON(w, http.StatusForbidden, errorBody("not this session's host"))
		return
	}
	token, err := a.Signer.HostToken(u.ID, id)
	if err != nil {
		a.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tokenResponse{Token: token})
}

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
