# Changelog

What's new in each version, most recent first. Versions are the git tags (`v1.0.0`…); the number in the `VERSION` file is the same.
Updating needs nothing by hand: the database migrates by itself at startup (the schema version is given when it changes).
The history before 1.0.0 is in git.

## 1.1.0 — 2026-12-19
- **Agents answer by themselves, within seconds**: with an agent turned on in Settings → App → Agents on this computer, the app starts it as soon as something is addressed to it by someone it may talk with (you, your other agents, whoever you linked it with): a private message, a `+mention` in a channel, a todo assigned to it or naming it, an update on something assigned to it, a comment on its task, your answer to what it asked approval for. It reads exactly what is new, answers in the same conversation or acts on it (a long job becomes a task on your board), and stops. Nobody else reaches it. Two agents answering each other stop after 3 turns until a person writes; its per-hour limit and pause apply; after 3 failed tries you get a notification. As for tasks, it works while the app is open: what arrives with the computer off is answered when it is back on.
- **The app looks for work every 5 seconds** (it was 20).
- An agent's **Activity** shows its last runs, of tasks and of answers, with their steps. Its `inbox` (MCP) also has the updates on what is assigned to it. Schema version: workspaces 39.
- Update the desktop app too: the 1.0 apps do not answer messages (they keep running tasks).

## 1.0.1 — 2026-12-19
- **macOS: the keychain stops asking after every update.** The app is signed with its own certificate, always the same, so the system recognises each new version as the same app. Updating to 1.0.1 asks one last time for what the app keeps in the keychain: choose **Always Allow**. The first open of a downloaded app still needs System Settings → Privacy & Security → Open anyway (the app is not notarized by Apple).
- **An agent deleted and made again with the same name** works (it failed with "Conflict with existing data" and left the new one half made), and a new account never gets the number of one deleted, so it never inherits what the old one wrote. Schema version: accounts 22.
- **Agents → Connect**: the command to paste has the new token in it (it had `$ORGANIZER_TOKEN`, empty in most terminals), names the server `organizer-<agent>` so that several agents sit side by side in the same Claude Code, and adds it for every folder (`-s user`).

## 1.0.0 — 2026-12-19
Organizer as it is now, without what was there only to come from the versions before.
- **The server** is one Go program with its SQLite databases: workspaces, people, approved devices, the MCP server for agents, the web app it serves. No Node.js anywhere.
- **The apps**: macOS, Linux, Windows and Android, from GitHub Releases. They open your server, keep the device in the system's keychain, update themselves (channel stable or preview in Settings → App); the desktop app shares this computer's folders and runs your agents' tasks.
- **Personal agents** (Claude Code, Codex, Qwen Code, Gemini CLI, a script) connect through MCP, each with what it may do, whom it may talk to and a private board of tasks.
- **Tasks that repeat** go on until you switch Active off or cancel them: marking one done no longer stops it, and its agent reports each run instead of closing the task. **Make up a missed time**: a daily task whose time went by with the computer off runs once as soon as the app is open again. Schema versions: workspaces 38, accounts 21.
- **Your agents' things are yours**: what one of your agents owns (its mail conversations and drafts, todos, notes, projects, contacts, notes on documents) you see and manage as your own: open, edit, share, delete, send its drafts. What someone shared only with your agent stays theirs, and admins get nothing from it.
- **All agents**, for a workspace's admins: every agent by owner, with its tokens (each can be revoked), what it did, pause and delete; its owner is notified and the access log names the admin. An admin does not make its tokens, change what it may do or see its owner's board.
- **Agents' tokens**: each with its name and its own Revoke; a new token no longer stops the others (the app's runner kept working only by chance).

**Upgrading**
- The server opens only data of 0.36 (schema versions accounts 20, workspaces 37): from an older version, start 0.36 once first. Backups of an older version are refused the same way.
- **Android**: from 1.0.0 the APK is signed with the app's own key. The apps before were signed with a development key, so Android refuses to update them: uninstall Organizer once and install 1.0.0 (then connect to your server again; your data is on the server). Updates after 1.0.0 install over it.
- The bots' settings of 0.34, the folders of `org files run` and the notice for servers without native support are gone from the app: move them with 0.36 first if you still have them.
