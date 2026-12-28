.PHONY: web test build-windows build-linux build-all clean

VERSION ?= 1.8.0

web:
	cd web && npm install && npm run build

test:
	go test -v ./...

build-windows: web
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.Version=$(VERSION)" -o bin/agentd.exe ./cmd/agentd
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.Version=$(VERSION)" -o bin/remote-agent-server.exe ./cmd/server

build-linux: web
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.Version=$(VERSION)" -o bin/remote-agent-server-linux-amd64 ./cmd/server

build-all: build-windows build-linux

clean:
	rm -rf bin web/dist
