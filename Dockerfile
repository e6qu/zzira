# Build stage: compile the server (static) and the browser worker (wasm).
# The Go image comes from the Amazon ECR Public copy of Docker's official
# images, pinned to the same index digest Docker Hub serves: Docker Hub limits
# anonymous pulls per address, and the shared CI runners exhaust it.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X github.com/e6qu/zzira/internal/build.Version=$VERSION" -o /out/zzira-server ./cmd/server
RUN CGO_ENABLED=0 GOOS=js GOARCH=wasm go build -trimpath -ldflags "-s -w -X github.com/e6qu/zzira/internal/build.Version=$VERSION" -o /out/zzira-worker.wasm ./cmd/client
RUN mkdir -p web/static/wasm \
 && cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/static/wasm/wasm_exec.js \
 && cp /out/zzira-worker.wasm web/static/zzira-worker.wasm \
 && make compressed-assets

# Runtime: scratch — the static binary is the entire dependency surface.
FROM scratch
COPY --from=build /out/zzira-server /zzira-server
COPY --from=build /src/web/static /static
# The demo scenario the -mode=demo flag defaults to. Without it in the image,
# the documented `docker compose exec zzira /zzira-server -mode=demo` answers
# "open demo/company.json: no such file or directory" -- the mode cannot build
# a company anywhere but a source checkout. The default path is relative and
# the working directory of a scratch image is /, so /demo/company.json is
# exactly what the flag already looks for.
COPY demo/company.json /demo/company.json
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
ENV STATIC_DIR=/static \
    DATA_DIR=/data \
    SERVER_PORT=8080
USER 65532:65532
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/zzira-server"]
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s CMD ["/zzira-server", "-healthcheck"]
