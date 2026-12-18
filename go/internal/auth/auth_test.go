package auth

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Made by the Node server (server/auth.js hashPassword('test-password')).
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

func TestGoHashVerifiesInGoAndNode(t *testing.T) {
	h := HashPassword("test-password")
	if !strings.HasPrefix(h, "scrypt$") || len(strings.Split(h, "$")[1]) != 32 || len(strings.Split(h, "$")[2]) != 128 {
		t.Fatalf("hash %q", h)
	}
	if !VerifyPassword("test-password", h) || VerifyPassword("other-password", h) {
		t.Fatal("Go's hash does not verify in Go")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: Go → Node not checked")
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..")
	cmd := exec.Command(node, "--input-type=module", "-e",
		`import { verifyPassword } from './server/auth.js'; console.log(await verifyPassword(process.argv[1], process.argv[2]), await verifyPassword('nope-nope', process.argv[2]))`,
		"test-password", h)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "true false" {
		t.Fatalf("Node verifies Go's hash: %s", out)
	}
}

func TestValidUsername(t *testing.T) {
	for u, ok := range map[string]bool{"fede": true, "a": false, "fede.lab-2_x": true, "all": false, "TUTTI": false, "allo": true, "fe de": false, "\u212aelvin": false} {
		if ValidUsername(u) != ok {
			t.Errorf("%q: %v", u, !ok)
		}
	}
}
