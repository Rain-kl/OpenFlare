# syntax=docker/dockerfile:1.7

ARG NODE_VERSION=22
ARG ALPINE_VERSION=3.23

FROM alpine:${ALPINE_VERSION} AS runtime-base

ARG TZ=Asia/Shanghai

RUN apk add --no-cache ca-certificates tzdata postgresql-client && \
    cp /usr/share/zoneinfo/${TZ} /etc/localtime && \
    echo "${TZ}" > /etc/timezone && \
    addgroup -S -g 10001 openflare && \
    adduser -S -D -H -u 10001 -G openflare openflare && \
    mkdir -p /app/data /app/uploads /app/logs /data && \
    chown 10001:10001 /app /app/data /app/uploads /app/logs /data

WORKDIR /app

USER 10001:10001
EXPOSE 3000
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s \
    CMD addr="${APP_ADDR:-:3000}"; wget -q -T 3 -O /dev/null "http://127.0.0.1:${addr##*:}${APP_API_PREFIX:-/api}/health"

ENTRYPOINT ["./openflare-server"]
CMD ["all"]

FROM runtime-base AS prebuilt

ARG TARGETARCH
COPY out/${TARGETARCH}/openflare-server ./openflare-server
COPY --chown=10001:10001 netintel ./data/netintel

FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-alpine AS frontend-builder

ENV PNPM_HOME="/pnpm"
ENV PATH="$PNPM_HOME:$PATH"
ENV NODE_ENV=production
ENV NEXT_STANDALONE_EXPORT=true

RUN corepack enable && corepack prepare pnpm@10.10.0 --activate

WORKDIR /workspace/frontend

COPY frontend/package.json frontend/pnpm-lock.yaml frontend/pnpm-workspace.yaml ./
RUN --mount=type=cache,id=pnpm,target=/pnpm/store \
    pnpm install --frozen-lockfile --store-dir /pnpm/store

COPY frontend/ ./

ARG VERSION=dev
ARG BUILD_DATE=""
ENV NEXT_PUBLIC_APP_VERSION=${VERSION}
ENV NEXT_PUBLIC_APP_BUILD_DATE=${BUILD_DATE}

RUN --mount=type=cache,id=nextjs-cache,target=/workspace/frontend/.next/cache \
    pnpm build:embed

FROM --platform=$BUILDPLATFORM golang:alpine AS backend-builder

ENV GOTOOLCHAIN=""

RUN apk add --no-cache ca-certificates git

WORKDIR /workspace

COPY go.mod go.sum ./
RUN --mount=type=bind,source=docker/go-toolchain.sh,target=/tmp/go-toolchain.sh \
    --mount=type=cache,target=/go/pkg/mod \
    sh /tmp/go-toolchain.sh && go mod download

COPY api/ ./api/
COPY cmd/ ./cmd/
COPY components/shared/edgeassets/ ./components/shared/edgeassets/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
COPY tools/fetch-resource/ ./tools/fetch-resource/
COPY --from=frontend-builder /workspace/frontend/out ./internal/router/root/dist

ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
ARG BUILD_DATE=""

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
      -tags embed_frontend,sqlite_modernc \
      -trimpath \
      -ldflags="-s -w -X github.com/Rain-kl/OpenFlare/internal/platform/buildinfo.Version=${VERSION} -X github.com/Rain-kl/OpenFlare/internal/platform/buildinfo.BuildTime=${BUILD_DATE}" \
      -o /out/${TARGETARCH}/openflare-server \
      ./cmd/server/main.go

FROM --platform=$BUILDPLATFORM golang:alpine AS netintel-fetcher

ARG BUNDLE_NETINTEL=true
ARG NETINTEL_GEOIP_SOURCE=fyralabs

ENV GOTOOLCHAIN=""

RUN apk add --no-cache ca-certificates git

WORKDIR /workspace
COPY go.mod go.sum ./
COPY tools/fetch-resource/ ./tools/fetch-resource/

RUN --mount=type=bind,source=docker/go-toolchain.sh,target=/tmp/go-toolchain.sh \
    --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    mkdir -p /out/netintel && \
    if [ "${BUNDLE_NETINTEL}" = "true" ]; then \
      sh /tmp/go-toolchain.sh && \
      CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /tmp/fetch-resource ./tools/fetch-resource/cmd/fetch-resource && \
      /tmp/fetch-resource --out-dir /out/netintel --preset all --geoip-source "${NETINTEL_GEOIP_SOURCE}" --write-manifest; \
    fi

FROM runtime-base

ARG TARGETARCH

COPY --from=backend-builder /out/${TARGETARCH}/openflare-server ./openflare-server
COPY --chown=10001:10001 --from=netintel-fetcher /out/netintel ./data/netintel
