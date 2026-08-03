# evcc-cos

`evcc-cos` ("evcc charger on steroids") is a small HTTP backend that wraps
EV chargers behind one consistent API. It complements [evcc](https://evcc.io/)
by supporting chargers and per-user authorization features evcc doesn't (in
particular the [Tinkerforge WARP](https://www.warp-charger.com/) charger
with NFC-tag-based user identification).

evcc-cos is meant to be registered with evcc as a **`custom` charger** so
evcc can drive the warp charger through it.

## Dashboard

A built-in status dashboard is served at the root path (`/`). It shows the
live charger and vehicle state, the matched user, charging speed over the
last hour, recent logs, the build version, and a quick link to the
configured evcc instance — with a light/dark theme toggle.

![evcc-cos dashboard](assets/dashboard.png)

## Features

- One unified HTTP API for every supported charger
  (`status`, `enabled`, `enable`, `maxcurrent`).
- Per-user mapping that ties an evcc vehicle id to a charger and (optionally)
  per-user charger credentials.
- WARP charger backend with HTTP Digest auth, NFC-tag injection for user
  identification, and `external_current` control.
- Stateless backend — configuration in a single YAML file.

## Quickstart

```bash
go build -o bin/evcc-cos ./server
./bin/evcc-cos -config bin/config.yaml
```

The server listens on `:8080` by default and exposes the API at
`/api/evcc/*`. See [Configuration](#configuration) below.

CLI flags:

| Flag       | Default       | Purpose                          |
|------------|---------------|----------------------------------|
| `-config`  | `config.yaml` | Path to the YAML config file.    |
| `-debug`   | `false`       | Enable debug logging (slog).     |

## Configuration

```yaml
cos:
  settings:
    retry: 3                              # retries after the initial HTTP attempt
    sleep: 3                              # initial backoff in seconds (3s, 6s, 12s)
    invoiceFolder: "/data/invoices"       # mounted persistent invoice directory

server:
  addr: ":8080"

evcc:
  baseUrl: "http://192.168.178.28:7070"   # evcc REST endpoint

chargers:
  - name: warp                            # stable id, used in ?charger=<name>
    type: warp                            # registry key
    baseUrl: "http://192.168.178.50"      # charger HTTP endpoint
    user: ""                              # optional HTTP digest user
    password: ""                          # optional HTTP digest password

users:
  - name: tobi                            # local id; also the WARP NFC username
    car: etron                            # evcc vehicle id (matches loadpoints[].vehicleName)
    charger: warp                         # which charger this user uses
```

`cos.settings.retry` and `cos.settings.sleep` apply to all outbound HTTP
requests to evcc and configured chargers. Transient failures are retried with
exponential backoff. Either setting defaults to `3` when omitted.

At startup and once per day, evcc-cos checks every completed month in the
running year and asks each WARP charger to generate any missing native
charge-log PDF. During January it checks December of the previous year. The
request uses date-only boundaries: the first day through the final calendar
day of that same month. Existing files are not regenerated. The dashboard's
**Check now** button runs the same reconciliation on demand. The directory
layout is:

```text
yyyy/mm/charger-name/invoice-mm.pdf
```

`cos.settings.invoiceFolder` defaults to `/data/invoices`. The dashboard lists
these files and opens each PDF through a read-only download route.

The charger's HTTP credentials live on the charger entry and are used to
authenticate every request the backend makes to the device. The user entry
maps an evcc vehicle id to a charger and to the username that gets used for
per-user actions (for WARP: which authorized NFC tag is injected when evcc
starts a session).

## API

Base path: `/api/evcc/`. All endpoints are `GET`, return JSON, and use the
envelope:

```json
{ "ok": true,  "data": { ... }, "error": "" }
{ "ok": false, "data": null,    "error": "human-readable reason" }
```

| Endpoint                   | Required query                                | Optional query   |
|----------------------------|-----------------------------------------------|------------------|
| `GET /api/evcc/status`     | `charger=<name>`                              | —                |
| `GET /api/evcc/enabled`    | `charger=<name>`                              | —                |
| `GET /api/evcc/enable`     | `charger=<name>`, `enable=true\|false`        | `user=<name>`    |
| `GET /api/evcc/maxcurrent` | `charger=<name>`, `current=<int 6..32>`       | —                |

`?user=` selects which configured user the action is performed on behalf of.
For `enable=true` it is required (either explicitly, or resolved from the
loadpoint's connected vehicle if the user has `car:` set in config).

HTTP status codes:

| Status | Meaning                                                    |
|--------|------------------------------------------------------------|
| `200`  | Success.                                                    |
| `400`  | Missing/invalid query parameter.                            |
| `404`  | Unknown charger name.                                       |
| `502`  | evcc or charger upstream call failed.                       |
| `500`  | Internal error.                                             |

### Examples

```bash
curl -s "http://localhost:8080/api/evcc/status?charger=warp" | jq
curl -s "http://localhost:8080/api/evcc/maxcurrent?charger=warp&current=12" | jq
curl -s "http://localhost:8080/api/evcc/enable?charger=warp&enable=true&user=tobi" | jq
```

## Wiring evcc-cos into evcc as a custom charger

Add a `custom` charger to your `evcc.yaml`. The four sources below match
the four endpoints above. Replace `warp` with whatever you set in
`chargers[].name`, and `tobi` with the user you want sessions to start for:

```yaml
chargers:
  - name: warp_via_cos
    type: custom

    status:                                           # IEC 61851 letter
      source: http
      uri: http://localhost:8080/api/evcc/status?charger=warp
      method: GET
      jq: .data.state
      headers:
        - content-type: application/json

    enabled:                                          # echoes bool
      source: http
      uri: http://localhost:8080/api/evcc/enabled?charger=warp
      method: GET
      jq: .data.enabled
      headers:
        - content-type: application/json

    enable:                                           # echoes bool
      source: http
      uri: http://localhost:8080/api/evcc/enable?charger=warp&enable={{if .enable}}true{{else}}false{{end}}
      method: GET
      jq: .data.enabled
      headers:
        - content-type: application/json

    maxcurrent:                                       # echoes int (A)
      source: http
      uri: http://localhost:8080/api/evcc/maxcurrent?charger=warp&current={{.maxcurrent}}
      method: GET
      jq: .data.maxCurrent
      headers:
        - content-type: application/json
```

Notes:

- `jq` selectors all read from `.data` because evcc-cos wraps responses in
  the `{ ok, data, error }` envelope.
- `status` returns the IEC 61851 letter (`A` disconnected, `B` connected,
  `C` charging, …). evcc's `custom` charger expects exactly this letter.
- For multi-charger setups, declare one evcc `custom` charger per
  `chargers[].name` in `config.yaml`.

## WARP-specific behaviour

For chargers of `type: warp`, `enable=true&user=<name>`:

1. Ensures `external_clear_on_disconnect` is enabled on the charger.
2. Resolves `<name>` to a WARP `user_id` via `/users/all_usernames`.
3. Looks up that user's authorized NFC tag in `/nfc/config`.
4. Re-writes `/evse/external_current` with the current value.
5. Injects the start tag via `PUT /nfc/inject_tag_start`.

`enable=false` calls `PUT /nfc/inject_tag_stop` with the first seen tag,
falling back to `PUT /evse/stop_charging`. `maxcurrent` writes
`/evse/external_current` (in mA).

## Docker

Pre-built multi-arch images (`linux/amd64`, `linux/arm64`) are published to
the GitHub Container Registry on every tag:

- `ghcr.io/happytobi/evcc-cos:latest`
- `ghcr.io/happytobi/evcc-cos:<tag>`

The image expects the config to be mounted at `/config/config.yaml`:

```bash
docker run --rm -p 8080:8080 \
  -v $(pwd)/config.yaml:/config/config.yaml:ro \
  -v $(pwd)/invoices:/data/invoices \
  ghcr.io/happytobi/evcc-cos:latest
```

To build locally:

```bash
make docker
```

## Development

```bash
make test    # go test ./...
make lint    # go vet + golangci-lint
make smoke   # build + boot + curl the API
make build   # produce bin/evcc-cos
make docker  # build the container image
```

## Resources

- [evcc docs](https://evcc.io/) ·
  [evcc REST API](https://docs.evcc.io/docs/integrations/rest-api) ·
  [evcc custom charger](https://docs.evcc.io/docs/devices/chargers#custom-charger)
- [Tinkerforge WARP](https://www.warp-charger.com/) ·
  [WARP HTTP API](https://docs.warp-charger.com/docs/mqtt_http/api_reference)
- [WARP CLI (reference impl)](https://github.com/HappyTobi/warp)
