.PHONY: run test build-arm64 docker-build docker-run

PORT ?= 8081

run:
	set -a; if [ -f .env ]; then . ./.env; fi; set +a; PORT=$(PORT) go run ./cmd/server

test:
	go vet ./... && go test -race -v ./...

build-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/homeautomation-arm64 ./cmd/server

docker-build:
	docker build -t homeautomation:local .

docker-run:
	docker run --rm -e PORT=8080 -p 8080:8080 homeautomation:local
