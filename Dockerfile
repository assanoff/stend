ARG GO_VERSION=1.27

#############################
# Backend build
#############################
# The builder runs natively and cross-compiles for the target platform, so a
# multi-arch build does not compile Go under emulation.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS backend
RUN apk add --no-cache make
# Release tag (v0.1.0); empty → `stend version` prints "(devel)", .git is not in the context.
ARG VERSION=
ARG TARGETOS
ARG TARGETARCH
WORKDIR /go/src/stend
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH CGO_ENABLED=0 make VERSION=$VERSION RELEASE=1 build

#############################
# Final image
#############################
# debian-slim (glibc): the official hurl ships glibc builds only, so hurl/hurlfmt
# come from the .deb for the Hurl runner. The stend binary is static (CGO off).
# wget is for compose healthchecks.
FROM debian:bookworm-slim
WORKDIR /opt/stend
EXPOSE 8080 8081

ARG HURL_VERSION=8.0.1
RUN ARCH="$(dpkg --print-architecture)" \
 && apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates wget \
 && wget -qO /tmp/hurl.deb "https://github.com/Orange-OpenSource/hurl/releases/download/${HURL_VERSION}/hurl_${HURL_VERSION}_${ARCH}.deb" \
 && apt-get install -y --no-install-recommends /tmp/hurl.deb \
 && rm -f /tmp/hurl.deb \
 && rm -rf /var/lib/apt/lists/*

COPY --from=backend /go/src/stend/build/stend ./stend

CMD ["./stend", "serve"]
