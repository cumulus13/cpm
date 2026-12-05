# Architecture

Single `package main`, stdlib plus three SQL drivers (`modernc.org/sqlite`, `lib/pq`, `go-sql-driver/mysql`).

- `pathjoin.go` path rules and style rendering (pure string logic, cross-OS)
- `clip.go` clipboard backends + OSC 52 fallback
- `store.go` `database/sql` layer; `?` placeholders rebound for PostgreSQL; timestamps are unix seconds
- `auth.go` PBKDF2-HMAC-SHA256 (100k iterations, own implementation checked against RFC 7914 vectors), token hashing
- `server.go` HTTP API, embedded `web/index.html`, ingest queue (buffered channel + worker: store, then Growl),
  hourly retention pruner, 5 s stats cache, login throttling
- `growl.go` minimal GNTP 1.0 client; `client.go` API client; `tui.go` terminal client

Tokens (API and sessions) are stored as SHA-256 hashes. Pinned entries are exempt from pruning.
Not implemented: GNTP encryption/passwords, per-user data separation (all users share one history).

## 👤 Author
        
[Hadi Cahyadi](mailto:cumulus13@gmail.com)
    

[![Buy Me a Coffee](https://www.buymeacoffee.com/assets/img/custom_images/orange_img.png)](https://www.buymeacoffee.com/cumulus13)

[![Donate via Ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/cumulus13)
 
[Support me on Patreon](https://www.patreon.com/cumulus13)