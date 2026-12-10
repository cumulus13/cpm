# Clipboard sync between devices

```
 laptop ──┐                         ┌── phone (future app)
 desktop ─┼── wss (WebSocket/TLS) ──┤        cpm server ── SQLite | PostgreSQL | MySQL/MariaDB
 termux ──┘                         └── web UI / TUI
```

Every device runs `cpm sync` (or the tray build in client mode). A copy on one device is stored on the server
(history, search, retention) and pushed live to the other devices, which put it on their clipboard.

## Setup

On the server (any machine reachable by your devices):

```sh
cpm tls init --host my.server.example,203.0.113.7     # self-signed cert; prints its sha256 fingerprint
cpm config set server.listen 0.0.0.0:8787
cpm serve                                             # or install the service, see SERVICE.md
cpm token new laptop                                  # one token per device (revoke in the web UI)
```

On each device:

```sh
cpm config set remote.url https://my.server.example:8787
cpm config set remote.token cpm_...
cpm config set remote.tls_fingerprint <fingerprint from tls init>   # not needed with a CA-signed certificate
cpm sync                                              # foreground; autostart: cpm autostart enable --sync
```

With `remote.url` set, `cpm-tray` runs as a sync client (menu: Open web UI, apply on/off, Quit) instead of starting a server.

Options: `sync.apply_remote` (default `true`; `cpm sync --no-apply` = send only), `sync.device` (default: hostname),
`sync.max_bytes` (larger items are not applied). Text only. What is on the clipboard when `cpm sync` starts is not sent.

## Why WebSocket over TLS

| Option | Verdict |
|---|---|
| **WebSocket (wss)** | chosen: one persistent, bidirectional connection over port 443/any HTTPS port; passes proxies, firewalls, CDNs and reverse proxies; native in browsers, Android, iOS; clipboard items are tiny so connection setup, not throughput, matters, and a persistent socket removes it |
| REST (`/api/sync`) | also provided: catch-up, polling, mobile background wake-ups, scripts |
| QUIC / HTTP/3 | not needed: no measurable gain for tiny messages, UDP is often blocked on corporate/hotel networks, large dependency. A reverse proxy (Caddy, nginx) can already speak HTTP/3 to clients in front of cpm |
| Raw TCP / UDP | custom framing, no proxy support, UDP is unreliable (lost copies); both worse for "no obstacles" |

## Security model

- TLS 1.2+ ; `cpm serve` refuses a non-loopback listener without TLS unless `server.allow_plain_http=true` (reverse proxy).
- Authentication: one API token per device (hashed in the DB). Tokens travel in the `Authorization` header; `?token=` on the WebSocket URL exists for clients that cannot set headers but ends up in proxy logs.
- Self-signed servers: pin the certificate with `remote.tls_fingerprint` (exact certificate, no CA needed) or trust a CA with `remote.ca_file`.
- Anything a device copies is sent to your server and applied to every device with `apply_remote=true`. A compromised token can therefore overwrite your clipboard. Use one token per device and revoke lost ones; use `--no-apply` where you do not want that. Monitor `ignore_regex` applies to what is sent.
- Not provided: end-to-end encryption between devices (the server sees the clipboard text), per-user separation (all tokens share one history).

## WebSocket protocol

`GET /api/ws?since=<rev>&device=<name>` with `Authorization: Bearer <token>`. JSON text frames, all of this shape (unused fields omitted):

```json
{"type":"...","id":"...","entries":[],"entry":{},"live":false,"cursor":0,"accepted":0,"uids":[],"server":"","error":""}
```

Server → client

| type | meaning |
|---|---|
| `hello` | `cursor` = current head revision, `server` = version |
| `entry` | `entry` = an entry that changed (new, pinned/unpinned, or deleted tombstone). `live:false` = replay of what happened after `since`, `live:true` = just happened |
| `ack` | answer to `push` with the same `id`; `uids` = processed entries, `cursor` = head revision |
| `pong`, `error` | |

Client → server

| type | meaning |
|---|---|
| `push` | `entries` (≤500, ≤1 MiB text each); idempotent per `uid` |
| `ping` | answered with `pong` (WebSocket ping/pong frames are also used; the server pings every 25 s, a connection silent for 70 s is dropped) |

Rules: a device with no cursor (`since=0`) starts from "now"; get history with `GET /api/sync`. Replayed entries
(`live:false`) must not be applied to the clipboard. Ignore entries whose `device` is your own. Remember the highest
`rev` you have seen and reconnect with it. Reconnect with exponential backoff and resend un-acked pushes.

## Entry

```json
{"id":42,"uid":"3f9c…","text":"…","kind":"clip","source":"monitor","device":"laptop","host":"laptop","os":"linux",
 "pinned":false,"deleted":false,"rev":1337,"created_at":1765000000}
```

`uid` is chosen by the creating device (16 random bytes as hex, ≤32 chars) and is the identity across devices.
`rev` is a server-wide counter bumped on every change; it is the sync cursor. `text` is immutable. `deleted` entries are
tombstones with empty text. Merge rules on push: unknown `uid` → insert; known → only `pinned` and `deleted` change
(deletion is sticky); a `created_at` more than 5 minutes in the future is replaced by the server time.

## Building a mobile app

1. Pair: show a token (web UI → API tokens, or `cpm token new phone`) and the server URL; store both in the secure keystore.
2. Foreground: open the WebSocket, send `push` for the device's own copies, apply `live:true` entries.
3. Background: mobile OSes suspend sockets and block background clipboard reads. Use `GET /api/sync?since=<cursor>` when the app wakes
   (and `POST /api/sync` to upload shared text, e.g. from a share sheet). Push notifications (FCM/APNs) are not implemented server-side.
4. History/search: `GET /api/entries` (see API.md).

## Limits and notes

- Text only (no images or files). Items over `monitor.max_bytes`/`sync.max_bytes` are skipped.
- The server's Growl notification fires for items arriving from devices; each device may also run its own Growl.
- CLI copies on a device running `cpm sync` are picked up by its clipboard monitor, so they are shared too.
- The server's hub notices writes from other processes within ~1 s (database poll); writes through the server are delivered immediately.
