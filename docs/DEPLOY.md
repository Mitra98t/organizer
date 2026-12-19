# Access from outside (and moving to a Raspberry Pi)

Goal: reach Organizer from anywhere with your own domain (e.g. `https://organizer.example.com`), with valid HTTPS and **no open ports**: neither on the router nor on the local network.

How it works: the app listens only on the computer that hosts it (`127.0.0.1:8080`). Next to it runs `cloudflared` (the `tunnel` service in `docker-compose.yml`), which opens an **outgoing** connection to Cloudflare; requests for your domain reach Cloudflare and go through that connection. From the internet your address is not visible and there is nothing listening to reach. Cloudflare manages the HTTPS certificate.

It works the same on a Mac today and on a Raspberry Pi tomorrow: only the place where Docker runs changes.

## 0. The app in Docker

The app is one Go program (`go/`) with the web app it serves (`public/`): the `Dockerfile` compiles it and puts it in a
small Alpine image with the app's files and `VERSION`; `docker-compose.yml` runs it as the service `app`, with the data
in `/data` (the Docker volume, or a folder of the host: `ORGANIZER_DATA=/path` in `.env`).

```bash
make up              # builds the image and starts it: http://localhost:8080
make up PREBUILT=1   # the same, with the binary compiled on this computer (needs Go): for a Docker whose disk has no room for the Go toolchain
make users           # a maintenance command, run inside the container (/app/organizer users); make help lists them
```

Without Docker: `make go-build` (or `cd go && go build -o bin/organizer ./cmd/organizer`), then
`DATA_DIR=/path/to/data PORT=8080 go/bin/organizer`; the binary finds `public/` next to it or above it
(`ORGANIZER_ROOT` to say where). Its settings are environment variables (`go/internal/config`).

## 1. The domain on Cloudflare (once)

1. Create a free account on cloudflare.com.
2. **Add a domain** → your domain → **Free** plan.
3. Cloudflare shows you two nameservers: set them in the dashboard of the registrar where you bought the domain (instead of the current ones). If the domain already has records (website, mail), Cloudflare imports them: check they are all there before changing the nameservers.
4. Wait until Cloudflare says the domain is **active** (usually minutes, sometimes a few hours).

## 2. The tunnel

1. Cloudflare dashboard → **Zero Trust** → **Networks** → **Tunnels** → **Create a tunnel** → type **Cloudflared** → a name, e.g. `organizer`.
2. On the installation page pick **Docker**: the command it shows contains `--token …`. Copy only the token (the long string after `--token`).
3. In the project folder, on the computer that hosts the app, create (or open) the `.env` file and add a line:

   ```
   TUNNEL_TOKEN=the-copied-token
   ```

   `.env` is excluded from git: the token does not end up in the repository. The token lets whoever has it run your tunnel: keep it like a password.

   On a **Mac** add `TUNNEL_PROTOCOL=http2` too: Docker Desktop carries UDP badly, and with the default protocol (QUIC, over UDP) the tunnel stops answering after a while (the site times out while it works at localhost). On Linux and on the Raspberry Pi it is not needed.
4. Start the tunnel:

   ```bash
   make tunnel
   ```

   Lines saying "Registered tunnel connection" must show up in the log. In the dashboard the tunnel becomes **Healthy**.
