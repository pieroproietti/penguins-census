# penguins-census

A lightweight, privacy-first telemetry server that provides a simple visualization of real-world **penguins-eggs** usage (`remaster` and `sysinstall` events).

## Overview

`penguins-census` collects strictly anonymous usage metrics to help understand how `penguins-eggs` is used across different Linux distributions, architectures (`amd64`, `arm64`, `riscv64`), desktop environments, and virtualization platforms.

### Privacy by Design

- **No IP Logging**: Client IP addresses are resolved in memory against a local MMDB database to determine the 2-letter ISO country code and immediately discarded. Apache access logs are configured to exclude `/api/census` requests (`dontlog`).
- **One-Way Anonymous UUID**: Machine uniqueness is derived locally via a salted SHA-256 hash (formatted as UUIDv5) of `/etc/machine-id`. The original machine ID never leaves the user's machine.
- **Full Transparency**: Every payload sent by `penguins-eggs` is saved locally on the user's system at `~/.config/penguins-eggs/census.json` (and `/etc/penguins-eggs/census.json`) for easy inspection.

## Live Usage Visualization

You can view the live aggregated statistics directly in your browser or via the terminal:

- **Web Dashboard (HTML)**: [https://penguins-eggs.net/api/census](https://penguins-eggs.net/api/census)
- **Terminal / Plain Text (Markdown tables)**:
  ```bash
  curl -s "[https://penguins-eggs.net/api/census?format=txt](https://penguins-eggs.net/api/census?format=txt)"
  ```
- **JSON Summary**:
  ```bash
  curl -s "[https://penguins-eggs.net/api/census?format=json](https://penguins-eggs.net/api/census?format=json)"
  ```

## Payload Schema (`POST /api/census`)

```json
{
  "uuid": "01f86488-6b11-59ff-9630-4215b4d2de3a",
  "eggs_version": "v26.10.14-6",
  "action": "remaster",
  "distro": {
    "id": "debian",
    "like": "debian",
    "codename": "trixie",
    "release": "13"
  },
  "system": {
    "arch": "amd64",
    "desktop": "xfce",
    "display_server": "x11",
    "virt": "kvm",
    "init": "systemd"
  },
  "options": {
    "clone": false,
    "coexist": false
  }
}
```

## Community Profiles API (`/api/community`)

To foster community connections while strictly maintaining telemetry anonymity, `penguins-census` provides an isolated community profile endpoint. Community profiles are completely decoupled from the telemetry log and persisted as individual `<uuid>.json` files in `/var/lib/penguins-census/community/`.

### Endpoints
- **Save Profile**: `POST /api/community` or `PUT /api/community/{uuid}`
- **Retrieve Profile**: `GET /api/community/{uuid}`
- **List Profiles**: `GET /api/community`

### Payload Schema

```json
{
  "uuid": "01f86488-6b11-59ff-9630-4215b4d2de3a",
  "nickname": "artisan",
  "location": "Rome, Italy",
  "bio": "Linux remixer and developer",
  "contact": "@artisan",
  "socials": {
    "github": "artisan-dev",
    "telegram": "@artisan"
  },
  "source_url": "https://github.com/artisan/distro"
}
```

### Privacy & Anti-Spam
- **Strict Email Prohibition**: Any profile containing an email address (in `email`, `bio`, `contact`, `nickname`, or `socials`) is rejected with HTTP 400 to prevent spam and protect user privacy. Fediverse handles (e.g. `@user@instance.social`) are permitted.
- **Decoupled Telemetry**: The main telemetry engine (`/api/census`) ignores and never stores user profile attributes in `census.jsonl`.

## Building and Installing the Debian Package

To build the static binary and package it as a `.deb` archive:

```bash
make test
make deb
```

Install the generated package on the server and download the GeoIP database:

```bash
sudo apt install ./penguins-census_26.12.23-1_amd64.deb
sudo penguins-census-update-geoip
sudo systemctl status penguins-census
```

To reset all collected census counts to zero (truncating `/var/lib/penguins-census/census.jsonl` in place while preserving file permissions):

```bash
sudo penguins-census -reset
```

## Basket Download Counters (`Packages` & `Naked` ISOs)

`penguins-census` can also display privacy-respecting download counters for `/basket/packages/` (latest-release standalone installer executables such as `eggs-setup-<version>-<arch>` that install `eggs`, `chef`, and `wizard`, as well as versioned package archives) and `/basket/isos/naked/` (currently existing `.iso` images on disk under `/var/www/html/basket/isos/naked/`).

Add an IP-free `CustomLog` to your Apache VirtualHost:

```apache
SetEnvIf Request_URI "^/basket/(packages|isos/naked)/" basket_dl
CustomLog /var/lib/penguins-census/basket.log "%{%Y-%m-%dT%H:%M:%SZ}t %m %>s %B \"%{Range}i\" \"%U\" \"%{User-Agent}i\"" env=basket_dl
```

To backfill historical downloads from existing Apache access logs (plain text or `.gz`, ignoring client IPs):

```bash
sudo penguins-census -import-log /var/log/apache2/penguins-eggs_access.log*
```

## License

MIT — Copyright (c) 2026 Piero Proietti
