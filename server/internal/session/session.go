// Package session creates sessions and the credentials a host needs to
// publish to one (docs/data-model.md section 6). Nothing is stored: a host
// secret is derived from the session ID and user ID with a server key, so
// any holler instance can check it.
package session

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"regexp"
)

// IDBytes is the size of a session ID: 128 random bits.
const IDBytes = 16

// IDLength is a session ID's length in base64url characters.
const IDLength = 22

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

// NewID returns a new session ID: 128 bits from crypto/rand, as 22 base64url
// characters. It can't be guessed.
func NewID() string {
	b := make([]byte, IDBytes)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// IsID reports whether s has the shape of a session ID.
func IsID(s string) bool { return idPattern.MatchString(s) }

// HostSecret ties a session to the user who created it:
// HMAC-SHA256(key, len(sessionID) || sessionID || len(userID) || userID),
// with each length as 8 bytes, big-endian. The lengths keep the two inputs
// apart, so "ab" + "cdef" and "abc" + "def" give different secrets.
func HostSecret(key []byte, sessionID, userID string) string {
	mac := hmac.New(sha256.New, key)
	writeField(mac, sessionID)
	writeField(mac, userID)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// CheckHostSecret reports whether secret is the host secret for this session
// and user, in constant time.
func CheckHostSecret(key []byte, sessionID, userID, secret string) bool {
	want := HostSecret(key, sessionID, userID)
	return hmac.Equal([]byte(secret), []byte(want))
}

func writeField(mac interface{ Write([]byte) (int, error) }, s string) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(s)))
	_, _ = mac.Write(n[:]) // hash writes never fail
	_, _ = mac.Write([]byte(s))
}

// MetaChannel and SegChannel name a session's two Centrifugo channels.
func MetaChannel(id string) string { return "meta:" + id }
func SegChannel(id string) string  { return "seg:" + id }
