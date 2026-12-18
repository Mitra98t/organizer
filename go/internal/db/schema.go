package db

// The workspaces' schema: the migrations of server/db.js, verbatim and in the same order. The version of a database
// is PRAGMA user_version = how many have run, as in Node, so a file can go back and forth between the two servers.
// Do not change released ones, add new ones at the end (in Go only, from now on).

// Each element is a migration: SQL, and optionally Step, Go run after it on the same connection, in the same
// transaction (steps() in Node).
var MIGRATIONS = []Migration{
	{SQL: `
  CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE COLLATE NOCASE,
    name TEXT NOT NULL DEFAULT '',
    pass TEXT NOT NULL,
    is_admin INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
  );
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
  CREATE TABLE projects (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    tag TEXT NOT NULL UNIQUE COLLATE NOCASE,
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'paused', 'closed')),
    notes TEXT NOT NULL DEFAULT '',
    private INTEGER NOT NULL DEFAULT 0,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
  );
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
    updated_at TEXT NOT NULL
  );
  CREATE INDEX entries_project ON entries(project_id);
  CREATE INDEX entries_parent ON entries(parent_id);
  CREATE INDEX entries_done ON entries(done_at);
  CREATE TABLE entry_log (
    id INTEGER PRIMARY KEY,
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    user_id INTEGER REFERENCES users ON DELETE SET NULL,
    text TEXT NOT NULL,
    system INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
  );
  CREATE INDEX entry_log_entry ON entry_log(entry_id);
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
    updated_at TEXT NOT NULL
  );
  CREATE TABLE item_links (
    parent_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    child_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    PRIMARY KEY (parent_id, child_id)
  );
  CREATE TABLE entry_items (
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    PRIMARY KEY (entry_id, item_id)
  );
  CREATE INDEX entry_items_item ON entry_items(item_id);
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
    created_at TEXT NOT NULL
  );
  CREATE INDEX documents_item ON documents(item_id);
  `},
	// v2: trash (soft delete), address book, mails with attachments
	{SQL: `
  ALTER TABLE entries ADD COLUMN deleted_at TEXT;
  ALTER TABLE entries ADD COLUMN deleted_by INTEGER REFERENCES users ON DELETE SET NULL;
  ALTER TABLE projects ADD COLUMN deleted_at TEXT;
  ALTER TABLE projects ADD COLUMN deleted_by INTEGER REFERENCES users ON DELETE SET NULL;
  ALTER TABLE items ADD COLUMN deleted_at TEXT;
  ALTER TABLE items ADD COLUMN deleted_by INTEGER REFERENCES users ON DELETE SET NULL;
  ALTER TABLE documents ADD COLUMN deleted_at TEXT;
  ALTER TABLE documents ADD COLUMN deleted_by INTEGER REFERENCES users ON DELETE SET NULL;
  ALTER TABLE entries ADD COLUMN mail_cc TEXT;
  ALTER TABLE entries ADD COLUMN mail_subject TEXT;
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
    deleted_by INTEGER REFERENCES users ON DELETE SET NULL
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
  `},
	// v3: subprojects and inventory items linked to a project by hand
	{SQL: `
  ALTER TABLE projects ADD COLUMN parent_id INTEGER REFERENCES projects ON DELETE SET NULL;
  CREATE TABLE project_items (
    project_id INTEGER NOT NULL REFERENCES projects ON DELETE CASCADE,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, item_id)
  );
  CREATE INDEX project_items_item ON project_items(item_id);
  `},
	// v4: notes on documents. With page/x/y it is a pin on a point of the file (x, y in 0..1),
	// without them it is a general note on the file.
	{SQL: `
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
    deleted_by INTEGER REFERENCES users ON DELETE SET NULL
  );
  CREATE INDEX doc_notes_doc ON doc_notes(doc_id);
  `},
	// v5: optional link on items; entries in several projects (project_id stays the main one,
	// entry_projects holds the others).
	{SQL: `
  ALTER TABLE items ADD COLUMN url TEXT NOT NULL DEFAULT '';
  CREATE TABLE entry_projects (
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    project_id INTEGER NOT NULL REFERENCES projects ON DELETE CASCADE,
    PRIMARY KEY (entry_id, project_id)
  );
  CREATE INDEX entry_projects_project ON entry_projects(project_id);
  `},
	// v6: contacts' time slot; colours picked by hand (hue 0..359) for projects and categories.
	{SQL: `
  ALTER TABLE contacts ADD COLUMN timeslot TEXT NOT NULL DEFAULT '';
  ALTER TABLE projects ADD COLUMN hue INTEGER;
  CREATE TABLE category_colors (
    name TEXT PRIMARY KEY COLLATE NOCASE,
    hue INTEGER NOT NULL
  );
  `},
	// v7: workspaces. Each workspace's users table becomes a copy of its members (names and role) for foreign keys
	// and names; passwords and sessions live in accounts.db. member = 0: former member.
	{SQL: `
  ALTER TABLE users ADD COLUMN member INTEGER NOT NULL DEFAULT 1;
  `},
	// v8: item status: '' active, 'outdated' superseded, 'discarded' (evaluated and then dropped).
	// Since 0.20.5 also 'evaluation' (being evaluated), without changing the schema.
	{SQL: `
  ALTER TABLE items ADD COLUMN status TEXT NOT NULL DEFAULT '';
  `},
	// v9: workspace chat. Links live in the text: #CODE, @project, [[doc:12]], [[voce:34]], [[contatto:5]].
	// chat_read_id: the last message read by each person (for the unread count).
	{SQL: `
  CREATE TABLE chat_messages (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users,
    text TEXT NOT NULL,
    created_at TEXT NOT NULL,
    edited_at TEXT,
    deleted_at TEXT
  );
  ALTER TABLE users ADD COLUMN chat_read_id INTEGER NOT NULL DEFAULT 0;
  `},
	// v10: links written in entries, for backlinks: [[doc:ID]] [[voce:ID]] [[contatto:ID]] [[progetto:ID]]
	// and, in mails, inventory codes written without # (kind 'articolo'). Computed again at every text change.
	{SQL: `
  CREATE TABLE entry_links (
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    kind TEXT NOT NULL,
    target_id INTEGER NOT NULL,
    PRIMARY KEY (entry_id, kind, target_id)
  );
  CREATE INDEX entry_links_target ON entry_links(kind, target_id);
  `},
	// v11: document kinds added by the workspace (besides the built-in ones) and mails awaiting a reply.
	{SQL: `
  CREATE TABLE doc_kinds (
    name TEXT PRIMARY KEY,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL
  );
  ALTER TABLE entries ADD COLUMN awaiting_reply INTEGER NOT NULL DEFAULT 0;
  `},
	// v12: colour picked for a contact (hue 0..359; NULL = automatic from the address).
	{SQL: `
  ALTER TABLE contacts ADD COLUMN hue INTEGER;
  `},
	// v13: items' alternative codes (besides the main code, by which the item is known).
	// Each code, main or alternative, belongs to one item only.
	{SQL: `
  CREATE TABLE item_aliases (
    code TEXT PRIMARY KEY COLLATE NOCASE,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    created_at TEXT NOT NULL
  );
  CREATE INDEX item_aliases_item ON item_aliases(item_id);
  `},
	// v14: notes on 3D models. The point is x, y, z (0..1 in the box containing the model), with page = 1.
	{SQL: `
  ALTER TABLE doc_notes ADD COLUMN z REAL;
  `},
	// v15: mail with the Thunderbird extension (server/thunderbird.js). mail_outbox: the mails to open in
	// Thunderbird; mail_messages: the conversations' messages (sent and replies received), tied to the Organizer
	// mail they belong to. A mail written as a reply has mail_thread (the conversation's first mail) and reply_to
	// (the message it replies to).
	{SQL: `
  CREATE TABLE mail_outbox (
    id INTEGER PRIMARY KEY,
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    claimed_at TEXT
  );
  CREATE TABLE mail_messages (
    id INTEGER PRIMARY KEY,
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    direction TEXT NOT NULL CHECK (direction IN ('out', 'in')),
    message_id TEXT NOT NULL UNIQUE,
    from_addr TEXT NOT NULL DEFAULT '',
    to_addr TEXT NOT NULL DEFAULT '',
    cc TEXT NOT NULL DEFAULT '',
    subject TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    attachments TEXT NOT NULL DEFAULT '[]',
    date TEXT NOT NULL,
    created_at TEXT NOT NULL
  );
  CREATE INDEX mail_messages_entry ON mail_messages(entry_id);
  ALTER TABLE entries ADD COLUMN mail_thread INTEGER REFERENCES entries ON DELETE SET NULL;
  ALTER TABLE entries ADD COLUMN reply_to INTEGER REFERENCES mail_messages ON DELETE SET NULL;
  `},
	// v16: everything is private to whoever creates it, except inventory and documents. Entries, projects, contacts
	// and notes on documents are shared with some people (shares) or with everyone (shared_all). The private column
	// no longer counts. Earlier data becomes private to whoever created it (whoever had an entry assigned still sees
	// it); what has no author any more stays everyone's.
	// Channel chat: "everyone" = all workspace members read and write, otherwise chat_members (can_write 0 =
	// read-only). chat_reads: the last message read per channel. The earlier chat becomes "general".
	{SQL: `
  CREATE TABLE shares (
    kind TEXT NOT NULL CHECK (kind IN ('entry', 'project', 'contact', 'docnote')),
    obj_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    PRIMARY KEY (kind, obj_id, user_id)
  );
  CREATE INDEX shares_user ON shares(user_id, kind);
  ALTER TABLE entries ADD COLUMN shared_all INTEGER NOT NULL DEFAULT 0;
  ALTER TABLE projects ADD COLUMN shared_all INTEGER NOT NULL DEFAULT 0;
  ALTER TABLE contacts ADD COLUMN shared_all INTEGER NOT NULL DEFAULT 0;
  ALTER TABLE doc_notes ADD COLUMN shared_all INTEGER NOT NULL DEFAULT 0;
  UPDATE entries SET shared_all = 1 WHERE created_by IS NULL;
  UPDATE projects SET shared_all = 1 WHERE created_by IS NULL;
  UPDATE contacts SET shared_all = 1 WHERE created_by IS NULL;
  UPDATE doc_notes SET shared_all = 1 WHERE created_by IS NULL;

  CREATE TABLE chat_channels (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    everyone INTEGER NOT NULL DEFAULT 0,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    deleted_at TEXT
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
    PRIMARY KEY (channel_id, user_id)
  );
  ALTER TABLE chat_messages ADD COLUMN channel_id INTEGER REFERENCES chat_channels ON DELETE CASCADE;
  INSERT INTO chat_channels (id, name, everyone, created_at) VALUES (1, 'general', 1, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'));
  UPDATE chat_messages SET channel_id = 1;
  INSERT INTO chat_reads (channel_id, user_id, read_id) SELECT 1, id, chat_read_id FROM users WHERE chat_read_id > 0;
  CREATE INDEX chat_messages_channel ON chat_messages(channel_id, id);
  `},
	// v17: entries created offline in the app. The app generates client_id: if sending is repeated (network dropped
	// halfway) the entry is not created twice.
	{SQL: `
  ALTER TABLE entries ADD COLUMN client_id TEXT;
  CREATE UNIQUE INDEX entries_client ON entries(created_by, client_id) WHERE client_id IS NOT NULL;
  `},
	// v18: muted channels (per person): no notification for every message, only for mentions.
	{SQL: `
  ALTER TABLE chat_reads ADD COLUMN muted INTEGER NOT NULL DEFAULT 0;
  `},
	// v19: mail threads. A thread (personal, of owner_id) gathers the messages received and sent and the mails
	// written in Organizer (entries.thread_id); active until archived. mail_thread_links: the links picked by hand
	// or found in the messages (inventory codes); those mentioned in mails written in Organizer come from
	// entry_links. Messages now belong to the thread (entry_id only for those sent from an Organizer mail);
	// read_at for the received ones. The earlier conversations become threads: a sent mail not awaiting a reply
	// ends up among the archived ones.
	{SQL: `
  CREATE TABLE mail_threads (
    id INTEGER PRIMARY KEY,
    owner_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    subject TEXT NOT NULL DEFAULT '',
    archived_at TEXT,
    last_at TEXT NOT NULL,
    created_at TEXT NOT NULL
  );
  CREATE INDEX mail_threads_owner ON mail_threads(owner_id, last_at);
  CREATE TABLE mail_thread_links (
    thread_id INTEGER NOT NULL REFERENCES mail_threads ON DELETE CASCADE,
    kind TEXT NOT NULL,
    target_id INTEGER NOT NULL,
    auto INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (thread_id, kind, target_id)
  );
  ALTER TABLE entries ADD COLUMN thread_id INTEGER REFERENCES mail_threads ON DELETE SET NULL;

  INSERT INTO mail_threads (id, owner_id, subject, archived_at, last_at, created_at)
    SELECT e.id, e.created_by, COALESCE(NULLIF(e.mail_subject, ''), e.title),
      CASE WHEN e.done_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM entries x WHERE (x.id = e.id OR x.mail_thread = e.id)
        AND x.kind = 'mail' AND x.deleted_at IS NULL AND (x.done_at IS NULL OR x.awaiting_reply = 1)) THEN e.done_at END,
      COALESCE((SELECT MAX(m.date) FROM mail_messages m JOIN entries x ON x.id = m.entry_id WHERE x.id = e.id OR x.mail_thread = e.id), e.updated_at),
      e.created_at
    FROM entries e WHERE e.kind = 'mail' AND e.mail_thread IS NULL AND e.created_by IS NOT NULL;
  UPDATE entries SET thread_id = COALESCE(mail_thread, id) WHERE kind = 'mail' AND COALESCE(mail_thread, id) IN (SELECT id FROM mail_threads);

  CREATE TABLE mail_messages_v19 (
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
    UNIQUE (thread_id, message_id)
  );
  INSERT INTO mail_messages_v19 (id, thread_id, entry_id, direction, message_id, from_addr, to_addr, cc, subject, body, attachments, date, read_at, created_at)
    SELECT m.id, e.thread_id, CASE WHEN m.direction = 'out' THEN m.entry_id END, m.direction, m.message_id, m.from_addr, m.to_addr, m.cc, m.subject,
      m.body, m.attachments, m.date, m.created_at, m.created_at
    FROM mail_messages m JOIN entries e ON e.id = m.entry_id WHERE e.thread_id IS NOT NULL;
  -- Dropping the old table SQLite clears entries.reply_to (ON DELETE SET NULL): save it and put it back.
  CREATE TEMP TABLE keep_reply AS SELECT id, reply_to FROM entries WHERE reply_to IS NOT NULL;
  DROP TABLE mail_messages;
  ALTER TABLE mail_messages_v19 RENAME TO mail_messages;
  UPDATE entries SET reply_to = (SELECT k.reply_to FROM keep_reply k WHERE k.id = entries.id)
    WHERE id IN (SELECT id FROM keep_reply) AND (SELECT k.reply_to FROM keep_reply k WHERE k.id = entries.id) IN (SELECT id FROM mail_messages);
  DROP TABLE keep_reply;
  CREATE INDEX mail_messages_thread ON mail_messages(thread_id, date);
  CREATE INDEX mail_messages_mid ON mail_messages(message_id);
  `, Step: step19},
	// v20: threads in the trash. When deleted, it takes along the mails written in Organizer that belong to it (same
	// deleted_at): they are restored together.
	{SQL: `
  ALTER TABLE mail_threads ADD COLUMN deleted_at TEXT;
  ALTER TABLE mail_threads ADD COLUMN deleted_by INTEGER;
  `},
	// v21: mail by topic. A topic (personal) gathers one or more conversations (mail_threads), each with star and
	// colour; the mail tree comes from in_reply_to and refs (References). Links removed by hand stay as hidden: they
	// do not come back. Starting over: only threads with mails written in Organizer stay (each in its own topic);
	// the rest is loaded again by the Thunderbird extension (the last month).
	{SQL: `
  CREATE TABLE mail_topics (
    id INTEGER PRIMARY KEY,
    owner_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    title TEXT NOT NULL DEFAULT '',
    hue INTEGER,
    starred INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
  );
  CREATE INDEX mail_topics_owner ON mail_topics(owner_id);
  ALTER TABLE mail_threads ADD COLUMN topic_id INTEGER REFERENCES mail_topics ON DELETE SET NULL;
  ALTER TABLE mail_threads ADD COLUMN hue INTEGER;
  ALTER TABLE mail_threads ADD COLUMN starred INTEGER NOT NULL DEFAULT 0;
  ALTER TABLE mail_messages ADD COLUMN in_reply_to TEXT NOT NULL DEFAULT '';
  ALTER TABLE mail_messages ADD COLUMN refs TEXT NOT NULL DEFAULT '[]';
  ALTER TABLE mail_thread_links ADD COLUMN hidden INTEGER NOT NULL DEFAULT 0;
  DELETE FROM mail_threads WHERE id NOT IN (SELECT thread_id FROM entries WHERE thread_id IS NOT NULL);
  INSERT INTO mail_topics (id, owner_id, title, created_at) SELECT id, owner_id, subject, created_at FROM mail_threads;
  UPDATE mail_threads SET topic_id = id;
  `},
	// v22: a topic can be linked too (to a project, an item…), besides its conversations.
	{SQL: `
  CREATE TABLE mail_topic_links (
    topic_id INTEGER NOT NULL REFERENCES mail_topics ON DELETE CASCADE,
    kind TEXT NOT NULL,
    target_id INTEGER NOT NULL,
    PRIMARY KEY (topic_id, kind, target_id)
  );
  `},
	// v23: notes on a piece of a PDF's text: quote is the selected text, marks the highlighted boxes
	// (JSON [[page, x, y, w, h], …] in 0..1); page/x/y stay the pin, at the end of the first line.
	{SQL: `
  ALTER TABLE doc_notes ADD COLUMN quote TEXT;
  ALTER TABLE doc_notes ADD COLUMN marks TEXT;
  `},
	// v24: saved copy of the web page of link documents (server/webpage.js): the cleaned page, its final address
	// (after redirects) and when it was downloaded. It goes away with the document.
	{SQL: `
  CREATE TABLE doc_pages (
    doc_id INTEGER PRIMARY KEY REFERENCES documents ON DELETE CASCADE,
    url TEXT NOT NULL,
    html TEXT NOT NULL,
    saved_at TEXT NOT NULL
  );
  `},
	// v25: dependencies between entries. entry_id waits for after_id (e.g. "try the PS5" waits for "Mirko lands"):
	// until after_id is done, entry_id is shown under it in the agenda instead of by its date.
	{SQL: `
  CREATE TABLE entry_deps (
    entry_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    after_id INTEGER NOT NULL REFERENCES entries ON DELETE CASCADE,
    created_by INTEGER REFERENCES users ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (entry_id, after_id)
  );
  CREATE INDEX entry_deps_after ON entry_deps(after_id);
  `},
	// v26: entries that will happen "eventually" (!eventually): no date, but not to be scheduled either. In the
	// agenda they have a column of their own. A date removes the flag, the flag removes the date.
	{SQL: `
  ALTER TABLE entries ADD COLUMN eventually INTEGER NOT NULL DEFAULT 0;
  `},
	// v27: journal notes archived when no longer needed: out of the Journal (and of project and item pages), not
	// deleted. Only notes; becoming another kind removes it.
	{SQL: `
  ALTER TABLE entries ADD COLUMN archived_at TEXT;
  `},
	// v28: bots (accounts used by a program, see server/bots.js) marked in the copy of the members; bot_owner = the
	// person responsible for it, who sees everything the bot creates.
	{SQL: `
  ALTER TABLE users ADD COLUMN bot INTEGER NOT NULL DEFAULT 0;
  ALTER TABLE users ADD COLUMN bot_owner INTEGER;
  `},
	// v29: a mail conversation can be shared too (shares kind 'mail', mail_threads.shared_all): the others read it and
	// prepare reply drafts, its owner sends them. The CHECK on the kinds cannot change in place: the table is made
	// again. A conversation that goes away for good (purged, moved to another workspace) takes its shares with it:
	// its number may be given again to a new one.
	{SQL: `
  CREATE TABLE shares_v29 (
    kind TEXT NOT NULL CHECK (kind IN ('entry', 'project', 'contact', 'docnote', 'mail')),
    obj_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    PRIMARY KEY (kind, obj_id, user_id)
  );
  INSERT INTO shares_v29 (kind, obj_id, user_id) SELECT kind, obj_id, user_id FROM shares;
  DROP TABLE shares;
  ALTER TABLE shares_v29 RENAME TO shares;
  CREATE INDEX shares_user ON shares(user_id, kind);
  ALTER TABLE mail_threads ADD COLUMN shared_all INTEGER NOT NULL DEFAULT 0;
  CREATE TRIGGER mail_threads_unshare AFTER DELETE ON mail_threads BEGIN
    DELETE FROM shares WHERE kind = 'mail' AND obj_id = OLD.id;
  END;
  `},
	// v30: a whole mail topic can be shared (shares kind 'mailtopic', mail_topics.shared_all): whoever receives it sees
	// all of its conversations, also those that join it later, as if each were shared with them (api.js TVIS_ANY).
	// The trigger of v29 names shares: it goes while the table is made again, then comes back.
	{SQL: `
  DROP TRIGGER IF EXISTS mail_threads_unshare;
  CREATE TABLE shares_v30 (
    kind TEXT NOT NULL CHECK (kind IN ('entry', 'project', 'contact', 'docnote', 'mail', 'mailtopic')),
    obj_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    PRIMARY KEY (kind, obj_id, user_id)
  );
  INSERT INTO shares_v30 (kind, obj_id, user_id) SELECT kind, obj_id, user_id FROM shares;
  DROP TABLE shares;
  ALTER TABLE shares_v30 RENAME TO shares;
  CREATE INDEX shares_user ON shares(user_id, kind);
  ALTER TABLE mail_topics ADD COLUMN shared_all INTEGER NOT NULL DEFAULT 0;
  CREATE TRIGGER mail_threads_unshare AFTER DELETE ON mail_threads BEGIN
    DELETE FROM shares WHERE kind = 'mail' AND obj_id = OLD.id;
  END;
  CREATE TRIGGER mail_topics_unshare AFTER DELETE ON mail_topics BEGIN
    DELETE FROM shares WHERE kind = 'mailtopic' AND obj_id = OLD.id;
  END;
  `},
	// v31: bots given access to people's things (api.js, visibility): in an area (the kinds of entries todo, note, mail
	// — mail also the received conversations —, projects, contacts, notes on documents) the bot sees what the person
	// created (scope created) or everything the person sees (scope sees). granted_by: who gave it (an admin, whoever
	// manages the agents, or the person to their own bot).
	{SQL: `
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
  `},
	// v32: a topic with only one conversation goes into that conversation's projects (maildata.js topicFollows):
	// the topics already there follow it now.
	{SQL: `
  INSERT OR IGNORE INTO mail_topic_links (topic_id, kind, target_id)
  SELECT t.topic_id, 'progetto', l.target_id FROM mail_thread_links l JOIN mail_threads t ON t.id = l.thread_id
  WHERE l.kind = 'progetto' AND l.hidden = 0 AND t.deleted_at IS NULL AND t.topic_id IS NOT NULL
    AND EXISTS (SELECT 1 FROM projects p WHERE p.id = l.target_id AND p.deleted_at IS NULL)
    AND (SELECT COUNT(*) FROM mail_threads x WHERE x.topic_id = t.topic_id AND x.deleted_at IS NULL) = 1;
  `},
	// v33: connected folders (folders.js): a folder of somebody's computer, e.g. a file server mounted there, shared like
	// the rest (shares kind 'folder'). A document can be a link to one of its files (folder_id, folder_path).
	// The triggers that name shares go while the table is made again, as in v30.
	{SQL: `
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
  ALTER TABLE documents ADD COLUMN folder_id INTEGER REFERENCES folders ON DELETE SET NULL;
  ALTER TABLE documents ADD COLUMN folder_path TEXT;
  DROP TRIGGER IF EXISTS mail_threads_unshare;
  DROP TRIGGER IF EXISTS mail_topics_unshare;
  CREATE TABLE shares_v33 (
    kind TEXT NOT NULL CHECK (kind IN ('entry', 'project', 'contact', 'docnote', 'mail', 'mailtopic', 'folder')),
    obj_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    PRIMARY KEY (kind, obj_id, user_id)
  );
  INSERT INTO shares_v33 (kind, obj_id, user_id) SELECT kind, obj_id, user_id FROM shares;
  DROP TABLE shares;
  ALTER TABLE shares_v33 RENAME TO shares;
  CREATE INDEX shares_user ON shares(user_id, kind);
  CREATE TRIGGER mail_threads_unshare AFTER DELETE ON mail_threads BEGIN
    DELETE FROM shares WHERE kind = 'mail' AND obj_id = OLD.id;
  END;
  CREATE TRIGGER mail_topics_unshare AFTER DELETE ON mail_topics BEGIN
    DELETE FROM shares WHERE kind = 'mailtopic' AND obj_id = OLD.id;
  END;
  CREATE TRIGGER folders_unshare AFTER DELETE ON folders BEGIN
    DELETE FROM shares WHERE kind = 'folder' AND obj_id = OLD.id;
  END;
  `},
	// v34: the inventory's history (history.js). item_history: the item's whole state (itemstate.js) after each change,
	// with who and when; the triggers note in item_dirty the items touched by any change, and at the end of each request
	// their new state is written (only if it differs). item_versions: a point of the history given a name ("v3").
	// releases: a tree (its root item) released with one version per item: release_items keeps a copy of each state,
	// links the tree as it was. project_trees: whole trees linked to a project. bot_tasks: what a bot does by itself at
	// set times (its agent, on its computer, decides when: cli/lib/schedule.js). chat_channels.direct: a private chat
	// between two (two people, or a person and their bot), only theirs. The items there already start their history
	// with their state of now.
	{SQL: `
  CREATE TABLE item_history (
    id INTEGER PRIMARY KEY,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    user_id INTEGER REFERENCES users ON DELETE SET NULL,
    at TEXT NOT NULL,
    snapshot TEXT NOT NULL
  );
  CREATE INDEX item_history_item ON item_history(item_id, id);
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
  CREATE TABLE project_trees (
    project_id INTEGER NOT NULL REFERENCES projects ON DELETE CASCADE,
    item_id INTEGER NOT NULL REFERENCES items ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, item_id)
  );
  CREATE INDEX project_trees_item ON project_trees(item_id);
  CREATE TABLE item_dirty (item_id INTEGER PRIMARY KEY);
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
  ALTER TABLE chat_channels ADD COLUMN direct INTEGER NOT NULL DEFAULT 0;
  `, Step: step34},
	// v35: a note on a change of the history (why, what was tried), written afterwards by anyone.
	{SQL: `ALTER TABLE item_history ADD COLUMN note TEXT NOT NULL DEFAULT '';`},
	// v36: the numbers of mail topics and conversations are never given again (freshId): links like #/t/12 and the
	// notifications must not lead to another topic after the first was deleted for good. id_floor: the highest number
	// each table has used.
	{SQL: `
  CREATE TABLE id_floor (tbl TEXT PRIMARY KEY, n INTEGER NOT NULL);
  INSERT INTO id_floor SELECT 'mail_topics', COALESCE(MAX(id), 0) FROM mail_topics;
  INSERT INTO id_floor SELECT 'mail_threads', COALESCE(MAX(id), 0) FROM mail_threads;
  `},
	// v37: personal agents (package agents, docs/design/AGENTS.md); the bots of 0.34 become agents (step37).
	// agent_scope: what of its owner's things each agent sees (its policy's scope, copied here for the visibility
	// SQL of package vis), limited = 1 when only in the projects of agent_projects (their trees). agent_links: who an
	// agent talks to beyond its owner and the owner's agents (a person, another person's agent, a channel), active
	// once the other side consented. agent_tasks: each person's board (owner_id, always a person) of tasks for their
	// agents, with subtasks (parent_id) and a schedule ({kind: every, every} / {kind: daily, at, days}, as
	// bot_tasks); agent_task_runs: each attempt or scheduled occurrence; agent_task_comments: the task's thread.
	// agent_log: every request of an agent (rate limit, what the owner sees). agent_approvals: what an agent waits
	// for its owner to allow.
	{SQL: `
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
  `, Step: step37},
}
