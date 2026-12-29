.PHONY: web test build-windows build-linux build-all clean

VERSION ?= 1.16.0
# Use cmd/server's version unless the server build is explicitly overridden.
SERVER_LDFLAGS = -s -w $(if $(SERVER_VERSION),-X main.Version=$(SERVER_VERSION))

web:
	cd web && npm install && npm run build

test:
	go test -v ./...

build-windows: web
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.Version=$(VERSION)" -o bin/agentd.exe ./cmd/agentd
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="$(SERVER_LDFLAGS)" -o bin/remote-agent-server.exe ./cmd/server

build-linux: web
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="$(SERVER_LDFLAGS)" -o bin/remote-agent-server-linux-amd64 ./cmd/server

build-all: build-windows build-linux

clean:
	rm -rf bin web/dist
