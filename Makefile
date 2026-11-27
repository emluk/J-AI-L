VERSION   ?= 0.4.0
GOFLAGS_R := -trimpath
LDFLAGS   := -s -w -X agentws/internal/worker.Version=$(VERSION)
WAILS_TAGS := desktop,production,webkit2_41

.PHONY: all worker provisioner frontend desktop guest-binaries arch-package test test-go test-frontend test-integration dev-ui clean

all: worker provisioner desktop

## Worker and provisioner: static, independently deployable binaries.
worker:
	CGO_ENABLED=0 go build $(GOFLAGS_R) -ldflags '$(LDFLAGS)' -o bin/aw-worker ./cmd/worker

provisioner:
	CGO_ENABLED=0 go build $(GOFLAGS_R) -ldflags '$(LDFLAGS)' -o bin/aw-provisioner ./cmd/provisioner

## Linux binaries installed into WSL2 / macOS guests (bundled with those apps).
guest-binaries:
	./scripts/build-guest-binaries.sh bin/guest $(VERSION)

## Frontend: builds into internal/ui/dist, which the desktop binary embeds.
frontend:
	cd frontend && npm ci && npm run build

## Desktop app (Linux: requires webkit2gtk-4.1 and gtk3).
desktop: frontend
	go build $(GOFLAGS_R) -tags $(WAILS_TAGS) -ldflags '-s -w' -o bin/agent-workspace ./cmd/desktop

## Installable Arch package in dist/arch (install with `sudo pacman -U`).
arch-package:
	mkdir -p dist/arch
	tar --exclude-vcs --exclude=./bin --exclude=./dist --exclude=./frontend/node_modules \
		--exclude='./internal/ui/dist/assets' --transform 's,^\.,agent-workspace-$(VERSION),' \
		-czf dist/arch/agent-workspace-$(VERSION).tar.gz .
	cp packaging/arch/PKGBUILD dist/arch/
	cd dist/arch && makepkg -f --cleanbuild
	@echo; echo "Install with: sudo pacman -U $$(ls dist/arch/*.pkg.tar.zst)"

test: test-go test-frontend

test-go:
	go vet ./...
	go test ./...

test-frontend:
	cd frontend && npx tsc -p . && npx vitest run

## Real Docker lifecycle (set AW_IT_ALLOW_ROOTFUL=1 on a rootful development daemon).
test-integration:
	AW_IT_DOCKER=1 go test -count=1 -v -run Integration ./internal/worker

## Frontend in a browser against the built-in development mock.
dev-ui:
	cd frontend && npx vite

clean:
	rm -rf bin
	find internal/ui/dist -mindepth 1 ! -name index.html -delete
