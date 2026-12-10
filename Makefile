SHELL := /bin/bash
.SHELLFLAGS := -eu -o pipefail -c

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GOFLAGS_LOCAL := -trimpath
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all web web-deps build build-go dev test lint fmt tidy web-check image clean

all: build

web-deps:
	cd web && pnpm install

web: web-deps
	cd web && pnpm build

build: web build-go

build-go:
	@bash -c 'source scripts/goenv.sh && CGO_ENABLED=0 go build $(GOFLAGS_LOCAL) -ldflags "$(LDFLAGS)" -o bin/a2a-agent-hub ./cmd/server'

dev:
	scripts/dev.sh

test:
	@bash -c 'source scripts/goenv.sh && go test -race ./...'

lint:
	@bash -c 'source scripts/goenv.sh && out=$$(gofmt -l $$(find . -name "*.go" -not -path "./.gomodcache/*" -not -path "./.gocache/*" -not -path "./.gopath/*" -not -path "./e2e/.gomodcache/*" -not -path "./e2e/.gocache/*" -not -path "./e2e/.gopath/*")); if [ -n "$$out" ]; then echo "$$out"; exit 1; fi; go vet ./...'

fmt:
	@bash -c 'source scripts/goenv.sh && gofmt -w $$(find . -name "*.go" -not -path "./.gomodcache/*" -not -path "./.gocache/*" -not -path "./.gopath/*" -not -path "./e2e/.gomodcache/*" -not -path "./e2e/.gocache/*" -not -path "./e2e/.gopath/*")'

tidy:
	@bash -c 'source scripts/goenv.sh && go mod tidy'

web-check: web-deps
	cd web && pnpm lint && pnpm typecheck && pnpm test

image:
	docker build --build-arg VERSION=$(VERSION) -t a2a-agent-hub:$(VERSION) -t a2a-agent-hub:local .

clean:
	rm -rf bin internal/webui/dist/assets internal/webui/dist/index.html
