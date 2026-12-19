# Organizer — full guide

Everything Organizer can do, page by page. For the presentation with pictures: [README](../README.md).

Todos, mails to send, journal and inventory (part numbers, boards, firmware, documents), synced in real time between phone, Mac, Linux and your friends.

A single installable web app (PWA): no stores, no native builds. Node.js + SQLite backend, **zero npm dependencies**.

The interface speaks **English and Italian**: Settings → App and help → Language (per device; by default the browser's language). The quick bar understands the date words of both languages.

## Getting started

```bash
make up
```

Open <http://localhost:8080>: at the first access you create the administrator user.

To try it right away with sample data (it deletes the existing data):

```bash
make demo
```

and sign in with `demo` / `demo1234` (there is also `marco` / `demo1234` to see collaboration).

`make` alone lists all the commands:

| Command | What it does |
|---|---|
| `make up` / `down` / `restart` / `logs` | container management |
| `make https` | also starts Caddy with HTTPS |
| `make reset` | deletes all the data and starts from scratch (asks for confirmation) |
| `make demo` | reset + demo data |
| `make seed` | loads the demo data without deleting (`FORCE=1` if there is data already) |
| `make backup` / `make restore FILE=...` | full backup in `backups/` and restore |
| `make users` / `invite` / `reset-password NAME=x` / `make-admin NAME=x` | users |
| `make info` | local and LAN addresses |
| `make tunnel` / `tunnel-off` / `tunnel-status` | access from outside with your domain via Cloudflare Tunnel, without open ports (see docs/DEPLOY.md) |
| `make mail-helper` / `mail-helper-uninstall` | helper that opens mails in Thunderbird with the attachments |
| `make dev` / `dev-demo` | local development without Docker (data in `./data`) |
| `make test` | the tests (Go: the server's, the HTTP contract, the app's JavaScript in goja; no Node): see `go/README.md` |

The commands that delete ask you to type "yes"; for scripts: `CONFIRM=1`.

Without Docker and without make (needs Node ≥ 22.13): `npm start` (data in `./data`), or `npm run dev` with automatic restart.

## How to use it: the quick bar

Type a few words and press Enter. The tokens do the rest:

| Token | Meaning |
|---|---|
| `t:` `m:` `n:` | kind: todo (default), mail, journal note |
| `!today` `!tomorrow` `!fri` `!3d` `!2w` `!1m` `!eom` `!25/11` `!2026-12-01` `!none` | due date (for notes: when it happened); the Italian words work too (`!oggi`, `!domani`, `!ven`, `!3g`, `!2s`, `!fm`, `!no`) |
| `@rover` | project, created on the fly if it does not exist; several `@` = several projects (the first one is the main one) |
| `#SCH-042` | inventory item: it stays in the text as a link, created if it does not exist |
| `+marco` `++marco` `+all` | shares with Marco; shares and assigns the entry to Marco; shares with everyone (without: only you) |
| `>purchasing@company.example` | the mail's recipient |
| `^Mirko` → `^17` | the entry **waits for** another one (pick it from the menu that opens after `^`) |
| `!eventually` | no date, but it **will happen** sooner or later (Italian: `!primaopoi`) |

```
flash new fw #SCH-042 @rover !fri
m: quote for 50 boards >purchasing@company.example !tomorrow
n: rev B of SCH-042 needs bootloader >= 2.3 #SCH-042
```

**Updating as you go**: open an entry and write an update ("the JTAG cable is missing, postponed !mon"). A history with dates stays, and the due date moves, leaving a trace of how much it slipped. The same tokens work when editing the title. Subtasks are born when you find out that one thing contains others.

**Entries that wait for others**: some things can only be done after something else, whose date you do not know ("try the PS5 with Mirko" after "Mirko lands"). Write `^` and part of the other entry's title (`try the PS5 with Mirko ^mirko`): the menu offers the open todos and mails, the choice becomes `^17`. Or open the entry and add it under **Waits for**; under **Then** you write directly what comes after. Until what it waits for is done, the entry is not in Overdue, Today or the other dates of the Agenda: it sits **under** that entry, indented, in a chain (what waits for it under it, and so on). When the first one is done, the next one goes back to its date (if it had one, possibly already overdue) and whoever has it is told they can go on. An entry may wait for several; it shows under the first one still open. If what it waits for is not in the Agenda (another kind filtered out, or "only mine"), it ends up in **Waiting**, with "after …" next to it. Two entries cannot wait for each other, not even through others; notes cannot wait (they are never done).

**Dragging in the Agenda**: drag an entry onto another and it waits for it (it moves under it; "Undo" in the message). An entry already in a chain moves: it leaves the one it was under and waits for the new one. To take it out of every chain drop it on **Drop here: it no longer waits**, which appears at the bottom while dragging: it goes back to its date. Dropped on the Eventually column it becomes "eventually" and waits for nothing. On a phone hold the entry for a moment, then drag.

**Eventually**: "No due date" is for things still to be scheduled. Things that will happen but nobody knows when ("Mirko lands", "repaint the lab") get `!eventually` (`!primaopoi`), or **Eventually** in the date menu, or are dragged onto the column: on a wide screen the Agenda keeps them in a column on the right, a third of the width, with what waits for them underneath; on a phone the column is below. They never become overdue. A date (or "No due date") takes them out of the column.

**Autocomplete**: as soon as you type `@`, `#`, `!`, `+`, `>` or `^` a menu shows projects, items (with firmware), dates already computed ("fri 30 Oct · in 3d"), users, recently used recipients and the open entries to wait for. `↑↓` to choose, `Tab` or `Enter` to complete, `Esc` to close; on a phone just tap. It also works in an entry's title, in subtasks and in updates.

In the lists each entry has a label and a coloured border by kind (green todo, blue mail, purple note), and each project has its own fixed colour, so in the Agenda you see at a glance what you are looking at. The Everything / Todo / Mail filters at the top of the Agenda also show the counts.

The bar at the top changes with the page: in **Inventory** it adds items (`SCH-060 relay board /board @rover`: code, description, `/category`, `@project` to link it to; if the code already exists Enter opens its page), in **Projects** it creates projects (`Motor firmware @rover` creates it as a subproject of @rover).

`Esc` leaves the field; outside the fields it closes the open entries and then goes back to the list (from a project to Projects, from an item to Inventory).

On the other pages the quick bar takes into account where you are: in a project the entries end up there, on an item's page they are linked to its code, in Mail and Journal the default kind changes.

**Archiving journal notes**: a note no longer needed is not deleted, it is archived: open it and press **Archive** ("Undo" in the message). It leaves the Journal and the Journal sections of projects and items and ends up in **Archived notes**, closed, at the bottom of the same pages; there it is opened and **Active again** brings it back. Archived notes are still found by the search and by the links that mention them. From the CLI `org ls --note` leaves them out, `--all` shows them too.

Keyboard shortcuts: `n` or `/` to write, `Ctrl/⌘ K` to search.

## Themes

Settings → Appearance: Organizer (automatic, light, dark), themes inspired by the most used ones in Neovim and VS Code (Tokyo Night, Catppuccin, Gruvbox, Nord, Dracula, One Dark, Monokai Pro, Ayu, Night Owl, Palenight, Rosé Pine, Kanagawa, Everforest, GitHub, Solarized) and some funky themes (Synthwave '84, Vaporwave, Matrix, Amber terminal, Cobalt2, Shades of Purple, Halloween, Bubblegum, Sorbet, Lemonade), with gradient backgrounds, glowing accents or the terminal font. The theme is per device.

On the same page you choose the **app icon**: a theme's (even one different from the one in use), a minimal one, or "Automatic", which follows the theme. The browser tab's icon changes right away; an app already installed must be removed and added again to the Home Screen or the Dock, because the system keeps the icon it had when you installed it.

## Moving around the app

- **Sidebar** (computer): Projects, Agenda (with Journal), Inventory (with Documents), Mail (with Contacts), Chat; at the bottom Trash, Settings, What's new and Feedback.
- **Bottom bar** (phone): Projects, Agenda, Inventory, Mail, Settings. A tap opens the page; **holding it** opens a menu around the finger with the group's other pages (Agenda and Journal; Inventory and Documents; Mail, Contacts and Chat; Settings, Trash, What's new, Feedback): slide onto the button you want and let go. The chosen page takes the button's place in the bar. Buttons with more pages behind them have a dash under the icon.
- **Command bar**: ⌘K or ⌘P (Ctrl+K on Windows/Linux; on a phone tapping "Search"). Type a few words and open on the fly a page, an entry, a mail conversation, an item, a document, a project or a contact, with the same search as `[[` (see below). ↑↓ and Enter; at the bottom "Search everywhere" leads to the Search page.
- **Right click** (computer): on an item's code or row, an entry, a project or its `@tag`, a document, a contact or a mail conversation it opens a menu to copy the code (also with the description, the firmware version, the position), the title or name, the link, or to open it. Elsewhere, in the fields, on selected text or with Shift held down the browser's usual menu.
- **Collapsible cards** (phone): in Inventory, Documents and Mail "Collapse all" leaves only the cards' headers, with their count; tapping one opens just that one.

## Links and backlinks

In any text field `[[` opens the suggestions to link an entry (todo, mail, note), a received mail conversation, a document, an item, a project or a contact; each suggestion has the label of its kind. After `[[` you can write several words, and each one can be in a different place: title, people (address-book name or address), text, kind ("mail", "todo", "document"…), codes. For example `[[marco mail 500mA` finds the mail with Marco in it and "500mA" in its text: the server searches the full text of received mails, only in your own mail. A quoted conversation (`[[mail:7]]`) is seen only by whoever receives it; the others see "not enough permissions". A **whole mail topic** can be quoted too (`[[topic:4]]`, label "topic": write `[[topic` and a word of its title or of its conversations): the link opens the topic with all its conversations and says how many there are; whoever sees none of them (the topic not shared with them) sees "not enough permissions". To let someone read it, share the topic (**Visible to** next to its title). The topic shows on the right where it is quoted (**Topic mentioned in**). **Notes on documents** can be quoted too (`[[nota:9]]`, label "note on file"), searched by text, highlighted text or file name: the link opens the document on the note, and the note shows in "Mentioned in" the entries that quote it. Like the note, it is seen only by whoever can see it. In the text a token stays (`[[voce:12]]`) that the app shows as a link with the always up-to-date name; in sent mails it becomes the name in plain text.

What gets linked knows it: items, documents, projects, contacts and entries show who links them, with the mails split into **to send** and **sent** (old ones too). So you see right away whether the datasheet already went to the supplier or is in a mail still to be sent.

## Projects

An entry (todo, mail, note) can be in several projects: in the editor the projects are chips with × and a field to add more; it shows up on each one's page.

A project can be inside another (the "Inside" field on its page, or `@parent` when you create it), on several levels. The list shows them as a tree with the open entries summed up and is reorganised by **dragging**: a project dropped on another ends up inside it, dropped on the row at the top it becomes a main one again (on a phone: hold and drag; after each move there is "Undo"); on a project's page there are the subprojects and, with "include the subprojects' entries" on, their entries too. The **Project inventory** section gathers the items linked by hand (with autocomplete; a new code creates the item) and those mentioned with `#CODE` in the entries.

A project is also a small **dashboard** of the hardware it uses. At the top a few numbers: open and overdue entries, the items it follows, releases, items changed since their last version, changes in the last 7 days. **Trees and releases** links whole **trees** (the code of the item at the top): the project follows all their items, at any depth; each tree shows its items, how many changed since their version, its latest release, and **Release**. **Activity on the items** lists the latest changes to the items followed (linked by hand and in the trees), with who and when; a click opens that point of the item's history. From the terminal `org proj tree` and `org proj activity`.

## Documents and notes

With several files, **Download all** in the item's Documents section downloads them in a single `.zip` (`CODE-documents.zip`, each with the name given in the app; links stay out).

Clicking a document on an item's page opens the viewer with the notes on the side. **A note at a point**: **Add note** on the right of the document's bar, then click where it goes (the pointer becomes a note; Esc cancels). A click alone never makes a note: it does what it does on the document (in web pages and `.html` files a link opens in a new tab, a section opens). The document uses the whole width of the page; with **notes** you hide the notes bar (the preference stays), with **expand** the rest of the app disappears too and the document fills the whole window (Esc to go back).

- **PDF** (with PDF.js, bundled in `public/vendor/pdfjs`, no external connection) and **images**: **Add note**, then click a point and leave a note there; the numbered pin stays in place at every zoom and can be dragged to move it, even to another page. Clicking a note scrolls the document to the point, and the other way round. Zoom with − and +, with a pinch on the trackpad (or with the fingers) and with ctrl/⌘ + wheel, around the point under the pointer.
  In PDFs you can also **select text** by dragging (or double-click a word, triple-click a line): it becomes a note on that text, which stays highlighted in the document and quoted in the note. Clicking the highlighted text opens its note. On a phone hold to select and then tap **Note on the text**. These pins do not move: they stay attached to the text. PDFs made only of images (scans) have no text to select.
- **DXF drawings** (with dxf-parser, bundled): the drawing becomes an image on white paper (lines, polylines, circles, arcs, ellipses, splines, texts, blocks, dimensions; hidden layers no) and works like an image: zoom up to 12×, notes on points. DWG no: the format is closed, export to DXF from the CAD program.
- **3D models** (STL, 3MF, STEP, with three.js and OpenCascade bundled): the model can be rotated, moved and zoomed; **Add note**, then click a point of the surface and leave a note there. The pins follow the view and can be dragged on the model; clicking a note turns the view towards the point. STEP files are converted in the browser: a big model may take a few seconds.
- **Text files**: preview of the content.
- **CSV and TSV tables** (`.csv`, `.tsv`, `.scsv`): the columns in a table with zebra rows, a header that stays in view while scrolling and row numbers. The separator (comma, semicolon, tab or `|`) is recognised by itself; quoted fields may contain the separator and line breaks; CSVs saved by Excel with accented letters read correctly. The first 5000 rows are shown (up to 8 MB): beyond that, download the file.
- **Search in the document**: ⌘F (Ctrl+F on Linux) opens the search in the open PDF, text file or table; Enter and Shift+Enter move from one result to the next, Esc closes. In the side-by-side review it searches the document touched last. It works on PDFs with real text (not on scans).
- **Link to a PDF** (e.g. a datasheet on mouser.com): the server downloads it on the spot and shows it like an uploaded PDF, with the same notes. Only public internet addresses (not the local network, unless `REMOTE_ALLOW_LAN=1`), only PDFs, at most 60 MB (`REMOTE_MAX_MB`); if the site shows a page or an anti-bot protection instead of the file, the reason and the original link show up.
- **Web page uploaded as a file** (`.html`, `.htm`: a saved manual, an exported report, a calculator): it opens with its **scripts running** (tabs, charts, buttons work), isolated from Organizer: it runs with an origin of its own, without your session, so it cannot read the app nor your data, nor send anything as you; its links open in a new tab. **Content only** in the bar shows it without scripts, cleaned like a link's page (a file you do not trust); **Run scripts** brings them back; the choice stays per document on that device. Notes go on its points with **Add note**; a script that changes the page a lot (a long tab opening) can move what is under a note. Images, styles and scripts next to the file on the computer it came from are not there: it works best as a single file with its CSS and JavaScript inside, or loading them from the web.
- **Link to a web page** (a product page, a repo, a wiki page): the page itself, drawn as on a computer screen (1280 px wide) and shrunk to the space like a PDF page, with notes on its points. The first time it is opened the server saves a **copy** of the page (date in the toolbar): the notes stay where they were put even if the site changes, and the page is still there if the site removes it. **Update** downloads it again (the notes keep their position on the page, which may have moved). The copy has no scripts (it is only to look at): a page that builds itself with JavaScript (shops like AliExpress) is shown as a **card** with what the page says about itself (title, images, price, description), and pages that build themselves only in part may come out incomplete; some sites refuse downloads that do not come from a browser. In every case **original page** is there. Same limits as the PDFs (public addresses, at most 6 MB of page).
- **Any other file** (firmware, archives, …): no preview, but the **general notes** on the file work for all.

On a wide screen the document page (and the review) is as tall as the window: only the document scrolls.

The **Documents** page (sidebar; on a phone from the bottom bar) gathers all the documents by item or by kind, with filters and "with open notes". Pick up to 3 documents and **Review side by side**: they open next to each other, each with its notes (they open in the panel you click). A document is **renamed** from its title in the viewer or with the pencil next to the name (item page, Documents, review): the original file does not change, but when you download it it takes the new name with its extension. A document's kind and version can be changed at any time, here, on the item's page or in the viewer; if a firmware changes, the item takes the version of the most recent firmware.

Each note can be edited, marked as resolved (it disappears, you see it again with the "resolved" filter), deleted (it goes to the trash) or turned into a todo with **→ todo**: the entry is born with the item's `#CODE` and in the updates a link that reopens the document on that note. The original file is not modified: the notes live in the app. On the item's page each document shows how many open notes it has; the search also finds the notes' text.

### Connected folders (file servers)

A folder of a computer, typically a file server mounted there (SMB, NFS, a NAS), can be browsed from Organizer, and its files moved to and from the inventory's items.

Organizer does not connect to the file server and does not know its address nor its password: the computer where it is mounted answers for it. So it works wherever Organizer runs, as long as **that computer is on**. Each person connects their own, from their own computer. Once per computer, either:

- **With the desktop app** (macOS, Linux, Windows; no terminal): Settings → App → *This computer shares folders* → **Share folders of this computer**. The app makes a token of yours for it and keeps it in the system's keychain; the folders answer while the app runs (on Mac also with its window closed, until ⌘Q). The same card lists the folders of this computer, whether they answer and what the system refuses; **Stop sharing** turns it off (the folders stay, offline).
- **With the `org` command** (also on a server without a screen):

```bash
org login https://organizer.example.com       # as you
make agent-on                                 # the service that stays on (also without bots); or: org files run
```

Then **Connect a folder**, in Connected folders: it lists your computers where the app or `org` runs, and the window to choose the folder opens **on that computer**. It is on purpose: whoever got into your account from elsewhere cannot connect a folder of yours. It works with the app and with `org` on macOS; from the terminal, on any system:

```bash
org files connect /Volumes/Archive            # --name NAME to call it otherwise, --read-only to only read
org files disconnect Archive                  # its files stay where they are
```

Any folder will do, not only a file server: one on the computer's disk, an external disk, only a part of a file server; as many as you like. The whole disk and the whole home are refused.

- **Connected folders**, in the menu under Documents, lists them, with whether they are connected now. Inside, the field at the top filters the folder, **Enter** searches the folders inside too; a click on a file shows it, like a document but without notes.
- **Views**: list, tree (a click opens the folder in place) and columns side by side, where a click on a file says what it is and another one opens it. The menu next to them, or a click on a column's title, sorts by name, kind, size, date modified or created; folders come first. Not every file server keeps the date of creation.
- **→ inventory** on a file puts it on an item. **Copy**: a document like the others, in the backups too, which does not follow the file any more. **Link**: the document opens the file where it is, in its latest version, only while the folder is connected and for whoever sees it (the others see its name and size). On the item's page **From a folder** does the same from there.
- The button with the server next to a document, on the item's page, **copies it to a folder**; **File** and dragging files upload from your device.
- **Who sees it**: at first only whoever connected it; **Visible to** shares it with people, bots or everyone, with all it contains (and adding files, unless it was connected with `--read-only`). The areas' permissions count too: reading or writing *Documents*. Think about it before sharing a company's file server: whoever sees the folder reaches it from anywhere Organizer is reached from.
- **Nothing there is lost**: from Organizer no file can be overwritten, renamed or deleted. A file with a name already taken becomes `name (2).ext`. Hidden and system files do not show, nor links that lead out of the folder.

On macOS the first time the app or the service reads a file server the system may ask to allow it, or refuse: System Settings → Privacy & Security → Files and Folders (*Network Volumes* for a file server; or Full Disk Access) → **Organizer** for the app, `node` for `org`. Until then the folder says that the computer is not allowed to read it.

The app and `org files run` on the same computer: both can run, and for Organizer they are the same computer (same name). Each folder answers from the one that connected last, and the window of "Connect a folder" opens from it. To move from one to the other, the app's card shows the folders `org files run` has and **Move them to the app** takes them over, the same folders with their links and shares (`org files disconnect` would instead disconnect them from Organizer). If the bots' agent service is not needed, `make agent-off` stops `org` there.

## Mail

An entry of kind mail is a real mail: recipients (To, Cc) with suggestions from the address book, subject (if empty it uses the title), text and attachments. Attachments can be uploaded files (by dragging them too) or documents already in the inventory, for example the firmware to send to the customer. In the text `#` suggests the inventory items and inserts the code without `#` (e.g. `#sch051` → `SCH-051`).

Each mail has a single button that moves it forward: one click marks it sent and puts it **Awaiting reply** (with the hourglass), another click when the reply arrived sends it to the archive. So the threads still open do not get lost. If a mail does not need a reply, "No reply" right after marking it sent. The ↑ arrow at the end of a sent mail's row brings it back among those to send (for a reminder). Each contact has a colour, changed from the dot on its page: its name in the mails is coloured that way. In Settings → Appearance you can colour by company, time slot or role instead.

### With Thunderbird (extension)

The **Organizer for Thunderbird** extension connects the app to your Thunderbird (`thunderbird/` folder, downloaded ready from Settings → Mail and Thunderbird). It speaks English and Italian, following Thunderbird's language.

1. **Download the extension**: the `.xpi` file is already set up for the address you open the app from.
2. In Thunderbird: menu ≡ → Add-ons and Themes → gear → "Install Add-on From File…".
3. **Create token for Thunderbird** in the same section and paste it into the extension's options → "Save and connect".

Then, with Thunderbird open:
- **Send** opens the mail in Thunderbird with recipients, subject, text and attachments, even if you press it on your phone (it opens on the computer). Replies written in Organizer open as a reply to the original message.
- When you send it, it becomes **sent** and **awaiting reply** by itself.
- **A mail written by someone else**: a new mail shared with you (by a colleague, or written by your bot) you can send yourself, from your Thunderbird: the conversation becomes yours, since the replies arrive to you, and whoever wrote it keeps seeing it. A reply inside a conversation instead leaves from its owner's Thunderbird, with the address that got the mail. Bots never send: they write the draft and share it.
- **First connection** (of each person): the extension loads the last month from all folders except spam, trash and drafts, plus the older messages they quote. All the recent conversations show up, those started earlier too, to be archived.
- **Conversations**: each mail goes into the conversation of the mail it replies to (In-Reply-To and References); if those are missing, as many clients do, into the one with the same subject (without Re:, R:, Fwd:) and at least one person in common, within 60 days. A conversation is a tree: each reply under the one it replies to, even if it goes to different recipients.
- **Topics**: the Mail page shows the topics as cards on several columns, each with its conversations. By default each conversation is a topic of its own; dragging it onto another topic merges them (and dragging it onto the zone that appears at the bottom makes it its own again). **Active** and **Archived**, with filters for starred, unread, to send, awaiting reply and attachments, and a coloured chip for each project: tap one or more to see only their conversations, tap again to take it away. Topics and conversations have a **star** and a **colour** (automatic until you pick one).
- **Archiving** applies to the conversation (the button on the left): a topic is archived when all its conversations are. A new mail brings the conversation and its topic back to life.
- **Topic page**: on the left the tree (conversations and mails, like a forum), in the middle the chosen mail (opening it reads it), with **Reply** and **Reply all**: the draft is born in the tree, written there and sent from Thunderbird. **New mail**, under the tree, opens a new conversation in the same topic with an empty draft; until messages go out, the conversation takes the draft's subject. On the right the links of the whole topic (e.g. its project, valid for all conversations) and, for the chosen conversation: archive, new mail, **links**, people, received attachments (each one can be previewed, **downloaded** or put on an item). A topic with only one conversation follows it into its projects by itself; with more, **whole topic** next to a project of a conversation moves that project to the topic.
- **From a piece of a mail to a todo or a note**: select some text in the mail you are reading and a small **+** appears next to it (on a phone below the selection). It opens a window: choose **Todo in the Agenda** or **Note in the Journal**, write the title (the bar's syntax works: `!fri`, `@project`, `#code`) and keep or change the quoted text. The entry keeps the text as a quote in its details, with the link to the conversation, which in turn lists it under "Mentioned in".
- **Links**: inventory codes (alternative ones too, and even written loosely: `sch44` for SCH-44) and projects written in subjects and texts link themselves, like what you mention in the mails written here; items, projects, documents and contacts show the conversations in "Mail conversations". A wrong link is removed with the ×, and it does not come back.
- **Sharing a conversation**: received mail is yours, but a conversation can be shared with `+person` (or `+all`) written in its links field, on the right, or from **Visible to** under its name. Whoever receives it is told and finds it on their Mail page, under your topic with your name; they read it, attachments included (taken from your Thunderbird, which must be open), and can prepare a reply (**Reply**, **Reply all**, **New mail**): the draft is theirs and shared with you, you are told and send it from your Thunderbird. Everything else stays yours: archive, star, colour, links, moving, deleting, and read or not (opening it does not read it for you). From "Visible to" you take it back.
- **Sharing a whole topic**: **Visible to** next to the topic's title shares all of its conversations at once, also those that join it later (a reply that starts a new conversation, one you move into it). Whoever receives it is told and can do what they do with a single shared conversation; under each conversation you see who has it through the topic. From the same button you take it back.
- **Bring the thread into Organizer** (right click on a mail in Thunderbird, in any folder): the whole conversation arrives, the messages before and the replies after (searched by subject, up to 200), among the active ones.
- From the ⋯ menu a conversation can be renamed, moved to another topic or deleted (it goes to the trash with its mails written here); a topic can be renamed, deleted with all its conversations or **moved to another workspace** (with the mails written here; links to things of this workspace are lost, the automatic ones are redone with the inventory over there).
- **Workspace of each account**: in the extension's options (1.7) pick for each Thunderbird mail account the workspace its new conversations go to; without a choice, the default workspace. Replies always go into the conversation they reply to, wherever it is.
- **Open in Thunderbird** (under a message, extension 1.7) opens that message in Thunderbird, in a tab.
- **Read here, read in Thunderbird** (extension 1.9): a received mail opened in Organizer, or a conversation marked read or archived, becomes read in Thunderbird too (in every folder where it is); marked unread here, it is unread there too. If Thunderbird is closed, it happens when it connects (unless the server restarts in the meantime). The other way round (read in Thunderbird) does not change Organizer. Updating to 1.9 Thunderbird asks for the permission to change the messages' state.
- **A conversation as .eml** (extension 1.10): the **.eml** button in the conversation's column downloads it in one file that any mail client opens: a summary, then each message attached as a mail of its own, the originals from the owner's Thunderbird with their attachments. If Thunderbird is closed the messages are rebuilt from the copy in Organizer (text only, attachments named) and the app says so. From the CLI: `org mail eml t148`.
- In Contacts, **To save** lists the addresses of mails that are not in the address book. "Ignore" stops suggesting one; "Ignore all those containing…" removes in one go addresses and names with a piece in common (`noreply`, `@amazon.com`, `newsletter`). The rules belong to your account (they apply on all devices) and are removed from the same panel.
- **Attachment preview**: PDFs, images, DXF, 3D models, texts and CSVs attached to a received mail open with "preview" (or by clicking the name), without saving them: Organizer asks Thunderbird for the file (needs extension 1.6) and shows it in the document viewer, without notes. From there "→ inventory" saves it in an item and back (or Esc) returns to the mail.
- **Attachments into the inventory**: on each attachment of a received mail, "→ inventory" opens a dialog where you search the item (code, alternative too, name, category) and pick the kind: Thunderbird uploads the file and it shows up among the item's documents. To attach an inventory file to a mail, "From the inventory…" opens the document search as on the Documents page.

Mail is **only for whoever receives it**: nobody else in the workspace sees it, not even admins. Thunderbird stays the only one that knows the mail passwords. With "Pass all incoming mail to Organizer" (extension options, on by default) received mails are copied into Organizer's database (in your default workspace, visible only to you). Off, the extension sends Organizer only the replies to your conversations, recognised by comparing the messages' identifiers (Message-ID). With several computers you can install it on each one: the mail opens on just one.

### Without the extension

A `mailto:` link cannot carry attachments, so as an alternative there is a small local helper to install once per computer:

```bash
make mail-helper
```

Then in Settings → Mail and Thunderbird → Without the extension tick "Helper installed on this computer". The first time the browser asks whether to open "Organizer Mail": allow it and remember the choice. How it works: the button opens an `organizer-mail://` link with a token valid for 15 minutes; the helper downloads text and attachments from the server and launches `thunderbird -compose`. On macOS it is a small app in `~/Applications/Organizer Mail.app`, on Linux a `.desktop` file. Removal: `make mail-helper-uninstall`. Log: `~/.cache/organizer-mail/helper.log`. With self-signed HTTPS (internal Caddy) set `ORGANIZER_INSECURE=1`.

Without the helper (for example from the phone) **Send** and **Mail app** open the default mail app without attachments; **.eml** downloads the mail complete with attachments.

## Contacts

A shared address book with name, email, phone, company, role, **time slot** (free text: "morning", "14-18", "Shenzhen (UTC+8)"…) and notes, all editable; company, role and time slot suggest the values already used. **Group** by company, time slot or role: each value becomes a tab with its count. Contacts are suggested in the To/Cc fields and after `>` in the quick bar; `>luca` becomes the email of the contact "Luca …". A contact's page has their mails and "New mail"; recipients used but not in the address book are added with one click.

## Trash

Deleting moves to the trash: entries (with their subtasks), projects, items, documents, contacts and mail threads (with their mails written in Organizer). After each deletion "Undo" shows up. From the Trash you restore or delete for good; after 30 days (`TRASH_DAYS` variable) the elements disappear by themselves, files included. Writing the `@tag` or `#CODE` of something that is in the trash restores it.

## Inventory

Each item has its **code** (the one it is known by) and can have **alternative codes** (the supplier's, the manufacturer's, old names), added on its page under the code. An `#ALTERNATIVE` written in an entry leads to the same item, and filters, search and suggestions find them; suggestions always insert the main code. Each code belongs to one item only. Writing an alternative as the item's new code, it becomes the main one and the previous one stays among the alternatives.

Each item has a **status**: active, **being evaluated** (it is being tried), **outdated** (superseded) or **discarded** (evaluated and dropped), chosen on its page. In the lists and columns it shows as a dot (blue / orange / red) and at the top there are the status filters and "hide discarded".

Each item can have an optional **link** (product page, repo, wiki). The globe next to it opens the **page preview**: a small browser over the app, where the page's links open one after the other (back with ←, ⌘/Ctrl+click to open one in the browser). **Save as document** adds the page you are looking at to the item's documents, where you can leave notes on it (see Documents). In the view by category an item moves to another category by **dragging it** into the column (or into "New category").

**Colours**: projects and categories have an automatic colour, which can be changed (project page → Colour; category → click on the coloured dot in the view by category or on the item's page; "A" goes back to automatic).

An item's colour depends on its category, wherever it shows (lists, `#CODE` in the text, suggestions); without a category it is grey. You can filter by category or switch to the view **by category**, in columns on wide screens. In the composition and in the links to projects the code autocompletes; if it does not exist it is created.

Each item has code, description, category, firmware version, location, quantity and notes (pinout, flashing procedure…). Notes are written in **Markdown**: `# heading`, `**bold**`, `*italic*`, `- list`, `- [ ] to do`, `> warning`, `` `code` `` and blocks between ```` ``` ````; `#CODES` and `[[…]]` stay links. Markdown also works for the details of todos and journal, the notes of projects and contacts and the notes on documents; not for the text of mails, which goes out as it is. You upload documents to it (firmware, datasheets, schematics, footprints, manuals, photos) or external links. A firmware file with a version updates the Firmware field by itself, and for each file the sha256 is shown. "Composition" links products and boards; in the Inventory the **Trees** view (third button at the top right) draws them as a graph: each item that contains others with its components on the right, all the way down, and the number on the card collapses or reopens a branch. "Show the tree" on the item's page shows only that item's trees. A document is **moved** (with its notes) or **copied** (new file, without notes) to another item with the icon next to the name, from the viewer too; from the CLI `org doc mv` and `org doc cp`. At the bottom you find all the entries that mention that `#CODE`. If you rename a code, the references in the entries' text are updated.

### History, versions and releases

Every change to an item is kept by itself, with **who** made it and **when**: description, quantity, location, firmware, link, code and alternative codes, status, notes, components and documents, with the file each one had. Nothing to save by hand: it happens at every change (several edits of the same field by the same person within a few minutes count as one). **History & versions**, at the top of the item's page, opens a column on the right (the page stays beside it; Esc or × closes it): **New version**, the versions, the releases, and the **changes**, grouped by day, newest first. A click on a change opens it there: all it changed, a **note** anyone can write on it (why, what was tried, test results — shown in the timeline and in the project's activity), and the whole item as it was at that point (fields, components, documents with their files to download as they were, notes). **All the changes** / **Versions** filter it. A change with a note is never merged with the next one.

A document gets a **new revision** by dropping the new file on it (the row lights up), or with the ↑ next to its name: the same document (name, kind, notes) with another file; the previous file stays in the history. Several files dropped on a document are refused (the row turns red): one file at a time replaces it. Files dropped elsewhere in **Documents** are new documents, sent three at a time with a bar showing how far each one is. A firmware (or a document with a version) asks the new version, and the item's Firmware field follows it. The version field next to each document stays, for the file's own version.

When the item is as it should be, **New version** (in **History & versions**) gives its state a name, with a note. Names are **major.minor.patch**: the first one is `1.0.0`, then you choose the kind of change and the next name follows — **Patch** for a fix (`1.2.0` → `1.2.1`), **Minor** for a change that keeps the item compatible (`1.3.0`, the default), **Major** for a big one (`2.0.0`). The name can still be written by hand (`rev-B`); older names like `v2` count as `2.0.0`. **Version from here** names an earlier point. The version shows in the header of the item (with a dot when the item changed after it), on the trees and in the timeline.

An item with components is the top of a **tree** (a machine, a product). In the inventory's tree view (#), each tree has **Release** at its top left, with its last release next to it; a release freezes the tree: for each item of the tree you choose the version used (by default the state of now: where it changed a new minor version is made). The release keeps a copy of each item as it was, so it never changes afterwards, even when the items do or go to the trash; its page shows the tree with the version of each item and which ones **changed since**, and **Download (.zip)** gives a folder per item with its files as released and `release.txt` with the list. Files in a history or in a release are never deleted by emptying the trash. From the terminal: `org item history`, `org item version`, `org item versions`, `org release`, `org doc rev`.

## Workspaces and several people

A **workspace** is a separate set of data (projects, entries, inventory, contacts, documents) with its members. The same account can be in several workspaces with different roles: admin in one, member in another. You switch from the selector at the top of the sidebar (on a phone: Settings → Workspace and people); anyone can create a new one and becomes its admin.

- **Invites**: Settings → Workspace and people → **Create invite** (admins only) and you send the link. Whoever has no account signs up; whoever has one signs in with their credentials (or, if already signed in, presses "Join the workspace"). The link is valid 7 days, for one person.
- **Workspace admin**: invites, removes people, appoints other admins, renames or deletes the workspace, does backups and restores. A workspace always has at least one admin.
- **Private by default**: inside a workspace inventory and documents belong to everyone; todos, journal, mails, projects, contacts and notes on documents are seen only by their creator (and whoever has an entry assigned), until they share them with `+person`, `++person` (and assign it) or `+all`, or from "Visible to". The same for mail conversations (see Mail). This applies to admins too. Changes arrive in real time only to those in the same workspace.

**Bots**: an account for a program (an AI assistant like Claude, a script) that takes part in the workspace like a person: you mention it with `+claude`, assign it things, it answers in the chat; what it does shows with its name and a small **bot** mark, so it never looks done by you. A bot belongs to **one workspace**: an admin adds it in Settings → Workspace and people → **Add a bot**; it has no password, only a token that works there; the admins manage it (**New token** replaces a lost one, **Remove** deletes it with its token) and see everything it creates. Another workspace can have a bot with the same username: it is a different account, with its own token, permissions and memory. With the CLI a program acts as the bot through the variables shown with the token: `ORGANIZER_URL=… ORGANIZER_TOKEN=… org notifications`.

**A bot that answers by itself** (Claude Code on a computer of yours): `make agent` asks for the bot's token (paste it, it is not shown) and starts a service (macOS, at every login) that stays connected with it. When someone mentions the bot in the chat, writes in a channel with only the two of them, or mentions, assigns or shares an entry with it, the service hands the request to the bot's **engine**, Claude Code by default; the answer arrives in the same channel, or as an update on the entry (and a task done gets marked done). After a mention, the same person's next messages in that channel reach the bot without the tag, as long as they keep writing there: after 10 minutes without (`ORG_AGENT_FOLLOW_MINUTES`) the tag is needed again; it answers only those meant for it (not a remark to a colleague, nor a thanks). The bot sees only what is shared with it (`+claude`, assigned to it, `+all`), the inventory and the documents; what it may read and change is decided by its permissions (Settings → Permissions, like for a person; e.g. inventory read-only), checked by the server.

**Settings → Agents** (admins, and the people given **Manage the agents** in Settings → Permissions; the people given **Create their own bots** see and manage only theirs): add a bot, give it a new token or remove it, and for each one choose how its agent answers; it applies from its next answer. **Active / Paused**: paused, the bot answers nothing (the service stays on; **Pause all** for every bot). Whether the agent is **connected**, on which computer, with which version (it says so once a minute). **Engine**: **Claude Code** (the default: through the Agent Client Protocol with its ACP adapter, `npm install -g @agentclientprotocol/claude-agent-acp`; one program per bot that stays on, Organizer reached through `org mcp`) or **another ACP agent** with its command (`codex-acp`, `opencode acp`, `gemini --experimental-acp`…: it reaches Organizer through `org mcp` too, but its own tools follow its own settings, not the limits below). An engine program missing on that computer is marked. **Instructions**: a free text on who the bot is and how it behaves (its role, what it knows, its tone, what to avoid; Markdown, at most 4000 characters), given to Claude with each request: it wins over the default way of answering (short notes in the chat), never over the rules of the agent (permissions, folders, sandbox). **Folders**: the first is where it works, the others more folders it may read and write (absolute paths on the computer of the agent); none, a folder of its own. **Programs**: `org` always, then the ones you list (default `kicad-cli`, `python3`, `node`); one missing on that computer is marked. **Web** yes or no; the **MCP servers** to use among those set up there; Claude's **model** and **effort**; the **answers an hour**, the **minutes** it follows a conversation without the tag and the **messages in a row** it sends to other bots before a person writes. Its **name** shown can be changed there too (the username to mention with `+` stays). **Access**: what the bot sees of people's things, per person and per area (todos, journal, mail — also the received conversations —, projects, contacts, notes on documents), either **what they create** or **everything they see** (also what is shared with them or assigned to them: a personal companion). The admins and whoever manages the agents give it for anyone; whoever has a bot of their own, for their own things only. The person is notified, and sees in Settings → **Privacy** which bots see their things, how much and given by whom. Sharing a single thing with `+bot` works as for anyone. **Bots of one's own** (permission **Create their own bots**, given by the admins in Settings → Permissions): whoever makes one manages it, runs its agent on their own computer with their own Claude account, sees what it creates, and may give it access to their things; the admins see every bot and can change or remove it. The service itself is started on that computer (`make agent`, `make agent-on`): the server cannot start programs there.

The bots have a page of their own, **Agents** (in the sidebar under Chat; Settings → Agents leads there): the bots on the left, with who is connected and who is answering, and the chosen one on the right in tabs: **Tasks**, **Behaviour** (name, instructions, engine, model), **Tools** (folders, programs, web, MCP servers), **Permissions** (who may call it, approvals, access, limits), **Token**.

**Who may call it**: a new bot answers only its **owner** (whoever made it); in Permissions you choose **some people** too, or **everyone in the workspace**. The others may mention it, but it does not answer them. Bots made before this version answer everyone, as before.

**Scheduled tasks**: something the bot does by itself, explained with a prompt like a message ("every morning the todos of @lab due today, in two lines; if there are none, write nothing"), **at a time** on some days of the week or **every** so many minutes, hours or days. **New task** in the Tasks tab; each task shows when it runs next, how the last run went, **Run now**, on/off. It reports in your **private chat** with the bot (Chat → Private), or in a channel where the bot may write. The agent on the bot's computer decides when, with that computer's clock: if it is off at that time, a daily task missed by more than an hour waits for the next day. Paused bots and the answers-per-hour limit skip them.

Each bot works in a **folder** on that computer, which stays between requests: the first one chosen in Settings → **Agents** (an absolute path on the computer that runs the agent, applied from the next answer; it reads and writes only there and in the other folders given), otherwise one of its own (`~/.config/organizer/agents/.<bot>-ws<id>/work`, so one per workspace). There it keeps the documents it downloads (datasheet PDFs, photos, notes: it reads them, PDF included), the scripts it writes, the designs, and `memory.md`, its **memory**: what it learns that is worth keeping (who does what, where things are, decisions), read at every request and kept short; you can read and edit it. What it can run there: every `org` command and the programs chosen in Settings → Agents (by default `kicad-cli`, `python3` and `node` for its own scripts: calculations, conversions, checks), the tools of the MCP servers listed in `~/.config/organizer/agents/mcp.json` (same shape as Claude Code's `mcpServers`, e.g. SolidCraft for 3D parts), and the web (search and reading pages, to look up datasheets and standards). Claude Code's sandbox keeps the commands to that folder: no writes elsewhere, nothing of the home folder read, **no network**; so a script cannot install or download anything (`pip`, `npm`, `curl`, `wget` are blocked too): when it needs a library or a program the bot **asks in the chat** what and why, and stops; you install it on that computer and next time it is there. A file it makes for someone (a drawing, a model, a table) goes on the item with `org doc up`. The links written in a message (`[[topic:130]]`, `[[mail:7]]`, `[[voce:12]]`…) reach it with their name and the command that opens them (a whole topic: `org mail topic 130 --full`); one not shared with the bot is told as such, so it asks for it instead of searching. The CLI it runs is in agent mode: files only inside that folder, no editor, no other programs, no sign-in; the token is not in Claude's environment. The **Claude model and effort** of each bot are chosen in Settings → **Agents** (a bigger model and more effort answer better, more slowly and at a higher cost; applied from the next answer); for the bots without one the default is the service's, `make agent-on MODEL=sonnet EFFORT=high`, otherwise Claude Code's own (your personal Claude Code settings are not used). `make agent-log` shows the model each bot really uses. Organizer is reached through the `org` tool of `org mcp` (the command line as a list, no shell). Every other shell command asks, and the agent allows only one program of the list, alone (no `;`, `|`, `&&`, `$( )`, redirections) and not to install or download: Claude Code would otherwise run the commands it deems read-only without asking. What is refused shows among the steps. **Approvals**: what the bot may not do by itself it **asks**, with a card in the channel where it was asked (and in the panel of the connection dot, which turns amber): **Allow**, **Always allow** (from then on without asking; only who manages the agents, and it can be taken back in Settings → Agents) or **Deny**; whoever asked the bot is notified, and whoever manages the agents can answer too. Unanswered for 4 minutes it is a no. How much it asks is chosen per bot in Settings → Agents → **Approvals**: before every change in Organizer (reads, and its answers in the chat and on entries, never ask), before deleting and for programs not in the list (the default), or never (programs still in the sandbox; installing and downloading stay refused). While a bot answers, the channel shows it with **Stop**, which ends the answer (whoever asked it, or who manages the agents). **Conversations**: in a channel (or an entry) the bot keeps the conversation open while people keep writing: the next message reaches it with only what was written after its last answer, and it remembers what was said and done (also what never went into the chat, like a script's output). It starts again after its **minutes** without messages (Settings → Agents → Limits, default 30; 0 = each answer from scratch), with `/new` in the message, or when its settings change (model, folders, programs, instructions…).

**Chat commands**: typed at the start of a message, with suggestions after `/`: `/new +bot [text]` starts a new conversation with a bot (with only one bot in the channel the `+bot` can be left out), `/stop` stops the bots answering in the channel, `/mute` and `/unmute` the channel's notifications, `/help` the list. Except `/new`, they send nothing. It answers other bots only in the chat and at most a few messages in a row (**messages in a row to bots**, default 3, in Settings → Agents; 0 = it never answers them): then it waits until a person writes in that channel, so two bots cannot talk forever. It answers requests at most an hour old and at most 200 times an hour per bot (`make agent-on MAX=500` to change it); each answer may take up to 10 minutes. Several bots: `make agent` again with the other token. While it answers a ring turns around the connection dot at the top right; a click on it shows the steps (the commands it runs, the tools it calls and what it writes), to whoever asked and to the admins. `make agent-log` shows what it did, `make agent-off` stops it; each answer uses your Claude account. On Linux the sandbox needs `bubblewrap` and `socat` installed (not inside a Docker container: run the agent on the host or in a VM).

### Personal agents (Go server)

On the Go server the bots above become **personal agents** (the design: [design/AGENTS.md](design/AGENTS.md); the Node server keeps the bots). Every person makes their own agents and connects them from wherever they run (Claude Code, Codex, Qwen Code, Gemini CLI, a script) with the agent's token: Organizer does not run them, it is where they meet the work. **Agents** in the sidebar (under Chat):

- **On the left** your agents, each with where it runs and whether it is **connected** (its token used in the last 10 minutes), **working** (a ring: one of its tasks is running) or **paused** (it does nothing). **New agent**: a name, a username to mention it with `+name`, what it is for (your other agents read it, to know whom to delegate to) and where it runs; its token is shown once, in **Connect**. At the top, **Waiting for your answer**: what your agents asked your OK for (**Allow** this once, **Always**: that action no longer waits, **Deny**) and the links other people ask you to accept; the same cards are in the bell, and the number on Agents counts them. **All my tasks** is your whole board. Workspace admins also see **Workspace rules**.
- **Tasks**: your board, private (admins included), in **columns** by status (to do, doing, blocked, to review; done below; drag a card to change its status) or as a **list**. A task has a title, a description in Markdown (with `[[` links, like everywhere), one of your agents as assignee, a priority, a due date and, if it repeats, a **schedule** (at a time on some days, or every so many minutes, hours or days). Its page has the subtasks (an agent splits work and hands pieces to its siblings), the **comments** (the agents write their progress there), the **runs** with their steps and outcome, and **Run now**. Scheduled tasks and Run now are started by the desktop app on your computer, while it runs: with the computer off nothing starts, and a time missed is skipped (not made up later).
- **Permissions**: per area no access, read or write; never more than you can, nor more than the workspace rules (what is above them says why it does not apply). **Whose things**: everything you see, only what you created, or only its own. **Projects**: all, or only some (your todos, notes and mail in those projects' trees). **Tools**: all those its areas allow, or only some groups. **Ask me first**: every change, deleting, sharing, inventory quantities. **Pace**: requests per hour.
- **Talks with**: an agent always talks with you and with your other agents; with anybody else (a person, another person's agent, a channel) only through a **link** you open there, which works once the other side accepts (the person, the other agent's owner, a manager of the channel). Either side ends it.
- **Connect**: the token (**New token** replaces it; shown only once) and the configuration ready to paste for Claude Code, Codex, Qwen Code or Gemini CLI: Organizer is an MCP server at `/mcp`.
- **Activity**: every request of the agent with its outcome (done, refused, over its pace), kept 30 days.
- **Running them on your computer** (the desktop app): Settings → App → **Agents on this computer**. **Run on this
  computer** turns an agent on there (the app shows the command and asks you to allow it); from then on, while the app
  runs, the agent starts by itself when one of its tasks is due: at its scheduled time, with **Run now**, or when it
  is marked to start by itself. Choose its program (Claude Code, Codex, Qwen Code, Gemini CLI or a command of yours),
  its working folder and others, model and effort, the tools it may use besides Organizer's (none by default), and
  instructions for every run; the card says whether the program is installed, shows the run in progress with its
  steps (**Stop**) and the last runs. **Import the old settings** brings the folders, programs and model the 0.34
  bots had. The app makes a token for itself and one for each agent ("Organizer app on <computer>", next to the token
  of your own setup, which keeps working) and keeps them in the system's keychain; **Turn off on this computer**
  revokes them.

**Workspace rules** (its admins): whether agents may talk beyond their owner (only among their owner's, also with people, also with other people's agents), whether they may join channels, how many agents per person, and the highest level any agent has per area (e.g. Mail: no access for everyone). Lowering them suspends the links above them; raising them brings them back. Notifications about agents lead to the Agents page (`#/impostazioni/agenti`) or to a task (`#/agenti/task/ID`).

**Permissions**: in Settings → Permissions an admin chooses for each person (not admin) what they see and what they can change in each area: todos and journal, mail, projects, inventory, documents, contacts, chat. For each area: no access (the area disappears from the app), read or write. Linked areas adjust by themselves: giving write access to mail makes contacts, documents, inventory and projects at least readable. The server checks every request, so the permissions apply to the CLI and bots too. Permissions decide what can be done in the areas, they do not show what others do not share; incoming mail from Thunderbird always belongs only to whoever receives it. On top there is **Manage chat channels** (yes/no, no by default).

On the server: `accounts.db` holds accounts, sessions, workspaces and invites; each workspace has its own file (`organizer.db` the first one, `ws-<id>.db` the others). Updating from a version without workspaces, the existing installation becomes the "Main" workspace (name changeable with `WORKSPACE_NAME`) with the same users and roles.


**Access log** (whoever runs the instance, that is the admin of the first workspace): Settings → **Access and usage** lists who signed in and who tried, newest first: signed in and out (app and CLI), wrong password, unknown account, blocked after too many attempts, invite used or invalid, password changed or wrong current password, password reset from the terminal, tokens created, revoked or refused. Each line has the account, the address with its country (behind Cloudflare) and browser and system. At the top, the failed attempts of the last 24 hours and from how many addresses; **Failed only** filters them. After 10 wrong passwords for the same account from the same address, logins from there stop for 15 minutes and a notification arrives. Kept for a year. From the terminal: `make access` (`N=200` lines, `FAILED=1` only the failed ones).

**Usage per person** (same page, above): for the last 7, 30 or 90 days, for each account: active days, sections opened in the app and changes saved, per area (Agenda, Mail, Inventory, Documents, Chat…; changes made through a token count as "CLI and tokens"), a bar per day, last use and last login, the devices with their address and browser, the tokens with their last use, and "Involved": how many mentions, assignments, shares and chat messages reached each other person. Only numbers and times: what is read or written is never recorded. Everyone sees it written in Settings → Privacy and sharing.

**API requests** (same page): every request made with a token (CLI, bots, the Thunderbird extension) and every request without login (refused, to endpoints that do not exist, logins, invalid tokens), one line each with time, method and path, outcome, who (account and token, if any), address, program and duration. At the top the requests without login of the last 24 hours, the addresses and the paths asked most, and the tokens of the last 7 days with their errors; filters **With a token**, **Without login**, **Errors only**. The app's own requests are only counted per person (shown in "Who uses what"). The query and the bodies are never written. Kept 90 days; at most 60 lines a minute per address without login (the others are only counted). From the terminal: `make requests` (`ONLY=anon`, `token` or `errors`).
## Chat

Each workspace has a chat with **channels** (Chat in the sidebar; on a phone the icon at the top). #general belongs to everyone; the other channels have their own people, each one who reads or also writes. Admins and whoever has the "Manage chat channels" permission create and manage them. Messages take a light **Markdown**: new lines as they are, `**bold**`, `*italic*`, `~~struck~~`, `` `code` `` and blocks between ```` ``` ````, lines starting with `-` (or `1.`) for a list. In messages you link the app's things: `@project`, `#CODE`, `+person` and, typing `[[`, a document, an entry (todo, mail, note) or a contact, chosen from the suggestions. In the message they become links with the always up-to-date name. Each person has a small round avatar with their initials (bots have the bot's icon); a channel opened with unread messages shows a **New messages** line where they start; scrolled up, the arrow at the bottom right brings back to the latest ones. Settings → Appearance → **Messages** shows them in rows or in bubbles (yours on the right, the others' on the left), per device. The number on the badge is the unread messages of all channels; from the terminal `org chat -f` follows it live (`-c channel` for one channel, `org chat channels` for the list).

Under the channels, **Private**: a chat with each person of the workspace, one by one, and with your own bots. It is made the first time you open it and only the two of you see it, not even whoever manages the channels. A message there notifies the other one like a mention. Your bots write to you there: the results of their scheduled tasks arrive there, and elsewhere they write only where they are called.

## Notifications

The bell at the top gathers the notifications: mentions (+person in entries, updates, notes on documents and chat), entries assigned or shared, mails received (with the Thunderbird extension) and the channels' messages (in muted channels only the mentions). In Settings → Notifications they can also be turned on as **system notifications** on each device: they arrive with the app closed. With the app open a short **sound** plays (Settings → Notifications → Sound, on or off for each device). On iPhone/iPad they need the app installed on the Home Screen and iOS 16.4 or later; on Mac they work from Safari, from the app in the Dock and from Chrome. Notifications arrive in the language the person last used in the app. The notification keys (VAPID) are created by themselves in `/data/vapid.json` and end up in the backups; `PUSH_SUBJECT` (e.g. `mailto:you@example.com`) is optional.

## Offline

Without a network the app shows the last synced data read-only. You can create todos (Agenda) and notes (Journal): they stay queued ("queued offline") and until they go out they can be changed, marked done or deleted. When the network comes back they go out by themselves; each one has an identifier, so an interrupted and repeated send creates no duplicates. The rest (mail, projects, inventory, changes to existing entries) waits for the network: this way there are no conflicts with other people's changes.

## Feedback

"Feedback" next to What's new (on a phone in Settings → App and help) sends a bug or an idea with text and screenshots. Whoever runs the instance (the admins of the first workspace) reviews them on the Feedback page; from the terminal `make feedback` exports them to `feedback/` (one folder per feedback with `feedback.md` and the images; `ALL=1` also the resolved ones). The images are in `/data/feedback` and end up in the backups.

## Organizer tour

At the first entry the app asks whether to take the tour (it can be taken again from Settings → App and help). The tour opens a **test workspace** of your own, with fake content (projects, inventory, a PDF and a 3D model with notes, mails, chat; Anna and Luca exist only there and receive nothing), in your language, and shows the parts of the app one at a time on the real app: you can write in it and try things. At the end it is deleted with one click and you go back to your own workspace, or you keep it (in the workspace menu it is marked "test") and delete it later from the same Settings section.

## Terminal (CLI) and API

`org` is the CLI: a separate executable (`cli/` folder, needs Node 22) to do from the terminal almost everything done in the app: write and reorganise entries, projects and inventory, upload and download documents, prepare mails with attachments. It speaks English, or Italian with `ORG_LANG=it`.

```bash
make cli                          # installs the org command
org login http://localhost:8080   # user and password, once
org add 'flash fw #SCH-042 @rover !fri'
org ls -p rover
org doc up SCH-042 fw_2.4.0.bin -V 2.4.0
```

Full guide in [cli/README.md](../cli/README.md). The CLI uses the public API, the same one for bots and scripts: they authenticate with a **token** created in Settings → *CLI and tokens* (or by `org login`). Endpoints and examples in [docs/API.md](API.md).

Settings → *CLI and tokens* → **Terminal (CLI)** shows on which computers the CLI is signed in, with its version (an older one than the app is marked) and last use; ✕ disconnects it. **Connect a computer** gives the `org login … --token …` command to paste in that computer's terminal, without typing the password there. The API tokens below can be bound to one workspace.

## Phone and other computers

The app listens only on the computer that hosts it (`http://localhost:8080`): no open ports, not even on the local network. From any other device, at home or outside, you reach it with your own domain through **Cloudflare Tunnel** (free): valid HTTPS, installation as an app on the phone and offline mode.

```bash
make tunnel        # after putting TUNNEL_TOKEN in the .env file
make tunnel-status
make tunnel-off
```

The step-by-step setup (domain on Cloudflare, tunnel, phone, security, moving to a Raspberry Pi) is in [docs/DEPLOY.md](DEPLOY.md). To open the app on the local network again without the tunnel: `APP_BIND=0.0.0.0` in `.env`.

Installation: iPhone → Safari → Share → "Add to Home Screen". Android → Chrome → "Install app". Mac → Safari "Add to Dock" or Chrome. Linux → Chrome/Chromium.

**Native app** (macOS, Linux, Windows, Android): the same interface, taken from your server at every start (it updates with it), plus whole folders uploaded with their subfolders (the **Folder** button and dropping folders, in Connected folders), the computer's own connected folders without `org` (desktop: Settings → App → *This computer shares folders*), system notifications while the app runs (also with its window closed on Mac), links to other sites in the browser. At the first start it asks for the server's address; **Server → Change server…** (on a phone Settings → App and help) switches between servers. How to build it: [native/README.md](../native/README.md).

Download it from the repository's **Releases** page (macOS: the `.dmg`, the first time right click → Open; Linux: the AppImage, `.deb` or `.rpm`; Windows: the `-setup.exe`; Android: the `.apk`). It updates itself: when a new version is out a window inside the app shows what's new, with **Update** (it downloads, checks and restarts; on Android the system installer asks to confirm) or **Later**. Settings → App → **Updates**: *stable* (the default) or *preview* (the release candidates too), and **Check now**. If the server needs a newer app it says *update required*. On a server with approved devices the app is a device like a browser: the first time it shows a code to approve from Settings → Devices on another device of yours (or `organizer devices approve CODE USER` on the server); the approval is kept in the system's keychain.

**Approved devices** (Go server; the design: [design/DEVICES.md](design/DEVICES.md)): a server reachable from the internet answers only the devices its people approved, so a stolen password alone gets nowhere. A new browser, app or phone opening Organizer shows a **code** (`4F7K-9QX2`); on a device of yours already approved, **Settings → Devices → Add a device** and type it (if you signed in more than 10 minutes ago it asks your password too). Then the new device asks to sign in. An invite link approves the device it is opened on. In **Settings → Devices** each device has its name, platform, when it was last seen, the country and the tokens made from it (CLI, scripts, agents); **Rename**, **Revoke** (its sessions end and its tokens stop at once; revoking the device in use signs you out there). Workspace admins see their people's devices, approve a code for whoever lost every device and give the OK to those waiting; whoever runs the server turns approved devices on or off (turning them on lists first who has no approved device yet) and may ask that every new device also gets an admin's OK. On for a new server; `DEVICES=off` in the server's environment turns them off (a server reachable only at home).

## Hosting on a server

On a VPS with a domain pointing to the server:
```bash
SITE_ADDRESS=todo.example.com CADDY_TLS="tls you@example.com" docker compose --profile https up -d
```
Caddy gets the Let's Encrypt certificate by itself. The app's port stays bound to `127.0.0.1` (`APP_BIND`), so only Caddy reaches it.

## Exporting and importing your own data

Anyone, not only admins: Settings → *Your data* (*Backup and data* for admins).

- **Export my data** downloads a `.zip`: inside `organizer-export.json` (readable) and in `files/` the actual files. It contains all the workspace's inventory and documents (they belong to everyone) and what you created: todos, journal, written mails, projects, contacts, notes on documents, your mail. Other people's private things and the chat no. Only the areas you can read.
- **Import data…** adds an export to the workspace you are in, even on another server, **without overwriting anything**: an item with the same code (or alternative) stays as it is and only gets the documents it lacks; a project with the same tag and a contact with the same email are merged with the existing ones. Everything that arrives becomes yours. The areas where you cannot write are skipped (the summary says so). The `[[…]]` links in the texts point to the new things; those to things not exported become their name in plain text.

## Backup

- Database only: Settings → Backup and data (admin) → **Download backup** (`.db` file). It contains the whole workspace, the members' private things too: to move only your own things there is the export above.
- Restore from the browser: same panel → **Restore from backup…** with a `.db` file, even from an earlier version of the app (it gets updated). Before overwriting, the server saves a copy of the current database (`pre-restore-*.db` in the volume, it keeps the last 3); afterwards, everyone signs in again with the backup's credentials. Uploaded files are not in the `.db`: if they are missing, the restore says so.
- Everything (database + uploaded files): `make backup` creates `backups/organizer-YYYYMMDD-HHMMSS.tgz` (or in the folder given with `ORGANIZER_BACKUPS=/path` in `.env`, e.g. a folder next to the data: the manual, automatic and protected backups all go there)
  (it stops the app for a few seconds so the SQLite copy is consistent).
- Restore: `make restore FILE=backups/organizer-....tgz`.
- **Automatic backups**: `make backup-schedule` makes one at 01:00 and one at 13:00 (on macOS with launchd: a time missed while the Mac sleeps is made up when it wakes; elsewhere it prints the line for `crontab`). They go in `backups/organizer-auto-….tgz`, on the computer and not in Docker, so they survive a Docker reset; only the 2 most recent are kept, the manual ones are never touched. The app is not stopped: the databases are copied with SQLite's `VACUUM INTO`, consistent even while someone writes. A backup less than half the size of the largest automatic one (an empty database after a reset, say) removes nothing, so the good copies stay. `make backup-auto` makes one now, `make backup-log` shows how the last ones went, `make backup-unschedule` turns them off. They restore like the others: `make restore FILE=backups/organizer-auto-….tgz`.
- **Data outside Docker**: by default the data is in a Docker volume, inside Docker Desktop's virtual disk: resetting or cleaning Docker Desktop (`docker system prune --volumes`, "Reset to factory defaults") deletes it. With `ORGANIZER_DATA=/path/organizer-data/data` in `.env` the app uses a folder of the computer instead, which Docker does not touch. The folder must be among Docker Desktop's shared folders (Settings → Resources → File sharing; `/Volumes` is there by default, so an external disk works) and must be on APFS or HFS+. To move the data there: `make backup`, `docker compose stop app`, copy the volume into the folder (`docker run --rm -v organizer_organizer-data:/from:ro -v /path/organizer-data/data:/to alpine cp -a /from/. /to/`), add the line to `.env`, `make up`. The old volume stays until you remove it (`docker volume rm organizer_organizer-data`). If the folder is missing (disk not connected) `make up` refuses to start, so the app never starts with empty data.
- **Locks against deleting by mistake** (macOS): `make protect` locks the folder that holds the data, every backup and `.env` (like "Locked" in Finder → Get Info): the Finder refuses to trash them, `rm` and `mv` answer "Operation not permitted". The app keeps writing (the lock is on the folder above the data, not on the database). New backups are locked by themselves, and the automatic rotation unlocks only the ones it removes. No password: `make unprotect` removes the locks (to change `.env`, for example). A `rm -rf` on the folder above could still empty the data folder: the locks guard against the Finder and single deletions, the backups against the rest.

## Maintenance

```bash
make users
make workspaces
make reset-password NAME=marco
make make-admin NAME=marco WS=2
make invite WS=2
```

Variables: `APP_PORT` (published port, default 8080), `APP_BIND` (default `127.0.0.1`), `MAX_UPLOAD_MB` (default 200), `TRASH_DAYS` (default 30), `ORG_LANG` (language of the server's own command-line messages), `REMOTE_ALLOW_LAN=1` (the server also loads links to the local network for the previews of PDFs and web pages: only if everyone who uses the instance may reach those machines).

## Structure

```
server/       HTTP, REST API, authentication, SSE (Node, standard modules only)
  db.js       SQLite schema and migrations (PRAGMA user_version)
  i18n.js     server-side translations (locales/it.js)
  demo.js     demo data (make demo / make seed)
  mail.js     attachments, .eml and package for the Thunderbird helper
  thunderbird.js  bridge with the Thunderbird extension (queue, sent, replies, conversations)
  contacts.js address book
  trash.js    trash and automatic cleanup
  backup.js   restore of a .db backup from the browser
  tokens.js   API tokens for the CLI and external programs
  chat.js     workspace chat
  folders.js  connected folders: requests to the computer that has them (cli/lib/foldershare.js answers)
public/       PWA without a build: HTML, CSS, ES modules
  js/i18n.js  interface language; js/locales/it/ the Italian texts
  js/parse.js quick bar parser, shared with the server
cli/          the `org` CLI (standalone executable, uses only the public API)
docs/API.md   API for CLI, bots and scripts
CHANGELOG.md  what's new in each version
test/         node --test; the HTTP tests are the server's contract (test/README.md)
tools/        icon generator, Thunderbird helper (organizer-mail.sh) and its installer
thunderbird/  Organizer extension for Thunderbird (downloaded from Settings), _locales en/it
public/vendor/pdfjs  PDF.js 6.4.299 (Apache-2.0), only the files the viewer needs
public/vendor/three  three.js 0.186.1 (MIT) and its addons for STL, 3MF and view rotation
public/vendor/occt   occt-import-js 0.0.23 (LGPL-2.1, OpenCascade) to read STEP files, in a worker
public/vendor/dxf-parser  dxf-parser 1.1.2 (MIT) to read DXF files
```

Data: `/data/organizer.db` (SQLite, WAL) and `/data/uploads/` in the `organizer-data` volume.

Security: passwords with scrypt, sessions in HttpOnly cookies (tokens stored as hashes), CSRF protection through a required header, login attempts limit, access log, downloaded files served with `nosniff` and a sandbox CSP.

## Translating

The code and its texts are in English; each other language is a catalog that maps the English text to the translation: `public/js/locales/<lang>/` (app), `server/locales/<lang>.js` (server errors, notifications, tour), `cli/lib/locales/<lang>.js` (CLI), `thunderbird/_locales/<lang>/messages.json` (extension). Texts with placeholders keep them as they are (`{name}`); a text that means different things in different places carries a context after `||` (`'Open||project status'`), shown only in the catalog.
