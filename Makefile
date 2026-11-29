.DEFAULT_GOAL := help

.PHONY: help dev test test-unit test-browser lint build

help:
	@printf '%s\n' \
		'dev              Run the current Go source with debug logging' \
		'test             Run unit and browser tests' \
		'test-unit        Run Go unit tests' \
		'test-browser     Run Playwright tests' \
		'lint             Check Go formatting, run go vet, and check app JavaScript syntax' \
		'build            Build bin/fast-fotos'

dev:
	LOG_LEVEL=debug PHOTO_ROOT=./test-photos DATABASE_PATH=./test-data/fast-fotos.db go run ./cmd/fast-fotos

test: test-unit test-browser

test-unit:
	go test ./...

test-browser:
	npm run test:e2e

lint:
	@unformatted="$$(find cmd internal -type f -name '*.go' -print0 | xargs -0 gofmt -l)"; \
	if [ -n "$$unformatted" ]; then \
		printf 'Go files need formatting:\n%s\n' "$$unformatted"; \
		exit 1; \
	fi
	go vet ./...
	node -c internal/app/static/app.js

build:
	mkdir -p bin
	CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o bin/fast-fotos ./cmd/fast-fotos
