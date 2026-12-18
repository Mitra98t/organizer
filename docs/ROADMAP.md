# Roadmap

Work decided but not done yet, in no particular order. What is done is in CHANGELOG.md.

- **Folders from a computer without a desktop**: a mode `organizer share /folder` of the Go binary, the computer side
  of connected folders (the protocol in `go/internal/folders/PROTOCOL.md`) for a machine without the desktop app —
  e.g. a Linux box next to the NAS. Today the desktop app does it.
- **Mail without Thunderbird**: Organizer reading and sending mail by itself. Not designed yet; the Thunderbird
  extension stays until then.
- **Notifications with the app closed**: native push (FCM on Android, APNs on iOS). Today the app notifies while it
  runs; the browser keeps Web Push.
- **iOS app**: needs full Xcode and an Apple Developer account (TestFlight / App Store).
- **macOS signing and notarization** (Apple Developer ID): no Gatekeeper warning at the first open, and the keychain
  stops asking again after each update.
- **Android release key**: today the APKs are signed with a stable debug key; moving to a release key needs one
  uninstall on each phone.
- **The agents' workroom**: a chat channel or a panel of its own next to the task board (open question in
  `docs/design/AGENTS.md`).
- **OAuth for MCP**: one-click connectors (Claude Desktop, claude.ai) besides the agent tokens.
