// Package accounts: accounts and workspaces: users with passwords, sessions, workspaces, memberships (admin or
// member), invites, API tokens. All in accounts.db; each workspace's data lives in its own file (see package db).
package accounts

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	"organizer/internal/auth"
	"organizer/internal/db"
	"organizer/internal/perms"
	"organizer/internal/util"
)

// Acc is accounts.db. Open sets it.
var Acc *db.DB

// Open opens accounts.db in DATA_DIR and brings it to the latest schema.
func Open() {
	db.EnsureDirs()
	Acc = db.OpenSqlite("accounts.db")
	db.RunMigrations(Acc, &Schema)
}

// NEXT_USER_ID is the id of a new account, in its INSERT: never one an account had before, also deleted (an agent's
// copy among a workspace's members stays with its id, for what it wrote). users_id_floor is the highest id gone (the
// trigger users_gone, and RaiseUserIDFloor for the copies made before it).
const NEXT_USER_ID = `(SELECT MAX(IFNULL((SELECT MAX(id) FROM users), 0),
    IFNULL((SELECT CAST(value AS INTEGER) FROM instance_settings WHERE key = 'users_id_floor'), 0)) + 1)`

// RaiseUserIDFloor makes users_id_floor at least the highest id among the workspaces' copies of the members.
func RaiseUserIDFloor() {
	var top int64
	for _, r := range Acc.All("SELECT file FROM workspaces WHERE deleted_at IS NULL") {
		if n := db.OpenDataDB(r.Str("file")).Get("SELECT IFNULL(MAX(id), 0) AS n FROM users").Int("n"); n > top {
			top = n
		}
	}
	Acc.Exec(`INSERT INTO instance_settings (key, value) VALUES ('users_id_floor', ?)
    ON CONFLICT(key) DO UPDATE SET value = MAX(CAST(value AS INTEGER), excluded.value)`, top)
}

// Close closes accounts.db (at shutdown).
func Close() {
	if Acc != nil {
		Acc.Close()
	}
}

// Atx runs fn in a transaction of accounts.db (BEGIN IMMEDIATE): everything in it must go through q.
func Atx(fn func(q db.Q)) { Acc.Tx(fn) }

// ---------- workspaces and members ----------

func UserCount(q ...db.Q) int64 { return on(q).Get("SELECT COUNT(*) AS n FROM users").Int("n") }

// on: the transaction when one is given, otherwise accounts.db.
func on(q []db.Q) db.Q {
	if len(q) > 0 && q[0] != nil {
		return q[0]
	}
	return Acc
}

// GetAccount is the account as the API shows it (nil when it does not exist).
func GetAccount(id any) *db.Row {
	return Acc.Get("SELECT id, username, name, last_workspace_id, lang, kind, owner_id, workspace_id FROM users WHERE id = ?", util.JSNumber(id))
}

// LangOfUser is the person's interface language ('en' when unknown).
func LangOfUser(id any) string {
	if l := Acc.Get("SELECT lang FROM users WHERE id = ?", util.JSNumber(id)).Str("lang"); l != "" {
		return l
	}
	return "en"
}

// WorkspaceByID is the workspace's row (nil when it does not exist or was deleted). id may be a number or the text
// of one.
func WorkspaceByID(id any) *db.Row {
	return Acc.Get("SELECT * FROM workspaces WHERE id = ? AND deleted_at IS NULL", util.JSNumber(id))
}

// Scope opens a workspace row's database.
func Scope(ws *db.Row) *db.WS { return db.Workspace(ws.Int("id"), ws.Str("file")) }

// PermsIn is a member's permissions in the workspace: nil = full access (admin, or no restriction set).
func PermsIn(wsID, userID any) perms.Perms {
	m := Acc.Get("SELECT role, perms FROM memberships WHERE workspace_id = ? AND user_id = ?", wsID, userID)
	if m == nil || m.Str("role") == "admin" || !m.Truthy("perms") {
		return nil
	}
	v, err := db.ParseJSON([]byte(m.Str("perms")))
	if err != nil {
		return nil
	}
	if r, ok := v.(*db.Row); ok {
		return perms.Normalize(r.Map())
	}
	return perms.Normalize(nil)
}

