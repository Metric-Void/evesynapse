package module

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// RFC3339 formats t in UTC to the second.
func RFC3339(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// TimeSet wraps t as a valid sql.NullTime.
func TimeSet(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t, Valid: true}
}

// IDString formats an EVE entity or type ID in base 10.
func IDString(id int64) string {
	return strconv.FormatInt(id, 10)
}

// Clip shortens s to at most max bytes without splitting a UTF-8 rune.
func Clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "")
}

// GCMForKey builds an AES-GCM AEAD over key.
func GCMForKey(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// DisplayPlanetType capitalizes an ESI planet type ("temperate" -> "Temperate").
func DisplayPlanetType(raw string) string {
	if raw == "" {
		return ""
	}
	return strings.ToUpper(raw[:1]) + raw[1:]
}

// HumanizeEnum turns an underscore-separated ESI enum into words
// ("market_escrow" -> "market escrow").
func HumanizeEnum(s string) string {
	return strings.ReplaceAll(s, "_", " ")
}

// NewShareToken returns n random bytes hex-encoded.
func NewShareToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// NewOAuthState returns 32 random bytes hex-encoded (64 chars).
func NewOAuthState() (string, error) {
	return NewShareToken(32)
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// EscapeLike escapes SQL LIKE wildcards so literal text matches as typed.
func EscapeLike(s string) string {
	return likeEscaper.Replace(s)
}

// LikePattern wraps non-empty term in SQL LIKE wildcards with literal escaping.
func LikePattern(term string) string {
	if term == "" {
		return ""
	}
	return "%" + EscapeLike(term) + "%"
}

// CharacterSyncs reports whether a character is eligible to be synced:
// healthy links are; token_dead and owner_changed wait for a fresh sign-in.
func CharacterSyncs(ch db.Character) bool {
	return ch.LinkState == "" || ch.LinkState == LinkStateOK
}
