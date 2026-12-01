<div align="center">

<h1>
  <img src="assets/logo.svg" alt="" height="32">
  Omixoro
</h1>

**Run the [Mixray](https://github.com/readeem/mixray) proxy core from the Omarchy bar.**

Subscriptions, groups, latency, rules, TUN, and live connections, one keypress away.

[![Omarchy 4](https://img.shields.io/badge/Omarchy-4-7aa2f7)](https://omarchy.org)
[![Bar widget](https://img.shields.io/badge/plugin-bar%20widget-bb9af7)](manifest.json)
[![License: GPL-3.0-only](https://img.shields.io/badge/license-GPL--3.0--only-9ece6a)](LICENSE)

![Omixoro's configs, connections, and rules views open over the Omarchy desktop](preview.png)

</div>

## Features

- **Proxy controls.** Start, stop, and install Mixray from the bar.
- **Subscriptions.** Paste a URL, and Omixoro imports it, names it, and refreshes it on the provider's schedule.
- **Groups and configs.** Pick a config, latency-test one or a whole group, and choose the primary group. Latency is colour-coded.
- **Live readout.** A traffic graph, uptime, and the egress IP with its round trip through the selected config.
- **Connections log.** Session totals and process → config flows, with open, closed, and blocked connections grouped by process, destination, and route. History keeps recording while the panel is closed and stays available after Stop until the next Start.
- **Your rules first.** Add `DOMAIN-SUFFIX`, `DOMAIN-KEYWORD`, `IP-CIDR`, and `PROCESS-NAME` rules that apply before the subscription's own rules, and test a domain or IP to see which rule catches it.
- **TUN, mode, Tailscale.** Toggle TUN, cycle rule, global, and direct mode, and route the tailnet through the proxy.
- **Keyboard first.** `1`–`4` switch views, `j`/`k` walk the view, and every action has a single-letter key.
- **Scriptable.** Everything the panel does is also an `omixoro` CLI verb.

## Screenshots

<table>
  <tr>
    <td align="center" width="33%"><img src="assets/screenshots/configs.png" alt="Configs view with the traffic graph, groups, and latency"><br><sub>Traffic, groups, and latency</sub></td>
    <td align="center" width="33%"><img src="assets/screenshots/subscriptions.png" alt="Subscriptions with quota and expiry"><br><sub>Subscriptions with quota and expiry</sub></td>
    <td align="center" width="33%"><img src="assets/screenshots/connections.png" alt="Connections view with process-to-config flows and the log"><br><sub>Flows and the connections log</sub></td>
  </tr>
  <tr>
    <td align="center"><img src="assets/screenshots/rules.png" alt="Rules view testing a hostname against the rules"><br><sub>Rule tester and your rules</sub></td>
    <td align="center"><img src="assets/screenshots/settings.png" alt="Settings with the preferred transport selector"><br><sub>Settings and transport selection</sub></td>
    <td></td>
  </tr>
</table>

## Requirements

- Omarchy 4 on Arch Linux
- `curl` and OpenSSL, for verified GitHub package installation
- A mihomo-compatible HTTPS subscription URL

## Install

```sh
omarchy plugin add https://github.com/readeem/omixoro.git --enable
omarchy bar move dev.readeem.omixoro
omarchy restart shell
```

Use the widget's **Install core** action to install the signed GitHub release and claim it
in a terminal. Settings checks for new releases and updates the widget and the core together, then restarts
the shell to load the new widget.

For Omihomo 1.2.1, choose **Update** in the existing widget and confirm the package replacement.
If the package is already replaced and checkout migration was interrupted, run
`bin/omixoro-install.sh update-core` from the plugin directory under
`~/.config/omarchy/plugins/`. The directory is named `dev.readeem.omihomo` before the move
and `dev.readeem.omixoro` afterwards.

## Usage

| Input | Action |
| --- | --- |
| Left click | Open the panel |
| Right click | Start or stop the core |
| Middle click | Refresh |
| `1` – `4`, `M` | Configs, Subs, Rules, Conns, settings |
| `j` / `k`, `enter` | Move, activate |
| `s` / `t` / `m` | Core on/off, TUN, mode |
| `a` / `n` | Add subscription, new rule |
| `d` / `D` | Latency test a config, a whole group |
| `/` | Filter configs, test a rule |

The key hints at the bottom of the panel show the rest, and `omixoro -h` lists the CLI verbs.

`omixoro conn list` shows open connections, and `omixoro conn history` shows grouped closed
and blocked connections for the session. Both include the inbound type and `process_status`.
`lookup_failed` may carry a `process_reason`. For UDP, `socket_not_found` can mean the sender
closed its socket before lookup, and `ambiguous_socket` means multiple sockets could have
sent the datagram. `no_local_socket` means the inbound supplied no usable source socket
address. Hover over a row in Conns to see its inbound and attribution details.

Continue a history page with its `next`, `session`, and `cleared_at` values as
`--before`, `--session`, and `--cleared-at`. If a clear returns `reset: true`, discard the
accumulated pages and restart without `--before`.

A subscription URL may return a full mihomo YAML config or raw share links. The daemon refreshes
it on the provider's schedule, 12 hours by default, and a failed refresh keeps the cached content.

Choose **mihomo** or **xray** under **Transport** in Settings, or run
`omixoro set core mihomo` or `omixoro set core xray`. The choice applies to every subscription.
With **xray** selected, Mixray uses Xray for compatible outbounds and falls back to mihomo.
Mixray handles rules, groups, TUN, DNS, and connection controls with either transport.
A stopped proxy saves the choice for the next start.

## What it changes on your system

| Change | Location |
| --- | --- |
| Daemon binary and package-owned system units | `/usr/bin/omixoro`, `/usr/lib/systemd/system/omixoro.{service,socket}` |
| Editable settings and rules | `$XDG_CONFIG_HOME/omixoro/{settings,rules}.json` (defaults to `~/.config`) |
| User settings sync units | `/usr/lib/systemd/user/omixoro-apply.{path,service}` |
| Private subscriptions, cached settings, core cache and geodata | `/var/lib/omixoro`, root-owned `0700`, files `0600` |
| Recorded owner and socket ownership | `/var/lib/omixoro/owner`, `/etc/systemd/system/omixoro.socket.d/owner.conf` |
| Tailscale proxy drop-in, while its integration is enabled | `/etc/systemd/system/tailscaled.service.d/omixoro.conf` |
| Owner-only control socket | `/run/omixoro/omixoro.sock`, `0600` |

The daemon starts at boot and restores the proxy's last on/off state. TUN runs in the
[sandboxed root service](docs/adr/0006-sandboxed-root-service.md); no binary is setuid and no
upgrade hook grants privileges. Only the recorded owner controls it, through the kernel-verified
socket. The daemon allowlists subscription content and accepts typed settings only. The remaining
trust is the privileged daemon and its embedded dependencies, including process-inspection access.

`settings.json` and `rules.json` can be tracked with a dotfile manager: edits apply on save.
Omixoro never edits Hyprland or terminal settings.

## Remove

```sh
sudo pacman -R omixoro
omarchy plugin remove dev.readeem.omixoro
```

Removing the package stops the daemon and keeps subscriptions and settings for reinstalling.
To erase them, including subscription credentials, then delete `/var/lib/omixoro` and
`/etc/systemd/system/omixoro.socket.d/owner.conf`. If you upgraded from Omihomo,
also delete its private backup under `/var/lib/.omihomo-backup.*`.

## Development

[`mise`](https://mise.jdx.dev) pins the toolchain and runs the tasks; `mise tasks` lists them.
Vocabulary is in [GLOSSARY.md](GLOSSARY.md), decisions in [docs/adr](docs/adr), the manual test
in [tests/README.md](tests/README.md), and publishing in [docs/release.md](docs/release.md).

## License

GNU General Public License, version 3 only (`GPL-3.0-only`). See [LICENSE](LICENSE).

The daemon embeds Mixray (GPL-3.0), which includes Xray-core (MPL-2.0).

Code contributed before the change to GPL-3.0-only was released under the MIT License. Its copyright
and permission notice is preserved below.

<details>
<summary>Original MIT license notice</summary>

```text
MIT License

Copyright (c) 2026 Readeem

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

</details>
