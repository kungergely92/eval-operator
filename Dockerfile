# Build from the repository root:
#   docker build -f Dockerfile -t eval-operator:dev .
# or simply `make docker-build` (linux/amd64 by default).
# The builder runs on the build machine's own platform and cross-compiles,
# so building for linux/amd64 on an arm64 Mac needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder

# Set automatically by BuildKit. The binary matches the platform you build
# for: arm64 for kind on an Apple Silicon Mac, amd64 for most cloud nodes.
# (Hardcoding GOARCH=amd64 gives an image that won't run on an arm64 kind node.)
ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /workspace

COPY go.mod go.sum ./
RUN go mod download

COPY api/ api/
COPY cmd/ cmd/
COPY internal/ internal/

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o manager ./cmd

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=builder /workspace/manager .
USER 65532:65532
ENTRYPOINT ["/manager"]
