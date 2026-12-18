package tokens_test

import (
	"regexp"
	"testing"

	"organizer/internal/apitest"
	_ "organizer/internal/core"
	"organizer/internal/tokens"
)

// /api/info tells the native apps which server this is and the oldest app it works with (minApp, a semver version
// the app compares with its own): without a session, and also to a device that is not approved.
func TestInfo(t *testing.T) {
	s := apitest.StartDevices(t)
	s.Setup("fede", "test-password")
	st, v := s.Anon().Obj("GET", "/api/info", nil)
	if st != 200 || v["app"] != "organizer" || v["api"] != float64(tokens.API_VERSION) {
		t.Fatalf("info: %d %v", st, v)
	}
	if v["minApp"] != tokens.MIN_APP {
		t.Errorf("minApp: %v, want %s", v["minApp"], tokens.MIN_APP)
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`).MatchString(tokens.MIN_APP) {
		t.Errorf("MIN_APP %q is not a semver version", tokens.MIN_APP)
	}
}
