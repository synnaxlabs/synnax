# syntax=docker/dockerfile:1@sha256:4edf897a3ffa55b89f906fc8cc78afdb3f1834cc9c7083565e611a8a7d5fe99e

# The tag must match the go line in go.mod.
FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS builder
WORKDIR /workspace

# Copy go.mod and go.sum files for better caching
COPY freighter/integration/go.mod freighter/integration/go.sum ./freighter/integration/
COPY freighter/go/go.mod freighter/go/go.sum ./freighter/go/
COPY alamos/go/go.mod alamos/go/go.sum ./alamos/go/
COPY x/go/go.mod x/go/go.sum ./x/go/

# Download dependencies with cache mount
WORKDIR /workspace/freighter/integration
ENV GOPROXY=https://proxy.golang.org|direct
RUN --mount=type=cache,target=/go/pkg/mod \
    for attempt in 1 2 3; do \
      go mod download && exit 0; \
      [ "$attempt" -lt 3 ] && sleep $((attempt * 15)); \
    done; \
    exit 1
WORKDIR /workspace

# Copy source code (only what's actually needed)
COPY freighter/go ./freighter/go
COPY freighter/integration ./freighter/integration
COPY alamos/go ./alamos/go
COPY x/go ./x/go

# Build with cache mounts
WORKDIR /workspace/freighter/integration

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -ldflags="-w -s" -o integration main.go

# Runtime image
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
WORKDIR /app
COPY --from=builder /workspace/freighter/integration/integration /app/integration
USER nonroot:nonroot
ENTRYPOINT ["/app/integration"]
