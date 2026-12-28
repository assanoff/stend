ARG GO_VERSION=1.27
# The version of hurl: the tag of its official image, the base of the final image.
ARG HURL_VERSION=8.0.1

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
# The licenses of Go and of the modules in the binary ask to go with it: their
# texts and notices, by module. A module without one stops the build.
RUN set -eu; \
    mkdir -p licenses/go; \
    cp "$(go env GOROOT)/LICENSE" licenses/go/; \
    for mod in $(go version -m build/stend | awk '$1 == "dep" {print $2}'); do \
        dir=$(go list -m -f '{{.Dir}}' "$mod"); \
        files=$(cd "$dir" && find . -type f ! -path '*/testdata/*' ! -name '*.go' \
            \( -iname 'licen[cs]e*' -o -iname 'notice*' -o -iname 'copying*' -o -iname 'patents*' \)); \
        [ -n "$files" ] || { echo "no license in $mod" >&2; exit 1; }; \
        for f in $files; do \
            mkdir -p "licenses/$mod/$(dirname "$f")"; \
            cp "$dir/$f" "licenses/$mod/$f"; \
        done; \
    done

#############################
# Final image
#############################
# The official image of hurl: Alpine with hurl and hurlfmt built for musl by the
# Hurl project, ca-certificates, and busybox wget for compose healthchecks. The
# stend binary is static (CGO off) and runs on it as is. hurl sends requests
# through the libcurl of Alpine; the libcurl 7.88 of debian bookworm, the base
# before, sent an empty chunked body without its last chunk.
FROM ghcr.io/orange-opensource/hurl:${HURL_VERSION}
WORKDIR /opt/stend
EXPOSE 8080 8081
# stend serve listens on 127.0.0.1 by default. In a container that is the
# container alone: other containers and the published ports need every address.
ENV STEND_HOST=0.0.0.0

COPY LICENSE NOTICE.md /usr/share/licenses/stend/
COPY --from=backend /go/src/stend/licenses /usr/share/licenses/stend/modules
COPY --from=backend /go/src/stend/build/stend ./stend

# The image of hurl runs hurl; this one runs the server of stend.
ENTRYPOINT []
CMD ["./stend", "serve"]
