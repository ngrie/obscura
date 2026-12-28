<p align="center">
  <img src="docs/images/logo.svg" alt="" width="112">
</p>

<h1 align="center">Obscura</h1>

<p align="center">
  A self-hosted, encrypted media library for videos, images, GIFs and text files.
</p>

<p align="center">
  <img src="docs/images/screenshot.webp" alt="The Obscura library: a grid of media thumbnails next to a sidebar with filters for type, place, topic and year">
</p>

Obscura keeps a private media collection on your own server and makes it
available in the browser. Everything it stores is encrypted with a key that only
your master password unlocks: media, thumbnails, titles and tags.

## Features

- **Encrypted at rest.** No cleartext is written to persistent disk, not even
  while uploads are processed.
- **Videos, images, GIFs and text files** in one library, with titles, search
  and filters based on free-form `key: value` tags.
- **Plays in the browser.** Uploaded videos (MP4, MOV, MKV, WebM, AVI, …)
  become MP4: H.264 is kept without re-encoding, everything else is transcoded.
  Optional downscaling to 1080p or 720p.
- **Originals stay untouched.** Images (JPEG, PNG, WebP, AVIF), GIFs and text
  files (UTF-8, up to 5 MiB) are kept bit for bit.
- **Instant seeking.** Videos are decrypted on the fly, straight from the
  encrypted files.
- **Easy to run.** A single Go binary with an embedded web interface, plus
  ffmpeg. No database.
- **English and German** web interface.

## Security at a glance

- The master password protects a random data key (Argon2id); all data is
  encrypted and authenticated with AES-256-GCM.
- While unlocked, the key exists only in memory. The vault locks when the last
  session ends or the server restarts.
- This protects stolen disks and backups. It does **not** protect against
  someone who controls the running server or your browser.
- **There is no password recovery.** Without the master password, all data is
  permanently lost.

