# syntax=docker/dockerfile:1.7

# --- server builder ---
FROM golang:1.26-alpine AS server
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download || true
COPY server/ ./server/
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=docker
ARG COMMIT=none
ARG DATE=unknown
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath \
    -ldflags="-s -w \
      -X github.com/HappyTobi/evcc-cos/server/version.Version=${VERSION} \
      -X github.com/HappyTobi/evcc-cos/server/version.Commit=${COMMIT} \
      -X github.com/HappyTobi/evcc-cos/server/version.Date=${DATE}" \
    -o /out/evcc-cos ./server
RUN mkdir -p /out/invoices

# --- runtime ---
FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=server /out/evcc-cos /app/evcc-cos
COPY --from=server --chown=nonroot:nonroot /out/invoices /data/invoices

# /config holds config.yaml; /data/invoices persists generated PDFs.
VOLUME ["/config", "/data/invoices"]

EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/app/evcc-cos", "-config", "/config/config.yaml"]
