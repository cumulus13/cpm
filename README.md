# cpm 📋

Clipboard path manager. Copies the current directory (or a joined path) to the clipboard on any platform,
records it in a searchable history, and ships a web UI, a REST API, a colored terminal UI and Growl notifications.

Single static Go binary, no CGO. Runs on Linux, macOS, Windows, FreeBSD and Android (Termux), incl. armv6/armv7.

## Quick start

```sh
go install github.com/cumulus13/cpm@latest   # or download a release binary
cpm                  # copy current directory
cpm src/main.go      # copy <cwd>/src/main.go
cpm -h
```

## Path rules

| Command | Result |
|---|---|
| `cpm` | cwd |
| `cpm PATH` | `cwd/PATH` (absolute `PATH` is copied as-is) |
| `cpm P1 P2` | `P1` absolute → `P1/P2`; `P1` exists in cwd → `cwd/P1/P2`; otherwise `P1/P2` as given |
| `cpm ANY -l` | POSIX style (`/`) on any OS |
| `cpm ANY -L` | Windows style (`\`) on any OS |
| `cpm -n ANY` | print only, do not touch the clipboard |

Default style follows the OS (`cpm config set style linux|windows|auto` to pin it). `~` is expanded, `..` is resolved.
Absolute detection understands both Windows (`C:\`, `\\server\share`) and POSIX syntax everywhere.
To copy a path named like a subcommand (`config`, `serve`, ...) use `cpm -- config` or `cpm ./config`.

## Clipboard backends

Termux (`termux-clipboard-set`, package `termux-api`), Windows (Win32 API, no external process), macOS (`pbcopy`),
Wayland (`wl-copy`), X11 (`xclip`, `xsel`), WSL (`clip.exe`). Fallback: OSC 52 terminal escape (works over SSH).

## Server, web UI and API

```sh
cpm serve                       # http://127.0.0.1:8787, first run prints the admin password
cpm user set admin 'new-password'
cpm token new laptop            # API token for CLI/TUI/scripts
```

Web UI: history with search, source/host/date/pinned filters and pagination, stats, retention + Growl settings,
live auto-refresh (on by default, toggle in the History tab; pauses when the tab is hidden), API tokens, light/dark/auto theme.

Point the CLI at a server (history and Growl then live on the server):

```sh
cpm config set remote.url http://server:8787
cpm config set remote.token cpm_...
```

See [docs/API.md](docs/API.md).

## Monitor mode

Records **everything copied on the machine**, by any application (text only), as entries with source `monitor`.
Off by default. Enable with `cpm config set monitor.enabled true`, the tray menu, or the web Settings tab (switchable
at runtime while `cpm serve`/`cpm tray` runs); or run `cpm monitor` in the foreground (it also works against `remote.url`).

- Windows: change detection through the clipboard sequence number and reading through the Win32 API: no polling cost
  while nothing changes, no external process. Copies flagged by password managers (`ExcludeClipboardContentFromMonitorProcessing`,
  `Clipboard Viewer Ignore`) are skipped.
- Linux/macOS/Termux: polls every >= 1 s through `wl-paste`/`xclip`/`xsel`/`pbpaste`/`termux-clipboard-get` (a process per poll).
- What was on the clipboard when monitoring started is not recorded; consecutive duplicates and cpm's own copies are not duplicated.
- Settings: `monitor.interval_ms`, `monitor.max_bytes` (longer text is skipped), `monitor.ignore_regex`.
- Growl: every newly recorded item (consecutive duplicates are not repeated) triggers a notification whenever Growl is enabled (`growl.enabled`, tray or web toggle), exactly like CLI copies. Sent in the background, so a slow Growl host never delays recording.
- Privacy: this captures anything you copy, including secrets. Retention (`retention.days`, `retention.max_entries`) still applies; use `ignore_regex`
  for patterns you never want stored. The tray deliberately does not list clipboard contents; browse them in the web UI or `cpm tui`.

## Tray and services

`cpm tray` (or just running the tray build, e.g. `cpm-tray.exe`, with no arguments) runs the server plus a tray icon (open web UI, monitor toggle, Growl toggle; it never lists clipboard contents). It needs the tray build
(`make tray`, or the `cpm-tray-*` release assets). `cpm autostart enable` starts it at login (registry Run key on Windows, XDG autostart on Linux, LaunchAgent on macOS). Install `cpm serve`/`cpm tray` as a service on Linux, macOS,
Windows, FreeBSD and Termux: see [docs/SERVICE.md](docs/SERVICE.md).

## Performance

The CLI sets the clipboard, prints, and exits; history and Growl are done by a detached child process
(`cpm __record`), so a slow database or an unreachable Growl host cannot delay the command. Failures there are
written to `<config dir>/record.log`. Debug timings with `CPM_TRACE=1 cpm ...`; run everything inline with `CPM_SYNC=1`.
On Windows the clipboard is set through the Win32 API (no external process). On Termux the clipboard goes through the
Termux:API app, which is inherently slower (a few hundred ms) and outside cpm's control.

## Troubleshooting

- Windows: if some application cannot copy, quit `cpm-tray` (a process exit always releases the clipboard) and check
  `<config dir>/record.log` (`cpm config path`) for `CloseClipboard failed` / `clipboard is busy` lines.
- `cpm` never reports a copy that did not happen: on Windows a failed clipboard write is an error (no OSC 52 fallback).
- Background failures (history, sync, monitor) are in `record.log`; `CPM_TRACE=1` / `CPM_SYNC=1` debug the CLI.

## Terminal UI

```sh
cpm tui                                  # prompts for user/password
cpm tui --url http://server:8787 --token cpm_...
```

Commands: `n`/`p` page, `/text` search, `s SRC` source filter, `k` pinned only, `c ID` copy, `d ID` delete,
`t ID` pin/unpin, `v ID` view, `r` refresh, `q` quit. Line-based on purpose: no raw-mode dependency, works on every platform.

## Share the clipboard between devices

`cpm sync` (or the tray build with `remote.url` set) connects to a cpm server over a WebSocket (wss) and shares text
copies live between all your devices (Windows, Linux, macOS, Termux...). TLS: `cpm tls init` (self-signed + pinning) or any
real certificate/reverse proxy. Setup, protocol, security notes and the mobile-app API: [docs/SYNC.md](docs/SYNC.md).

## Database and retention

Default: SQLite file in the config dir (pure Go driver, no CGO). The schema is created and upgraded automatically on
startup (versioned migrations; databases from earlier versions are upgraded in place). The same test suite passes on
SQLite, PostgreSQL 16 and MariaDB 10.11; CockroachDB (via `postgres`) is untested. DuckDB is not supported: its Go driver needs
CGO, which would break the static cross-platform builds. Others:

```sh
cpm config set db.driver postgres
cpm config set db.dsn "postgres://user:pass@host/cpm?sslmode=disable"
cpm config set db.driver mysql
cpm config set db.dsn "user:pass@tcp(host:3306)/cpm"
```

Retention (`retention.days`, `retention.max_entries`, or via the web UI) is enforced hourly by `cpm serve`.
Pinned entries are never removed.

## Growl

GNTP 1.0 over TCP (default `127.0.0.1:23053`), unencrypted, no password. Enable with
`cpm config set growl.enabled true` or in the web UI (the DB setting wins once saved there).
Notifications carry `assets/cpm.png` as icon (sent as a GNTP binary resource). Replace the file before building, or set `growl.icon` to any PNG path at runtime.

## Build

```sh
make build   # ./cpm
make test
# against a server database:
CPM_TEST_DRIVER=postgres CPM_TEST_DSN='postgres://u:p@localhost/cpm_test?sslmode=disable' go test ./...
make dist    # all platforms into dist/
```

More: [docs/CONFIG.md](docs/CONFIG.md), [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md), [docs/TERMUX.md](docs/TERMUX.md).

## License

MIT

## 👤 Author
        
[Hadi Cahyadi](mailto:cumulus13@gmail.com)
    

[![Buy Me a Coffee](https://www.buymeacoffee.com/assets/img/custom_images/orange_img.png)](https://www.buymeacoffee.com/cumulus13)

[![Donate via Ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/cumulus13)
 
[Support me on Patreon](https://www.patreon.com/cumulus13)
