package appicons

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"organizer/internal/apitest"
	"organizer/internal/appicons/iconsgen"
	"organizer/internal/config"
	"organizer/internal/golden"
)

func TestServe(t *testing.T) {
	s := apitest.Start(t)
	get := func(p string) (*http.Response, []byte) {
		res, err := http.Get(s.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, b
	}
	res, body := get("/icons/app/min-dot.svg")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/svg+xml" || !bytes.Contains(body, []byte("<circle")) {
		t.Errorf("svg: %d %s", res.StatusCode, body)
	}
	for _, p := range []string{"/icons/app/t-nord-180.png", "/icons/app/t-synthwave-512-maskable.png", "/icons/app/organizer-192.png"} {
		res, body = get(p)
		img, _, err := image.Decode(bytes.NewReader(body))
		if res.StatusCode != 200 || err != nil || res.Header.Get("Cache-Control") != "public, max-age=604800" {
			t.Errorf("%s: %d %v", p, res.StatusCode, err)
			continue
		}
		if b := img.Bounds(); b.Dx() != b.Dy() || b.Dx() < 180 {
			t.Errorf("%s: %v", p, b)
		}
	}
	for _, p := range []string{"/icons/app/t-nord-64.png", "/icons/app/does-not-exist-192.png", "/icons/app/min-dot-180.svg", "/icons/app/min-dot.png"} {
		if res, _ := get(p); res.StatusCode != 404 {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	res, body = get("/manifest.webmanifest?icon=min-ring")
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil || res.Header.Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("manifest: %v %s", err, body)
	}
	if m["start_url"] != "./#/agenda" || m["background_color"] != "#f2f0eb" {
		t.Errorf("manifest: %v", m)
	}
	found := false
	for _, i := range m["icons"].([]any) {
		e := i.(map[string]any)
		found = found || (e["src"] == "icons/app/min-ring-512-maskable.png" && e["purpose"] == "maskable")
	}
	if !found {
		t.Error("no maskable icon in the manifest")
	}
	// An unknown icon: the manifest as it is.
	if _, body = get("/manifest.webmanifest?icon=nope"); bytes.Contains(body, []byte("icons/app/")) {
		t.Error("unknown icon changed the manifest")
	}
}

// icons.json is what public/js/appicons.js describes now (read with goja: iconsgen).
func TestIconsJSONIsTheApps(t *testing.T) {
	want, err := iconsgen.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(iconsJSON) {
		t.Fatal("icons.json is behind public/js/appicons.js: go generate ./internal/appicons")
	}
}

// The same SVG and the same pixels as Node's server/appicons.js: testdata/node-icons.json, recorded with
// NODE_GOLDEN=1 (see internal/golden), with the icons' descriptions it was recorded from (a changed icon asks for
// a new recording while Node is there; once it is gone, for a look at the new picture).
func TestSameAsNode(t *testing.T) {
	ids := []string{"organizer", "organizer-light", "min-dark", "min-green", "min-dot", "min-ring", "min-tile", "t-nord", "t-synthwave", "t-latte"}
	type drawn struct{ SVG, PNG, Mask string }
	type recorded struct {
		Icons json.RawMessage  `json:"icons"` // icons.json then
		Drawn map[string]drawn `json:"drawn"`
	}
	file := filepath.Join("testdata", "node-icons.json")
	if golden.Update() {
		script := `
const { iconSvg, iconPng } = await import(process.env.APPICONS_JS);
const { iconById } = await import(process.env.APPICONS_PUBLIC_JS);
const out = {};
for (const id of JSON.parse(process.argv[1])) {
  const i = iconById(id);
  out[id] = { svg: iconSvg(i), png: iconPng(i, 64).toString('base64'), mask: iconPng(i, 48, true).toString('base64') };
}
process.stdout.write(JSON.stringify(out));`
		ids2, _ := json.Marshal(ids)
		cmd := exec.Command(golden.Node(t), "--disable-warning=ExperimentalWarning", "--input-type=module", "-e", script, string(ids2))
		cmd.Env = append(os.Environ(), "APPICONS_JS="+filepath.Join(config.AppRoot, "server", "appicons.js"),
			"APPICONS_PUBLIC_JS="+filepath.Join(config.AppRoot, "public", "js", "appicons.js"))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		raw, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, stderr.String())
		}
		var d map[string]drawn
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		golden.WriteJSON(t, file, recorded{Icons: iconsJSON, Drawn: d})
	}
	var rec recorded
	golden.ReadJSON(t, file, &rec)
	var a, b any
	json.Unmarshal(rec.Icons, &a)
	json.Unmarshal(iconsJSON, &b)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("the icons changed since Node drew them: NODE_GOLDEN=1 go test ./internal/appicons (needs node)")
	}
	for _, id := range ids {
		icon := ByID(id)
		r, ok := rec.Drawn[id]
		if !ok {
			t.Fatalf("%s: not in %s", id, file)
		}
		if SVG(icon) != r.SVG {
			t.Errorf("%s svg:\n go: %s\nnode: %s", id, SVG(icon), r.SVG)
		}
		samePixels(t, id, PNG(icon, 64, false), r.PNG)
		samePixels(t, id+" maskable", PNG(icon, 48, true), r.Mask)
	}
}

// samePixels compares the decoded images (the compressed bytes differ: Go's zlib is not Node's).
func samePixels(t *testing.T, what string, got []byte, nodeB64 string) {
	t.Helper()
	nb, _ := base64.StdEncoding.DecodeString(nodeB64)
	a, _, err1 := image.Decode(bytes.NewReader(got))
	b, _, err2 := image.Decode(bytes.NewReader(nb))
	if err1 != nil || err2 != nil {
		t.Fatalf("%s: %v %v", what, err1, err2)
	}
	if a.Bounds() != b.Bounds() {
		t.Fatalf("%s: %v vs %v", what, a.Bounds(), b.Bounds())
	}
	diff := 0
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			r1, g1, b1, a1 := a.At(x, y).RGBA()
			r2, g2, b2, a2 := b.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				diff++
			}
		}
	}
	if diff > 0 {
		t.Errorf("%s: %d pixels differ", what, diff)
	}
}
