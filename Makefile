VERSION     ?= 0.5.2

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
	rm -rf rfmpd rfmp-display rfmpd-arm64 rfmp-display-arm64 coverage.out coverage.html