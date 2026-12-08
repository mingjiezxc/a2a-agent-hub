#!/usr/bin/env bash
# Local Go caches: the sandboxed home module cache is read-only.
export GOMODCACHE="${GOMODCACHE:-$PWD/.gomodcache}"
export GOCACHE="${GOCACHE:-$PWD/.gocache}"
export GOPATH="${GOPATH:-$PWD/.gopath}"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
export GOFLAGS="${GOFLAGS:--mod=mod}"
