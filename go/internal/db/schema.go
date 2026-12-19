package db

// The workspaces' schema. A new database is made by the baseline, the schema as it was at version 37 (Organizer 0.36);
// a database of an earlier version is refused (RunMigrations). Changes go in Migrations, at the end, one version each:
// a released one is never changed. Keep them additive (new tables, new nullable or defaulted columns), and update
// testdata/schema.txt (UPDATE_SCHEMA=1 go test ./internal/db).
var WorkspaceSchema = Schema{
	Name:    "workspace",
	Version: 37,
	Baseline: `
  -- The workspace's copy of its members (the accounts are in accounts.db), for foreign keys and names: member = 0 a
  -- former member, bot = 1 an agent (bot_owner its owner). pass is always ''; chat_read_id is no longer read
  -- (chat_reads has the last message read, per channel).
  CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE COLLATE NOCASE,
    name TEXT NOT NULL DEFAULT '',
    pass TEXT NOT NULL,
    is_admin INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    member INTEGER NOT NULL DEFAULT 1,
    chat_read_id INTEGER NOT NULL DEFAULT 0,
    bot INTEGER NOT NULL DEFAULT 0,
    bot_owner INTEGER
  );

  -- From before the workspaces (accounts.db has the sessions and the invites): left empty, never restored.
  CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    last_seen TEXT NOT NULL
  );
  CREATE TABLE invites (
    code TEXT PRIMARY KEY,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_by INTEGER REFERENCES users ON DELETE SET NULL,
    used_at TEXT
  );

  -- Projects and subprojects (parent_id). Like entries, contacts and notes on documents, private to whoever creates
  -- them and shared with some people (shares) or everyone (shared_all); private no longer counts. hue: a colour
  -- picked by hand (0..359, NULL = automatic). deleted_at, deleted_by: in the trash.
  CREATE TABLE projects (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    tag TEXT NOT NULL UNIQUE COLLATE NOCASE,
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'paused', 'closed')),
    notes TEXT NOT NULL DEFAULT '',
    private INTEGER NOT NULL DEFAULT 0,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    deleted_at TEXT,
    deleted_by INTEGER REFERENCES users ON DELETE SET NULL,
    parent_id INTEGER REFERENCES projects ON DELETE SET NULL,
    hue INTEGER,
    shared_all INTEGER NOT NULL DEFAULT 0
  );

  -- Todos, mails and journal notes. project_id is the main project, entry_projects the others; parent_id: a subtask.
  -- A mail written here belongs to a conversation (thread_id); reply_to is the message it answers. client_id: made
  -- offline by the app (sent twice, made once). eventually: no date, but not to be scheduled either; archived_at: a
  -- journal note out of the Journal.
  CREATE TABLE entries (
    id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('todo', 'mail', 'note')),
    title TEXT NOT NULL,
    notes TEXT NOT NULL DEFAULT '',
    contact TEXT,
    due TEXT,
    done_at TEXT,
    pinned INTEGER NOT NULL DEFAULT 0,
    private INTEGER NOT NULL DEFAULT 0,
    project_id INTEGER REFERENCES projects ON DELETE SET NULL,
    parent_id INTEGER REFERENCES entries ON DELETE CASCADE,
    assignee_id INTEGER REFERENCES users ON DELETE SET NULL,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    deleted_at TEXT,
    deleted_by INTEGER REFERENCES users ON DELETE SET NULL,
    mail_cc TEXT,
    mail_subject TEXT,
    awaiting_reply INTEGER NOT NULL DEFAULT 0,
    mail_thread INTEGER REFERENCES entries ON DELETE SET NULL,
    reply_to INTEGER REFERENCES mail_messages ON DELETE SET NULL,
    shared_all INTEGER NOT NULL DEFAULT 0,
    client_id TEXT,
    thread_id INTEGER REFERENCES mail_threads ON DELETE SET NULL,
    eventually INTEGER NOT NULL DEFAULT 0,
    archived_at TEXT
  );
  CREATE INDEX entries_project ON entries(project_id);
  CREATE INDEX entries_parent ON entries(parent_id);
  CREATE INDEX entries_done ON entries(done_at);
  CREATE UNIQUE INDEX entries_client ON entries(created_by, client_id) WHERE client_id IS NOT NULL;
  CREATE TABLE entry_log (
    id INTEGER PRIMARY KEY,
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    user_id INTEGER REFERENCES users ON DELETE SET NULL,
    text TEXT NOT NULL,
    system INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
  );
  CREATE INDEX entry_log_entry ON entry_log(entry_id);
  CREATE TABLE entry_projects (
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    project_id INTEGER NOT NULL REFERENCES projects ON DELETE CASCADE,
    PRIMARY KEY (entry_id, project_id)
  );
  CREATE INDEX entry_projects_project ON entry_projects(project_id);
  CREATE TABLE entry_items (
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    PRIMARY KEY (entry_id, item_id)
  );
  CREATE INDEX entry_items_item ON entry_items(item_id);

  -- Links written in entries ([[doc:ID]], [[voce:ID]], [[contatto:ID]], [[progetto:ID]] and, in mails, inventory
  -- codes, kind 'articolo'), for backlinks: computed again at every change of the text.
  CREATE TABLE entry_links (
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    kind TEXT NOT NULL,
    target_id INTEGER NOT NULL,
    PRIMARY KEY (entry_id, kind, target_id)
  );
  CREATE INDEX entry_links_target ON entry_links(kind, target_id);

  -- entry_id waits for after_id: until that is done, it is shown under it in the agenda instead of by its date.
  CREATE TABLE entry_deps (
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    after_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (entry_id, after_id)
  );
  CREATE INDEX entry_deps_after ON entry_deps(after_id);

  -- Who something is shared with (shared_all: everyone). A conversation, a topic or a folder that goes for good
  -- takes its shares along (the triggers below): its number may be given again.
  CREATE TABLE "shares" (
    kind TEXT NOT NULL CHECK (kind IN ('entry', 'project', 'contact', 'docnote', 'mail', 'mailtopic', 'folder')),
    obj_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    PRIMARY KEY (kind, obj_id, user_id)
  );
  CREATE INDEX shares_user ON shares(user_id, kind);

  -- The inventory. code (and each of item_aliases') belongs to one item only. status: '' active, 'outdated',
  -- 'discarded', 'evaluation'.
  CREATE TABLE items (
    id INTEGER PRIMARY KEY,
    code TEXT NOT NULL UNIQUE COLLATE NOCASE,
    name TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT '',
    firmware TEXT NOT NULL DEFAULT '',
    location TEXT NOT NULL DEFAULT '',
    qty INTEGER,
    notes TEXT NOT NULL DEFAULT '',
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    deleted_at TEXT,
    deleted_by INTEGER REFERENCES users ON DELETE SET NULL,
    url TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT ''
  );
  CREATE TABLE item_aliases (
    code TEXT PRIMARY KEY COLLATE NOCASE,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    created_at TEXT NOT NULL
  );
  CREATE INDEX item_aliases_item ON item_aliases(item_id);
  CREATE TABLE item_links (
    parent_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    child_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    PRIMARY KEY (parent_id, child_id)
  );

  -- Items linked to a project by hand; project_trees: whole trees linked to a project.
  CREATE TABLE project_items (
    project_id INTEGER NOT NULL REFERENCES projects ON DELETE CASCADE,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, item_id)
  );
  CREATE INDEX project_items_item ON project_items(item_id);
  CREATE TABLE project_trees (
    project_id INTEGER NOT NULL REFERENCES projects ON DELETE CASCADE,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, item_id)
  );
  CREATE INDEX project_trees_item ON project_trees(item_id);
  CREATE TABLE category_colors (
    name TEXT PRIMARY KEY COLLATE NOCASE,
    hue INTEGER NOT NULL
  );

  -- The inventory's history: the item's whole state (db.ItemSnapshot) after each change, with who and when, and a
  -- note written afterwards. The triggers below mark in item_dirty the items any change touches; at the end of each
  -- request their new state is written (when it differs). item_versions: a point of the history given a name;
  -- releases: a tree released with one version per item (release_items keeps each state, links the tree as it was).
  CREATE TABLE item_history (
    id INTEGER PRIMARY KEY,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    user_id INTEGER REFERENCES users ON DELETE SET NULL,
    at TEXT NOT NULL,
    snapshot TEXT NOT NULL,
    note TEXT NOT NULL DEFAULT ''
  );
  CREATE INDEX item_history_item ON item_history(item_id, id);
  CREATE TABLE item_dirty (
    item_id INTEGER PRIMARY KEY
  );
  CREATE TABLE item_versions (
    id INTEGER PRIMARY KEY,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    history_id INTEGER NOT NULL REFERENCES item_history ON DELETE CASCADE,
    tag TEXT NOT NULL COLLATE NOCASE,
    note TEXT NOT NULL DEFAULT '',
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    UNIQUE (item_id, tag)
  );
  CREATE TABLE releases (
    id INTEGER PRIMARY KEY,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    name TEXT NOT NULL,
    notes TEXT NOT NULL DEFAULT '',
    links TEXT NOT NULL DEFAULT '[]',
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL
  );
  CREATE INDEX releases_item ON releases(item_id);
  CREATE TABLE release_items (
    release_id INTEGER NOT NULL REFERENCES releases ON DELETE CASCADE,
    item_id INTEGER NOT NULL,
    version_id INTEGER REFERENCES item_versions ON DELETE SET NULL,
    tag TEXT NOT NULL,
    code TEXT NOT NULL,
    snapshot TEXT NOT NULL,
    PRIMARY KEY (release_id, item_id)
  );
  CREATE INDEX release_items_version ON release_items(version_id);

  -- Files, links and connected folders' files (folder_id, folder_path) of an item. doc_kinds: the kinds the
  -- workspace added. doc_notes: notes on a file: a pin at page/x/y (z too on 3D models, 0..1 in the box), on a piece
  -- of a PDF's text (quote, marks: [[page, x, y, w, h], …]) or on the whole file. doc_pages: the saved copy of a
  -- link's page.
  CREATE TABLE documents (
    id INTEGER PRIMARY KEY,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    kind TEXT NOT NULL DEFAULT 'altro',
    label TEXT NOT NULL DEFAULT '',
    version TEXT NOT NULL DEFAULT '',
    filename TEXT,
    mime TEXT,
    size INTEGER,
    sha256 TEXT,
    stored TEXT,
    url TEXT,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    deleted_at TEXT,
    deleted_by INTEGER REFERENCES users ON DELETE SET NULL,
    folder_id INTEGER REFERENCES folders ON DELETE SET NULL,
    folder_path TEXT
  );
  CREATE INDEX documents_item ON documents(item_id);
  CREATE TABLE doc_kinds (
    name TEXT PRIMARY KEY,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL
  );
  CREATE TABLE doc_notes (
    id INTEGER PRIMARY KEY,
    doc_id INTEGER NOT NULL REFERENCES documents ON DELETE CASCADE,
    page INTEGER,
    x REAL,
    y REAL,
    text TEXT NOT NULL,
    resolved_at TEXT,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    deleted_at TEXT,
    deleted_by INTEGER REFERENCES users ON DELETE SET NULL,
    z REAL,
    shared_all INTEGER NOT NULL DEFAULT 0,
    quote TEXT,
    marks TEXT
  );
  CREATE INDEX doc_notes_doc ON doc_notes(doc_id);
  CREATE TABLE doc_pages (
    doc_id INTEGER PRIMARY KEY REFERENCES documents ON DELETE CASCADE,
    url TEXT NOT NULL,
    html TEXT NOT NULL,
    saved_at TEXT NOT NULL
  );

  -- Connected folders: a folder of somebody's computer, shared like the rest (shares kind 'folder').
  CREATE TABLE folders (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    can_write INTEGER NOT NULL DEFAULT 0,
    shared_all INTEGER NOT NULL DEFAULT 0,
    created_by INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    deleted_at TEXT
  );

  -- The address book. timeslot: when to reach them; hue: a colour picked by hand.
  CREATE TABLE contacts (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL DEFAULT '',
    email TEXT NOT NULL DEFAULT '',
    phone TEXT NOT NULL DEFAULT '',
    company TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT '',
    notes TEXT NOT NULL DEFAULT '',
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    deleted_at TEXT,
    deleted_by INTEGER REFERENCES users ON DELETE SET NULL,
    timeslot TEXT NOT NULL DEFAULT '',
    hue INTEGER,
    shared_all INTEGER NOT NULL DEFAULT 0
  );

  -- Mail by topic. A topic (personal, of owner_id) gathers conversations (mail_threads: the messages received and
  -- sent and the mails written here, active until archived), each with star and colour; topics and conversations can
  -- be shared. Links picked by hand or found in the messages; those removed by hand stay as hidden, so they do not
  -- come back. mail_messages: the tree comes from in_reply_to and refs. mail_outbox: the mails for Thunderbird to
  -- open.
  CREATE TABLE mail_topics (
    id INTEGER PRIMARY KEY,
    owner_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    title TEXT NOT NULL DEFAULT '',
    hue INTEGER,
    starred INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    shared_all INTEGER NOT NULL DEFAULT 0
  );
  CREATE INDEX mail_topics_owner ON mail_topics(owner_id);
  CREATE TABLE mail_threads (
    id INTEGER PRIMARY KEY,
    owner_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    subject TEXT NOT NULL DEFAULT '',
    archived_at TEXT,
    last_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    deleted_at TEXT,
    deleted_by INTEGER,
    topic_id INTEGER REFERENCES mail_topics ON DELETE SET NULL,
    hue INTEGER,
    starred INTEGER NOT NULL DEFAULT 0,
    shared_all INTEGER NOT NULL DEFAULT 0
  );
  CREATE INDEX mail_threads_owner ON mail_threads(owner_id, last_at);
  CREATE TABLE mail_topic_links (
    topic_id INTEGER NOT NULL REFERENCES mail_topics ON DELETE CASCADE,
    kind TEXT NOT NULL,
    target_id INTEGER NOT NULL,
    PRIMARY KEY (topic_id, kind, target_id)
  );
  CREATE TABLE mail_thread_links (
    thread_id INTEGER NOT NULL REFERENCES mail_threads ON DELETE CASCADE,
    kind TEXT NOT NULL,
    target_id INTEGER NOT NULL,
    auto INTEGER NOT NULL DEFAULT 0,
    hidden INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (thread_id, kind, target_id)
  );
  CREATE TABLE "mail_messages" (
    id INTEGER PRIMARY KEY,
    thread_id INTEGER NOT NULL REFERENCES mail_threads ON DELETE CASCADE,
    entry_id INTEGER REFERENCES entries ON DELETE SET NULL,
    direction TEXT NOT NULL CHECK (direction IN ('out', 'in')),
    message_id TEXT NOT NULL,
    from_addr TEXT NOT NULL DEFAULT '',
    to_addr TEXT NOT NULL DEFAULT '',
    cc TEXT NOT NULL DEFAULT '',
    subject TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    attachments TEXT NOT NULL DEFAULT '[]',
    date TEXT NOT NULL,
    read_at TEXT,
    created_at TEXT NOT NULL,
    in_reply_to TEXT NOT NULL DEFAULT '',
    refs TEXT NOT NULL DEFAULT '[]',
    UNIQUE (thread_id, message_id)
  );
  CREATE INDEX mail_messages_thread ON mail_messages(thread_id, date);
  CREATE INDEX mail_messages_mid ON mail_messages(message_id);
  CREATE TABLE mail_outbox (
    id INTEGER PRIMARY KEY,
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    claimed_at TEXT
  );
  CREATE TABLE mail_attachments (
    id INTEGER PRIMARY KEY,
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    doc_id INTEGER REFERENCES documents ON DELETE CASCADE,
    filename TEXT NOT NULL,
    mime TEXT,
    size INTEGER,
    stored TEXT,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL
  );
  CREATE INDEX mail_attachments_entry ON mail_attachments(entry_id);
  CREATE TABLE mail_tokens (
    token_hash TEXT PRIMARY KEY,
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    expires_at TEXT NOT NULL
  );

  -- The highest number each table has used (WS.FreshID): mail topics and conversations never take one again.
  CREATE TABLE id_floor (
    tbl TEXT PRIMARY KEY,
    n INTEGER NOT NULL
  );

  -- Chat. A channel for everyone (all members read and write) or for its chat_members (can_write 0 = read-only);
  -- direct: a private chat between two. chat_reads: the last message read and muted, per person and channel.
  CREATE TABLE chat_channels (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    everyone INTEGER NOT NULL DEFAULT 0,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    deleted_at TEXT,
    direct INTEGER NOT NULL DEFAULT 0
  );
  CREATE TABLE chat_members (
    channel_id INTEGER NOT NULL REFERENCES chat_channels ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    can_write INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (channel_id, user_id)
  );
  CREATE TABLE chat_reads (
    channel_id INTEGER NOT NULL REFERENCES chat_channels ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    read_id INTEGER NOT NULL DEFAULT 0,
    muted INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (channel_id, user_id)
  );
  CREATE TABLE chat_messages (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users,
    text TEXT NOT NULL,
    created_at TEXT NOT NULL,
    edited_at TEXT,
    deleted_at TEXT,
    channel_id INTEGER REFERENCES chat_channels ON DELETE CASCADE
  );
  CREATE INDEX chat_messages_channel ON chat_messages(channel_id, id);

  -- Personal agents (package agents, docs/design/AGENTS.md). agent_scope: what of its owner's things each agent sees
  -- (its policy's scope, for the visibility SQL), limited = 1 when only in agent_projects' trees. agent_links: who
  -- an agent talks to beyond its owner and the owner's agents, active once the other side consented. agent_tasks:
  -- each person's board of tasks for their agents, with subtasks and a schedule; agent_task_runs: each attempt or
  -- scheduled occurrence; agent_task_comments: the task's thread. agent_log: every request of an agent.
  -- agent_approvals: what an agent waits for its owner to allow.
  CREATE TABLE agent_scope (
    agent_id INTEGER PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    owner_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    scope TEXT NOT NULL DEFAULT 'owner' CHECK (scope IN ('owner', 'owner-own', 'own')),
    limited INTEGER NOT NULL DEFAULT 0
  );
  CREATE TABLE agent_projects (
    agent_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    project_id INTEGER NOT NULL REFERENCES projects ON DELETE CASCADE,
    PRIMARY KEY (agent_id, project_id)
  );
  CREATE TABLE agent_links (
    id INTEGER PRIMARY KEY,
    agent_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    peer_kind TEXT NOT NULL CHECK (peer_kind IN ('person', 'agent', 'channel')),
    peer_id INTEGER NOT NULL,
    direction TEXT NOT NULL DEFAULT 'both' CHECK (direction IN ('in', 'out', 'both')),
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'active')),
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    consent_by INTEGER REFERENCES users ON DELETE SET NULL,
    consent_at TEXT,
    UNIQUE (agent_id, peer_kind, peer_id)
  );
  CREATE INDEX agent_links_peer ON agent_links(peer_kind, peer_id);
  CREATE TABLE agent_tasks (
    id INTEGER PRIMARY KEY,
    owner_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    agent_id INTEGER REFERENCES users ON DELETE SET NULL,
    parent_id INTEGER REFERENCES agent_tasks ON DELETE CASCADE,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'todo' CHECK (status IN ('todo', 'doing', 'blocked', 'review', 'done', 'cancelled')),
    priority INTEGER NOT NULL DEFAULT 0,
    due TEXT,
    schedule TEXT,
    active INTEGER NOT NULL DEFAULT 1,
    auto INTEGER NOT NULL DEFAULT 0,
    channel_id INTEGER REFERENCES chat_channels ON DELETE SET NULL,
    result TEXT NOT NULL DEFAULT '',
    run_now TEXT,
    last_run_at TEXT,
    last_status TEXT,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
  );
  CREATE INDEX agent_tasks_owner ON agent_tasks(owner_id);
  CREATE INDEX agent_tasks_agent ON agent_tasks(agent_id);
  CREATE INDEX agent_tasks_parent ON agent_tasks(parent_id);
  CREATE TABLE agent_task_runs (
    id INTEGER PRIMARY KEY,
    task_id INTEGER NOT NULL REFERENCES agent_tasks ON DELETE CASCADE,
    agent_id INTEGER REFERENCES users ON DELETE SET NULL,
    status TEXT NOT NULL CHECK (status IN ('running', 'ok', 'error', 'skipped')),
    reason TEXT NOT NULL DEFAULT '',
    runner TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    ended_at TEXT,
    summary TEXT NOT NULL DEFAULT '',
    steps TEXT NOT NULL DEFAULT '[]',
    started_by INTEGER REFERENCES users ON DELETE SET NULL
  );
  CREATE INDEX agent_task_runs_task ON agent_task_runs(task_id, id);
  CREATE TABLE agent_task_comments (
    id INTEGER PRIMARY KEY,
    task_id INTEGER NOT NULL REFERENCES agent_tasks ON DELETE CASCADE,
    user_id INTEGER REFERENCES users ON DELETE SET NULL,
    text TEXT NOT NULL,
    created_at TEXT NOT NULL
  );
  CREATE INDEX agent_task_comments_task ON agent_task_comments(task_id, id);
  CREATE TABLE agent_log (
    id INTEGER PRIMARY KEY,
    agent_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    at TEXT NOT NULL,
    tool TEXT NOT NULL,
    args TEXT NOT NULL DEFAULT '',
    status INTEGER NOT NULL,
    ms INTEGER NOT NULL DEFAULT 0
  );
  CREATE INDEX agent_log_agent ON agent_log(agent_id, at);
  CREATE TABLE agent_approvals (
    id INTEGER PRIMARY KEY,
    agent_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    action TEXT NOT NULL,
    key TEXT NOT NULL,
    what TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'allow', 'always', 'deny')),
    created_at TEXT NOT NULL,
    decided_by INTEGER REFERENCES users ON DELETE SET NULL,
    decided_at TEXT,
    used_at TEXT
  );
  CREATE INDEX agent_approvals_agent ON agent_approvals(agent_id, status);

  -- Unused: the bots of 0.34, which became agents.
  CREATE TABLE bot_access (
    bot_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    person_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    area TEXT NOT NULL CHECK (area IN ('todo', 'note', 'mail', 'projects', 'contacts', 'docnotes')),
    scope TEXT NOT NULL CHECK (scope IN ('created', 'sees')),
    granted_by INTEGER,
    granted_at TEXT NOT NULL,
    PRIMARY KEY (bot_id, person_id, area)
  );
  CREATE INDEX bot_access_person ON bot_access(person_id);
  CREATE TABLE bot_tasks (
    id INTEGER PRIMARY KEY,
    bot_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    title TEXT NOT NULL,
    prompt TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('every', 'daily')),
    every INTEGER,
    at TEXT,
    days TEXT NOT NULL DEFAULT '1234567',
    channel_id INTEGER REFERENCES chat_channels ON DELETE SET NULL,
    active INTEGER NOT NULL DEFAULT 1,
    run_now TEXT,
    last_run_at TEXT,
    last_status TEXT,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
  );
  CREATE INDEX bot_tasks_bot ON bot_tasks(bot_id);

  -- A conversation, a topic or a folder that goes for good takes its shares along; a change to an item, its codes, its
  -- children or its documents marks it in item_dirty (the history).
  CREATE TRIGGER mail_threads_unshare AFTER DELETE ON mail_threads BEGIN
      DELETE FROM shares WHERE kind = 'mail' AND obj_id = OLD.id;
  END;
  CREATE TRIGGER mail_topics_unshare AFTER DELETE ON mail_topics BEGIN
      DELETE FROM shares WHERE kind = 'mailtopic' AND obj_id = OLD.id;
  END;
  CREATE TRIGGER folders_unshare AFTER DELETE ON folders BEGIN
      DELETE FROM shares WHERE kind = 'folder' AND obj_id = OLD.id;
  END;
  CREATE TRIGGER items_dirty_i AFTER INSERT ON items BEGIN INSERT OR IGNORE INTO item_dirty VALUES (NEW.id); END;
  CREATE TRIGGER items_dirty_u AFTER UPDATE ON items BEGIN INSERT OR IGNORE INTO item_dirty VALUES (NEW.id); END;
  CREATE TRIGGER aliases_dirty_i AFTER INSERT ON item_aliases BEGIN INSERT OR IGNORE INTO item_dirty VALUES (NEW.item_id); END;
  CREATE TRIGGER aliases_dirty_d AFTER DELETE ON item_aliases BEGIN INSERT OR IGNORE INTO item_dirty VALUES (OLD.item_id); END;
  CREATE TRIGGER links_dirty_i AFTER INSERT ON item_links BEGIN INSERT OR IGNORE INTO item_dirty VALUES (NEW.parent_id); END;
  CREATE TRIGGER links_dirty_d AFTER DELETE ON item_links BEGIN INSERT OR IGNORE INTO item_dirty VALUES (OLD.parent_id); END;
  CREATE TRIGGER docs_dirty_i AFTER INSERT ON documents BEGIN INSERT OR IGNORE INTO item_dirty VALUES (NEW.item_id); END;
  CREATE TRIGGER docs_dirty_u AFTER UPDATE ON documents BEGIN
      INSERT OR IGNORE INTO item_dirty VALUES (NEW.item_id);
      INSERT OR IGNORE INTO item_dirty VALUES (OLD.item_id);
  END;

  INSERT INTO chat_channels (id, name, everyone, created_at) VALUES (1, 'general', 1, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'));
  INSERT INTO id_floor (tbl, n) VALUES ('mail_topics', 0), ('mail_threads', 0);
  `,
	Migrations: []Migration{
		// v38: agent_tasks.catch_up, a daily time missed while the owner's app was not running runs when it runs again.
		{SQL: `ALTER TABLE agent_tasks ADD COLUMN catch_up INTEGER NOT NULL DEFAULT 0;`},
		// v39: an agent answers by itself what is addressed to it (agents/inbox.go). agent_task_runs made again (SQLite
		// changes no constraint in place): task_id may be NULL (a run of answering, reason 'messages'), inbox is the
		// cursor such a run reads up to, and an index by agent. agent_inbox: per agent, how far its runs handled what
		// was addressed to it (an inbox cursor) and its runs ended with an error in a row.
		{SQL: `
  ALTER TABLE agent_task_runs RENAME TO agent_task_runs_old;
  CREATE TABLE agent_task_runs (
    id INTEGER PRIMARY KEY,
    task_id INTEGER REFERENCES agent_tasks ON DELETE CASCADE,
    agent_id INTEGER REFERENCES users ON DELETE SET NULL,
    status TEXT NOT NULL CHECK (status IN ('running', 'ok', 'error', 'skipped')),
    reason TEXT NOT NULL DEFAULT '',
    runner TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    ended_at TEXT,
    summary TEXT NOT NULL DEFAULT '',
    steps TEXT NOT NULL DEFAULT '[]',
    started_by INTEGER REFERENCES users ON DELETE SET NULL,
    inbox TEXT
  );
  INSERT INTO agent_task_runs (id, task_id, agent_id, status, reason, runner, started_at, ended_at, summary, steps, started_by)
    SELECT id, task_id, agent_id, status, reason, runner, started_at, ended_at, summary, steps, started_by FROM agent_task_runs_old;
  DROP TABLE agent_task_runs_old;
  CREATE INDEX agent_task_runs_task ON agent_task_runs(task_id, id);
  CREATE INDEX agent_task_runs_agent ON agent_task_runs(agent_id, id);
  CREATE TABLE agent_inbox (
    agent_id INTEGER PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    handled TEXT NOT NULL DEFAULT '',
    errors INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL
  );`},
	},
}
