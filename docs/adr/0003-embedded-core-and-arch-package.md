# Embed Mixray and distribute the daemon as a signed Arch package

The daemon embeds a pinned Mixray Go library behind `core.Core`, so configuration, lifecycle and live data share an in-process boundary. Shipping a separate proxy executable would retain the controller and privilege-grant machinery this architecture removes.

Mixray owns listeners, DNS, routing, groups and connection tracking with either transport.
Selecting `xray` uses Xray transports for compatible outbounds and the mihomo adapter for the rest.
Keeping one routing engine preserves rule ordering, process matching and group behavior across
switches. Both transports use the same uplink policy for DNS, interfaces and firewall marks under TUN.

Release CI publishes the tested `omixoro` package to GitHub Releases and signs metadata binding its bytes and the bootstrap updater to a checked-in public key. This keeps widget installation and update discovery available without a separate package repository. Pacman owns installation and upgrades; the Omarchy plugin remains a separate git installation. The combined binary is GPL-3.0-only.

The proxy daemon never installs updates. A short-lived authenticated installer verifies downloads in root-owned private staging before pacman sees them, keeping package management outside the daemon's capabilities and network protocol. The plugin checkout and signing key remain trusted code and authority for root package installation.
