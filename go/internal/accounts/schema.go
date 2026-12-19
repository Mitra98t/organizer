package accounts

import "organizer/internal/db"

// The schema of accounts.db. A new one is made by the baseline, the schema as it was at version 20 (Organizer 0.36);
// an accounts.db of an earlier version is refused (db.RunMigrations). Changes go in Migrations, at the end, one version
// each: a released one is never changed. Update testdata/schema.txt with them (UPDATE_SCHEMA=1 go test
// ./internal/accounts).
var Schema = db.Schema{
	Name:    "accounts.db",
	Version: 20,
	Baseline: `
  -- Accounts: people (kind 'person') and agents (kind 'agent': no password, only tokens; owner_id the person
  -- responsible, workspace_id the only workspace it is in, description, vendor a label, policy as JSON, paused). A
  -- person's username is unique among people, an agent's in its workspace. mail_addresses: the Thunderbird
  -- identities' addresses; mail_ignore: contacts not to suggest; mail_backfill_at: the extension loaded the last
  -- month; onboarded_at: the tour's invitation seen; lang: the interface language. agent_dir, agent_model,
  -- agent_effort, agent_conf: unused (0.34's bots).
  CREATE TABLE "users" (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL COLLATE NOCASE,
    name TEXT NOT NULL DEFAULT '',
    pass TEXT NOT NULL,
    last_workspace_id INTEGER,
    created_at TEXT NOT NULL,
    mail_addresses TEXT NOT NULL DEFAULT '[]',
    onboarded_at TEXT,
    mail_backfill_at TEXT,
    mail_ignore TEXT NOT NULL DEFAULT '[]',
    lang TEXT NOT NULL DEFAULT 'en',
    kind TEXT NOT NULL DEFAULT 'person',
    owner_id INTEGER REFERENCES users ON DELETE SET NULL,
    workspace_id INTEGER REFERENCES workspaces ON DELETE CASCADE,
    agent_dir TEXT,
    agent_model TEXT,
    agent_effort TEXT,
    agent_conf TEXT,
    description TEXT NOT NULL DEFAULT '',
    vendor TEXT NOT NULL DEFAULT '',
    policy TEXT,
    paused INTEGER NOT NULL DEFAULT 0
  );
  CREATE UNIQUE INDEX users_person_name ON users(username COLLATE NOCASE) WHERE kind NOT IN ('bot', 'agent');
  CREATE UNIQUE INDEX users_agent_name ON users(username COLLATE NOCASE, workspace_id) WHERE kind IN ('bot', 'agent');

  -- file: its database in DATA_DIR (organizer.db for the first, ws-<id>.db); tour_of: that person's demo workspace
  -- of the tour; agent_rules: the ceiling the admins set for every agent (JSON, NULL = the defaults).
  CREATE TABLE workspaces (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    file TEXT NOT NULL UNIQUE,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    deleted_at TEXT,
    tour_of INTEGER REFERENCES users ON DELETE CASCADE,
    agent_rules TEXT
  );

  -- perms: the member's permissions per area (JSON, see public/js/perms.js), NULL = everything.
  CREATE TABLE memberships (
    workspace_id INTEGER NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    created_at TEXT NOT NULL,
    perms TEXT,
    PRIMARY KEY (workspace_id, user_id)
  );
  CREATE INDEX memberships_user ON memberships(user_id);
  CREATE TABLE invites (
    code TEXT PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_by INTEGER REFERENCES users ON DELETE SET NULL,
    used_at TEXT
  );

  -- ip and agent: of the last use; device_id: the device it was made on (it dies with it).
  CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    workspace_id INTEGER REFERENCES workspaces ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    last_seen TEXT NOT NULL,
    ip TEXT NOT NULL DEFAULT '',
    agent TEXT NOT NULL DEFAULT '',
    device_id INTEGER REFERENCES devices ON DELETE CASCADE
  );

  -- Tokens (Authorization: Bearer). workspace_id: the only workspace it works in (NULL = all of the person's);
  -- last_agent: the program that used it last; device_id: the device it was made on.
  CREATE TABLE api_tokens (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    name TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    hint TEXT NOT NULL,
    created_at TEXT NOT NULL,
    last_used_at TEXT,
    workspace_id INTEGER REFERENCES workspaces ON DELETE CASCADE,
    last_agent TEXT NOT NULL DEFAULT '',
    device_id INTEGER REFERENCES devices ON DELETE CASCADE
  );
  CREATE INDEX api_tokens_user ON api_tokens(user_id);

  -- Approved devices (package devices, docs/design/DEVICES.md): a browser or an app install, known by the sha256 of
  -- its secret (the dev cookie); user_id NULL while nobody has claimed it. The pairing code is never stored:
  -- code_hash finds the device, which works the code out from its secret and code_nonce.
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

  -- The instance's own switches: devices (on/off), devices_admin_ok.
  CREATE TABLE instance_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
  );

  -- Unused: the inbox of 0.14 and earlier, since moved into the conversations of each workspace.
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

  -- A person's notifications, in every workspace (workspace_id: where url leads); push_subs: the devices to send
  -- them to with the app closed.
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

  -- Feedback about the app, with screenshots, for whoever runs the instance.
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

  -- Logins, failed attempts, tokens; kept a year.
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

  -- Per person and day: the sections opened and the changes saved in each area, never the contents.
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

  -- Each request made with a token, kept 90 days; request_daily: per person and day, the requests of the app and of
  -- tokens, and how many failed.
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

  -- Approved devices are on for a new instance: nobody to lock out yet.
  INSERT INTO instance_settings (key, value) VALUES ('devices', 'on');
  `,
	Migrations: []db.Migration{
		// 21: access_log.by_id, who did it to the account when it was someone else (an admin on someone's agent).
		{SQL: "ALTER TABLE access_log ADD COLUMN by_id INTEGER REFERENCES users ON DELETE SET NULL;"},
		// 22: an account's id is never given again (NEXT_USER_ID): the highest one deleted is kept.
		{SQL: `CREATE TRIGGER users_gone AFTER DELETE ON users BEGIN
    INSERT INTO instance_settings (key, value) VALUES ('users_id_floor', OLD.id)
      ON CONFLICT(key) DO UPDATE SET value = MAX(CAST(value AS INTEGER), OLD.id);
  END;`},
	},
}
