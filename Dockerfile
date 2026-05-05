# syntax=docker/dockerfile:1.7

# --- server builder ---
FROM golang:1.26-alpine AS server
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download || true
COPY server/ ./server/
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags="-s -w" -o /out/evcc-cos ./server

# --- runtime ---
FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=server /out/evcc-cos /app/evcc-cos

# /config is the volume that holds the user-supplied config.yaml.
# Mount it from the host with e.g.
#   docker run -v /path/to/config.yaml:/config/config.yaml:ro ...
VOLUME ["/config"]

EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/app/evcc-cos", "-config", "/config/config.yaml"]
