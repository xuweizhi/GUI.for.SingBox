APP_NAME ?= GUI.for.SingBox
GO ?= go
PNPM ?= pnpm
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO_LDFLAGS ?= -s -w -X guiforcores/bridge.AppVersion=$(VERSION)

.PHONY: install frontend build test test-cores clean

install:
	cd frontend && $(PNPM) install --frozen-lockfile

frontend:
	cd frontend && VITE_APP_VERSION=$(VERSION) $(PNPM) build

build: frontend
	mkdir -p build/bin
	$(GO) build -trimpath -ldflags="$(GO_LDFLAGS)" -o build/bin/$(APP_NAME) .

test: frontend
	$(GO) test ./...
	cd frontend && $(PNPM) test
	node scripts/test-taskworker-paths.mjs
	./scripts/test-headless-systemd-service.sh
	./scripts/test-rebuild-restart-headless.sh

test-cores: frontend
	./scripts/test-sing-box-cores.sh

clean:
	$(GO) clean
