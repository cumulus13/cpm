# REST API

Auth: `Authorization: Bearer <token>` (API token or session token from `/api/login`) or the `cpm_session` cookie.
All bodies are JSON. Errors: `{"error": "..."}`.

| Method & path | Description |
|---|---|
| `GET /api/health` | no auth; `{status, version}` |
| `POST /api/login` | `{user, password}` → `{token}` (7 days, also sets cookie). 10 failures / 5 min / IP then 429 |
| `POST /api/logout`, `GET /api/me` | |
| `GET /api/entries` | query: `q, source, host, kind, device, from, to` (YYYY-MM-DD), `pinned=1`, `page`, `per` (≤200) → `{items,total,page,per}` |
| `POST /api/entries` | `{text, kind?, host?, os?, source?}` → 202, queued (≤1 MiB) |
| `DELETE /api/entries/{id}` | |
| `POST /api/entries/{id}/pin` | `{pinned: bool}` |
| `GET /api/sync` | `since` (rev), `limit` (≤1000) → `{entries, cursor, more, head}`; entries include tombstones, ordered by `rev` |
| `POST /api/sync` | `{device, entries:[Entry…]}` → `{accepted, uids, cursor}`; idempotent merge by `uid` |
| `GET /api/ws` | WebSocket, see [SYNC.md](SYNC.md) (`since`, `device`; `?token=` allowed here) |
| `GET /api/stats` | totals, 14-day histogram, top sources/hosts (cached 5 s) |
| `GET /api/settings`, `PUT /api/settings` | `{retention_days, max_entries, growl_enabled, growl_host}` |
| `GET /api/tokens`, `POST /api/tokens`, `DELETE /api/tokens/{id}` | token value is returned once on create |

```sh
curl -H "Authorization: Bearer $T" -d '{"text":"/srv/app","source":"script"}' http://127.0.0.1:8787/api/entries
```

Entries carry `uid`, `device`, `rev`, `deleted` (see [SYNC.md](SYNC.md#entry)). `DELETE /api/entries/{id}` is a soft delete
(a tombstone other devices receive); `POST /api/entries` accepts `uid`/`device`, generating them when absent.

## 👤 Author
        
[Hadi Cahyadi](mailto:cumulus13@gmail.com)
    

[![Buy Me a Coffee](https://www.buymeacoffee.com/assets/img/custom_images/orange_img.png)](https://www.buymeacoffee.com/cumulus13)

[![Donate via Ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/cumulus13)
 
[Support me on Patreon](https://www.patreon.com/cumulus13)
