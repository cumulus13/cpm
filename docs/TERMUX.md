# Android / Termux

1. `pkg install termux-api` and install the Termux:API app (needed for `termux-clipboard-set`).
2. Build natively: `pkg install golang git && go install github.com/cumulus13/cpm@latest`.
   Or use a release binary: `cpm-linux-armv7` (armv7l), `cpm-linux-arm64` (aarch64).

Release binaries are `GOOS=linux`. Go's pure resolver reads `/etc/resolv.conf`, which Android lacks, so hostnames in
`remote.url` / `growl.host` may fail to resolve; use IP addresses or build natively on Termux.
Without termux-api, cpm falls back to OSC 52 (terminal-dependent).

## 👤 Author
        
[Hadi Cahyadi](mailto:cumulus13@gmail.com)
    

[![Buy Me a Coffee](https://www.buymeacoffee.com/assets/img/custom_images/orange_img.png)](https://www.buymeacoffee.com/cumulus13)

[![Donate via Ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/cumulus13)
 
[Support me on Patreon](https://www.patreon.com/cumulus13)