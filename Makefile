.PHONY: build assets test check

build:
	CGO_ENABLED=0 go build -trimpath -o bin/mcp-pastebin ./cmd/mcp-pastebin

assets:
	npm ci
	npm run build

test:
	go test -race ./...
	npm test

check:
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	$(MAKE) test build
