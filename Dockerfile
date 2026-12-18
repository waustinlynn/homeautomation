FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder

WORKDIR /src

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=none

COPY go.mod ./
COPY . .

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/homeautomation ./cmd/server

FROM gcr.io/distroless/static-debian12

COPY --from=builder /out/homeautomation /homeautomation

EXPOSE 80

ENTRYPOINT ["/homeautomation"]
