# Running cpm as a service

Two ways to run the server:

- **`cpm serve`**: headless server (web UI + API + retention + Growl). Use this for services.
- **`cpm tray`**: tray icon **and** the same server in one process, for desktops. Needs the tray build
  (`cpm-tray-*` release assets, or `make tray`). Menu: Open web UI, Monitor clipboard on/off, Growl on/off, Quit
  (no clipboard listing: there can be thousands of entries; use the web UI). On first run the generated admin password is written to `<config dir>/admin-password.txt`
  (a GUI build has no console to print it). Use *either* `serve` *or* `tray`, not both on the same port. The tray build starts the tray when run with no arguments (the GUI build has no console, so errors go to `<config dir>/record.log`); a second instance exits because the port is taken.

The CLI (`cpm path`) never needs a running service: it writes to the DB itself (or to `remote.url`).
Service files live in [`contrib/`](../contrib). They are provided as-is; paths assume the binary is in
`/usr/local/bin` (or `~/.local/bin` for user units), adjust as needed. First run prints (or logs) the admin password;
change it with `cpm user set admin NEWPASSWORD`. The server listens on `127.0.0.1:8787` by default. To expose it run `cpm tls init`, then
`cpm config set server.listen 0.0.0.0:8787` (a non-loopback listener without TLS is refused unless `server.allow_plain_http`
is set for a TLS-terminating reverse proxy). The login is rate-limited but there is no other hardening.
Devices that only share their clipboard run `cpm sync` (see [SYNC.md](SYNC.md); `cpm autostart enable --sync`, or `contrib/systemd/cpm-sync.user.service`).

## Linux (systemd)

System-wide (`contrib/systemd/cpm.service`, runs as a dynamic user, data in `/var/lib/cpm`):

```sh
sudo install -m755 cpm /usr/local/bin/cpm
sudo cp contrib/systemd/cpm.service /etc/systemd/system/
sudo systemctl enable --now cpm
sudo CPM_HOME=/var/lib/cpm cpm user set admin 'new-password'   # needs the same data dir; or read: journalctl -u cpm
journalctl -u cpm -f
```

Per-user (`contrib/systemd/cpm.user.service`):

```sh
install -Dm755 cpm ~/.local/bin/cpm
mkdir -p ~/.config/systemd/user && cp contrib/systemd/cpm.user.service ~/.config/systemd/user/cpm.service
systemctl --user daemon-reload && systemctl --user enable --now cpm
loginctl enable-linger "$USER"      # optional: run without an open session
```

Tray on Linux: `cpm autostart enable` (or copy `contrib/xdg/cpm-tray.desktop` to `~/.config/autostart/`). The tray speaks the
StatusNotifierItem D-Bus protocol; GNOME needs the *AppIndicator and KStatusNotifierItem* extension, KDE/XFCE/others work out of the box.
Do not enable the systemd unit and the tray together.

## Linux (OpenRC: Alpine, Gentoo)

```sh
adduser -S -D -H cpm
cp contrib/openrc/cpm /etc/init.d/cpm && chmod +x /etc/init.d/cpm
rc-update add cpm default && rc-service cpm start
```

## macOS (launchd)

```sh
sudo install -m755 cpm /usr/local/bin/cpm
cp contrib/launchd/com.cumulus13.cpm.plist ~/Library/LaunchAgents/
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.cumulus13.cpm.plist
launchctl bootout gui/$(id -u)/com.cumulus13.cpm        # uninstall
```

For the menu-bar app use the tray build and `cpm autostart enable` (writes a LaunchAgent loaded at next login) or `contrib/launchd/com.cumulus13.cpm.tray.plist`.
The macOS tray needs CGO (Cocoa), so it must be built on macOS: `CGO_ENABLED=1 go build -tags tray`.

## Windows

Per-user, at logon, no extra software (writes the registry `Run` key through the Win32 API):

```bat
cpm-tray.exe autostart enable          rem tray build, no console window
cpm.exe autostart enable --serve       rem headless server (a console window appears at logon)
cpm.exe autostart status
cpm.exe autostart disable
```

A real Windows service that starts before logon: `sc.exe create cpm binPath= "C:\Tools\cpm.exe serve"` does **not**
work (cpm does not implement the service control protocol, error 1053). Wrap it with [NSSM](https://nssm.cc):

```bat
nssm install cpm C:\Tools\cpm.exe serve
nssm set cpm AppEnvironmentExtra CPM_HOME=C:\ProgramData\cpm
nssm start cpm
```

Or the built-in Task Scheduler (`schtasks.exe`, hidden-window needs the tray build):

```bat
schtasks /Create /TN cpm /TR "\"C:\Tools\cpm-tray.exe\" tray" /SC ONLOGON /F
schtasks /Delete /TN cpm /F
```

The NSSM service runs as LocalSystem unless you set `ObjectName`; its config/data dir is then that account's, so
set `CPM_HOME` as above and use the same value for `cpm user set` / `cpm token new`.

## FreeBSD

```sh
install -m755 cpm /usr/local/bin/cpm
cp contrib/freebsd/cpm /usr/local/etc/rc.d/cpm && chmod +x /usr/local/etc/rc.d/cpm
sysrc cpm_enable=YES && service cpm start
```

## Android (Termux)

```sh
pkg install termux-services        # then restart Termux
mkdir -p $PREFIX/var/service/cpm/log
cp contrib/termux/run $PREFIX/var/service/cpm/run && chmod +x $PREFIX/var/service/cpm/run
ln -sf $PREFIX/share/termux-services/svlogger $PREFIX/var/service/cpm/log/run
sv-enable cpm
```

Start at device boot: install **Termux:Boot** and copy `contrib/termux/boot-cpm.sh` to `~/.termux/boot/`.
Android may kill background processes; disable battery optimization for Termux. There is no tray on Android.

## Verify

```sh
curl http://127.0.0.1:8787/api/health      # {"status":"ok","version":"..."}
cpm history -n 3                           # the CLI shares the same database
```
