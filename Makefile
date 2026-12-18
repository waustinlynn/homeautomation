.PHONY: run run-connect test build-arm64 docker-build docker-run

PORT ?= 8081

run:
	set -a; if [ -f .env ]; then . ./.env; fi; set +a; PORT=$(PORT) go run ./cmd/server

run-connect: docker-build
	@mkdir -p .local-data
	@if [ -f .spotify-token.json ] && [ ! -f .local-data/spotify-token.json ]; then cp .spotify-token.json .local-data/spotify-token.json; fi
	@if [ -f .spotify-recent.json ] && [ ! -f .local-data/spotify-recent.json ]; then cp .spotify-recent.json .local-data/spotify-recent.json; fi
	@ENV_FLAG=""; if [ -f .env ]; then ENV_FLAG="--env-file .env"; fi; \
	docker run --rm --init --network host --read-only \
		-v "$(CURDIR)/.local-data:/data" \
		$$ENV_FLAG \
		-e PORT=$(PORT) \
		-e SPOTIFY_TOKEN_FILE=/data/spotify-token.json \
		homeautomation:local

test:
	go vet ./... && go test -race -v ./...

build-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/homeautomation-arm64 ./cmd/server

docker-build:
	docker build -t homeautomation:local .

docker-run:
	docker run --rm -e PORT=8080 -p 8080:8080 homeautomation:local
