package main

// The packages that register routes, /api/sync contributions and start-up tasks (from their init functions).
// One line per package: a module that is not imported here does not exist for the server.
import (
	_ "organizer/internal/accessapi"  // access-api.js
	_ "organizer/internal/appicons"   // appicons.js
	_ "organizer/internal/backup"     // backup.js (snapshot.js is the snapshot command)
	_ "organizer/internal/core"       // api.js: setup, login, invites, me, events, sync, workspace admin
	_ "organizer/internal/tokens"     // tokens.js
	_ "organizer/internal/usage"      // usage.js
	_ "organizer/internal/webpage"    // webpage.js, remote.js
	_ "organizer/internal/workspaces" // workspaces.js
)
