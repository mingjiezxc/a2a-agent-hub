ARG NODE_IMAGE=node:24-slim
ARG GO_IMAGE=golang:1.27-alpine
ARG RUNTIME_IMAGE=alpine:3.22

FROM ${NODE_IMAGE} AS web
ARG NPM_REGISTRY=https://registry.npmmirror.com
WORKDIR /src/web
RUN npm install -g pnpm@9.15.9 --registry=$NPM_REGISTRY
COPY web/package.json web/pnpm-lock.yaml web/.npmrc ./
RUN pnpm config set registry $NPM_REGISTRY && pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM ${GO_IMAGE} AS gobuild
ARG VERSION=dev
ENV GOPROXY=https://goproxy.cn,direct
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/a2a-agent-hub ./cmd/server \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/seed-agents ./cmd/seed-agents

FROM ${RUNTIME_IMAGE}
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 -h /app hub \
    && mkdir -p /data && chown hub:hub /data
COPY --from=gobuild /out/a2a-agent-hub /usr/local/bin/a2a-agent-hub
# seed-agents is the one-shot bootstrap job (cmd/seed-agents): it registers the
# agent directory and binds the Lark bot before the server starts.
# It shares this stage's ENTRYPOINT and HEALTHCHECK, so a Job must override
# `command:` (the manifests do) — otherwise the container starts the server and
# the job never completes.
COPY --from=gobuild /out/seed-agents /usr/local/bin/seed-agents
USER 10001
# DATABASE_URL (PostgreSQL DSN) is supplied through the env file; DB_PATH stays
# as the SQLite path used by the migration tool and the rollback image.
ENV APP_ADDR=:8788 \
    DB_PATH=/data/a2a.db
EXPOSE 8788
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8788/healthz >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/a2a-agent-hub"]
