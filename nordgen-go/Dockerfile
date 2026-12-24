FROM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN GOTOOLCHAIN=local GOFLAGS=-mod=readonly go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux GOFLAGS=-mod=readonly go build -buildvcs=false -trimpath -ldflags="-s -w -buildid=" -o /out/nordgen ./cmd/nordgen \
    && mkdir -p /out/data \
    && chmod 0700 /out/data

FROM scratch
ENV SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /out/nordgen /usr/local/bin/nordgen
COPY --from=builder --chown=65532:65532 /out/data /data
USER 65532:65532
WORKDIR /data
ENTRYPOINT ["/usr/local/bin/nordgen"]
