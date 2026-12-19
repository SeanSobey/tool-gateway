# tg's image for local Docker mode (mode 2): the core, its packs, and the backends that
# cannot come from the tool store (sf, and rd with a JRE). glab, gcx and
# twg come from docker/tools.lock.yaml through `tg tools sync` into the state volume.
# Built locally only: nothing is pushed anywhere. docker/README.md has the steps.
#
# Build from the repository root:
#
#   docker build -f docker/Dockerfile -t tg:local .
#
# Behind a TLS-inspecting network, give the build its CA as a BuildKit secret (never a
# layer): --secret id=build_ca,src=<PEM file>. Downloads use the public registries only.
#
# Every base image is pinned by digest, every package by version or lock file.

ARG DEBIAN_IMAGE=debian:13-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
ARG NODE_IMAGE=node:24.23.0-trixie-slim@sha256:83079001d4ca6bf276035aa1c7b819b9542fc87a858a4fdc52ccc014bbf92143
ARG GO_IMAGE=golang:1.27.4-trixie@sha256:0265811751813d84b20ece57dc7af6c2f9832595c5e8dc3d138f05aca9f9bf28
ARG JRE_IMAGE=eclipse-temurin:21.0.13.1_2-jre-noble@sha256:d8c4be3c3bfbb003cf84ce7ad32dd73533cee8f21bd8a0a1f9a38eaddcdfd443

# ---------------------------------------------------------------------------
# 1. The admin UI, built against the core's API (VITE_API_MODE=http).
FROM ${NODE_IMAGE} AS ui
ARG PNPM_VERSION=10.12.1
ENV npm_config_registry=https://registry.npmjs.org/ \
    npm_config_update_notifier=false \
    npm_config_fund=false \
    npm_config_audit=false
WORKDIR /src/ui
COPY ui/package.json ui/pnpm-lock.yaml ui/.pnpmfile.cjs ./
RUN --mount=type=secret,id=build_ca,target=/run/build-ca/ca.pem,required=false \
    set -eu; \
    if [ -f /run/build-ca/ca.pem ]; then export NODE_EXTRA_CA_CERTS=/run/build-ca/ca.pem; fi; \
    npm install --global "pnpm@${PNPM_VERSION}"; \
    pnpm install --frozen-lockfile
COPY ui/ ./
RUN VITE_API_MODE=http pnpm build --outDir /out/dist --emptyOutDir

# ---------------------------------------------------------------------------
# 2. tg, with the UI embedded (-tags tgui). Modules come from go.sum; the build itself
#    runs with the proxy off.
FROM ${GO_IMAGE} AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=secret,id=build_ca,target=/run/build-ca/ca.pem,required=false \
    SSL_CERT_DIR=/etc/ssl/certs:/run/build-ca go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=ui /out/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOPROXY=off \
    go build -trimpath -tags tgui -o /out/tg ./cmd/tg

# ---------------------------------------------------------------------------
# 3. sf (the Salesforce CLI), at a pinned version; npm installs it from the dependency
#    tree the package itself pins (npm-shrinkwrap.json), with no install scripts (sf's
#    only checks the Node version; npm 11 holds such scripts back for a global install anyway).
FROM ${NODE_IMAGE} AS sf
ARG SF_VERSION=2.126.4
ENV npm_config_update_notifier=false npm_config_fund=false npm_config_audit=false
RUN --mount=type=secret,id=build_ca,target=/run/build-ca/ca.pem,required=false \
    set -eu; \
    if [ -f /run/build-ca/ca.pem ]; then export NODE_EXTRA_CA_CERTS=/run/build-ca/ca.pem; fi; \
    npm install --global --ignore-scripts --registry=https://registry.npmjs.org/ "@salesforce/cli@${SF_VERSION}"

# ---------------------------------------------------------------------------
# 4. rd (the Rundeck CLI), the vendor's release archive, checked by its sha256.
FROM ${DEBIAN_IMAGE} AS rd
ARG UNZIP_VERSION=6.0-29+deb13u1
RUN apt-get update \
 && apt-get install -y --no-install-recommends "unzip=${UNZIP_VERSION}" \
 && rm -rf /var/lib/apt/lists/*
ADD --checksum=sha256:5c04b5e3c662f969a2706f5a28e1857e755751421b7a43a758beea847e81892e \
    https://github.com/rundeck/rundeck-cli/releases/download/v2.2.1/rd-2.2.1.zip /tmp/rd.zip
RUN set -eu; \
    unzip -q /tmp/rd.zip -d /tmp/rd; \
    mv /tmp/rd/rd-2.2.1 /opt/rd; \
    chmod -R a+rX,go-w /opt/rd; \
    chmod 0755 /opt/rd/bin/rd

FROM ${JRE_IMAGE} AS jre

FROM ${NODE_IMAGE} AS node

# ---------------------------------------------------------------------------
# 5. The image.
FROM ${DEBIAN_IMAGE}
ARG CA_CERTIFICATES_VERSION=20250419+deb13u1
# The user the core runs as. A Linux host can build with its own uid and gid so the
# client folder it shares is readable on the host (docker/README.md).
ARG TG_UID=10001
ARG TG_GID=10001

RUN apt-get update \
 && apt-get install -y --no-install-recommends "ca-certificates=${CA_CERTIFICATES_VERSION}" \
 && rm -rf /var/lib/apt/lists/*

COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=jre /opt/java/openjdk /opt/java/openjdk
COPY --from=sf /usr/local/lib/node_modules/@salesforce/cli /usr/local/lib/node_modules/@salesforce/cli
COPY --from=rd /opt/rd /opt/rd
COPY --from=go /out/tg /usr/local/bin/tg
COPY packs /opt/tg/packs
COPY docker/tools.lock.yaml /opt/tg/tools.lock.yaml
COPY --chmod=0755 docker/entrypoint.sh /usr/local/bin/tg-entrypoint

# The two trust stores become links into /tmp/tg-trust, which the entrypoint fills at
# every start (the image's own files, plus any CA mounted at /run/tg-ca), so the root
# filesystem stays read-only and nothing runs as root. The image's own files are kept
# under /opt/tg/trust.
RUN set -eu; \
    ln -s ../lib/node_modules/@salesforce/cli/bin/run.js /usr/local/bin/sf; \
    mkdir -p /opt/tg/trust; \
    mv /etc/ssl/certs/ca-certificates.crt /opt/tg/trust/ca-certificates.crt; \
    ln -s /tmp/tg-trust/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt; \
    mv /opt/java/openjdk/lib/security/cacerts /opt/tg/trust/cacerts; \
    ln -s /tmp/tg-trust/cacerts /opt/java/openjdk/lib/security/cacerts; \
    chmod 0444 /opt/tg/trust/ca-certificates.crt /opt/tg/trust/cacerts; \
    groupadd --gid "${TG_GID}" tg; \
    useradd --uid "${TG_UID}" --gid "${TG_GID}" --home-dir /home/tg --create-home --shell /usr/sbin/nologin tg; \
    mkdir -p /var/lib/tg /tg-client /run/tg-env /run/tg-ca; \
    chown "${TG_UID}:${TG_GID}" /var/lib/tg /tg-client; \
    chmod 0700 /var/lib/tg /tg-client /home/tg

ENV HOME=/home/tg \
    TG_HOME=/var/lib/tg \
    PATH=/opt/rd/bin:/opt/java/openjdk/bin:/usr/local/bin:/usr/bin:/bin

USER ${TG_UID}:${TG_GID}
WORKDIR /home/tg
EXPOSE 8443
ENTRYPOINT ["/usr/local/bin/tg-entrypoint"]
CMD ["serve"]
