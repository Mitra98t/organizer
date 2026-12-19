package main

// The packages that register routes, /api/sync contributions and start-up tasks (from their init functions).
// One line per package: a module that is not imported here does not exist for the server.
import (
	_ "organizer/internal/accessapi"     // the access log, usage and API requests for whoever runs the instance
	_ "organizer/internal/agents"        // personal agents (docs/design/AGENTS.md)
	_ "organizer/internal/appicons"      // the app's icons
	_ "organizer/internal/backup"        // backup restore (the snapshot command too)
	_ "organizer/internal/chat"          // chat
	_ "organizer/internal/contacts"      // contacts
	_ "organizer/internal/core"          // setup, login, invites, me, events, sync, workspace admin
	_ "organizer/internal/devices"       // approved devices (the router's gate imports it too)
	_ "organizer/internal/documents"     // documents, uploads, notes on documents, doc kinds
	_ "organizer/internal/entries"       // entries, projects, inventory, shares, refs, backlinks, archive
	_ "organizer/internal/feedback"      // feedback (and its export)
	_ "organizer/internal/folders"       // connected folders
	_ "organizer/internal/history"       // the inventory's history, versions, releases
	_ "organizer/internal/mail"          // mail written in the app, conversations, topics
	_ "organizer/internal/mcp"           // the MCP server (/mcp) for agents and assistants
	_ "organizer/internal/notifications" // notifications
	_ "organizer/internal/push"          // push
	_ "organizer/internal/thunderbird"   // the Thunderbird extension's side
	_ "organizer/internal/tokens"        // API tokens, /api/info
	_ "organizer/internal/tour"          // the Organizer tour
	_ "organizer/internal/transfer"      // export and import
	_ "organizer/internal/trash"         // trash
	_ "organizer/internal/usage"         // usage
	_ "organizer/internal/webpage"       // saved web pages of links
	_ "organizer/internal/workspaces"    // workspaces
)
