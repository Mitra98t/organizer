# org: Organizer from the terminal

A standalone executable (`org`) that talks to the server through the [public API](../docs/API.md). It needs Node 22 on the computer, no dependencies.

```bash
make cli                                # from the project folder: installs the org command
org login http://localhost:8080         # user and password → token saved in ~/.config/organizer/cli.json
org help                                # all the commands;  org COMMAND --help  for the options
```

`org login` creates a token called "cli <computer name>", which shows up (and can be revoked) in the app in Settings → *CLI and tokens*. `org logout` revokes it. Alternatively: `org login URL --token org_…` with a token created in the app.

**Language**: English, or Italian with `ORG_LANG=it` (or an Italian system locale, e.g. `LANG=it_IT.UTF-8`). The server's error messages follow the same language.

## Examples

The text of entries uses the quick bar syntax. In the shell it goes between **single quotes** (`!` and `#` mean something to zsh and bash), or run `org add` without text and type it at the prompt.

```bash
org add 'flash fw 2.3.1 #SCH-042 @rover !fri +marco'
org add -p rover -d 3d check ripple            # options instead of tokens
cat list.txt | org add                         # one entry per line
org add --parent 12 'build with gcc 13'        # subtask

org ls                     # open todos and mails, by due date
org ls -p rover --late     # of the project (and subprojects), overdue or due today
org ls --mine --mail       # the mails that are up to me
org ls --note -p rover     # the project's journal
org show 12                # everything: notes, history, subtasks, attachments
org done 12 13
org due 12 mon             # or 3d, 25/11, eom, none
org log 12 'jumper J3 was open, postponed !wed'
org edit 12                # title and notes in $EDITOR
org mv 12 13 greenhouse-iot # moves to another project
org assign 12 marco

org proj                                   # project tree with the open entries
org proj add Motor firmware --in rover     # subproject
org proj mv motor-firmware -               # back to the top level
org proj set rover -s paused --color 210

org item board                             # inventory, filtered
org item show SCH-042
org item add SCH-060 relay board -c board -l B4 -q 3
org item mv SCH-060 SCH-061 relay          # changes category
org item link PRD-ROVER-1 SCH-060          # composition
org item alias SCH-060 G5V-1-DC5           # alternative code (--rm to remove it)
org item history SCH-060                   # every change, with who and when, and its notes
org item history SCH-060 --note 'bench ok'  # a note on the latest change (--at ID another one)
org item version SCH-060 -m 'rev B bench ok'   # names its state of now (1.0.0, then 1.1.0…; --patch, --major)
org doc rev 41 fw_1.2.bin -V 1.2           # new file for document 41 (the old one stays in the history)
org release new PRD-ROVER-1 Rover R2 --pick SCH-060=1.0.0   # freezes the tree, SCH-060 at 1.0.0
org release get 3                          # the release's files in a .zip
org proj tree rover PRD-ROVER-1            # the whole tree followed by the project
org proj activity rover                    # latest changes to its items

org doc up SCH-060 fw_1.1.bin -V 1.1       # kind guessed: firmware (updates the item's version)
org doc up SCH-060 relay.kicad_mod         # → footprint
org doc up SCH-060 *.pdf -k datasheet
org doc link SCH-060 https://…/relay.pdf -k datasheet --label 'Relay datasheet'
org doc SCH-060                            # the item's documents
org doc get 7 -o ~/Downloads
org doc open 7                             # with the system viewer
org doc notes 7                            # the notes written on the PDF, by page (--all also the resolved ones)
org doc rename 7 G5V datasheet
org doc mv 7 SCH-061                       # to another item, with the notes (cp: a copy)
org doc kinds --add gerber                 # new document kind

org files connect /Volumes/Archive         # a folder of this computer (a mounted file server) reachable from Organizer
org files run                              # keeps it connected (the bots' agent service does it by itself)
org files                                  # the connected folders, and whether they are connected now
org files ls 'Archive/Projects 2026'
org files find Archive relay datasheet     # by name, in the folders inside too
org files get Archive/Datasheets/relay.pdf -o ~/Downloads
org files put report.pdf Archive/Reports   # never overwrites: "report (2).pdf"
org files to-item Archive/Datasheets/relay.pdf SCH-060   # on an item: a copy, or --link
org files from-item 7 Archive/Firmware     # a document of the inventory there

org mail new 'send firmware #SCH-060 >purchasing@pcbfab.example @rover'
org mail edit 22                           # To, Cc, Subject and text in $EDITOR
org mail attach 22 report.pdf --doc 7      # files from the computer or inventory documents
org mail send 22 --done                    # opened in Thunderbird with the attachments (make mail-helper)
org mail eml 22                            # or as .eml
org mail threads offer                     # the conversations (t148…), filtered
org mail thread t148                       # its messages, each with its number (m527…)
org mail topic 130 --full                  # a whole topic ([[topic:130]]): its conversations, --full with all the messages
org mail link t148 SCH-042 @rover          # links items, projects, [[doc:N]]… to a conversation (topic:130 for a whole topic); unlink takes them away
org mail attachment m308/1                 # downloads an attachment (m308/1 from org mail thread; a12 of a mail written here)
org mail save m308/1 K75A -k cad           # puts a received attachment on an item as a document
org mail reply t148 --body 'Confirmed.'    # the reply to its last received message (m527 for another, --all, --new)
org mail replied 22                        # the reply arrived: it leaves "awaiting reply"

org chat                                   # latest messages of the workspace chat
org chat -f                                # and keep listening
org chat send 'flashed the #SCH-042 of @rover, +marco your turn'
org notifications                          # where you were mentioned, what was assigned to you (--read marks them)

org agent add https://organizer.example.com   # a bot's token (asked hidden), for the agent
org agent run                              # the bots answer by themselves through Claude Code (make agent: as a service)
org mcp                                    # Organizer as an MCP server for AI agents (the bots' agent uses it)

org search jtag
org trash ; org restore entry 12
```

The built-in document kinds are `firmware`, `datasheet`, `schematic`, `footprint`, `manual`, `photo` and `other` (the Italian names `schema`, `manuale`, `foto` and `altro` work too).

## Scripts

- `--json` on every reading command: `org ls --late --json | jq -r '.[].title'`.
- `-w ID` for a single command on another workspace; `org ws NAME` to change the CLI's default one.
- Environment variables instead of the configuration: `ORGANIZER_URL`, `ORGANIZER_TOKEN`, `ORGANIZER_WS`.
- Non-interactive login: `echo "$PW" | org login URL -u fede --password-stdin`.
- `org api GET /sync`, `org api PATCH /entries/12 '{"done":true}'`: any endpoint, with the token ready.
- Exit code 1 on error; messages go to stderr.
- Self-signed certificate (Caddy on the LAN): `NODE_EXTRA_CA_CERTS=/path/to/root.crt org …`.

`NO_COLOR=1` removes the colours; `VISUAL`/`EDITOR` choose the editor.
