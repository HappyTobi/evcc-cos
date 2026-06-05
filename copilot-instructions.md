# evcc-cos — Copilot Instructions

## Project summary

`evcc-cos` ("evcc charger on steroids") is an HTTP server that wraps EV
chargers behind one consistent API. It complements [evcc](https://evcc.io/)
by supporting chargers and per-user authorization features evcc doesn't
(in particular the [Tinkerforge WARP](https://www.warp-charger.com/) charger
with NFC-tag-based user identification). evcc-cos is meant to be registered
with evcc as a `custom` charger so evcc can drive WARP through it.

The backend talks to the **evcc REST API** to read loadpoint state and
directly to the WARP HTTP API to control charging. A `users:` config block
maps a user name to {evcc vehicle id, charger, optional charger credentials}
so `?user=<name>` on `/api/evcc/enable` resolves to the right NFC tag and
digest credentials.

This repo is **backend-only** — there is no web UI in this codebase.

## Tech stack

| Layer       | Tool / Library                        | Version       | Notes                                    |
|-------------|---------------------------------------|---------------|------------------------------------------|
| Backend     | Go                                    | latest stable | stdlib first; module `github.com/HappyTobi/evcc-cos` |
| HTTP router | `net/http` (`http.ServeMux`, Go 1.22+ patterns) | stdlib | no gin/chi/echo                          |
| Logging     | `log/slog`                            | stdlib        | text in dev, JSON in prod                |
| Config      | YAML + `gopkg.in/yaml.v3` + `fsnotify` | latest       | hot-reload on file change                |
| Tests       | `testing` (stdlib)                    | stdlib        | table-driven; no testify                 |
| Lint        | `gofmt`, `go vet`, `golangci-lint` v1 | latest        |                                          |
| Runtime     | Go ≥ 1.24                             |               | repo currently builds with Go 1.26       |
| Container   | Docker (single-stage Go build)        |               | **no docker-compose**                    |

## Project structure

```
.
├── copilot-instructions.md
├── readme.md
├── Makefile
├── Dockerfile
├── .golangci.yml
├── .gitignore
├── go.mod
├── go.sum
├── config.yaml              # sample / default config
├── scripts/
│   └── smoke.sh             # CI smoke test
└── server/
    ├── main.go              # entrypoint; wires config, evcc client, chargers, routes
    ├── routes/
    │   └── evcc.go          # handlers for /api/evcc/*
    ├── charger/
    │   ├── charger.go       # Charger interface (see below)
    │   └── warp/            # WARP implementation (HTTP client to WARP API)
    ├── evcc/
    │   └── client.go        # typed REST client for evcc
    ├── config/
    │   └── config.go        # YAML load + fsnotify reload
    └── utils/
        └── response.go      # JSON envelope helpers
```

## Build & run commands

Use `make` — never invent ad-hoc shell commands when a target exists:

| Target         | Command                                                      |
|----------------|--------------------------------------------------------------|
| `make fmt`     | `gofmt -w .`                                                 |
| `make lint`    | `go vet ./...` + `golangci-lint run` (skipped if missing)    |
| `make test`    | `go test ./...`                                              |
| `make build`   | `go build -o bin/evcc-cos ./server`                          |
| `make run`     | `go run ./server`                                            |
| `make smoke`   | builds the server, boots the binary, curls `/api/evcc/*`, asserts status codes (CI-only; requires :8080 free) |
| `make docker`  | `docker build -t evcc-cos .`                                 |

Run in container:
`docker run --rm -p 8080:8080 -v $PWD/config.yaml:/app/config.yaml evcc-cos`.

The server listens on `:8080` by default and exposes the JSON API at
`/api/evcc/*`.

## API contract

All endpoints: `GET`, return JSON, base path `/api/evcc/`. **Every endpoint
requires `?charger=<name>`** identifying which configured charger to act on
(matched case-insensitively against `chargers[].name`). `enable=true` also
requires (or resolves) a `?user=<name>` to identify whose NFC tag/credentials
to use.

Response envelope (always):

```json
{ "ok": true,  "data": { ... }, "error": "" }
{ "ok": false, "data": null,    "error": "human-readable reason" }
```

| Endpoint                    | Required query                              | Optional       |
|-----------------------------|---------------------------------------------|----------------|
| `GET /api/evcc/status`      | `charger=<name>`                            | —              |
| `GET /api/evcc/enabled`     | `charger=<name>`                            | —              |
| `GET /api/evcc/enable`      | `charger=<name>`, `enable=true\|false`      | `user=<name>`  |
| `GET /api/evcc/maxcurrent`  | `charger=<name>`, `current=<int 6..32>`     | —              |

`status` returns: `{ charger, state, enabled, maxCurrent }` and is
sourced **directly from the charger** via `Charger.Status` (it does not
call evcc).
`state` is the IEC 61851 letter (`A`/`B`/`C`/...) so evcc's `custom` charger
type can read it directly via `jq: .data.state`.

HTTP status: `200` for `ok:true`, `400` for bad/missing params, `404` for an
unknown charger name, `502` if evcc/WARP upstream fails, `500` otherwise.
Always include the envelope in the body.

Example:

```bash
curl -s 'http://localhost:8080/api/evcc/status?charger=warp' | jq
curl -s 'http://localhost:8080/api/evcc/maxcurrent?charger=warp&current=12' | jq
curl -s 'http://localhost:8080/api/evcc/enable?charger=warp&enable=true&user=tobi' | jq
```

## Charger abstraction

New chargers implement this interface in `server/charger/<name>/`:

```go
package charger

import "context"

type Charger interface {
    Name() string
    Status(ctx context.Context) (Status, error)
    Enabled(ctx context.Context) (bool, error)
    // user is the charger-side identity (e.g. WARP NFC username); empty when
    // the charger has no user concept.
    Enable(ctx context.Context, on bool, user string) error
    MaxCurrent(ctx context.Context, amps int) error
}

type Config struct {
    Name     string `yaml:"name"`
    Type     string `yaml:"type"`
    BaseURL  string `yaml:"baseUrl"`
    User     string `yaml:"user,omitempty"`     // optional HTTP creds
    Password string `yaml:"password,omitempty"`
}

type Status struct {
    Enabled    bool   `json:"enabled"`
    MaxCurrent int    `json:"maxCurrent"`
    State      string `json:"state,omitempty"` // IEC 61851 letter (A..F)
}
```

HTTP credentials are owned by the charger implementation (constructed from
`Config.User`/`Config.Password`) — callers don't pass them through the
interface.

A registry in `server/charger/charger.go` maps config `type:` → constructor.

## Configuration (`config.yaml`)

```yaml
server:
  addr: ":8080"
evcc:
  baseUrl: "http://evcc.local:7070"   # required
chargers:
  - name: warp1                       # stable id, used in ?charger=<name>
    type: warp                        # registry key
    baseUrl: "http://warp1.local"
    user: admin                       # optional HTTP digest user
    password: secret                  # optional HTTP digest password
users:
  - name: tobi                        # used in ?user=<name>; also WARP NFC user
    car: tobi-id3                     # value matched against the evcc loadpoint
    charger: warp1                    # which charger this user uses
    selector: id                      # optional: id (default) → vehicleName,
                                      #           title       → vehicleTitle
```

Charger HTTP credentials live on the charger config; user entries map an
evcc vehicle (by id or title) to a charger and to the username used for
per-user actions (e.g. WARP NFC tag injection). `Validate()` rejects
users that reference an undeclared charger or use an unknown selector
value. Use `config.FindUser(name)` /
`config.FindUserByVehicle(vehicleName, vehicleTitle)` for lookups.

The `config.Holder` type uses `atomic.Pointer[Config]` and is wired through
`routes.Deps` so a hot-reload story is a non-breaking addition. **Current
state:** YAML parsing works; `fsnotify` watching is a TODO. When implementing
real reload: parse → `Validate()` → `Holder.Set()`; on error log and keep the
previous config active. Allowed deps for this: `gopkg.in/yaml.v3` and
`github.com/fsnotify/fsnotify` (add via `go get`).

## Coding guidelines

- Stdlib first. Add a dependency only when stdlib is clearly insufficient.
  Allowed deps so far: `gopkg.in/yaml.v3`, `github.com/fsnotify/fsnotify`.
- HTTP handlers return early; use `utils.WriteOK(w, data)` /
  `utils.WriteErr(w, http.Status…, err)`.
- Wrap errors with `fmt.Errorf("doing X: %w", err)`. Never `panic` from a
  handler.
- Logging via `slog`. Pass `*slog.Logger` through structs; do not use
  `log.Print*`.
- Use `context.Context` as the first arg of any function doing I/O. All
  upstream HTTP calls go through `http.Client` with explicit timeouts (5s
  default).
- Tests: table-driven, file `foo_test.go` next to `foo.go`, package `foo`
  (white-box). No external test frameworks.
- Format with `gofmt`. `golangci-lint` must pass.
- No CGO. No global mutable state outside `config` (which uses
  `atomic.Pointer`).

## Testing

- Run all tests: `make test`.
- Add a test alongside every non-trivial change. Aim for behavior coverage,
  not lines.
- Integration tests for routes use `httptest.NewServer` and a fake
  `evcc.Client`.

## Things NOT to do

- Do **not** drop the `?charger=<name>` query param. It is required on every
  endpoint — the API is explicitly multi-charger.
- Do **not** add `docker-compose.yml`. Single image, `docker run` only.
- Do **not** add authentication in v1 (assume trusted LAN).
- Do **not** add a database. Persist YAML/JSON files under `data/`.
- Do **not** add a Go HTTP framework (gin/chi/echo). Use `net/http`.
- Do **not** enable CGO (Docker build sets `CGO_ENABLED=0`).
- Do **not** re-introduce a web UI / client folder — this repo is
  backend-only.
- Do **not** create per-change markdown summary files.
- Do **not** invent file paths — follow the structure tree above.

## Resources

- [evcc docs](https://evcc.io/) ·
  [evcc REST API](https://docs.evcc.io/docs/integrations/rest-api)
- [Tinkerforge WARP](https://www.warp-charger.com/) ·
  [WARP API reference](https://docs.warp-charger.com/en/docs/api_reference)
- [WARP CLI](https://github.com/HappyTobi/warp)
- [Go docs](https://go.dev/doc/) · [Docker](https://docs.docker.com/)
