# syntax=docker/dockerfile:1

FROM docker.io/library/golang:1.27 AS builder

ARG VERSION=dev
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/fibonacci \
    ./cmd/fibonacci

FROM scratch

COPY --from=builder /out/fibonacci /fibonacci

USER 10001:10001
EXPOSE 8080 9090

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD ["/fibonacci", "healthcheck"]

ENTRYPOINT ["/fibonacci"]
