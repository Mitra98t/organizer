// Package auth: passwords, session cookie and validation (port of server/auth.js). Sessions live in accounts.
// Password hashes are the Node server's: scrypt$<salt hex>$<key hex>, N=16384 r=8 p=1, 64 bytes; each server
// verifies the other's.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"

	"organizer/internal/util"
)

const SessionMaxAge = 400 * 24 * 3600 // the browsers' maximum: nobody wants to log in again on the phone

func key(pw string, salt []byte) []byte {
	k, err := scrypt.Key([]byte(pw), salt, 16384, 8, 1, 64)
	if err != nil {
		panic(err)
	}
	return k
}

// HashPassword gives the stored form of a password.
func HashPassword(pw string) string {
	salt := RandomBytes(16)
	return "scrypt$" + hex.EncodeToString(salt) + "$" + hex.EncodeToString(key(pw, salt))
}

// VerifyPassword checks pw against a stored hash (false for anything that is not a scrypt hash).
func VerifyPassword(pw, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) < 3 || parts[0] != "scrypt" || parts[1] == "" || parts[2] == "" {
		return false
	}
	k := key(pw, hexLenient(parts[1]))
	expected := hexLenient(parts[2])
	return len(expected) == len(k) && subtle.ConstantTimeCompare(k, expected) == 1
}

// hexLenient is Buffer.from(s, 'hex'): it stops at the first pair that is not hex.
func hexLenient(s string) []byte {
	out := make([]byte, 0, len(s)/2)
	for i := 0; i+1 < len(s); i += 2 {
		b, err := hex.DecodeString(s[i : i+2])
		if err != nil {
			break
		}
		out = append(out, b[0])
	}
	return out
}

// SessionCookie is the Set-Cookie value for the session token (” logs out: Max-Age=0).
func SessionCookie(r *http.Request, token string) string {
	maxAge := 0
	if token != "" {
		maxAge = SessionMaxAge
	}
	c := "sid=" + token + "; Path=/; HttpOnly; SameSite=Lax; Max-Age=" + strconv.Itoa(maxAge)
	if util.IsHTTPS(r) {
		c += "; Secure"
	}
	return c
}

// Without (?i): Go folds case the Unicode way (K matches the Kelvin sign), JavaScript's /i without /u does not.
var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9_.-]{2,32}$`)
var reservedRe = regexp.MustCompile(`^([aA][lL][lL]|[tT][uU][tT][tT][iI])$`)

// ValidUsername: "all" and "tutti" are not names, +all shares with everyone. u is the decoded JSON value.
func ValidUsername(u any) bool {
	s := ""
	if util.Truthy(u) {
		s = util.JSString(u)
	}
	return usernameRe.MatchString(s) && !reservedRe.MatchString(util.JSString(u))
}

// ValidPassword: a string of 8 to 200 characters (UTF-16 units, as .length).
func ValidPassword(p any) bool {
	s, ok := p.(string)
	return ok && util.Len16(s) >= 8 && util.Len16(s) <= 200
}

// RandomCode is an invite code or a generated password: letters and digits that cannot be confused.
func RandomCode(n int) string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := RandomBytes(n)
	out := make([]byte, n)
	for i, c := range b {
		out[i] = alphabet[int(c)%len(alphabet)]
	}
	return string(out)
}

// RandomBytes is crypto.randomBytes.
func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}
