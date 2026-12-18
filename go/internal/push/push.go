// Package push: push notifications (Web Push, port of server/push.js) with the standard library only: message
// encryption (RFC 8291, aes128gcm) and the VAPID signature (RFC 8292, an ES256 JWT). The VAPID keys are created the
// first time and stay in DATA_DIR/vapid.json, the same file the Node server reads and writes (a JWK of the private
// key): if they changed, devices already subscribed would stop receiving and would have to be turned on again.
// The package sets notify.SendPush; the routes (/api/push/...) are in package notifications.
package push

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/db"
	"organizer/internal/notify"
	"organizer/internal/util"
)

var b64u = base64.RawURLEncoding

// unb64u decodes base64url as Node's Buffer.from(s, 'base64url') does: padding and whitespace are tolerated.
func unb64u(s string) []byte {
	s = strings.TrimRight(strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, s), "=")
	// Node also accepts the standard alphabet in 'base64url'.
	s = strings.NewReplacer("+", "-", "/", "_").Replace(s)
	out, err := b64u.DecodeString(s)
	if err != nil {
		// Node decodes what it can and drops the rest; a broken key fails later anyway (ECDH refuses it).
		return nil
	}
	return out
}

// jwk is vapid.json: the private key as Node's crypto exports it ({kty, x, y, crv, d}, in this order).
type jwk struct {
	Kty string `json:"kty"`
	X   string `json:"x"`
	Y   string `json:"y"`
	Crv string `json:"crv"`
	D   string `json:"d"`
}

var (
	keysOnce  sync.Once
	vapidKey  *ecdsa.PrivateKey
	vapidPubl string
)

func loadKeys() {
	file := filepath.Join(config.DataDir, "vapid.json")
	data, err := os.ReadFile(file)
	var k jwk
	if err == nil && json.Unmarshal(data, &k) == nil {
		// A file that is there but holds no usable key stops here, as createPrivateKey stopped Node: keys the devices
		// were subscribed with are never overwritten.
		key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), unb64u(k.D))
		if err != nil {
			panic(fmt.Sprintf("vapid.json: %v", err))
		}
		vapidKey = key
		// Node takes the public key from x and y of the file.
		vapidPubl = b64u.EncodeToString(append(append([]byte{4}, unb64u(k.X)...), unb64u(k.Y)...))
		return
	}
	// Missing or not JSON (Node's catch): a new pair, written for the next start.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	pub, _ := key.PublicKey.Bytes() // 0x04 || x || y
	d, _ := key.Bytes()
	data, _ = json.Marshal(jwk{Kty: "EC", X: b64u.EncodeToString(pub[1:33]), Y: b64u.EncodeToString(pub[33:]), Crv: "P-256", D: b64u.EncodeToString(d)})
	if err := os.WriteFile(file, data, 0o600); err != nil {
		panic(err)
	}
	vapidKey, vapidPubl = key, b64u.EncodeToString(pub)
}

func keys() *ecdsa.PrivateKey {
	keysOnce.Do(loadKeys)
	return vapidKey
}

// VapidPublic is the "raw" public key (0x04 || x || y, base64url): the one the app passes to pushManager.subscribe.
func VapidPublic() string {
	keys()
	return vapidPubl
}

func init() {
	// As Node did when push.js was loaded: vapid.json is there from the first start.
	api.Startup("push", func() { keys() })
	notify.SendPush = func(sub, data *db.Row) (int, error) {
		return SendPush(Sub{Endpoint: sub.Str("endpoint"), P256dh: sub.Str("p256dh"), Auth: sub.Str("auth"), Origin: sub.Str("origin")}, data)
	}
}

// Sub is a device's subscription (a push_subs row): where to send and its keys.
type Sub struct {
	Endpoint, P256dh, Auth, Origin string
}

