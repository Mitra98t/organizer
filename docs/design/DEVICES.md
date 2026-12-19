# Approved devices — design

Status: decided 2026-12-18, for the Go server (`native` branch). Goal: a server exposed on the internet (Cloudflare
Tunnel) answers only the devices its people approved; a stolen password alone gets nowhere, and an unknown device
reaches almost nothing of the server.

## The rule

Every request with a session must come from an **approved device**. A device that is not approved reaches only:
the app's static files, the *device not approved* page, and the pairing endpoints below. No login, no setup (after the
first account), no invite page, no API. API tokens are separate credentials (below).

The instance can switch it off (`DEVICES=off` in the environment, for a server reachable only at home); default on
for new instances, off for existing ones until the admin turns it on from the app (with a warning listing the people
who have no approved device yet).

## Device identity

- First contact: the client calls `POST /api/devices/hello` `{name, platform}` and gets a **device secret** (32 random
  bytes, base64url) and a **pairing code** (8 characters, unambiguous alphabet, shown as `4F7K-9QX2`, valid
  15 minutes, renewable). The server stores only `sha256(secret)`.
- The secret travels in an `HttpOnly; Secure; SameSite=Strict` cookie `dev` (browser and the Tauri webview: the UI is
  same-origin with the API) — never readable by the page's JavaScript. The native apps also keep it in the system
  keychain (macOS Keychain, Android Keystore-encrypted storage, Secret Service on Linux) and put the cookie back if
  the webview loses it.
- Table `devices` in `accounts.db`: `id, secret_hash, user_id (null while pending), name, platform, status
  (pending|approved|revoked), code_hash, code_expires, approved_by, approved_at, created_at, last_seen, last_ip,
  last_country`.

## Approving

1. **By its person, from a device of theirs already approved** (the normal way, like adding a device to Signal):
   Settings → Devices → **Add a device** → type the code shown on the new one → it becomes theirs and approved; the
   new device then shows the login. The approving device must have signed in within the last 10 minutes (else it asks
   the password again).
2. **Invite**: an invite link opened on a pending device approves that device for the new account when it registers
   (the invite is the trust; it is single-use and expires as today).
3. **Admin**: Settings → Devices (admin view) → **Approve a code for…** a person: for whoever lost every device. The
   person is notified on their other devices, if any.
4. **First account** (`/api/setup`): the device that creates it is approved.

Workspace admins cannot see or approve devices of people outside their workspaces; the instance owner (whoever runs
it: `isOwner`) can for everyone. Option for the instance owner: **every new device also needs an admin's OK** (off by
default).

## Living with it

- Settings → Devices: each device with name, platform, last seen, approximate place (country from Cloudflare's
  `CF-IPCountry` header when present), the tokens created from it; **Rename**, **Revoke** (its sessions end at once
  and its tokens stop working). Revoking the device in use asks for confirmation.
- Security notifications (like today's): a device added, a device revoked, many pairing attempts with wrong codes.
- Throttling: pairing codes are tried at most 5 times per device and per IP per 15 minutes; `hello` is rate-limited
  per IP. Access log events: `device_hello`, `device_paired`, `device_refused`, `device_revoked`.

## Tokens, scripts, agents

An API token (scripts, MCP agents, the desktop app) is created only from an approved device and remembers it (`api_tokens.device_id`).
The token is the credential: it works without a device cookie, from anywhere, but it is listed under the device that
made it and **dies when that device is revoked**. Existing tokens: attached to the first approved device of their
person when the feature is turned on.

## Not now

Cloudflare-side layers (country block, mTLS client certificates) — possible later, independent of this.
