# tg in a container (local Docker mode, mode 2)

This folder builds and runs one developer's `tg` core in a container on their own machine,
on their own credentials. It is a **guard-rail, not a boundary**: anything that can run
`docker` can open a shell in the container and read its volume. The core itself (its
configuration, credentials, the client on the host) is described in
[`docs/guide.md`](../docs/guide.md), "Local Docker mode"; this file is the image and the
compose steps.

| File | What it is |
|------|------------|
| `Dockerfile` | The image: multi-stage, every base image pinned by digest |
| `Dockerfile.dockerignore` | What the build may read from the repository (BuildKit reads it beside the Dockerfile) |
| `entrypoint.sh` | Builds the trust stores (the image's own, plus a mounted CA), then runs `tg serve` |
| `compose.yaml` | The service: read-only root, no capabilities, loopback port, one named volume |
| `compose.ca.yaml` | Adds a TLS-inspecting network's CA, mounted read-only |
| `tools.lock.yaml` | glab, gcx and twg for `linux-amd64`, with the vendors' URLs and sha256 values |

## What the image holds

| Part | Version | From |
|------|---------|------|
| Base | Debian 13 (`debian:13-slim`), `ca-certificates` 20250419+deb13u1 | Docker Hub, by digest; Debian's archive |
| Node.js | 24.23.0 | `node:24.23.0-trixie-slim`, by digest (the `node` program only) |
| Java runtime | Temurin 21.0.13.1+2 JRE | `eclipse-temurin:21.0.13.1_2-jre-noble`, by digest |
| `tg` | built from this repository with the admin UI (`-tags tgui`) | `golang:1.27.4-trixie`, by digest; modules from `go.sum`; UI with pnpm 10.12.1 from `ui/pnpm-lock.yaml` |
| `sf` | 2.126.4 | npm, `@salesforce/cli` (its own `npm-shrinkwrap.json` pins the tree) |
| `rd` | 2.2.1 | the vendor's release archive, checked by its sha256 |
| Packs | this repository's `packs/` | |

The glab, gcx and twg programs are not in the image: `tg tools sync` installs them from `tools.lock.yaml`
into the state volume. Teams (`m365`) is refused in a container. Inside the container:
`tg` at `/usr/local/bin/tg`, packs at `/opt/tg/packs`, the lock file at
`/opt/tg/tools.lock.yaml`, Java at `/opt/java/openjdk/bin/java`. `examples/config.docker.yaml` names them.

The image holds no credential, no CA of any network, no registry setting and no
configuration of a backend.

## Build

From the repository root:

```powershell
docker build -f docker/Dockerfile -t tg:local .
```

The build downloads from the public registries only (Docker Hub, the npm registry, the Go
module proxy, the vendor's release for rd). On a network that inspects TLS, give the build
the network's CA as a BuildKit secret, which never becomes part of a layer:
`--secret id=build_ca,src=<PEM file>` (how to export it is below). A build for a Linux
host user is described under "Linux: your own uid".

## Run

1. **Make the folders** (any names; these are examples):
   - a client folder, empty: the core writes its token (`core.token`) and its certificate
     (`core.crt`) there. It is the only folder the container writes to on your machine;
   - an env-file folder holding your credentials as env files (guide.md, "Local Docker
     mode"), mounted read-only;
   - `config.yaml`: a copy of [`examples/config.docker.yaml`](../examples/config.docker.yaml)
     with your name as `docker.owner`. It is mounted read-only.
2. **Point compose at them** and start it, from this folder:

   ```powershell
   $env:TG_CONFIG = 'C:\tg\config.yaml'
   $env:TG_CLIENT_DIR = 'C:\tg\client'
   $env:TG_ENV_DIR = 'C:\tg\env'
   docker compose up -d
   ```

   The state (database, certificate, volume-store secrets, installed tools) lives in the
   named volume `tg-state`. `docker compose down` keeps it; `docker compose down -v`
   deletes it.
3. **Point the `tg` on your machine at it:**

   ```powershell
   $env:TG_CORE_URL = 'https://localhost:8443'
   $env:TG_CORE_DIR = 'C:\tg\client'
   tg core status
   tg whoami
   ```

4. **Install glab, gcx and twg** into the volume: `tg tools sync --reason "first start"`,
   then `tg tools list` shows them `installed`. Behind a TLS-inspecting network this needs
   the network's CA (next section).


## A TLS-inspecting network's CA

The image holds only the public CAs Debian and Temurin ship. If your network inspects TLS,
the backends (and `tg tools sync`) need its CA. Put it, as PEM, in a folder of its own and
add `compose.ca.yaml`:

```powershell
$env:TG_CA_DIR = 'C:\tg\ca'
docker compose -f compose.yaml -f compose.ca.yaml up -d
```

At every start the entrypoint copies the image's CA bundle and Java's truststore into
`/tmp/tg-trust` (a tmpfs) and adds each certificate in the folder's `*.pem` and `*.crt`
files to both: `/etc/ssl/certs/ca-certificates.crt`, which Go (`tg`, glab, gcx) and Node
(sf, with `NODE_USE_SYSTEM_CA`) read, and Java's default `cacerts`,
which rd reads with no JVM switch. Both paths are links into `/tmp/tg-trust` made when the
image was built, so the root filesystem stays read-only and nothing runs as root. With no
CA mounted the image's own two files are used unchanged. A file there with no certificate,
or one Java cannot read, stops the container rather than start it with half a trust store.

**Export it on Windows.** The inspecting proxy's CAs are in your certificate store, and
the container needs the whole chain: the certificate that issues the sites' certificates
(often an intermediate) and every certificate above it up to the root. They usually have
different names, so filtering the store by one name finds only part of the chain. Look at
the issuer of any site's certificate in your browser for the first name, then follow each
certificate's issuer up to the root, in both the root and the intermediate stores:

```powershell
$all = Get-ChildItem Cert:\LocalMachine\Root, Cert:\LocalMachine\CA, Cert:\CurrentUser\Root, Cert:\CurrentUser\CA
# The certificate that issues the sites' certificates: the issuer your browser shows.
$cert = $all | Where-Object Subject -like '*<issuer name>*' | Select-Object -First 1
$chain = @()
while ($cert -and $chain.Count -lt 10) {
  $chain += $cert
  if ($cert.Issuer -eq $cert.Subject) { break }   # the root issued itself
  $issuer = $cert.Issuer
  $cert = $all | Where-Object Subject -eq $issuer | Select-Object -First 1
}
$chain | Format-Table Subject, Issuer, NotAfter -Wrap
$chain | ForEach-Object { "-----BEGIN CERTIFICATE-----`n$([Convert]::ToBase64String($_.RawData, 'InsertLineBreaks'))`n-----END CERTIFICATE-----" } | Set-Content -Encoding ascii C:\tg\ca\network-ca.pem
```

Check the table before you start the container: the last row's subject and issuer must be
the same (the root; if they differ, the root was not in these stores, so find it by the
issuer shown and export it too), no certificate may have expired, and the file must hold
each certificate the proxy does not send with a site's certificate, which is usually every
one above the site's own (the browser's certificate viewer shows the chain).
`(Select-String -Path C:\tg\ca\network-ca.pem -Pattern 'BEGIN CERTIFICATE').Count` gives
the number of certificates in the file. When a store holds two certificates of the same name
(an old and a renewed one), pick the one that has not expired.

**On Linux,** copy the file your administrator installed (often under
`/usr/local/share/ca-certificates/`, ending `.crt`) into the folder. It is a public
certificate, not a secret, but keep it out of the repository and out of the image.

## Linux: your own uid

The core writes `core.token` (mode 0600) into the client folder, a bind mount. On a Linux
host, a file written by uid 10001 is not readable by you unless your uid is 10001. Build the
image with your ids and run it as yourself:

```sh
docker build -f docker/Dockerfile -t tg:local --build-arg TG_UID=$(id -u) --build-arg TG_GID=$(id -g) .
```

Then set `user: "${UID}:${GID}"` in `compose.yaml` (export both first: `export UID GID=$(id -g)`).
A volume made by an image with another uid keeps that owner: start with a new volume. On
Docker Desktop for Windows and macOS the client folder's file modes are not enforced, so
"keep `TG_CORE_DIR` readable only by you" rests on the folder's own permissions on your
machine.

## How compose runs it

- `read_only: true`, with two tmpfs: `/tmp` (the trust stores) and `/home/tg` (the core's
  own home, which a backend's version probe writes to; each connection has its own home on
  the volume). Both are empty at every start.
- `user: "10001:10001"`, `cap_drop: [ALL]`, `no-new-privileges`, `init: true` (an init as
  process 1 reaps what a backend leaves behind), `restart: unless-stopped`.
- `ports: ["127.0.0.1:8443:8443"]`: the host's loopback address only.
- **Healthcheck:** a TLS handshake with the core, trusting only the certificate it wrote
  into the client folder. It sends no token and needs no secret. A bare TCP connect would
  also need none, but the core logs a "TLS handshake error" for every connection that closes
  before the handshake, so it would fill the log; `tg core status` would need the token.

## Remove it

`docker compose down -v` removes the container, its network and the `tg-state` volume
(every secret, the database and the installed tools). Remove the image with
`docker image rm tg:local`, and the client, env-file and CA folders yourself.
