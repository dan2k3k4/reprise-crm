# Tool versions live here only; CI runs these same targets.
GOLANGCI    := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
ifeq ($(shell uname -s),Darwin)
# the oldest macOS the app supports (Go 1.27 needs 13); also silences linker warnings about newer SDK objects
export MACOSX_DEPLOYMENT_TARGET := 13.0
export CGO_LDFLAGS := -mmacosx-version-min=13.0
endif
GOVULNCHECK := go run golang.org/x/vuln/cmd/govulncheck@v1.10.0
COVERAGE_MIN := 82

.PHONY: all web build app run test e2e lint fmt vuln check clean

all: check build

web/node_modules: web/package-lock.json
	cd web && npm ci --no-fund --no-audit
	@touch $@

## web: compile the TypeScript into web/dist (embedded in the binary)
web: web/node_modules
	cd web && npm run build

## build: a single binary in bin/reprise
build: web
	go build -trimpath -ldflags "-s -w" -o bin/reprise ./cmd/reprise

## app: dist/Reprise.app on macOS (an archive on Linux or Windows)
app: web
	build/package.sh 0.0.0-dev $$(go env GOARCH)

run: build
	./bin/reprise serve

## test: Go tests with the race detector; fails below COVERAGE_MIN percent
test:
	go test -race -coverpkg=./... -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | awk '/^total:/ { sub("%", "", $$3); \
		if ($$3 + 0 < $(COVERAGE_MIN)) { print "coverage " $$3 "% is below $(COVERAGE_MIN)%"; exit 1 } \
		print "coverage " $$3 "%" }'

## lint: golangci-lint (see .golangci.yml), strict TypeScript and Biome (lint + format)
lint: web/node_modules
	$(GOLANGCI) run ./...
	cd web && npm run typecheck && npm run lint

## fmt: gofumpt + goimports, Biome
fmt: web/node_modules
	$(GOLANGCI) fmt ./...
	cd web && npm run format

## vuln: known vulnerabilities in Go and npm dependencies
vuln: web/node_modules
	$(GOVULNCHECK) ./...
	cd web && npm audit --audit-level=moderate

## e2e: the real app in Chrome, with a fake AI tool, browser opener and clipboard
e2e: build
	cd web && ./node_modules/.bin/playwright test

check: lint test vuln e2e

clean:
	rm -rf bin coverage.out web/dist/*.js