// VapidHeader is the Authorization header for the push service of endpoint: an ES256 JWT valid 12 hours, its
// subject PUSH_SUBJECT if set, otherwise the HTTPS address the device subscribed from (Apple wants one).
func VapidHeader(endpoint, origin string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid endpoint %q", endpoint)
	}
	// The origin as URL.origin writes it: lower case, without the scheme's default port.
	host := strings.ToLower(u.Host)
	if p := u.Port(); (u.Scheme == "https" && p == "443") || (u.Scheme == "http" && p == "80") {
		host = strings.ToLower(u.Hostname())
	}
	aud := strings.ToLower(u.Scheme) + "://" + host
	sub := config.PushSubject
	if sub == "" {
		sub = "mailto:organizer@example.com"
		if strings.HasPrefix(origin, "https://") {
			sub = origin
		}
	}
	head := b64u.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims := b64u.EncodeToString([]byte(util.JSON(db.NewRow("aud", aud, "exp", time.Now().Unix()+12*3600, "sub", sub))))
	sig, err := sign(keys(), head+"."+claims)
	if err != nil {
		return "", err
	}
	return "vapid t=" + head + "." + claims + "." + b64u.EncodeToString(sig) + ", k=" + VapidPublic(), nil
}

// sign is ES256: ECDSA P-256 over SHA-256, the signature as r || s of 32 bytes each (JWS, Node's ieee-p1363).
func sign(key *ecdsa.PrivateKey, input string) ([]byte, error) {
	h := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, h[:])
	if err != nil {
		return nil, err
	}
	out := make([]byte, 64)
	r.FillBytes(out[:32])
	s.FillBytes(out[32:])
	return out, nil
}

// Encrypt is the message encrypted for the device (RFC 8291, a single aes128gcm record, as it wants for short
// messages): a new sender key pair and salt every time.
func Encrypt(p256dh, auth string, payload []byte) ([]byte, error) {
	as, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	return encrypt(unb64u(p256dh), unb64u(auth), payload, as, salt)
}

// keysFor derives the content key and the nonce (RFC 8291 section 3.4, RFC 8188 section 2.2).
func keysFor(shared, authSecret, uaPublic, asPublic, salt []byte) (cek, nonce []byte, err error) {
	info := "WebPush: info\x00" + string(uaPublic) + string(asPublic)
	ikm, err := hkdf.Key(sha256.New, shared, authSecret, info, 32)
	if err != nil {
		return nil, nil, err
	}
	if cek, err = hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, err
	}
	nonce, err = hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	return cek, nonce, err
}

func encrypt(uaPublic, authSecret, payload []byte, as *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	ua, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, err
	}
	shared, err := as.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPublic := as.PublicKey().Bytes()
	cek, nonce, err := keysFor(shared, authSecret, uaPublic, asPublic, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// Header: salt (16), record size (4, 4096 as Node), key id length (1), key id = the sender's public key.
	header := make([]byte, 21, 21+len(asPublic))
	copy(header, salt)
	binary.BigEndian.PutUint32(header[16:], 4096)
	header[20] = byte(len(asPublic))
	header = append(header, asPublic...)
	// The last (and only) record ends with the padding delimiter 0x02.
	return gcm.Seal(header, nonce, append(append([]byte{}, payload...), 2), nil), nil
}

// Decrypt reverses Encrypt with the device's private key (for tests, as push.js decryptForTest).
func Decrypt(body []byte, ua *ecdh.PrivateKey, authSecret []byte) ([]byte, error) {
	if len(body) < 21 {
		return nil, errors.New("short body")
	}
	salt := body[:16]
	idlen := int(body[20])
	if len(body) < 21+idlen+16 {
		return nil, errors.New("short body")
	}
	asPublic := body[21 : 21+idlen]
	as, err := ecdh.P256().NewPublicKey(asPublic)
	if err != nil {
		return nil, err
	}
	shared, err := ua.ECDH(as)
	if err != nil {
		return nil, err
	}
	cek, nonce, err := keysFor(shared, authSecret, ua.PublicKey().Bytes(), asPublic, salt)
	if err != nil {
		return nil, err
	}
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+idlen:], nil)
	if err != nil {
		return nil, err
	}
	i := bytes.LastIndexByte(plain, 2)
	if i < 0 {
		return nil, errors.New("no padding delimiter")
	}
	return plain[:i], nil
}

var client = &http.Client{Timeout: 10 * time.Second}

// SendPush sends data (as JSON) to the device: the HTTP status (201 = delivered to the push service; 404/410 =
// expired subscription). TTL a day, normal urgency, as push.js.
func SendPush(sub Sub, data any) (int, error) {
	auth, err := VapidHeader(sub.Endpoint, sub.Origin)
	if err != nil {
		return 0, err
	}
	body, err := Encrypt(sub.P256dh, sub.Auth, []byte(util.JSON(data)))
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest("POST", sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("TTL", strconv.Itoa(86400))
	req.Header.Set("Urgency", "normal")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	return res.StatusCode, nil
}
