package main

// The packages that register routes, /api/sync contributions and start-up tasks (from their init functions).
// One line per package: a module that is not imported here does not exist for the server.
import (
	_ "organizer/internal/accessapi"     // access-api.js
	_ "organizer/internal/agents"        // personal agents (docs/design/AGENTS.md; replaces bots.js, botstate.js)
	_ "organizer/internal/appicons"      // appicons.js
	_ "organizer/internal/backup"        // backup.js (snapshot.js is the snapshot command)
	_ "organizer/internal/chat"          // chat.js, chatdata.js
	_ "organizer/internal/contacts"      // contacts.js
	_ "organizer/internal/core"          // api.js: setup, login, invites, me, events, sync, workspace admin
	_ "organizer/internal/devices"       // Go only: approved devices (the router's gate imports it too)
	_ "organizer/internal/documents"     // api.js: documents, uploads, notes on documents, doc kinds
	_ "organizer/internal/entries"       // api.js: entries, projects, inventory, shares, refs, backlinks, archive
	_ "organizer/internal/feedback"      // feedback.js, feedback-export.js
	_ "organizer/internal/folders"       // folders.js, folderstate.js
	_ "organizer/internal/history"       // history.js (itemstate.js is db.ItemSnapshot)
	_ "organizer/internal/mail"          // mail.js, maildata.js
	_ "organizer/internal/mcp"           // Go only: the MCP server (/mcp) for agents and assistants
	_ "organizer/internal/notifications" // notifications.js
	_ "organizer/internal/push"          // push.js
	_ "organizer/internal/thunderbird"   // thunderbird.js
	_ "organizer/internal/tokens"        // tokens.js
	_ "organizer/internal/tour"          // tour.js
	_ "organizer/internal/transfer"      // transfer.js
	_ "organizer/internal/trash"         // trash.js
	_ "organizer/internal/usage"         // usage.js
	_ "organizer/internal/webpage"       // webpage.js, remote.js
	_ "organizer/internal/workspaces"    // workspaces.js
)