5. Still in the tunnel → **Public Hostname** → **Add a public hostname**:
   - Subdomain: `organizer` (or whatever you prefer); Domain: your domain
   - Service: **HTTP**, URL: `app:8080`

   (`app` is the name of the app's container in the Docker network: the tunnel reaches it from inside.)
6. Open `https://organizer.example.com`: it is Organizer, with the padlock.

7. **Browser cache**: Cloudflare → your domain → *Caching* → *Configuration* → **Browser Cache TTL** → *Respect Existing Headers*. Otherwise Cloudflare tells the browser to keep JS and CSS for 4 hours, and after an update the first opening would use the old code (the installed app checks again by itself anyway).

Useful commands: `make tunnel-status` (status and log), `make tunnel-off` (turns off access from outside), `make info`.

## 3. Afterwards

- **Phone**: open the new address, sign in and install the app (iPhone: Safari → Share → "Add to Home Screen"; Android: Chrome → "Install app"). If you had installed it from another address (e.g. a Tailscale one), remove it and install this one.
- **Desktop app**: on first start it asks for the server: give it the new address (Settings → App → Change server if it had another one).
- **Thunderbird**: the extension downloaded from the new address is already set up for it; the old helper works by itself with the address you open the app from.
- **At home**: from the phone on Wi-Fi you use the domain address too. The app is no longer reachable at `http://COMPUTER-IP:8080`; if you need it, `APP_BIND=0.0.0.0` in `.env` and `make up` open it on the local network again (it is an open port on the LAN).

## A Mac as the server

- The app is reachable only while the Mac is on and **not asleep**: System Settings → Battery / Energy → prevent automatic sleep (with the power adapter connected), or keep `caffeinate -s` open in a terminal.
- Docker Desktop must start by itself: Docker settings → *Start Docker Desktop when you sign in*. Tunnel and app restart by themselves with Docker.
- Cloudflare limit (Free plan): a single upload goes through up to 100 MB. Bigger files can be uploaded from the host itself at `http://localhost:8080`.

## Security: what protects what

- **No open ports**: the tunnel is outgoing; the app listens only on `127.0.0.1`.
- **HTTPS** always, with Cloudflare's certificate; the browser remembers to use only HTTPS (HSTS).
- **Access to the app**: user and password (scrypt), sign-up only with an invite, a limit of 10 wrong attempts every 15 minutes per address and user (behind the tunnel the real address counts, from `CF-Connecting-IP`). Every login, failed attempt, block and token is written in the **access log** (Settings → Access for whoever runs the instance, `make access` from the terminal), with address, country (`CF-IPCountry`) and browser; a block sends a notification. Sessions with `HttpOnly`, `Secure`, `SameSite=Lax` cookies; revocable API tokens; permissions per area.
- **Extra (optional)**: Cloudflare **Access** (Zero Trust → Access → Applications) puts a second sign-in in front of the app (code by email, Google…). Careful: it also blocks scripts, agents (MCP), the desktop app's folders and the Thunderbird extension, which use the API with their tokens without going through that page; if you turn it on, create a rule that lets `/api/` through or use Cloudflare service tokens for those programs.
- **Before exposing a new installation** (e.g. the Raspberry Pi): bring the data over first (section below). On an empty installation the first-start page creates the admin for whoever arrives first.

## Backup

The disk of the computer that hosts the app is the only copy of the data: run `make backup` regularly (it creates `backups/organizer-….tgz` with the database and the files) and copy those archives somewhere else (another disk, a cloud).

## Later: moving to a Raspberry Pi

1. Raspberry Pi 4/5 (4 GB are enough), official power supply, external disk (better an SSD), network cable. Raspberry Pi OS Lite 64-bit written with Raspberry Pi Imager, SSH on.
2. On the Raspberry Pi: Docker, the disk mounted at boot (e.g. `/mnt/organizer`) with the app's data on it, the project from GitHub.
3. The move: `make backup` on the old host → copy the archive to the Raspberry Pi → `make restore FILE=…` there → try it locally.
4. The same `.env` with the same `TUNNEL_TOKEN` on the Raspberry Pi, `make tunnel` there and `make tunnel-off` on the old host: the domain moves to the Raspberry Pi without touching Cloudflare.

## Releases of the app

The native app (`native/`) is built and published by GitHub Actions (`.github/workflows/release.yml`) when a tag `vX.Y.Z` or `vX.Y.Z-rc.N` is pushed: macOS (universal dmg), Linux (AppImage, deb, rpm), Windows (NSIS installer) and Android (APK), on the repository's Releases page. The installed apps find the new version by themselves (stable channel: only tags without `-rc`; preview channel: all of them) and offer to update. The design: [design/UPDATES.md](design/UPDATES.md).

**Once: the secrets.** GitHub → the repository → Settings → Secrets and variables → Actions → New repository secret:

| secret | value |
|---|---|
| `TAURI_SIGNING_PRIVATE_KEY` | the content of `~/.organizer-keys/updater.key` (the updater's private key; its public key is in `native/src-tauri/tauri.conf.json`) |
| `TAURI_SIGNING_PRIVATE_KEY_PASSWORD` | the content of `~/.organizer-keys/updater.password` |
| `ANDROID_KEYSTORE_BASE64` | the app's Android keystore in base64: `base64 -i ~/.organizer-keys/android-release.p12 \| pbcopy` |
| `ANDROID_KEYSTORE_PASSWORD` | its password (`~/.organizer-keys/android-release.password`) |
| `ANDROID_KEY_ALIAS` | `organizer` |
| `ANDROID_KEY_PASSWORD` | the same password (optional: the keystore's when missing) |
| `MACOS_CERTIFICATE_BASE64` | the app's macOS signing certificate (self-signed) in base64: `base64 -i ~/.organizer-keys/macos-signing.p12 \| pbcopy` |
| `MACOS_CERTIFICATE_PASSWORD` | its password (`~/.organizer-keys/macos-signing.password`) |

Keep a copy of `~/.organizer-keys/` somewhere safe (a password manager, an encrypted disk): **without the updater key no installed app accepts an update any more** (a new key means installing the apps again by hand). The Android keystore must stay the same for the same reason: an APK signed by another key does not install over the app. The macOS certificate too: an app signed by another one is a different app for the keychain, which asks again for everything the app keeps there. Without these secrets the workflow stops with a message instead of publishing apps that cannot update.

**Every release.**

1. The version: `cd go && go run ./cmd/release-tool set-version X.Y.Z` writes it in `VERSION` (the one source: the server, the tests and the release read it) and in its copies in the native app (`tauri.conf.json`, `Cargo.toml`, `Cargo.lock`: Tauri and Cargo take only a literal; `go test` and the app's build fail when a copy differs). Then its section `## X.Y.Z — date` in CHANGELOG.md (the release's notes and the "what's new" of the app's update dialog). Commit.
2. `git tag vX.Y.Z && git push origin vX.Y.Z` (or `vX.Y.Z-rc.N`).
3. Actions → *Release*: it checks the tag against VERSION (and the copies, and the changelog's section: `release-tool check`), builds the four platforms, publishes the release (a prerelease for `-rc`) and replaces the manifests in the release **updater** (`latest-preview.json` at every tag, `latest.json` only for stable ones). That release is a prerelease that only holds the manifests: don't delete it.

The server says which apps it still works with: `MIN_APP` in `go/internal/tokens/tokens.go` (`minApp` of `/api/info`). Raise it only when the server needs something new from the app's native part: older apps then say *update required*. Every push also runs `.github/workflows/ci.yml` (go vet and go test, the HTTP contract against the Go binary included; clippy and the app's unit tests).
