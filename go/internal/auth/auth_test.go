package auth

import (
	"path/filepath"
	"strings"
	"testing"

	"organizer/internal/golden"
)

// Made by the Node server (its auth.js, hashPassword('test-password')).
const nodeHash = "scrypt$ed6a4d612b6d325f2439fb563865a5c1$e46c7d16484d40bbf08c29339c9a8a782ba6ae85235729251e2697f8ecd9576608548a0e9451c7cb568696504de8100167ec9b9ca67791070e2f8446a5853879"

func TestNodeHashVerifiesInGo(t *testing.T) {
	if !VerifyPassword("test-password", nodeHash) {
		t.Fatal("Node's hash does not verify")
	}
	if VerifyPassword("test-passwore", nodeHash) {
		t.Fatal("a wrong password verifies")
	}
	for _, bad := range []string{"", "x", "scrypt$$", "bcrypt$aa$bb", "scrypt$zz$" + strings.Repeat("ab", 64)} {
		if VerifyPassword("test-password", bad) {
			t.Errorf("%q verifies", bad)
		}
	}
}

// A hash Go made verifies in Node: testdata/node-verify.json is a hash made by Go and what Node's verifyPassword
// answered for it, recorded while Node was in the repository. Go verifies it the same way, and makes its hashes with
// the same parameters (format, salt and key lengths), so what Node accepted then it accepts for any Go hash (the data
// folder stays readable by the Node server of 0.35, should anyone go back to it).
func TestGoHashVerifiesInGoAndNode(t *testing.T) {
	h := HashPassword("test-password")
	if !strings.HasPrefix(h, "scrypt$") || len(strings.Split(h, "$")[1]) != 32 || len(strings.Split(h, "$")[2]) != 128 {
		t.Fatalf("hash %q", h)
	}
	if !VerifyPassword("test-password", h) || VerifyPassword("other-password", h) {
		t.Fatal("Go's hash does not verify in Go")
	}
	type verified struct {
		Hash  string `json:"hash"`
		Right bool   `json:"right"` // Node's verifyPassword('test-password', hash)
		Wrong bool   `json:"wrong"` // Node's verifyPassword('nope-nope', hash)
	}
	file := filepath.Join("testdata", "node-verify.json")
	var v verified
	golden.ReadJSON(t, file, &v)
	if !v.Right || v.Wrong {
		t.Fatalf("Node did not verify Go's hash: %+v", v)
	}
	if VerifyPassword("test-password", v.Hash) != v.Right || VerifyPassword("nope-nope", v.Hash) != v.Wrong {
		t.Fatalf("Go and Node verify %s differently", v.Hash)
	}
	if p, q := strings.Split(v.Hash, "$"), strings.Split(h, "$"); len(p) != len(q) || p[0] != q[0] || len(p[1]) != len(q[1]) || len(p[2]) != len(q[2]) {
		t.Fatalf("Go's hashes are not made as the one Node verified: %s, %s", h, v.Hash)
	}
}

func TestValidUsername(t *testing.T) {
	for u, ok := range map[string]bool{"fede": true, "a": false, "fede.lab-2_x": true, "all": false, "TUTTI": false, "allo": true, "fe de": false, "\u212aelvin": false} {
		if ValidUsername(u) != ok {
			t.Errorf("%q: %v", u, !ok)
		}
	}
}
