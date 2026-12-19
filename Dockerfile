FROM alpine:latest AS runtime

# Install dependencies
RUN apk --no-cache add ca-certificates tzdata shadow su-exec

# Set the working directory
WORKDIR /listmonk

COPY config.toml.sample config.toml

# Copy the entrypoint script
COPY docker-entrypoint.sh /usr/local/bin/

# Make the entrypoint script executable
RUN chmod +x /usr/local/bin/docker-entrypoint.sh

# Expose the application port
EXPOSE 9000

# Set the entrypoint
ENTRYPOINT ["docker-entrypoint.sh"]

# Define the command to run the application
CMD ["./listmonk"]

# GoReleaser 的上下文只包含已打包的目标平台二进制和运行时文件。
FROM runtime AS release
COPY listmonk .

# 本地和 Compose 构建在构建机上运行 Bun 和 stuffbin，仅交叉编译 Go 程序。
FROM --platform=$BUILDPLATFORM oven/bun:1.4.3 AS bun
FROM --platform=$BUILDPLATFORM golang:1.27.3-trixie AS build
COPY --from=bun /usr/local/bin/bun /usr/local/bin/bun
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY Makefile ./
COPY queries/ queries/
COPY scripts/build-icons.py scripts/
COPY static/ static/
RUN --mount=type=cache,target=/root/.bun/install/cache make build-frontend

COPY cmd/ cmd/
COPY internal/ internal/
COPY models/ models/
COPY i18n/ i18n/
COPY config.toml.sample permissions.json schema.sql ./
ARG TARGETARCH
ARG REVISION=local
ARG LISTMONK_VERSION=listmonk_diy
RUN --mount=type=cache,target=/root/.cache/go-build \
    make dist GOOS=linux GOARCH="$TARGETARCH" LAST_COMMIT="$REVISION" VERSION="$LISTMONK_VERSION"

FROM runtime
COPY --from=build /src/listmonk .
