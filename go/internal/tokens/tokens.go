// Package tokens: API tokens (port of server/tokens.js). Scripts and external programs (curl, Telegram bots) use the
// same endpoints as the app, authenticating with "Authorization: Bearer org_..." instead of the cookie. See
// docs/API.md. Also /api/info and /api/changelog.
package tokens

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"organizer/internal/access"
	"organizer/internal/accounts"
	"organizer/internal/api"
	"organizer/internal/config"
	"organizer/internal/core"
	"organizer/internal/db"
	"organizer/internal/devices"
	"organizer/internal/util"
)

// API_VERSION is the version of the public API: it changes only if an existing client would stop working.
const API_VERSION = 1

// MIN_APP is the oldest version of the native app (native/) this server works with: /api/info gives it as minApp,
// and an older app asks to be updated instead of opening (docs/design/UPDATES.md). Raised only when a server change
// needs something new from the app's native part, never just because the app has a new release.
const MIN_APP = "0.35.0-rc.5"

var (
	versionOnce sync.Once
	version     string
)

// revoked: what ends with a token, besides the token itself (package folders: the connections a computer opened with
// it). Registered from init functions only, so read without a lock.
var revoked []func(userID, tokenID int64)

// OnRevoke registers fn, called after one of a person's tokens is revoked (DELETE /api/tokens/:id): what was opened
// with it and still runs (a stream) must end now, not when it next makes a request.
func OnRevoke(fn func(userID, tokenID int64)) { revoked = append(revoked, fn) }

// Revoked runs what ends with a token (OnRevoke) for one deleted elsewhere (an agent's token, revoked by its owner
// in package agents).
func Revoked(userID, tokenID int64) {
	for _, fn := range revoked {
		fn(userID, tokenID)
	}
}

// BuildVersion is the version the binary was built from, stamped by the build (`-ldflags "-X
// organizer/internal/tokens.BuildVersion=…"`: make go-build, the Dockerfile). Empty with `go run` and in the tests.
var BuildVersion string

// Version is the app's version: the VERSION file next to the app (the project's one source, which the release
// workflow and the native app read too), else the version stamped in the binary. The file comes first because it goes
// with the public/ and CHANGELOG.md this server serves, which a binary built earlier may not.
func Version() string {
	versionOnce.Do(func() { version = versionOf(config.AppRoot, BuildVersion) })
	return version
}

func versionOf(root, stamped string) string {
	if data, err := os.ReadFile(filepath.Join(root, "VERSION")); err == nil {
		if v := strings.TrimSpace(string(data)); v != "" {
			return v
		}
	}
	return stamped
}

func init() {
	api.Route("GET", "/api/info", func(c *api.Ctx) any {
		return map[string]any{"app": "organizer", "version": Version(), "api": API_VERSION, "minApp": MIN_APP}
	}, api.AuthNone)

	// What's new in every version (the app's What's new page): the project's CHANGELOG.md, as it is.
	api.Route("GET", "/api/changelog", func(c *api.Ctx) any {
		text, err := os.ReadFile(filepath.Join(config.AppRoot, "CHANGELOG.md"))
		if err != nil {
			util.Fail(404, "Changelog not available")
		}
		c.W.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		c.W.Header().Set("Cache-Control", "no-cache")
		c.W.WriteHeader(200)
		c.W.Write(text)
		return nil
	}, api.NoWS)

	api.Route("GET", "/api/tokens", func(c *api.Ctx) any {
		rows := accounts.APITokensOf(c.User.ID, 0)
		for _, t := range rows {
			t.Set("current", t.Int("id") == c.User.APIToken)
		}
		return rows
	}, api.NoWS, api.Bound)

	// From the app (session): a new token for a script. A token cannot create others. workspace: it works only
	// there (otherwise in all of one's workspaces).
	api.Route("POST", "/api/tokens", func(c *api.Ctx) any {
		if c.User.APIToken != 0 {
			util.Fail(403, "Tokens are created from the app or with username and password")
		}
		b := c.Body()
		var wsID int64
		// +b.workspace: NaN and 0 are "no workspace", as in Node.
		if n := b.Num("workspace"); b.Truthy("workspace") && n == n && n != 0 {
			if n != float64(int64(n)) || accounts.WorkspaceByID(n) == nil || accounts.RoleIn(int64(n), c.User.ID) == "" {
				util.Fail(403, "You are not in workspace {ws}", map[string]any{"ws": n})
			}
			wsID = int64(n)
		}
		name := b.Str("name", 60)
		if name == "" {
			util.Fail(400, `Give the token a name (e.g. "telegram bot")`)
		}
		// Listed under the device it is made from, and dies with it (with approved devices: only from one).
		t := accounts.CreateAPITokenOn(c.User.ID, name, wsID, devices.ForToken(c))
		access.Log(c.R, "token_created", access.Who{UserID: c.User.ID, Username: c.User.Username})
		return t
	}, api.NoWS)

	// From the CLI: username and password in exchange for a token. Same attempt limits as the login.
	api.Route("POST", "/api/auth/token", func(c *api.Ctx) any {
		b := c.Body()
		u := core.CheckLogin(c.R, b)
		// With approved devices the program must be one (hello, then paired from the app: its `dev` cookie), like a
		// browser signing in.
		dev := devices.ForLogin(c, u.Int("id"))
		name := b.Str("name", 60)
		if name == "" {
			name = "cli"
		}
		t := accounts.CreateAPITokenOn(u.Int("id"), name, 0, dev)
		access.Log(c.R, "login", access.Who{UserID: u.Int("id"), Username: b.Get("username")})
		access.Log(c.R, "token_created", access.Who{UserID: u.Int("id"), Username: b.Get("username")})
		return t.Clone().Set("user", accounts.GetAccount(u.Get("id")))
	}, api.AuthNone)

	// The token in use names itself: the CLI signed in with a token made in the app ("cli") writes the computer's
	// name.
	api.Route("PATCH", "/api/tokens/current", func(c *api.Ctx) any {
		if c.User.APIToken == 0 {
			util.Fail(400, "Only with a token")
		}
		name := c.Body().Str("name", 60)
		if name == "" {
			util.Fail(400, `Give the token a name (e.g. "telegram bot")`)
		}
		accounts.Acc.Exec("UPDATE api_tokens SET name = ? WHERE id = ? AND user_id = ?", name, c.User.APIToken, c.User.ID)
		return db.NewRow("id", c.User.APIToken, "name", name)
	}, api.NoWS, api.Bound, api.Quiet)

	api.Route("DELETE", "/api/tokens/:id", func(c *api.Ctx) any {
		// Not a number: Node bound NaN (NULL), which revoked all of the person's tokens; here it is simply not found.
		id := util.Num(c.Params["id"])
		if id != float64(int64(id)) || accounts.RevokeAPITokens(c.User.ID, int64(id)) == 0 {
			util.Fail(404, "Token not found")
		}
		access.Log(c.R, "token_revoked", access.Who{UserID: c.User.ID, Username: c.User.Username})
		Revoked(c.User.ID, int64(id))
		return nil
	}, api.NoWS, api.Bound)
}
