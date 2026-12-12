package session

import (
	"crypto/ecdsa"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// TokenTTL is how long a Centrifugo connection token lasts. The host's
	// client asks for a new one before it runs out.
	TokenTTL = time.Hour
	// Audience is the aud claim Centrifugo accepts.
	Audience = "centrifugo"
)

// MetaChannel and SegChannel name a session's two Centrifugo channels.
func MetaChannel(id string) string { return "meta:" + id }
func SegChannel(id string) string  { return "seg:" + id }

// Capability grants rights on channels, as Centrifugo's "caps" claim.
// "pub" allows publishing; "prs" allows presence and presence stats.
type Capability struct {
	Channels []string `json:"channels"`
	Allow    []string `json:"allow"`
}

// Claims are a host's connection token claims.
type Claims struct {
	jwt.RegisteredClaims
	Caps []Capability `json:"caps"`
}

// Signer makes Centrifugo connection tokens, signed with ES256. Centrifugo
// holds only the public key, so it can check tokens but never make them.
type Signer struct {
	Key    *ecdsa.PrivateKey
	Issuer string
	// Now is the clock. Default: time.Now.
	Now func() time.Time
}

// HostToken returns a token that lets userID publish to this session's two
// channels and read presence stats on its segment channel, and nothing
// else, for TokenTTL.
func (s Signer) HostToken(userID, sessionID string) (string, error) {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	t := now()
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			Issuer:    s.Issuer,
			Audience:  jwt.ClaimStrings{Audience},
			IssuedAt:  jwt.NewNumericDate(t),
			ExpiresAt: jwt.NewNumericDate(t.Add(TokenTTL)),
		},
		Caps: []Capability{
			{Channels: []string{MetaChannel(sessionID), SegChannel(sessionID)}, Allow: []string{"pub"}},
			{Channels: []string{SegChannel(sessionID)}, Allow: []string{"prs"}},
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodES256, claims).SignedString(s.Key)
	if err != nil {
		return "", fmt.Errorf("sign host token: %w", err)
	}
	return signed, nil
}