The promise of "no cleartext on disk" also depends on the reverse proxy and the
host, see the [checklist](#before-you-store-real-data). The details are in
[Security in detail](#security-in-detail).

## Installation

You need Docker with Docker Compose. The image is available for `linux/amd64`
and `linux/arm64`.

```bash
mkdir obscura && cd obscura
curl -fsSLO https://raw.githubusercontent.com/ngrie/obscura/main/docker-compose.yml
mkdir -m 700 data
cat > .env <<EOF
OBSCURA_ORIGIN=http://localhost:8080
OBSCURA_UID=$(id -u)
OBSCURA_GID=$(id -g)
EOF
docker compose up -d
```

Open <http://localhost:8080> and choose a master password (at least 8
characters).

The container runs as your user, so `data/` belongs to you. If you are logged in
as root, leave out `OBSCURA_UID` and `OBSCURA_GID` and run
`chown 10001:10001 data` instead. If the container does not start, check
`docker compose logs`; `permission denied` on `/data` means that the owner of
`data/` does not match.

### Before you store real data

1. Set up a [reverse proxy](#reverse-proxy) with HTTPS that does not buffer to
   disk. Plain `http` only works for `localhost`.
2. Set `OBSCURA_ORIGIN` in `.env` to the exact public URL, e.g.
   `https://obscura.example.com`, and run `docker compose up -d` again. Requests
   from any other origin are rejected.
3. [Disable swap](#swap-and-core-dumps) on the host or encrypt it.
4. Check that the [memory limits](#sizing) fit your host. The defaults are made
   for 8 GB RAM and uploads of up to 4 GB.

### Reverse proxy

Obscura speaks plain HTTP on `127.0.0.1:8080` and needs a reverse proxy for
HTTPS. The proxy sees all media in cleartext, so it **must not buffer requests
or responses to disk**. Its body size limit should equal `OBSCURA_MAX_UPLOAD`.

<details>
<summary><b>Nginx</b></summary>

Nginx buffers large requests and responses to disk by default. Turn both off for
the whole location, and do not add `proxy_cache`:

```nginx
server {
    listen 443 ssl;
    http2 on;
    server_name obscura.example.com;

    ssl_certificate     /etc/ssl/obscura/fullchain.pem;
    ssl_certificate_key /etc/ssl/obscura/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8080;

        # Never write request or response bodies to disk.
        client_max_body_size     4g;   # = OBSCURA_MAX_UPLOAD
        proxy_request_buffering  off;
        proxy_buffering          off;
        proxy_max_temp_file_size 0;

        # Streaming uploads, video and server-sent events.
        proxy_http_version  1.1;
        proxy_set_header    Connection "";
        client_body_timeout 5m;
        proxy_send_timeout  5m;
        proxy_read_timeout  5m;

        proxy_set_header Host              $host;
        proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

The timeouts apply between two reads or writes, not to the whole transfer, so
large uploads are not cut off.

</details>

<details>
<summary><b>Caddy</b></summary>

Caddy does not buffer by default. Do not enable `request_buffers` or
`response_buffers`:

```caddyfile
obscura.example.com {
	request_body {
		max_size 4GiB # = OBSCURA_MAX_UPLOAD
	}
	reverse_proxy 127.0.0.1:8080 {
		flush_interval -1
	}
}
```

</details>

<details>
<summary><b>Traefik</b></summary>

Traefik streams by default. Do not attach a `buffering` middleware to Obscura.
Since Traefik v3 (and v2.11) the entry point's `readTimeout` defaults to 60
seconds, which aborts uploads that take longer; disable it in the static
configuration:

```yaml
# traefik.yml
entryPoints:
  websecure:
    address: ":443"
    transport:
      respondingTimeouts:
        readTimeout: 0
```

With Traefik running in Docker, replace the `ports:` section of Obscura's
`docker-compose.yml` with labels and a network shared with Traefik:

```yaml
services:
  obscura:
    # …
    networks: [traefik]
    labels:
      - traefik.enable=true
      - traefik.http.routers.obscura.rule=Host(`obscura.example.com`)
      - traefik.http.routers.obscura.entrypoints=websecure
      - traefik.http.routers.obscura.tls.certresolver=letsencrypt
      - traefik.http.services.obscura.loadbalancer.server.port=8080

networks:
  traefik:
    external: true
```

</details>

Behind a proxy, all clients share one login rate limit until you list the proxy
in `OBSCURA_TRUSTED_PROXIES`.

<a id="trusted-proxies"></a>

<details>
<summary><b>Trusted proxies</b></summary>

Login, setup and password changes are rate limited per client IP (5 attempts,
then one more every 12 seconds). Behind a reverse proxy every request comes
from the proxy's address, so without further configuration all clients share
one limit: an attacker can then keep you from logging in for a while, but never
gets more attempts. To give each client its own limit, list the proxy in
`OBSCURA_TRUSTED_PROXIES`; Obscura then takes the client address from
`X-Forwarded-For` (the rightmost entry that is not a trusted proxy, so clients
cannot spoof it).

- **Proxy on the host** (Nginx/Caddy connecting to `127.0.0.1:8080`): Docker
  forwards the connection from the gateway of the container's network. Find it
  with

  ```bash
  docker inspect obscura --format '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}'
  ```

  and set e.g. `OBSCURA_TRUSTED_PROXIES: "172.18.0.1"`. The gateway can change
  when the network is recreated; pin the network's subnet in
  `docker-compose.yml` if you want it stable.
- **Proxy in another container** (e.g. Traefik on a shared network): use that
  container's IP or the subnet of the shared network, as long as nothing else
  untrusted can reach Obscura on it.

Only list addresses that are really your proxy: a trusted address can claim to
be any client.

</details>

### Without Docker

This needs Go (version in [`go.mod`](go.mod)), Node.js 24 with npm to build, and
ffmpeg/ffprobe in `PATH` to run. In a checkout of this repository:

```bash
make build
```

This creates the static binary `bin/obscura`. Start it with a RAM-only work
directory, here on Linux:

```bash
sudo mkdir -p /mnt/obscura-work
sudo mount -t tmpfs -o size=4G,mode=0700,uid=$(id -u),gid=$(id -g) tmpfs /mnt/obscura-work
ulimit -c 0
OBSCURA_ORIGIN=https://obscura.example.com \
OBSCURA_LISTEN_ADDR=127.0.0.1:8080 \
OBSCURA_DATA_DIR="$PWD/data" \
OBSCURA_WORK_DIR=/mnt/obscura-work \
  ./bin/obscura
```

The hardening from `docker-compose.yml` (no swap, read-only file system, no
capabilities) does not apply here; use your service manager for that. The
[checklist](#before-you-store-real-data) applies as well.

## Configuration

All settings are environment variables. With Docker Compose, `OBSCURA_ORIGIN`
belongs in `.env`; change the others in `docker-compose.yml`.

<details>
<summary><b>All environment variables</b></summary>

| Variable | Binary default | Docker image | Description |
|---|---|---|---|
| `OBSCURA_ORIGIN` | `http://localhost:8080` | – (required in Compose) | Public origin as seen by the browser. Used for the `Origin` check of all state-changing requests and for the session cookie. Must be `https://` unless the host is `localhost`, `127.0.0.1` or `[::1]`. |
| `OBSCURA_LISTEN_ADDR` | `:8080` | `:8080` | Address the HTTP server listens on. |
| `OBSCURA_DATA_DIR` | `data` | `/data` | Persistent, encrypted data. |
| `OBSCURA_WORK_DIR` | `work` | `/work` | Scratch directory for ffmpeg output. **Must be a tmpfs.** |
| `OBSCURA_SESSION_TTL` | `12h` | `12h` | Sessions end after this much inactivity (at least `1m`). The vault locks when the last session ends. |
| `OBSCURA_MAX_UPLOAD` | `4G` | `4G` | Maximum size of an upload request, e.g. `512M`, `4G`, `1T` (binary units). |
| `OBSCURA_WORKERS` | `1` | `1` | Number of uploads processed concurrently (1–64). Each one needs its own space in `/work`. |
| `OBSCURA_TRUSTED_PROXIES` | none | none | Comma-separated IPs/CIDRs of reverse proxies whose `X-Forwarded-For` header is trusted, see [trusted proxies](#trusted-proxies). |
| `OBSCURA_LOG_LEVEL` | `info` | `info` | `debug`, `info`, `warn` or `error`. Logs never contain titles, tags, file names or ffmpeg output. |
| `TMPDIR` | – | `/work` | Obscura sets it to `OBSCURA_WORK_DIR` itself; set in the image as well so nothing can fall back to a temp directory on disk. |

In Compose, `OBSCURA_UID` and `OBSCURA_GID` (default `10001`) select the user
the container runs as; both the `user:` and the owner of the `/work` tmpfs
follow them.

With an `https` origin the session cookie is `__Host-obscura_session`
(`Secure`, `HttpOnly`, `SameSite=Strict`); the server also sends HSTS.

</details>

### Sizing

These values must fit together:

- **`/work` tmpfs** must hold the largest output video plus some slack. When a
  video is remuxed, the output is about as large as the upload; a
  downscaled transcode is usually much smaller. Images, GIFs and text files need almost
  nothing there.
  With `OBSCURA_WORKERS` > 1 the requirement multiplies.
- **`mem_limit`** = tmpfs size + 1–2 GB for Obscura and ffmpeg. The tmpfs
  counts towards the container's memory limit. Set `memswap_limit` to the same
  value.
- **`OBSCURA_MAX_UPLOAD`** should not exceed the tmpfs size, and the proxy's
  body limit (`client_max_body_size`, `max_size`) should equal it.
- **Disk:** besides the library itself, `data/tmp/` holds the encrypted upload
  while it is processed (about the upload size).

The defaults (4 GB uploads, 4 GB tmpfs, 6 GB memory limit) fit a host with
8 GB RAM. For smaller hosts, lower all three together, e.g. `OBSCURA_MAX_UPLOAD:
1G`, `/work:size=1G` and `mem_limit`/`memswap_limit: 2500m`.

## Updating

Back up `data/` first (see [backup and restore](#backup-and-restore)), then:

```bash
docker compose pull && docker compose up -d
```

A restart locks the vault and cancels uploads that are still being processed. If
`docker-compose.yml` changed in this repository, update your copy as well.

<details>
<summary><b>Pinning a version and rolling back</b></summary>

Every push to `main` that passes all tests is published under two tags:

- `latest`: the newest version, used by default.
- `sha-<commit>`: exactly this commit (first 7 characters of its hash), e.g.
  `sha-1a2b3c4`.

Tags ending in `-amd64` or `-arm64` are the parts these are assembled from. They
are pushed before all tests have finished, so do not deploy them.

To pin a version, set its tag in `.env`:

```dotenv
OBSCURA_TAG=sha-1a2b3c4
```

This shows the commit of the running version:

```bash
docker inspect obscura --format '{{index .Config.Labels "org.opencontainers.image.revision"}}'
```

To roll back, set `OBSCURA_TAG` to the previous version and run the update
command again. An older version refuses to open data in a newer format; in that
case, also restore the backup made before the update.

</details>

## Backup and restore

Back up the whole `data/` directory. It is safe to store anywhere, since
everything in it is encrypted:

| Path | Content |
|---|---|
| `auth.json` | Argon2id parameters, salt and the wrapped data key. **Without it nothing can be decrypted**, even with the right password. |
| `catalog.enc` | Encrypted catalog with all titles, tags and media metadata. |
| `catalog.enc.bak` | Previous catalog generation, used automatically if `catalog.enc` is damaged. |
| `media/` | Encrypted media files (`.venc`). |
| `thumbs/` | Encrypted thumbnails (`.tenc`); text files have none. |
| `orphans/` | Encrypted files without a catalog entry, see below. Only exists if there were any. |

`tmp/` only holds encrypted uploads in progress and is emptied on start; it
does not need to be backed up. For a consistent snapshot, stop the container
or make sure no upload is running and no titles or tags are being edited.

To restore, put the files back into `data/` (owned by the container user) and
start Obscura. A backup is only as good as your memory of the password: it
cannot be recovered. Each backup opens with the password that was valid when
it was taken.

<details>
<summary><b>The <code>orphans/</code> directory</b></summary>

When the vault is unlocked, media files and thumbnails that the catalog does
not list are moved to `orphans/`, never deleted. This happens when an older
catalog was loaded, and occasionally after a crash during an upload or a
deletion, so the directory can also contain media you meant to delete. The web
interface does not show these files. If you restore a catalog that lists them,
stop Obscura and move them back: `.venc` files to `media/`, `.tenc` files to
`thumbs/`. Otherwise, delete the directory once you are sure that you
do not need them.

</details>

## Security in detail

### Encryption

The master password is stretched with Argon2id into a key
that wraps a random 256-bit data key (`auth.json`). The data key never touches
the disk unwrapped. Media files are encrypted in 64 KiB chunks with
AES-256-GCM (each chunk authenticated and bound to its position and file), so
any byte range can be decrypted for playback. The catalog with all metadata is
a single AES-256-GCM blob. While the vault is unlocked the data key lives only
in the server's memory; the vault locks itself as soon as the last session ends
(logout, inactivity timeout, manual lock or restart) and no upload is being
processed.

### What Obscura protects against

- Offline access to the disk or to backups (stolen disk, compromised backup
  target, decommissioned SSD): content, titles, tags and thumbnails are
  unreadable without the master password.
- Tampering with the stored data: modified, swapped or truncated files and
  chunks are detected when they are read.
- Leftovers in the browser cache: all API responses are sent with `no-store`.

### What Obscura does not protect against

- An attacker with root access to the **running** host while the vault is
  unlocked. They can read process memory, the `/work` tmpfs and traffic inside
  the container.
- A compromised browser or device of the user.
- **Metadata about the collection.** The number of files in `media/` and
  `thumbs/`, their (encrypted) sizes and timestamps are visible on disk. The
  size hints at the media type (images are usually much smaller than videos),
  a media file without a thumbnail is a text file, and the exact size may
  identify a publicly known file.
- **Losing the master password.** There is no recovery, reset or backdoor.
  Without the password, all data is permanently lost. Store it in a password
  manager.

### Changing the password

Changing the password only re-wraps the data key in `auth.json`; the media
stay encrypted with the same key. Anyone holding an old `auth.json` together
with the old password can therefore also decrypt files added later. If an old
password may be compromised, delete old copies of `auth.json` (including those
in backups).

### Container hardening

`docker-compose.yml` sets up the following:

- `/work` is a `tmpfs` (RAM only) for ffmpeg output; it is the only writable
  place besides `/data`, the root file system is read-only.
- `mem_limit` equals `memswap_limit`, so the container's memory, including the
  tmpfs, is never swapped out.
- `ulimits: core: 0` disables core dumps, which would contain the data key.
- All capabilities are dropped and `no-new-privileges` is set.
- The image has a health check against `/api/status` (it assumes the default
  listen port 8080).

### Swap and core dumps

The tmpfs and the server's memory (including the data key and decrypted
chunks) can be written to swap. The Compose file forbids swap for the
container (`memswap_limit` = `mem_limit`) and disables core dumps. In addition,
**disable swap on the host or use only encrypted swap**:

```bash
sudo swapoff -a
```

and remove swap entries from `/etc/fstab` (or set up encrypted swap with your
distribution's tools). If the host pipes core dumps to a handler
(`/proc/sys/kernel/core_pattern` starting with `|`, e.g. `systemd-coredump`),
make sure it respects the container's core limit or stores nothing; a crashing
ffmpeg process holds decrypted media.

## Development

Required tools: Go (see `go.mod`), Node.js 24 with npm, ffmpeg/ffprobe in
`PATH`, plus [golangci-lint](https://golangci-lint.run/) v2 and
[govulncheck](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) for
`make check`. Docker is optional.

| Command | What it does |
|---|---|
| `make dev` | Backend on `localhost:8080` and the Vite dev server with hot reload on <http://localhost:5173>. |
| `make run` | Builds everything and serves it on <http://localhost:8080>. |
| `make build` | Builds the frontend into `internal/web/dist/` and a static binary `bin/obscura` with the frontend embedded. |
| `make test` | Fast tests (Go and frontend), skips the ffmpeg integration tests. |
| `make check` | Lint, all tests including ffmpeg integration tests, vulnerability check. Must pass before every merge. |
| `make fuzz` | Runs every fuzz target (`FUZZTIME=30s` each by default). |
| `make docker` | Builds the Docker image `obscura:latest`. |
| `make docker-smoke` | Builds the image and runs [`scripts/docker-smoke.sh`](scripts/docker-smoke.sh): setup, upload, Range request and lock against a hardened container. |

`make dev` and `make run` keep their data in `./data` and `./work`. `./work`
is a normal directory there, so do not use real media during development
unless you mount a tmpfs on it.

### Building the image yourself

In a checkout of this repository, the additional Compose file
`docker-compose.build.yml` builds the image locally instead of pulling it:

```bash
docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build
```

## License

Obscura is licensed under version 3 of the
[GNU Affero General Public License](LICENSE) (`AGPL-3.0-only`). If you run a
modified version that others use over a network, you must offer them its source
code.
