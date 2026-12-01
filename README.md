<div align="center">

<h1>
  <img src="assets/logo.svg" alt="" height="32">
  Omixoro
</h1>

**Proxy control from the Omarchy bar, powered by [Mixray](https://github.com/readeem/mixray).**

Subscriptions, groups, chained exits, rules, TUN, and live connections, one keypress away.

[![Omarchy 4](https://img.shields.io/badge/Omarchy-4-7aa2f7)](https://omarchy.org)
[![Bar widget](https://img.shields.io/badge/plugin-bar%20widget-bb9af7)](manifest.json)
[![License: GPL-3.0-only](https://img.shields.io/badge/license-GPL--3.0--only-9ece6a)](LICENSE)

![Omixoro's configs, connections, and rules views open over the Omarchy desktop](preview.png)

</div>

## Features

- **Subscriptions.** Paste an HTTPS URL (mihomo YAML or share links) to import, switch, track quota and expiry, and auto-refresh on schedule.
- **Groups, configs, and chained exits.** Browse groups, test latency for a single config or a whole group, pick a primary group, or chain a config from any subscription as a named exit.
- **Live readout.** Traffic graph, uptime, egress IP, and round-trip latency at a glance.
- **Rules and rule tester.** Organize custom routing rules into ordered categories that run before subscription rules, toggle categories on or off, and test any domain, URL, or IP to see what catches it.
- **Connections log.** Session traffic totals, a process-to-exit flow diagram, and a combined log of open, closed, and blocked connections.
- **System routing.** Toggle TUN, switch between rule, global, and direct mode, choose a DNS destination, pick **mihomo** or **xray** transport, and keep Tailscale working alongside TUN.
- **Keyboard first.** Navigate views and lists from the keyboard, with single-key shortcuts for common actions.
- **CLI.** Everything the panel does is also available through the `omixoro` command.

## Screenshots

<table>
  <tr>
    <td align="center" width="33%"><img src="assets/screenshots/configs.png" alt="Configs view with the traffic graph, groups, and latency"><br><sub>Traffic, groups, and latency</sub></td>
    <td align="center" width="33%"><img src="assets/screenshots/subscriptions.png" alt="Subscriptions with quota and expiry"><br><sub>Subscriptions with quota and expiry</sub></td>
    <td align="center" width="33%"><img src="assets/screenshots/connections.png" alt="Connections view with process-to-exit flows and the log"><br><sub>Flows and the connections log</sub></td>
  </tr>
  <tr>
    <td align="center"><img src="assets/screenshots/rules.png" alt="Rules view testing a hostname against the rules"><br><sub>Rule tester and your rules</sub></td>
    <td align="center"><img src="assets/screenshots/settings.png" alt="Settings with the preferred transport selector"><br><sub>Settings and transport selection</sub></td>
    <td></td>
  </tr>
</table>

## Requirements

- Omarchy 4 on Arch Linux (`x86_64`)
- An HTTPS subscription URL (mihomo YAML config or share links)

## Install

```sh
omarchy plugin add https://github.com/readeem/omixoro.git --enable
omarchy bar move dev.readeem.omixoro
omarchy restart shell
```

Open the widget in your bar and choose **Install core** to verify and install the signed Omixoro package and link it to your account.

Future updates are available directly from **Settings**, which updates the widget and system package together and restarts the shell.

## Usage

Open the panel from the Omarchy bar. Key hints at the bottom show shortcuts for the current view, and `omixoro -h` lists all CLI commands.

- **Subscriptions.** Add any HTTPS mihomo YAML config or share-link subscription in **Subs**. Automatic refreshes follow the provider's schedule (12 hours by default) while the proxy is running, and can be toggled in **Settings**. A failed refresh keeps your cached config.
- **Chained exits.** Click the chain icon next to the group tabs in **Configs** to create named exits that route a config from any subscription through your active subscription's primary group. Activate an exit for all traffic or target it from individual rules.
- **Transport.** Choose **mihomo** or **xray** under **Transport** in **Settings** (or run `omixoro set core mihomo` / `omixoro set core xray`). With **xray** selected, compatible configs use Xray and others fall back to mihomo, while rules, groups, TUN, DNS, and connection tracking work the same either way.
- **Connections.** Hover over any row in **Conns** to see inbound and process details, or close connections and clear the session log from the panel.

## Configuration

Your editable settings and rules live in `$XDG_CONFIG_HOME/omixoro/` (default `~/.config/omixoro/`):

- `settings.json` for routing mode, TUN, DNS, exits, and Tailscale options
- `rules.json` for your custom rules and rule categories

Both files are safe to track in dotfiles and apply automatically when saved. Subscription URLs and cached configs stay private on disk under `/var/lib/omixoro`.

Omixoro runs as a background system service that starts at boot, restores your last on/off state, and only accepts control from your user account. It never modifies Hyprland or terminal configs.

## Remove

You can uninstall the package from **Settings**, or remove everything from a terminal:

```sh
sudo pacman -R omixoro
omarchy plugin remove dev.readeem.omixoro
```

Removing the package stops the service while keeping your subscriptions and settings for reinstalling. To also erase saved subscriptions and state, delete `/var/lib/omixoro` and `/etc/systemd/system/omixoro.socket.d/owner.conf`.

## License

GNU General Public License, version 3 only (`GPL-3.0-only`). See [LICENSE](LICENSE).

The daemon embeds Mixray (GPL-3.0), which includes Xray-core (MPL-2.0).
