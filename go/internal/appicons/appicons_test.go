package appicons

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/png"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"organizer/internal/apitest"
	"organizer/internal/appicons/iconsgen"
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

// The same SVG and the same pixels as the Node server's appicons.js drew: testdata/node-icons.json, recorded while
// Node was in the repository, with the descriptions the icons had then. An icon whose description changed since is no
// longer compared (there is no Node to draw it again): look at the new picture instead (/icons/app/ID-512.png).
func TestSameAsNode(t *testing.T) {
	ids := []string{"organizer", "organizer-light", "min-dark", "min-green", "min-dot", "min-ring", "min-tile", "t-nord", "t-synthwave", "t-latte"}
	var rec struct {
		Icons []Icon `json:"icons"` // icons.json then
		Drawn map[string]struct{ SVG, PNG, Mask string }
	}
	file := filepath.Join("testdata", "node-icons.json")
	golden.ReadJSON(t, file, &rec)
	compared := 0
	for _, id := range ids {
		icon := ByID(id)
		var then *Icon
		for i := range rec.Icons {
			if rec.Icons[i].ID == id {
				then = &rec.Icons[i]
			}
		}
		if icon == nil || then == nil || !reflect.DeepEqual(*icon, *then) {
			t.Logf("%s: changed since Node drew it, not compared", id)
			continue
		}
		r, ok := rec.Drawn[id]
		if !ok {
			t.Fatalf("%s: not in %s", id, file)
		}
		if SVG(icon) != r.SVG {
			t.Errorf("%s svg:\n go: %s\nnode: %s", id, SVG(icon), r.SVG)
		}
		nodePNG, _ := base64.StdEncoding.DecodeString(r.PNG)
		nodeMask, _ := base64.StdEncoding.DecodeString(r.Mask)
		samePixels(t, id, PNG(icon, 64, false), nodePNG)
		samePixels(t, id+" maskable", PNG(icon, 48, true), nodeMask)
		compared++
	}
	if compared < len(ids)/2 {
		t.Errorf("only %d of %d icons still as Node drew them: choose others to compare", compared, len(ids))
	}
}

// samePixels compares the decoded images (the compressed bytes may differ: Go's zlib is not Node's).
func samePixels(t *testing.T, what string, got, want []byte) {
	t.Helper()
	a, _, err1 := image.Decode(bytes.NewReader(got))
	b, _, err2 := image.Decode(bytes.NewReader(want))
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
