# Configuration

File: `cpm config path` (override with `CPM_CONFIG`; data dir with `CPM_HOME`). Create with `cpm config init`.
Edit with `cpm config set KEY VALUE` (dotted keys).

| Key | Default | Meaning |
|---|---|---|
| `style` | `auto` | `auto`, `linux`, `windows` |
| `color`, `emoji` | `true` | auto-disabled when stdout is not a terminal; `NO_COLOR` is honored |
| `history` | `true` | record each copy |
| `db.driver` | `sqlite` | `sqlite`, `postgres`, `mysql` |
| `db.dsn` | *(empty)* | empty = `<config dir>/cpm.db`; sqlite takes a file path |
| `server.listen` | `127.0.0.1:8787` | |
| `server.tls_cert`, `server.tls_key` | | enable HTTPS when both set |
| `remote.url`, `remote.token` | | send copies to a server instead of the local DB; also what `cpm sync`/tray client use |
| `remote.ca_file`, `remote.tls_fingerprint` | | trust an extra CA / pin the server certificate (sha256 hex, from `cpm tls init`) |
| `server.allow_plain_http` | `false` | allow a non-loopback listener without TLS (only behind a TLS-terminating reverse proxy) |
| `sync.apply_remote`, `sync.device`, `sync.max_bytes` | `true`, hostname, `262144` | see SYNC.md |
| `growl.enabled`, `growl.host` | `false`, `127.0.0.1:23053` | initial values; web settings override |
| `growl.icon` | *(empty)* | PNG path; empty = embedded `assets/cpm.png` |
| `monitor.enabled` | `false` | record everything copied (see README, Monitor mode); runtime value in the DB overrides |
| `monitor.interval_ms`, `monitor.max_bytes` | `500`, `262144` | poll interval (>= 1000 off Windows); longer text is skipped |
| `monitor.ignore_regex` | *(empty)* | never record matching text |
| `retention.days`, `retention.max_entries` | `90`, `0` | `0` disables the limit |

Environment: `CPM_CONFIG`, `CPM_HOME`, `CPM_USER`, `CPM_PASSWORD` (TUI), `NO_COLOR`, `COLUMNS` (TUI width).

## 👤 Author
        
[Hadi Cahyadi](mailto:cumulus13@gmail.com)
    

[![Buy Me a Coffee](https://www.buymeacoffee.com/assets/img/custom_images/orange_img.png)](https://www.buymeacoffee.com/cumulus13)

[![Donate via Ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/cumulus13)
 
[Support me on Patreon](https://www.patreon.com/cumulus13)