// SetPerms stores a member's permissions (p falsy = full access).
func SetPerms(wsID, userID any, p any) {
	var v any
	if util.Truthy(p) {
		v = util.JSON(perms.Normalize(p))
	}
	Acc.Exec("UPDATE memberships SET perms = ? WHERE workspace_id = ? AND user_id = ?", v, wsID, userID)
}

// RoleIn is "admin", "member" or "" (not a member).
func RoleIn(wsID, userID any, q ...db.Q) string {
	return on(q).Get("SELECT role FROM memberships WHERE workspace_id = ? AND user_id = ?", wsID, userID).Str("role")
}

// WorkspacesOf: the person's workspaces, by name: id, name, role, tour (1 for their tour's demo workspace).
func WorkspacesOf(userID any) []*db.Row {
	return Acc.All(`SELECT w.id, w.name, m.role, w.tour_of IS NOT NULL AS tour FROM memberships m JOIN workspaces w ON w.id = m.workspace_id
    WHERE m.user_id = ? AND w.deleted_at IS NULL ORDER BY w.name COLLATE NOCASE`, userID)
}

// MembersOf: the workspace's members, by name: id, username, name, role.
func MembersOf(wsID any) []*db.Row {
	return Acc.All(`SELECT u.id, u.username, u.name, m.role FROM memberships m JOIN users u ON u.id = m.user_id
    WHERE m.workspace_id = ? ORDER BY u.name COLLATE NOCASE`, wsID)
}

// SyncMirror writes the member's copy in the workspace's users table (for foreign keys and names).
func SyncMirror(ws *db.Row, userID int64) {
	u := GetAccount(userID)
	role := RoleIn(ws.Get("id"), userID)
	data := db.OpenDataDB(ws.Str("file"))
	// Whoever joins the workspace finds the chat already read: earlier messages do not count as new.
	// bot: an agent (marked in the interface; what it creates is seen by the admins and by its owner, bot_owner).
	bot := u.Str("kind") == "agent"
	var owner any
	if bot {
		owner = u.Get("owner_id")
	}
	// A former member's copy (a deleted agent's: it stays for what it wrote) gives its username up to the new account.
	data.Exec("UPDATE users SET username = username || '~' || id WHERE username = ? COLLATE NOCASE AND id != ? AND member = 0",
		u.Get("username"), u.Get("id"))
	data.Exec(`INSERT INTO users (id, username, name, pass, is_admin, member, created_at, chat_read_id, bot, bot_owner)
    VALUES ($id, $username, $name, '', $admin, $member, $t, (SELECT IFNULL(MAX(id), 0) FROM chat_messages), $bot, $owner)
    ON CONFLICT(id) DO UPDATE SET username = $username, name = $name, is_admin = $admin, member = $member, bot = $bot, bot_owner = $owner`,
		db.P{"id": u.Get("id"), "username": u.Get("username"), "name": u.Get("name"), "admin": role == "admin", "member": role != "",
			"t": util.Now(), "bot": bot, "owner": owner})
	// Per channel too: whoever joins finds the everyone-channels read (the others when added to them, see chat).
	if role != "" {
		data.Exec(`INSERT OR IGNORE INTO chat_reads (channel_id, user_id, read_id)
      SELECT c.id, ?, IFNULL((SELECT MAX(m.id) FROM chat_messages m WHERE m.channel_id = c.id), 0) FROM chat_channels c WHERE c.everyone = 1`, u.Get("id"))
	}
}

// AddMember adds the account to the workspace with role (nothing if it is already in).
func AddMember(ws *db.Row, userID int64, role string) {
	Acc.Exec(`INSERT INTO memberships (workspace_id, user_id, role, created_at) VALUES (?, ?, ?, ?)
    ON CONFLICT(workspace_id, user_id) DO NOTHING`, ws.Get("id"), userID, role, util.Now())
	SyncMirror(ws, userID)
}

