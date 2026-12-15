# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/v-sftp .

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 v-sftp \
    && adduser -S -D -H -u 10001 -G v-sftp v-sftp \
    && mkdir -p /var/lib/v-sftp/files /var/lib/v-sftp/logs \
    && chown -R 10001:10001 /var/lib/v-sftp
WORKDIR /app
COPY --from=build --chown=10001:10001 /out/v-sftp /usr/local/bin/v-sftp
COPY --from=build --chown=10001:10001 /src/sqlite_ddl.sql /src/postgres_ddl.sql ./
ENV LISTEN_ADDR=0.0.0.0:2022 \
    HEALTH_ADDR=0.0.0.0:8081 \
    HOST_KEY_PATH=/var/lib/v-sftp/host_key \
    DB_TYPE=sqlite \
    DB_DSN=/var/lib/v-sftp/sftp.db \
    STORAGE_BACKEND=database \
    BASE_FS_ROOT=/var/lib/v-sftp/files \
    LOG_PATH=/var/lib/v-sftp/logs/sftp.log \
    LOG_LEVEL=info \
    WEB_ADDR=127.0.0.1:8082 \
    WEB_COOKIE_SECURE=true
USER 10001:10001
EXPOSE 2022/tcp 8081/tcp 8082/tcp
VOLUME ["/var/lib/v-sftp"]
ENTRYPOINT ["/usr/local/bin/v-sftp"]
CMD ["serve"]
