# Package metadata — single source of truth for all package formats
VERSION     ?= 0.5.2
NAME        := rfmpd
SUMMARY     := RFMP daemon — resilient mesh messaging over AX.25 packet radio
MAINTAINER  := Doug Prostko
LICENSE     := MIT
DEPENDS     := direwolf
CONFLICTS   := brltty

DOCKER_ARGS := --build-arg VERSION=$(VERSION) \
	--build-arg NAME=$(NAME) --build-arg "SUMMARY=$(SUMMARY)" \
	--build-arg "MAINTAINER=$(MAINTAINER)" --build-arg LICENSE=$(LICENSE) \
	--build-arg DEPENDS=$(DEPENDS) --build-arg CONFLICTS=$(CONFLICTS)

# Build the main binary and display binary
build: generate
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w -X main.version=$(VERSION)" -o rfmpd .
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o rfmp-display ./cmd/rfmp-display

generate:
	protoc --go_out=. --go_opt=paths=source_relative internal/protocol/pb/rfmp.proto

build-arm64:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w -X main.version=$(VERSION)" -o rfmpd-arm64 .
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o rfmp-display-arm64 ./cmd/rfmp-display

build-arm64-test: build-arm64
	go test ./... -timeout 30s

build-amd64:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w -X main.version=$(VERSION)" -o rfmpd .
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o rfmp-display ./cmd/rfmp-display

test:
	go test ./...

cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report: coverage.html"

clean:
	rm -rf $(DIST) $(NAME) rfmp-display coverage.out coverage.html