func randomUUID() string {
	b := auth.RandomBytes(16)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// CreateWorkspace makes a workspace with userID as its admin: {id, name, file}.
func CreateWorkspace(name string, userID int64) *db.Row {
	t := util.Now()
	var ws *db.Row
	Atx(func(q db.Q) {
		// The first workspace uses organizer.db, the others ws-<id>.db.
		first := q.Get("SELECT COUNT(*) AS n FROM workspaces").Int("n") == 0
		id := q.Exec("INSERT INTO workspaces (name, file, created_by, created_at) VALUES (?, ?, ?, ?)",
			name, "tmp-"+randomUUID(), userID, t).LastInsertID
		file := fmt.Sprintf("ws-%d.db", id)
		if first {
			file = "organizer.db"
		}
		q.Exec("UPDATE workspaces SET file = ? WHERE id = ?", file, id)
		q.Exec("INSERT INTO memberships (workspace_id, user_id, role, created_at) VALUES (?, ?, 'admin', ?)", id, userID, t)
		ws = db.NewRow("id", id, "name", name, "file", file)
	})
	SyncMirror(ws, userID)
	return ws
}

func AdminCount(wsID any) int64 {
	return Acc.Get("SELECT COUNT(*) AS n FROM memberships WHERE workspace_id = ? AND role = 'admin'", wsID).Int("n")
}

// RemoveMember takes the account out of the workspace (never its only admin).
func RemoveMember(ws *db.Row, userID int64) {
	id := ws.Get("id")
	if RoleIn(id, userID) == "admin" && AdminCount(id) == 1 {
		util.Fail(400, "They are the only admin of the workspace: make someone else admin first")
	}
	Acc.Exec("DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?", id, userID)
	Acc.Exec("UPDATE sessions SET workspace_id = NULL WHERE user_id = ? AND workspace_id = ?", userID, id)
	Acc.Exec("DELETE FROM api_tokens WHERE user_id = ? AND workspace_id = ?", userID, id) // its tokens for there
	SyncMirror(ws, userID)
	// An agent belongs to this workspace only: with the membership its account goes too (the copy stays, for what it
	// wrote).
	if GetAccount(userID).Str("kind") == "agent" {
		Acc.Exec("DELETE FROM users WHERE id = ?", userID)
	}
}

// ---------- sessions ----------

// Sha is the stored form of a session or API token: sha256, hex.
func Sha(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// CreateSession gives the new session's token (the cookie); wsID 0 = no active workspace.
func CreateSession(userID, wsID int64) string { return CreateSessionOn(userID, wsID, 0) }

// CreateSessionOn is CreateSession on a device (0 = none): the session is bound to it and ends when it is revoked
// (see package devices).
func CreateSessionOn(userID, wsID, deviceID int64) string {
	token := base64.RawURLEncoding.EncodeToString(auth.RandomBytes(32))
	Acc.Exec("INSERT INTO sessions (token_hash, user_id, workspace_id, created_at, last_seen, device_id) VALUES (?, ?, ?, ?, ?, ?)",
		Sha(token), userID, nullID(wsID), util.Now(), util.Now(), nullID(deviceID))
	return token
}

// nullID: 0 is NULL.
func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// TouchSession: the session in use, its last use, address and browser (see usage, at most once a minute).
func TouchSession(token, ip, agent string) {
	if token != "" {
		Acc.Exec("UPDATE sessions SET last_seen = ?, ip = ?, agent = ? WHERE token_hash = ?", util.Now(), ip, agent, Sha(token))
	}
}

func DestroySession(token string) {
	if token != "" {
		Acc.Exec("DELETE FROM sessions WHERE token_hash = ?", Sha(token))
	}
}

// SetSessionWorkspace: with an API token there is no session (token ”): only the account's default workspace
// changes.
func SetSessionWorkspace(token string, userID, wsID int64) {
	if token != "" {
		Acc.Exec("UPDATE sessions SET workspace_id = ? WHERE token_hash = ?", wsID, Sha(token))
	}
	Acc.Exec("UPDATE users SET last_workspace_id = ? WHERE id = ?", wsID, userID)
}

// DefaultWorkspace: the last one used, if still valid, otherwise the first by name; 0 = none.
func DefaultWorkspace(userID int64) int64 {
	u := GetAccount(userID)
	if last := u.Int("last_workspace_id"); last != 0 && RoleIn(last, userID) != "" && WorkspaceByID(last) != nil {
		return last
	}
	if ws := WorkspacesOf(userID); len(ws) > 0 {
		return ws[0].Int("id")
	}
	return 0
}

// Auth is who makes a request: the account, the active workspace (nil if none), the role there ("" if none) and
// the permissions there (nil = everything). With an API token also its id and, for a token bound to a workspace,
// that workspace (Bound, 0 = not bound).
type Auth struct {
	Account  *db.Row
	WS       *db.Row
	Role     string
	Perms    perms.Perms
	APIToken int64
	Bound    int64
}

// ResolveAuth is the session of a cookie: nil when unknown.
func ResolveAuth(token string) *Auth {
	if token == "" {
		return nil
	}
	s := Acc.Get("SELECT user_id, workspace_id FROM sessions WHERE token_hash = ?", Sha(token))
	if s == nil {
		return nil
	}
	account := GetAccount(s.Get("user_id"))
	if account == nil {
		return nil
	}
	uid := account.Int("id")
	wsID := s.Int("workspace_id")
	if wsID == 0 || RoleIn(wsID, uid) == "" || WorkspaceByID(wsID) == nil {
		wsID = DefaultWorkspace(uid)
		Acc.Exec("UPDATE sessions SET workspace_id = ? WHERE token_hash = ?", nullID(wsID), Sha(token))
	}
	a := &Auth{Account: account}
	if wsID != 0 {
		a.WS = WorkspaceByID(wsID)
	}
	if a.WS != nil {
		a.Role = RoleIn(a.WS.Get("id"), uid)
		a.Perms = PermsIn(a.WS.Get("id"), uid)
	}
	return a
}

// ---------- API tokens ----------

// CreateAPIToken makes a token: shown only once, when created; the database keeps its hash and last 4 characters
// (to recognise it). wsID: the only workspace it works in (agents always; people when they choose so); 0 = all of
// the person's. Returns {id, name, token, workspace_id}.
func CreateAPIToken(userID int64, name string, wsID int64) *db.Row {
	return CreateAPITokenOn(userID, name, wsID, 0)
}

// CreateAPITokenOn is CreateAPIToken made from a device (0 = none): the token is listed under it and stops working
// when the device is revoked (see package devices).
func CreateAPITokenOn(userID int64, name string, wsID, deviceID int64) *db.Row {
	token := "org_" + base64.RawURLEncoding.EncodeToString(auth.RandomBytes(32))
	id := Acc.Exec("INSERT INTO api_tokens (user_id, name, token_hash, hint, created_at, workspace_id, device_id) VALUES (?, ?, ?, ?, ?, ?, ?)",
		userID, name, Sha(token), token[len(token)-4:], util.Now(), nullID(wsID), nullID(deviceID)).LastInsertID
	return db.NewRow("id", id, "name", name, "token", token, "workspace_id", nullID(wsID))
}

// APITokensOf lists the person's tokens (wsID 0: all of them).
func APITokensOf(userID int64, wsID int64) []*db.Row {
	w := nullID(wsID)
	return Acc.All(`SELECT t.id, t.name, t.hint, t.created_at, t.last_used_at, t.last_agent, t.workspace_id, w.name AS workspace_name
    FROM api_tokens t LEFT JOIN workspaces w ON w.id = t.workspace_id
    WHERE t.user_id = ? AND (? IS NULL OR t.workspace_id = ?) ORDER BY t.created_at DESC`, userID, w, w)
}

// RevokeAPITokens deletes one token (id) or all of the person's (id nil): how many went.
func RevokeAPITokens(userID int64, id any) int64 {
	return Acc.Exec("DELETE FROM api_tokens WHERE user_id = ? AND (? IS NULL OR id = ?)", userID, id, id).Changes
}

// ResolveAPIToken is like ResolveAuth, for an API token. The workspace is chosen with each request (X-Workspace
// header), otherwise it is the account's default one. A token bound to a workspace works only there. Unknown token
// → nil. agent: the program using it (User-Agent), shown in Settings.
func ResolveAPIToken(token, wsHeader, agent string) *Auth {
	// A token made on a device works only while the device does (revoking it deletes its tokens too; this also covers
	// a device revoked some other way).
	t := Acc.Get(`SELECT t.id, t.user_id, t.last_used_at, t.last_agent, t.workspace_id FROM api_tokens t
    LEFT JOIN devices d ON d.id = t.device_id
    WHERE t.token_hash = ? AND (t.device_id IS NULL OR d.status = 'approved')`, Sha(token))
	if t == nil {
		return nil
	}
	// "Last used" to the minute: no need to write on every request.
	ua := util.Slice16(agent, 0, 200)
	last, ok := util.ParseISO(t.Str("last_used_at"))
	if !t.Truthy("last_used_at") || (ok && util.NowMs()-last.UnixMilli() > 60e3) || ua != t.Str("last_agent") {
		Acc.Exec("UPDATE api_tokens SET last_used_at = ?, last_agent = ? WHERE id = ?", util.Now(), ua, t.Get("id"))
	}
	account := GetAccount(t.Get("user_id"))
	uid := account.Int("id")
	bound := t.Int("workspace_id")
	var wsID int64
	if bound != 0 {
		wsID = bound
		if wsHeader != "" && util.Num(wsHeader) != float64(bound) {
			util.Fail(403, "This token works only in its own workspace")
		}
		if WorkspaceByID(wsID) == nil || RoleIn(wsID, uid) == "" {
			util.Fail(403, "The workspace of this token is no longer available")
		}
	} else if wsHeader != "" {
		n := util.Num(wsHeader)
		if n != float64(int64(n)) || WorkspaceByID(n) == nil || RoleIn(int64(n), uid) == "" {
			util.Fail(403, "You are not in workspace {ws}", map[string]any{"ws": wsHeader})
		}
		wsID = int64(n)
	} else {
		wsID = DefaultWorkspace(uid)
	}
	a := &Auth{Account: account, APIToken: t.Int("id"), Bound: bound}
	if wsID != 0 {
		a.WS = WorkspaceByID(wsID)
	}
	if a.WS != nil {
		a.Role = RoleIn(a.WS.Get("id"), uid)
		a.Perms = PermsIn(a.WS.Get("id"), uid)
	}
	return a
}

// MailIgnoreOf: "to save" contacts the person does not want to see, whole addresses or parts of an address or name.
func MailIgnoreOf(userID int64) []any {
	return jsonList(Acc.Get("SELECT mail_ignore FROM users WHERE id = ?", userID).Str("mail_ignore"))
}

// MailAddressesOf: the user's Thunderbird identity addresses (sent by the extension): they are "my" addresses.
func MailAddressesOf(userID int64) []any {
	return jsonList(Acc.Get("SELECT mail_addresses FROM users WHERE id = ?", userID).Str("mail_addresses"))
}

// jsonList is JSON.parse(s || '[]') for the lists kept as JSON text (a broken value fails the request).
func jsonList(s string) []any {
	if s == "" {
		s = "[]"
	}
	v, err := db.ParseJSON([]byte(s))
	if err != nil {
		panic(err)
	}
	if a, ok := v.([]any); ok {
		return a
	}
	return []any{}
}

// IsOwner: who runs the instance (for feedback, the access log): the admins of the first workspace, the one
// created at installation.
func IsOwner(userID int64) bool {
	first := Acc.Get("SELECT id FROM workspaces ORDER BY id LIMIT 1")
	return first != nil && RoleIn(first.Get("id"), userID) == "admin"
}

// OpenFeedback for /api/sync: whoever runs the instance sees the Feedback page with the number of open ones (others
// nil).
func OpenFeedback(userID int64) any {
	if !IsOwner(userID) {
		return nil
	}
	return Acc.Get("SELECT COUNT(*) AS n FROM feedback WHERE status = 'open'").Int("n")
}

// TourOf is the person's demo workspace of the Organizer tour (nil if none).
func TourOf(userID int64) *db.Row {
	return Acc.Get("SELECT * FROM workspaces WHERE tour_of = ? AND deleted_at IS NULL", userID)
}

// TourInfo: whether the person has seen the tour's invitation (onboarded) and their demo workspace (tourWs).
func TourInfo(userID int64) map[string]any {
	var tourWs any
	if t := TourOf(userID); t != nil {
		tourWs = t.Get("id")
	}
	return map[string]any{
		"onboarded": Acc.Get("SELECT onboarded_at FROM users WHERE id = ?", userID).Truthy("onboarded_at"),
		"tourWs":    tourWs,
	}
}
