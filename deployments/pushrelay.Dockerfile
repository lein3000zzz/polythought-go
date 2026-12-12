# syntax=docker/dockerfile:1

# The push relay, which forwards alerts for the Polythought app, each sealed for its
# phone, to Firebase Cloud Messaging. Build from the repository root:
#   docker build -f deployments/pushrelay.Dockerfile -t polythought-pushrelay .
# On the builder's own platform, Go cross-compiling for the image's: no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build

ARG TARGETOS TARGETARCH

WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY pkg ./pkg

# The version a release was tagged and the commit it was built from; dev for a build from
# the code.
ARG VERSION=dev
ARG COMMIT=

RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -o /out/pushrelay \
      -ldflags="-s -w -X github.com/lein3000zzz/polythought-go/internal/buildinfo.version=${VERSION} -X github.com/lein3000zzz/polythought-go/internal/buildinfo.commit=${COMMIT}" \
      ./cmd/pushrelay

# The installations' file lives here, the relay's to write: a volume, so it outlives the
# container.
RUN mkdir -p /out/data

# static: no libc needed with CGO off; it carries the CA certificates FCM and Google's
# token endpoint are reached with.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/pushrelay /pushrelay
COPY --from=build --chown=nonroot:nonroot /out/data /data

ENV PUSHRELAY_DATA=/data/pushrelay.db
VOLUME /data
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["/pushrelay", "health"]

ENTRYPOINT ["/pushrelay"]
CMD ["serve"]
