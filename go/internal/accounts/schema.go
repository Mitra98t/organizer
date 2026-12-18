package accounts

import "organizer/internal/db"

// The schema of accounts.db: the migrations of server/accounts.js, verbatim and in the same order, versioned with
// PRAGMA user_version as in Node. Do not change released ones, add new ones at the end (in Go only, from now on).
var MIGRATIONS = []db.Migration{
	{SQL: `
  CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE COLLATE NOCASE,
    name TEXT NOT NULL DEFAULT '',
    pass TEXT NOT NULL,
    last_workspace_id INTEGER,
    created_at TEXT NOT NULL
  );
  CREATE TABLE workspaces (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    file TEXT NOT NULL UNIQUE,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    deleted_at TEXT
  );
  CREATE TABLE memberships (
    workspace_id INTEGER NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (workspace_id, user_id)
  );
  CREATE INDEX memberships_user ON memberships(user_id);
  CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    workspace_id INTEGER REFERENCES workspaces ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    last_seen TEXT NOT NULL
  );
  CREATE TABLE invites (
    code TEXT PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_by INTEGER REFERENCES users ON DELETE SET NULL,
    used_at TEXT
  );
  `},
	// Tokens for the CLI and external programs (bots, scripts): sent as "Authorization: Bearer ...".
	{SQL: `
  CREATE TABLE api_tokens (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    name TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    hint TEXT NOT NULL,
    created_at TEXT NOT NULL,
    last_used_at TEXT
  );
  CREATE INDEX api_tokens_user ON api_tokens(user_id);
  `},
	// Members' permissions per area (JSON, see public/js/perms.js); NULL = full access.
	{SQL: `
  ALTER TABLE memberships ADD COLUMN perms TEXT;
  `},
	// Inbox passed on by the Thunderbird extension (server/thunderbird.js): personal, only whoever receives it sees
	// it, in any workspace. thread_ws/thread_entry: the Organizer mail it belongs to.
	// mail_addresses: the addresses of the Thunderbird identities (for "reply all" without oneself).
	{SQL: `
  CREATE TABLE mail_inbox (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    message_id TEXT NOT NULL,
    from_addr TEXT NOT NULL DEFAULT '',
    to_addr TEXT NOT NULL DEFAULT '',
    cc TEXT NOT NULL DEFAULT '',
    subject TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    attachments TEXT NOT NULL DEFAULT '[]',
    date TEXT NOT NULL,
    thread_ws INTEGER,
    thread_entry INTEGER,
    read_at TEXT,
    archived_at TEXT,
    created_at TEXT NOT NULL,
    UNIQUE (user_id, message_id)
  );
  CREATE INDEX mail_inbox_user ON mail_inbox(user_id, date);
  ALTER TABLE users ADD COLUMN mail_addresses TEXT NOT NULL DEFAULT '[]';
  `},
	// Feedback about the app (bugs, ideas) with screenshots: reviewed by whoever runs the instance (server/feedback.js).
	{SQL: `
  CREATE TABLE feedback (
    id INTEGER PRIMARY KEY,
    user_id INTEGER REFERENCES users ON DELETE SET NULL,
    workspace_id INTEGER,
    text TEXT NOT NULL,
    page TEXT NOT NULL DEFAULT '',
    version TEXT NOT NULL DEFAULT '',
    client TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'done')),
    created_at TEXT NOT NULL,
    resolved_at TEXT
  );
  CREATE TABLE feedback_files (
    id INTEGER PRIMARY KEY,
    feedback_id INTEGER NOT NULL REFERENCES feedback ON DELETE CASCADE,
    stored TEXT NOT NULL,
    name TEXT NOT NULL,
    mime TEXT NOT NULL,
    size INTEGER NOT NULL,
    created_at TEXT NOT NULL
  );
  `},
	// Notifications (server/notify.js): mentions, incoming mail, channel messages. They belong to the person, in every
	// workspace (workspace_id says where the url leads). push_subs: the devices to send them to with the app closed.
	{SQL: `
  CREATE TABLE notifications (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    workspace_id INTEGER,
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    url TEXT NOT NULL DEFAULT '',
    actor_id INTEGER,
    created_at TEXT NOT NULL,
    read_at TEXT
  );
  CREATE INDEX notifications_user ON notifications(user_id, id);
  CREATE TABLE push_subs (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    endpoint TEXT NOT NULL UNIQUE,
    p256dh TEXT NOT NULL,
    auth TEXT NOT NULL,
    client TEXT NOT NULL DEFAULT '',
    origin TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
  );
  `},
	// Organizer tour (server/tour.js): onboarded_at = the invitation has been seen (existing users do not get it);
	// tour_of = that person's demo workspace.
	{SQL: `
  ALTER TABLE users ADD COLUMN onboarded_at TEXT;
  UPDATE users SET onboarded_at = created_at;
  ALTER TABLE workspaces ADD COLUMN tour_of INTEGER REFERENCES users ON DELETE CASCADE;
  `},
	// Mail by topic: mail_backfill_at = the Thunderbird extension has loaded the last month (NULL = to do at the next
	// connection, also for existing users: mail starts over).
	{SQL: `
  ALTER TABLE users ADD COLUMN mail_backfill_at TEXT;
  `},
	// "To save" contacts not to suggest: whole addresses or parts (noreply, @shop.example, a name), per person.
	{SQL: `
  ALTER TABLE users ADD COLUMN mail_ignore TEXT NOT NULL DEFAULT '[]';
  `},
	// Interface language of the person (en, it): sent by the app with every request, used for what is written to
	// them later (notifications).
	{SQL: `
  ALTER TABLE users ADD COLUMN lang TEXT NOT NULL DEFAULT 'en';
  `},
	// Access log (server/access.js): logins, failed attempts, tokens; kept for a year.
	{SQL: `
  CREATE TABLE access_log (
    id INTEGER PRIMARY KEY,
    at TEXT NOT NULL,
    event TEXT NOT NULL,
    user_id INTEGER REFERENCES users ON DELETE SET NULL,
    username TEXT NOT NULL DEFAULT '',
    ip TEXT NOT NULL DEFAULT '',
    country TEXT NOT NULL DEFAULT '',
    agent TEXT NOT NULL DEFAULT ''
  );
  CREATE INDEX access_log_at ON access_log(at);
  `},
	// Usage (server/usage.js): per person and day, the sections opened (views) and the changes saved (writes) in each
	// area, never the contents; the sessions keep the address and the browser of their last use.
	{SQL: `
  CREATE TABLE usage_daily (
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    day TEXT NOT NULL,
    area TEXT NOT NULL,
    views INTEGER NOT NULL DEFAULT 0,
    writes INTEGER NOT NULL DEFAULT 0,
    first_at TEXT NOT NULL,
    last_at TEXT NOT NULL,
    PRIMARY KEY (user_id, day, area)
  );
  CREATE INDEX usage_daily_day ON usage_daily(day);
  ALTER TABLE sessions ADD COLUMN ip TEXT NOT NULL DEFAULT '';
  ALTER TABLE sessions ADD COLUMN agent TEXT NOT NULL DEFAULT '';
  `},
	// API requests (server/usage.js): one line for each request made with a token (CLI, bots, Thunderbird), kept 90
	// days; and per person and day how many requests the app and the tokens made, and how many ended in an error.
	{SQL: `
  CREATE TABLE api_log (
    id INTEGER PRIMARY KEY,
    at TEXT NOT NULL,
    user_id INTEGER REFERENCES users ON DELETE SET NULL,
    token_id INTEGER,
    token_name TEXT NOT NULL DEFAULT '',
    method TEXT NOT NULL,
    route TEXT NOT NULL,
    path TEXT NOT NULL,
    status INTEGER NOT NULL,
    ms INTEGER NOT NULL,
    ip TEXT NOT NULL DEFAULT '',
    agent TEXT NOT NULL DEFAULT ''
  );
  CREATE INDEX api_log_at ON api_log(at);
  CREATE TABLE request_daily (
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    day TEXT NOT NULL,
    app INTEGER NOT NULL DEFAULT 0,
    api INTEGER NOT NULL DEFAULT 0,
    errors INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, day)
  );
  `},
	// Bots (server/bots.js): accounts used by a program (an AI assistant, a script) that take part in the workspace
	// like a person. kind 'bot': no password, only tokens; owner_id = the person responsible for it.
	// Tokens bound to a workspace (workspace_id): with them nothing outside that workspace can be reached. NULL = the
	// person's tokens of before, valid in all their workspaces.
	{SQL: `
  ALTER TABLE users ADD COLUMN kind TEXT NOT NULL DEFAULT 'person';
  ALTER TABLE users ADD COLUMN owner_id INTEGER REFERENCES users ON DELETE SET NULL;
  ALTER TABLE api_tokens ADD COLUMN workspace_id INTEGER REFERENCES workspaces ON DELETE CASCADE;
  ALTER TABLE api_tokens ADD COLUMN last_agent TEXT NOT NULL DEFAULT '';
  `},
	{Own: botsPerWorkspace},
	// v7: where a bot's agent works on the computer that runs it (Settings → Permissions); NULL = a folder of its own.
	{SQL: `
  ALTER TABLE users ADD COLUMN agent_dir TEXT;
  `},
	// v8: the Claude model and effort of a bot's agent (Settings → Permissions); NULL = Claude Code's default.
	{SQL: `
  ALTER TABLE users ADD COLUMN agent_model TEXT;
  ALTER TABLE users ADD COLUMN agent_effort TEXT;
  `},
	// v9: the rest of a bot's agent settings (Settings → Agents), as JSON: its folders, the programs it may run, the web,
	// the MCP servers, its limits, paused. See server/bots.js (agentConf).
	{SQL: `
  ALTER TABLE users ADD COLUMN agent_conf TEXT;
  `},
	// v10: personal agents (package agents, docs/design/AGENTS.md). kind 'agent' (the bots of 0.34, converted by
	// agentsFrom034), always with an owner; description (what it is for, shown to its owner's other agents), vendor
	// (claude, codex, qwen…: a label), policy (JSON, package agents/policy: what it may do), paused. The agents'
	// usernames are unique per workspace like the bots' were. workspaces.agent_rules: the ceiling its admins set for
	// every agent (JSON; NULL = the defaults). agent_conf stays, unread, for a rollback to 0.35.
	{SQL: `
  ALTER TABLE users ADD COLUMN description TEXT NOT NULL DEFAULT '';
  ALTER TABLE users ADD COLUMN vendor TEXT NOT NULL DEFAULT '';
  ALTER TABLE users ADD COLUMN policy TEXT;
  ALTER TABLE users ADD COLUMN paused INTEGER NOT NULL DEFAULT 0;
  ALTER TABLE workspaces ADD COLUMN agent_rules TEXT;
  DROP INDEX users_person_name;
  DROP INDEX users_bot_name;
  CREATE UNIQUE INDEX users_person_name ON users(username COLLATE NOCASE) WHERE kind NOT IN ('bot', 'agent');
  CREATE UNIQUE INDEX users_agent_name ON users(username COLLATE NOCASE, workspace_id) WHERE kind IN ('bot', 'agent');
  `, Step: agentsFrom034},
	// v11 (Go only): approved devices (package devices, docs/design/DEVICES.md). A device is a browser or an app
	// install, known by the sha256 of its secret (the `dev` cookie); user_id is NULL while nobody has claimed it.
	// The pairing code is never stored: code_hash finds the device, and the device itself recomputes the code from
	// its secret and code_nonce (see devices.codeOf). Sessions and API tokens remember the device they were made on
	// and die with it. instance_settings: the instance's own switches (key → value), here `devices` (on/off) and
	// `devices_admin_ok` (every new device also needs an admin's OK).
	{SQL: `
  CREATE TABLE devices (
    id INTEGER PRIMARY KEY,
    secret_hash TEXT NOT NULL UNIQUE,
    user_id INTEGER REFERENCES users ON DELETE CASCADE,
    name TEXT NOT NULL DEFAULT '',
    platform TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'revoked')),
    code_hash TEXT,
    code_nonce TEXT,
    code_expires TEXT,
    approved_by INTEGER REFERENCES users ON DELETE SET NULL,
    approved_at TEXT,
    created_at TEXT NOT NULL,
    last_seen TEXT,
    last_ip TEXT NOT NULL DEFAULT '',
    last_country TEXT NOT NULL DEFAULT ''
  );
  CREATE INDEX devices_user ON devices(user_id);
  CREATE INDEX devices_code ON devices(code_hash);
  ALTER TABLE sessions ADD COLUMN device_id INTEGER REFERENCES devices ON DELETE CASCADE;
  ALTER TABLE api_tokens ADD COLUMN device_id INTEGER REFERENCES devices ON DELETE CASCADE;
  CREATE TABLE IF NOT EXISTS instance_settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
  `, Step: func(q db.Q) {
		// On for a new instance (nobody to lock out yet), off for one already in use until its owner turns it on from
		// the app (their people would otherwise be locked out without warning).
		v := "off"
		if q.Get("SELECT COUNT(*) AS n FROM users").Int("n") == 0 {
			v = "on"
		}
		q.Exec("INSERT OR IGNORE INTO instance_settings (key, value) VALUES ('devices', ?)", v)
	}},
}
