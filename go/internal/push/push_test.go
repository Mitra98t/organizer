package push

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"organizer/internal/config"
)

// The example of RFC 8291 section 5 (intermediate values in appendix A): the same keys and salt must give the
// same bytes.
func TestEncryptRFC8291Example(t *testing.T) {
	asPriv, err := ecdh.P256().NewPrivateKey(unb64u("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	uaPublic := unb64u("BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4")
	auth := unb64u("BTBZMqHH6r4Tts7J_aSIgg")
	salt := unb64u("DGv6ra1nlYgDCS1FRnbzlw")
	got, err := encrypt(uaPublic, auth, []byte("When I grow up, I want to be a watermelon"), asPriv, salt)
	if err != nil {
		t.Fatal(err)
	}
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml" +
		"mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT" +
		"pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64u.EncodeToString(got) != want {
		t.Fatalf("encrypted\n got %s\nwant %s", b64u.EncodeToString(got), want)
	}

	// And the receiver reads it back with its private key.
	ua, _ := ecdh.P256().NewPrivateKey(unb64u("q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"))
	plain, err := Decrypt(got, ua, auth)
	if err != nil || string(plain) != "When I grow up, I want to be a watermelon" {
		t.Fatalf("decrypted %q, %v", plain, err)
	}
}

// A push sent to a fake push service: the body decrypts with the device's key, the headers are those of push.js, the
// VAPID JWT verifies with the public key "k" and is for the push service's origin.
func TestSendPushVAPID(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	config.Load()
	keysOnce = sync.Once{}

	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	var hdr http.Header
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(201)
	}))
	defer srv.Close()

	status, err := SendPush(Sub{Endpoint: srv.URL + "/push/abc", P256dh: b64u.EncodeToString(ua.PublicKey().Bytes()), Auth: b64u.EncodeToString(auth),
		Origin: "https://organizer.example.com"}, map[string]any{"title": "Hello", "body": "a mail arrived"})
	if err != nil || status != 201 {
		t.Fatalf("status %d, %v", status, err)
	}
	for k, v := range map[string]string{"Content-Encoding": "aes128gcm", "Ttl": "86400", "Urgency": "normal", "Content-Type": "application/octet-stream"} {
		if hdr.Get(k) != v {
			t.Errorf("%s: %q", k, hdr.Get(k))
		}
	}
	plain, err := Decrypt(body, ua, auth)
	if err != nil || string(plain) != `{"body":"a mail arrived","title":"Hello"}` {
		t.Fatalf("decrypted %q, %v", plain, err)
	}

	m := regexp.MustCompile(`^vapid t=([^,]+), k=(.+)$`).FindStringSubmatch(hdr.Get("Authorization"))
	if m == nil || m[2] != VapidPublic() {
		t.Fatalf("authorization %q", hdr.Get("Authorization"))
	}
	parts := strings.Split(m[1], ".")
	raw := unb64u(m[2])
	pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(raw[1:33]), Y: new(big.Int).SetBytes(raw[33:])}
	sig := unb64u(parts[2])
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(pub, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the VAPID signature does not verify with the public key")
	}
	var head, claims map[string]any
	json.Unmarshal(unb64u(parts[0]), &head)
	json.Unmarshal(unb64u(parts[1]), &claims)
	if head["alg"] != "ES256" || head["typ"] != "JWT" {
		t.Errorf("head %v", head)
	}
	if claims["aud"] != srv.URL || claims["sub"] != "https://organizer.example.com" {
		t.Errorf("claims %v", claims)
	}

	// The keys were written as Node writes them, and read back the same at the next start.
	data, err := os.ReadFile(filepath.Join(config.DataDir, "vapid.json"))
	if err != nil || !bytes.HasPrefix(data, []byte(`{"kty":"EC","x":"`)) {
		t.Fatalf("vapid.json %s, %v", data, err)
	}
	before := VapidPublic()
	keysOnce = sync.Once{}
	if VapidPublic() != before {
		t.Fatal("another public key after reading vapid.json")
	}
}

// A vapid.json written by Node (a JWK made by crypto.generateKeyPairSync): the same public key.
func TestNodeVapidFile(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	config.Load()
	keysOnce = sync.Once{}
	// Invented key pair, generated for this test.
	os.WriteFile(filepath.Join(config.DataDir, "vapid.json"), []byte(`{"kty":"EC","x":"o29UX8QWFDWNf9rsokBJCREM28gNRnan4MQsD7kloF8","y":"MKk2oZ_bG5afxqSpAADlIVM-QnBrzU9ofO3kbgVfzU4","crv":"P-256","d":"BJF0NhLsYgIaTHs2p-Cjfn2FbHwRpcuqIjlf8M4TaH0"}`), 0o600)
	want := "BKNvVF_EFhQ1jX_a7KJASQkRDNvIDUZ2p-DELA-5JaBfMKk2oZ_bG5afxqSpAADlIVM-QnBrzU9ofO3kbgVfzU4"
	if got := VapidPublic(); got != want {
		t.Fatalf("public key %s", got)
	}
	// d gives the same public point as x, y.
	pub, _ := keys().PublicKey.Bytes()
	if b64u.EncodeToString(pub) != want {
		t.Fatal("d does not match x, y")
	}
}
