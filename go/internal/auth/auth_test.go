package auth

import (
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/golden"
)

// A stored hash of 'test-password', made by an earlier server: what accounts.db keeps must keep verifying.
const storedHash = "scrypt$ed6a4d612b6d325f2439fb563865a5c1$e46c7d16484d40bbf08c29339c9a8a782ba6ae85235729251e2697f8ecd9576608548a0e9451c7cb568696504de8100167ec9b9ca67791070e2f8446a5853879"

func TestStoredHashVerifies(t *testing.T) {
	if !VerifyPassword("test-password", storedHash) {
		t.Fatal("the stored hash does not verify")
	}
	if VerifyPassword("test-passwore", storedHash) {
		t.Fatal("a wrong password verifies")
	}
	for _, bad := range []string{"", "x", "scrypt$$", "bcrypt$aa$bb", "scrypt$zz$" + strings.Repeat("ab", 64)} {
		if VerifyPassword("test-password", bad) {
			t.Errorf("%q verifies", bad)
		}
	}
}

// A hash made here verifies, and verifies elsewhere: testdata/verify.json is a hash made by HashPassword and what an
// independent scrypt verifier answered for it. It verifies the same way here, and new hashes are made with the same
// parameters (format, salt and key lengths).
func TestHashVerifies(t *testing.T) {
	h := HashPassword("test-password")
	if !strings.HasPrefix(h, "scrypt$") || len(strings.Split(h, "$")[1]) != 32 || len(strings.Split(h, "$")[2]) != 128 {
		t.Fatalf("hash %q", h)
	}
	if !VerifyPassword("test-password", h) || VerifyPassword("other-password", h) {
		t.Fatal("a new hash does not verify")
	}
	type verified struct {
		Hash  string `json:"hash"`
		Right bool   `json:"right"` // the verifier, with 'test-password'
		Wrong bool   `json:"wrong"` // the verifier, with 'nope-nope'
	}
	file := filepath.Join("testdata", "verify.json")
	var v verified
	golden.ReadJSON(t, file, &v)
	if !v.Right || v.Wrong {
		t.Fatalf("the verifier did not verify the hash: %+v", v)
	}
	if VerifyPassword("test-password", v.Hash) != v.Right || VerifyPassword("nope-nope", v.Hash) != v.Wrong {
		t.Fatalf("%s verifies differently here", v.Hash)
	}
	if p, q := strings.Split(v.Hash, "$"), strings.Split(h, "$"); len(p) != len(q) || p[0] != q[0] || len(p[1]) != len(q[1]) || len(p[2]) != len(q[2]) {
		t.Fatalf("new hashes are not made as the one verified: %s, %s", h, v.Hash)
	}
}

func TestValidUsername(t *testing.T) {
	for u, ok := range map[string]bool{"fede": true, "a": false, "fede.lab-2_x": true, "all": false, "TUTTI": false, "allo": true, "fe de": false, "\u212aelvin": false} {
		if ValidUsername(u) != ok {
			t.Errorf("%q: %v", u, !ok)
		}
	}
}
