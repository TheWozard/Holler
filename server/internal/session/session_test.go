package session

import (
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func key(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestNewID(t *testing.T) {
	seen := map[string]bool{}
	for range 10_000 {
		id := NewID()
		if len(id) != IDLength || !IsID(id) {
			t.Fatalf("NewID() = %q: want %d base64url characters", id, IDLength)
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(id)
		if err != nil || len(raw) != IDBytes {
			t.Fatalf("NewID() = %q doesn't decode to %d bytes", id, IDBytes)
		}
		if seen[id] {
			t.Fatalf("NewID() repeated %q", id)
		}
		seen[id] = true
	}
}

func TestIsID(t *testing.T) {
	for _, bad := range []string{
		"", "short", "q8Zr3vKfT0aW1nYbLx5uH", "q8Zr3vKfT0aW1nYbLx5uHgg",
		"q8Zr3vKfT0aW1nYbLx5u+g", "q8Zr3vKfT0aW1nYbLx5u/g", "q8Zr3vKfT0aW1nYbLx5u=g",
		"../../../../../../etc", "q8Zr3vKfT0aW1nYbLx5u%g",
	} {
		if IsID(bad) {
			t.Errorf("IsID(%q) = true", bad)
		}
	}
	if !IsID("q8Zr3vKfT0aW1nYbLx5uHg") {
		t.Error("IsID rejected a valid ID")
	}
}

func TestHostSecret(t *testing.T) {
	k := key(t)
	s := HostSecret(k, "session-1", "user-1")
	if !CheckHostSecret(k, "session-1", "user-1", s) {
		t.Fatal("secret doesn't check against its own inputs")
	}
	if HostSecret(k, "session-1", "user-1") != s {
		t.Error("secret isn't stable")
	}
	for name, ok := range map[string]bool{
		"other session": CheckHostSecret(k, "session-2", "user-1", s),
		"other user":    CheckHostSecret(k, "session-1", "user-2", s),
		"other key":     CheckHostSecret(key(t), "session-1", "user-1", s),
		"empty secret":  CheckHostSecret(k, "session-1", "user-1", ""),
		"truncated":     CheckHostSecret(k, "session-1", "user-1", s[:len(s)-1]),
	} {
		if ok {
			t.Errorf("%s: secret accepted", name)
		}
	}
}

// Moving characters between the session ID and the user ID changes the
// secret: the lengths keep the two inputs apart.
func TestHostSecretCantBeShifted(t *testing.T) {
	k := key(t)
	whole := "q8Zr3vKfT0aW1nYbLx5uHg" + "https://auth.example.com#user-1"
	seen := map[string]int{}
	for split := 0; split <= len(whole); split++ {
		s := HostSecret(k, whole[:split], whole[split:])
		if prev, ok := seen[s]; ok {
			t.Fatalf("split at %d and %d give the same secret", prev, split)
		}
		seen[s] = split
	}
	if HostSecret(k, "ab", "cdef") == HostSecret(k, "abc", "def") {
		t.Error(`"ab"+"cdef" and "abc"+"def" give the same secret`)
	}
}
