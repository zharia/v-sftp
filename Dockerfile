# SOURCE_DATE_EPOCH fixes image/config timestamps for reproducible BuildKit output.
ARG SOURCE_DATE_EPOCH=0

# Couchbase Lite is a native library. Build on the target architecture rather
# than cross-compiling a Go binary against the wrong architecture's C library.
FROM docker.io/library/golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
ARG SOURCE_DATE_EPOCH
WORKDIR /src
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl build-essential \
    && curl -fsSLO https://packages.couchbase.com/releases/couchbase-release/couchbase-release-1.0-noarch.deb \
    && dpkg -i couchbase-release-1.0-noarch.deb \
    && apt-get update \
    && apt-get install -y --no-install-recommends libcblite-community=4.1.3-2 libcblite-dev-community=4.1.3-2 \
    && rm -rf /var/lib/apt/lists/*
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/v-sftp . \
    && CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/v-sftp-migrate-accounts ./cmd/migrate-accounts \
    && CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/v-sftp-migrate-filesystem ./cmd/migrate-filesystem \
    && touch -d "@${SOURCE_DATE_EPOCH}" /out /out/v-sftp /out/v-sftp-migrate-accounts /out/v-sftp-migrate-filesystem

FROM docker.io/library/ubuntu:noble@sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18
ARG SOURCE_DATE_EPOCH
RUN apt-get update \
    && apt-get upgrade -y --no-install-recommends \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && curl -fsSLO https://packages.couchbase.com/releases/couchbase-release/couchbase-release-1.0-noarch.deb \
    && dpkg -i couchbase-release-1.0-noarch.deb \
    && apt-get update \
    && apt-get install -y --no-install-recommends libcblite-community=4.1.3-2 tzdata \
    && apt-get purge -y --auto-remove curl \
    && rm -rf /var/lib/apt/lists/* couchbase-release-1.0-noarch.deb /var/log/apt/* /var/log/dpkg.log /var/log/alternatives.log \
    && groupadd --system --gid 10001 v-sftp \
    && useradd --system --uid 10001 --gid v-sftp --home-dir /var/lib/v-sftp --no-create-home v-sftp \
    && mkdir -p /var/lib/v-sftp/logs /var/lib/v-sftp/storage /var/lib/v-sftp/filesystems \
    && chmod 0750 /var/lib/v-sftp /var/lib/v-sftp/logs \
    && chmod 0700 /var/lib/v-sftp/storage /var/lib/v-sftp/filesystems \
    && chown -R 10001:10001 /var/lib/v-sftp \
    && find / -xdev \( -path /proc -o -path /sys -o -path /dev -o -path /run \) -prune -o -type d -exec touch -h -d "@${SOURCE_DATE_EPOCH}" {} + \
    && find /var/lib/dpkg /var/lib/apt /var/cache -xdev -type f -exec touch -h -d "@${SOURCE_DATE_EPOCH}" {} + \
    && for generated in /etc/passwd /etc/group /etc/shadow /etc/gshadow /etc/ld.so.cache /etc/timezone /etc/ssl/certs/ca-certificates.crt /var/cache/ldconfig/aux-cache; do \
         if [ -e "$generated" ] || [ -L "$generated" ]; then touch -h -d "@${SOURCE_DATE_EPOCH}" "$generated"; fi; \
       done
WORKDIR /app
COPY --link --from=build --chown=10001:10001 /out/ /usr/local/bin/
ENV LISTEN_ADDR=0.0.0.0:2022 \
    HEALTH_ADDR=0.0.0.0:8081 \
    HOST_KEY_PATH=/var/lib/v-sftp/host_key \
    ADMIN_SOCKET_PATH=/var/lib/v-sftp/admin.sock \
    STORAGE_DB_DIR=/var/lib/v-sftp/storage \
    STORAGE_DB_NAME=v-sftp \
    FILESYSTEM_STORAGE_DIR=/var/lib/v-sftp/filesystems \
    LOG_PATH=/var/lib/v-sftp/logs/sftp.log \
    LOG_LEVEL=info \
    SFTP_SHUTDOWN_GRACE_SECONDS=20
USER 10001:10001
EXPOSE 2022/tcp 8081/tcp
VOLUME ["/var/lib/v-sftp"]
ENTRYPOINT ["/usr/local/bin/v-sftp"]
