FROM golang:1.26-bookworm AS builder

ENV DEBIAN_FRONTEND=noninteractive
ENV GOTOOLCHAIN=auto

RUN apt-get update && apt-get install -y --no-install-recommends \
    build-essential \
    pkg-config \
    libopencore-amrnb-dev \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /build
COPY src/ ./

RUN CGO_ENABLED=1 GOOS=linux GOARCH=amd64 \
    go build -tags jodu -mod=readonly -ldflags='-s -w' \
    -o /build/jodu-gateway ./cmd/jodu-gateway

FROM debian:bookworm-slim

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
    libopencore-amrnb0 \
    ca-certificates \
    jq \
    iproute2 \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /build/jodu-gateway /usr/local/bin/jodu-gateway
COPY run.sh /usr/local/bin/run.sh
RUN chmod 755 /usr/local/bin/jodu-gateway /usr/local/bin/run.sh

ENTRYPOINT ["/usr/local/bin/run.sh"]
