# PUPS for Go

A **[Personal Upload Server](https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS.md)** (PUPS, `spec_version` 0.1) as one stand-alone program with HTTPS built in. It is a port of [pups-php](../pups-php): the same endpoints, owner pages, validation and data directory, for a server or VPS of your own instead of shared hosting. It gets its certificate from Let's Encrypt by itself, so it needs no web server in front.

> **Experimental:** PUPS is at an experimental stage. Expect backward-incompatible changes to the protocol, the configuration and the stored data between versions.

It does everything pups-php does: discovery, OAuth 2.1 with PKCE and Client ID Metadata Documents, the upload API, `host-meta.json` editing, identity tokens, kept feeds with archives and a WebSub hub, feeds restricted to a list of domains ([Restricted Feeds](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Restricted-Feeds.md)), whose members' comments are published at once unless the feed asks for approval, the built-in receiver of mentions and comments with your private inbox, encrypted comments ([Encrypted Submissions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Encrypted-Submissions.md)), and the owner pages, including the homepage ([webpup](../webpup)). See the [pups-php README](../pups-php/README.md) for how these work. This README covers only what differs.

## Download

Download the program for your server: [Linux amd64](https://github.com/bigwide-net/PUPS/releases/latest/download/pups-go-linux-amd64.tar.gz) or [Linux arm64](https://github.com/bigwide-net/PUPS/releases/latest/download/pups-go-linux-arm64.tar.gz). `uname -m` on the server tells which: `x86_64` is `amd64`, `aarch64` is `arm64`. On the server:

```sh
curl -LO https://github.com/bigwide-net/PUPS/releases/latest/download/pups-go-linux-amd64.tar.gz
tar -xzf pups-go-linux-amd64.tar.gz     # pups-go, config.example.json, this README and the licenses
```

The [release](https://github.com/bigwide-net/PUPS/releases/latest) also has a macOS build for local tests, and `SHA256SUMS`. To update, replace the program and restart it.

## Build it yourself

Build on your own computer and copy the binary to the server: it needs no other files at run time, and the server needs neither Go nor Node.js. You need Go 1.26 or later and Node.js, and two repositories side by side, because webpup's build uses the shared libraries in [bigwide-net/lib](https://github.com/bigwide-net/lib):

```sh
git clone https://github.com/bigwide-net/PUPS.git
git clone https://github.com/bigwide-net/lib.git
cd PUPS/pups-go
go generate ./...     # copies the owner-page assets from lib/pups-ui and builds webpup into pups/shared/
GOOS=linux GOARCH=amd64 go build -o pups-go ./cmd/pups-go     # arm64 for ARM servers; leave both out for this computer
scp pups-go you@server:/opt/pups/
```

`go generate` runs `scripts/sync-shared.sh`. It installs the npm packages of webpup and lib if they are missing, builds webpup, and copies the files that pups-go shares with the other implementations (pups-ui's `owner.css`, `owner.js`, `sun.svg` and `texts.json`, and the webpup build) into `pups/shared/`, which git ignores. The binary embeds them.

## Install

1. Point your domain's DNS (`A`/`AAAA`) at the server, and open ports 80 and 443.
2. Copy `config.example.json` to `config.json` next to the binary. Set `origin` to your domain, and `setup_secret` to a long random value (`openssl rand -base64 32`).
3. Start it: `./pups-go -config config.json`. It must be allowed to listen on ports 80 and 443: run it as a service with that capability (`AmbientCapabilities=CAP_NET_BIND_SERVICE` in a systemd unit), not as root.
4. Open `https://<your domain>/pups/setup` and enter the setup secret. `/pups/setup#<setup secret>` fills it in; treat that link like the secret itself. Or enter your domain in an app that supports PUPS: signing in leads you through the setup first.

The first request to the domain gets the certificate from Let's Encrypt (TLS-ALPN-01 on port 443, or HTTP-01 on port 80). Port 80 also redirects to HTTPS. Certificates are kept in `data/acme/` and renewed by themselves.

A systemd unit:

```ini
[Unit]
Description=PUPS
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/opt/pups/pups-go -config /opt/pups/config.json
User=pups
AmbientCapabilities=CAP_NET_BIND_SERVICE
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

**Behind a reverse proxy** (nginx, Caddy) that terminates TLS: set `"tls": "off"` and `"listen": "127.0.0.1:8080"`, and let the proxy forward everything for the domain, with request bodies of at least `max_upload_bytes`. **With certificates of your own:** `"tls": "files"` with `tls_cert_file` and `tls_key_file`. pups-go reads them again when they change.

**Local tests:** `"origin": "http://localhost:8080"`, `"allow_http": true`, `"tls": "off"`.

## Configuration

`config.json` has the keys of pups-php's `config.php` (see its [Configuration](../pups-php/README.md#configuration)), with the same names, defaults and meanings, plus these for the server itself:

| Key | Default | Meaning |
| --- | --- | --- |
| `tls` | `"acme"` for an `https` origin, else `"off"` | `"acme"`: certificates from Let's Encrypt. `"files"`: `tls_cert_file` and `tls_key_file`. `"off"`: plain HTTP, behind a proxy or for local tests. |
| `acme_email` | none | Contact address for Let's Encrypt (optional). |
| `acme_directory` | Let's Encrypt | Another ACME directory URL, e.g. Let's Encrypt's staging server for tests. |
| `listen` | `":443"`, with `tls` off `":8080"` | Where the server listens. |
| `http_listen` | `":80"`, with `tls` off none | Where the redirect to HTTPS and the HTTP challenges are served; `""` for none. |
| `tls_cert_file`, `tls_key_file` | none | With `"tls": "files"`: the certificate chain and key (PEM). |

Relative paths in the file are relative to its folder. `data_dir` defaults to `data/` there, and `site_dir`, where `/pups/homepage` installs webpup, to `data/site/`. `base_path` defaults to `''`: pups-go owns its domain. There is no `.htaccess` and no web server in front, so the setup checks of pups-php for blocked `PUT`/`DELETE` don't apply. `post_fallback` is only declared when you set it.

## Homepage

[webpup](../webpup) is always your homepage, at `/` and its pages under `/p/`. pups-go owns its domain, so there is nothing to install or remove: webpup is served from the build in the binary, and updating pups-go updates it.

You can replace any of webpup's files with your own: a file in `site_dir` (default `data/site/`) is served instead of webpup's file of the same name. That works for `theme.css` (a theme of your own), `webpup-config.json` ([webpup's settings](../webpup)), `webpup.css`, `webpups.js`, `pups-badge.png` and the files in `webpup-themes/`. Delete your file to get webpup's back. An `index.html` of your own replaces webpup altogether: `/` then serves that file, and webpup's URLs are gone.

The page `/pups/homepage` chooses the theme, and turns the theme browser and the "Running on PUPS" badge on or off. It writes only `theme.css` and `webpup-config.json` in `site_dir`; the default theme is no `theme.css` at all. A `theme.css` that PUPS didn't write shows up there as your own theme, and PUPS keeps it.

While webpup is the homepage, `host-meta.json` declares its post pages (`https://bigwide.net/ns/post-url-template`, `<origin>/p/{feed}/post/{index}`), so that apps link new posts to them. PUPS sets this once, and removes it when an `index.html` of your own replaces webpup, unless you changed it.

## Data

The data directory has the same layout and file formats as pups-php's (see its [Data](../pups-php/README.md#data)), without the `.htaccess` files, plus `acme/` with the certificates and `site/` with your own homepage files (see [Homepage](#homepage)). pups-php's `webpup-source.txt` isn't used. To move from pups-php, stop it, copy its `data/` folder and use the same `origin`. The grants, tokens, passkeys, feeds, inbox and uploads carry over.

pups-go is one process, so it needs no file locks: changes of `state.json`, uploads with their preconditions and `host-meta.json` changes are serialized inside the process. Don't run two servers on one data directory.

## Development

```sh
go generate ./...
go test ./...
go vet ./...
```

The code is one package, `pups/`, with a file for each file of pups-php (`lib/archive.php` is `archive.go`), and the same function names. A change in one should be made in the other. Panics stand in for PHP's exceptions: handlers panic with an `*HttpError`, and `handle()` turns it into the JSON error response. The tests are ports of pups-php's, on the same harness (`harness_test.go`, from `tests/lib.php`).
