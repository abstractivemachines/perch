GO ?= go
GOPATH ?= $(if $(XDG_DATA_HOME),$(XDG_DATA_HOME),$(HOME)/.local/share)/go
GOMODCACHE ?= $(if $(XDG_CACHE_HOME),$(XDG_CACHE_HOME),$(HOME)/.cache)/go/mod
export GOPATH GOMODCACHE

.PHONY: build test check
build:
	$(GO) build -trimpath -o bin/branchwatch ./cmd/branchwatch

test:
	$(GO) test -race ./...

check: test
	$(GO) vet ./...
