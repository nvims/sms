# syntax=docker/dockerfile:1

# Build stage. The Go version must match the toolchain line in go.mod;
# `make check` fails if they differ. Images are pinned by multi-arch digest
# and Dependabot keeps them current.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build

WORKDIR /src

# Static binary, reproducible paths, and never download a different toolchain.
ENV CGO_ENABLED=0 \
    GOTOOLCHAIN=local \
    GOFLAGS=-trimpath

COPY go.mod go.sum ./
COPY api/ api/
COPY cmd/ cmd/
COPY internal/ internal/

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -ldflags="-s -w -buildid=" -o /out/sms ./cmd/sms

# Runtime stage: distroless static, no shell or package manager, non-root.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

LABEL org.opencontainers.image.title="NVIMS Student Management System" \
      org.opencontainers.image.source="https://github.com/nvims/sms" \
      org.opencontainers.image.licenses="MIT"

COPY --from=build /out/sms /sms

USER nonroot:nonroot
ENV SMS_HTTP_ADDR=:8080
EXPOSE 8080

# No shell or curl in the image: the binary checks itself.
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/sms", "healthcheck"]

ENTRYPOINT ["/sms"]
CMD ["serve"]
