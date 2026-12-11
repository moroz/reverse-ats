VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all build build-web build-all test clean

all: build

build-web:
	pnpm --dir web install --frozen-lockfile || pnpm --dir web install
	pnpm --dir web build

build: build-web
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/jobhunt ./cmd/jobhunt

build-go:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/jobhunt ./cmd/jobhunt

build-all: build-web
	@mkdir -p dist
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/jobhunt-linux-amd64 ./cmd/jobhunt
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/jobhunt-linux-arm64 ./cmd/jobhunt
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/jobhunt-darwin-amd64 ./cmd/jobhunt
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/jobhunt-darwin-arm64 ./cmd/jobhunt
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/jobhunt-windows-amd64.exe ./cmd/jobhunt
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/jobhunt-windows-arm64.exe ./cmd/jobhunt

test:
	go test -race ./...

clean:
	rm -rf bin dist
