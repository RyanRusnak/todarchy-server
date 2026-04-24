# todarchy-server

Self-hostable sync relay for [todarchy](https://github.com/todarchy/todarchy).

The server is a dumb blob store. It holds one opaque, client-encrypted
ciphertext per project, addressed by id, and serves it back over HTTP.
It never sees plaintext and never parses the Automerge document inside.

- Single Go binary, distroless Docker image (~12 MB).
- SQLite persistence, WAL mode, one file.
- ETag-based optimistic concurrency.
- No accounts. In v1, knowing the project id is the credential.

This README has two audiences. Client authors (iOS, Linux) should read
[Client integration](#client-integration) top to bottom — it contains
the full contract needed to sync against the server. Operators running
their own instance should skip to [Deploy](#deploy).

For the precise wire spec, see
[`docs/PROTOCOL.md`](docs/PROTOCOL.md). For threat-model notes, see
[`docs/THREAT_MODEL.md`](docs/THREAT_MODEL.md).

---

## Client integration

### The sync model in one paragraph

Each project is a single ciphertext blob on the server. Clients fetch
it, merge with their local Automerge doc, encrypt the merge result,
and write it back. Concurrency is controlled with strong ETags: the
client remembers the ETag it last observed, sends it as `If-Match` on
writes, and the server rejects the write with `412 Precondition Failed`
if another peer has written since. The client re-fetches, re-merges,
and retries.

There is no server push in v1. Clients poll. v2 will add WebSocket
notifications at `/ws`; the HTTP contract below will not change.

### Division of responsibility

| Concern                    | Server          | Client                   |
| -------------------------- | --------------- | ------------------------ |
| Encrypt / decrypt          | no              | **yes (ChaCha20-Poly1305)** |
| Automerge merge            | no              | **yes**                  |
| Ciphertext framing         | no (opaque)     | **yes**                  |
| Key derivation             | no              | **yes**                  |
| Share links                | no              | **yes**                  |
| ETag computation           | **yes** (SHA-256) | mirrors what server returned |
| Conflict detection         | **yes** (If-Match) | drives the retry loop |
| Blob persistence           | **yes** (SQLite) | local cache              |

The server will accept any bytes up to `TODARCHY_MAX_DOC_BYTES` (5 MiB
default) on `PUT /doc/:id`. The envelope format is entirely a
client-layer contract. iOS and Linux clients must agree with each
other; the server is not involved.

### Endpoint reference

Base URL is whatever the user configured (`http://localhost:8080`,
`https://sync.example.com`, etc.). No path prefix in v1. A future
breaking change would ship under `/v2/doc/...` and clients should try
the newer prefix first and fall back on `404`.

```
GET    /doc/:id        fetch ciphertext
HEAD   /doc/:id        fetch metadata only
PUT    /doc/:id        write ciphertext
DELETE /doc/:id        remove ciphertext
GET    /healthz        liveness probe
```

#### `GET /doc/:id` — fetch

Request headers:

| Header          | Required | Purpose                                            |
| --------------- | -------- | -------------------------------------------------- |
| `If-None-Match` | no       | ETag you last saw. `304` if still current.         |

Responses:

| Status | Meaning                                       | Body                          |
| ------ | --------------------------------------------- | ----------------------------- |
| `200`  | here is the ciphertext                        | `application/octet-stream`    |
| `304`  | your `If-None-Match` matches; no changes      | empty                         |
| `400`  | id is malformed                               | JSON error                    |
| `404`  | no such doc                                   | JSON error                    |
| `5xx`  | server problem — retry with backoff           | JSON error (maybe)            |

Response headers on `200`:

- `ETag: "<64 hex chars>"` — quoted, strong. Persist this alongside
  the local doc.
- `Last-Modified: <RFC 1123>` — informational only. Use the ETag for
  conditional requests.
- `Content-Type: application/octet-stream`

#### `HEAD /doc/:id` — metadata only

Same status codes and headers as `GET`, empty body. Useful for cheap
existence / etag probes when you don't want to download the body.

#### `PUT /doc/:id` — write

Request headers:

| Header          | Required             | Purpose                                                    |
| --------------- | -------------------- | ---------------------------------------------------------- |
| `Content-Type`  | recommended          | `application/octet-stream`. Anything else non-empty → 415. |
| `Content-Length`| auto (most clients)  | Oversized bodies are rejected up front.                    |
| `If-Match`      | **strongly advised** | ETag you last observed. Omit for blind last-writer-wins.   |

Responses:

| Status | Meaning                                       | Body          |
| ------ | --------------------------------------------- | ------------- |
| `204`  | written; new ETag in response header          | empty         |
| `400`  | id is malformed                               | JSON error    |
| `412`  | your `If-Match` did not match current ETag    | JSON error    |
| `413`  | body exceeds `TODARCHY_MAX_DOC_BYTES`         | JSON error    |
| `415`  | wrong `Content-Type`                          | JSON error    |

Response headers on `204`: `ETag`, `Last-Modified`. The `ETag` is the
server-computed ETag of the bytes you just wrote — persist it.

Writing identical bytes twice produces the same ETag. That means a
retry after a network blip that did in fact reach the server is
idempotent: you'll get back the same ETag you'd have gotten the first
time.

#### `DELETE /doc/:id` — remove

`204` on success, `204` also if the doc was already gone (safe to
retry). `400` on malformed id.

#### `GET /healthz` — liveness

`200 ok`, plain text. Use this for load balancer health checks and
for connectivity probes from the client before kicking off sync.

### ETag semantics

- Strong, quoted per RFC 7232: `"<64 hex chars>"`. The quotes are part
  of the value — send them back verbatim.
- Deterministic: `ETag = "\"" + hex(SHA-256(body)) + "\""`. Clients
  can compute the expected ETag locally before a write to predict
  dedup behavior, but there is no need — the server always returns
  the authoritative value.
- Comparison is byte-exact. `"abc"` and `W/"abc"` are treated as
  equivalent by the server on conditional headers, but the server
  only ever emits the strong form.
- `If-None-Match: *` always matches when the doc exists → `304`.
- `If-Match` only supports literal ETag comparison in v1. Send the
  exact quoted ETag you last observed.

### The sync loop

A minimal correct client runs two flows. Both must be serialized
per-project — never have two in flight for the same id concurrently
from a single device, or you will fight your own writes on the
`If-Match` check.

```text
# State the client holds per project:
#   lastETag  — the ETag we last saw (from GET or PUT response), or "" if never
#   localDoc  — the current Automerge document

function pull(projectId):
    headers = {}
    if lastETag != "":
        headers["If-None-Match"] = lastETag

    resp = GET base + "/doc/" + projectId, headers

    switch resp.status:
        case 304:
            return                              # no remote changes
        case 404:
            return                              # project not yet on server
        case 200:
            remoteDoc = decrypt(resp.body, projectKey)
            merged    = Automerge.merge(localDoc, remoteDoc)
            save(merged)
            lastETag  = resp.headers["ETag"]
            # If the merge added anything local, push it back.
            if Automerge.hasChangesSince(merged, remoteDoc):
                push(projectId)
        default:
            retryWithBackoff()

function push(projectId):
    body = encrypt(localDoc, projectKey)
    headers = { "Content-Type": "application/octet-stream" }
    if lastETag != "":
        headers["If-Match"] = lastETag

    resp = PUT base + "/doc/" + projectId, headers, body

    switch resp.status:
        case 204:
            lastETag = resp.headers["ETag"]
            return
        case 412:
            pull(projectId)                     # someone else wrote first
            push(projectId)                     # retry (bounded — see below)
        case 413:
            # body exceeded cap. Escalate to the user; don't loop.
            surfaceError("document too large for this server")
        case 400|415:
            # our fault — bug in the client, don't retry
            logAndGiveUp()
        default:
            retryWithBackoff()
```

Practical additions on top of the skeleton:

- **Bootstrap.** A brand-new project has `lastETag == ""`. The first
  `pull` will return `404`; the first `push` omits `If-Match` and
  creates the doc. From then on, `lastETag` is always populated.
- **Pull frequency.** Every 30 s when the app is foregrounded; on
  window focus; when coming back from backgrounded; after any local
  edit. v2 will replace the timer with WebSocket pushes.
- **412 retry budget.** Cap the `pull → push` loop at ~3 attempts per
  user action. Beyond that, surface a "syncing…" state rather than
  spinning forever.
- **Local edit debouncing.** Don't push on every keystroke. 500 ms of
  quiet is a reasonable debounce; always push before the app
  backgrounds.
- **Offline.** On network errors, queue the push and retry when the
  network returns. The `If-Match` on the queued push will still point
  at the ETag you had when the edit was made — the 412 path will
  reconcile you correctly when you come back online.

### Project id format

From the server's perspective, an id is any string matching:

```
^[A-Za-z0-9_\-]{1,64}$
```

Anything else is rejected with `400 malformed_id` (including `.`, `/`,
spaces, percent-encoded characters). The server uses this pattern to
prevent path traversal and oversized-key attacks.

Clients should generate ids as:

```
p_<22 chars of url-safe base64, no padding>
```

That's 128 bits of entropy — enough that ids are unguessable by design
(the id is the v1 credential). The `p_` prefix is a convention so logs
and support interactions can spot a project id at a glance. Any
conforming shape is accepted; both clients must use the same one.

### Body format (ciphertext envelope)

The server stores bytes. The envelope is a client-layer contract that
iOS and Linux must agree on. What the server guarantees:

- Bodies round-trip byte-for-byte.
- Up to `TODARCHY_MAX_DOC_BYTES` (5 MiB default).
- `Content-Type: application/octet-stream` on both directions.

What the server does **not** do:

- Parse, validate, or strip any framing.
- Enforce a cipher, key size, or nonce scheme.
- Decrypt for indexing, search, or any other purpose.

The reference client uses a CryptoBox-style frame around a
ChaCha20-Poly1305 sealed box wrapping an Automerge document. The
exact on-the-wire layout (version byte, nonce placement, associated
data) is out of scope for this README — define it once between the
two clients and pin a version byte so you can rev it later without a
server change.

### Error envelope

Every non-success response that is not `204`/`304` carries this JSON:

```json
{"error": "short_code", "message": "human-readable detail"}
```

Stable codes (clients should branch on `error`):

| Code                      | When                                                     | Client action                               |
| ------------------------- | -------------------------------------------------------- | ------------------------------------------- |
| `malformed_id`            | id failed validation                                     | bug in client — log & bail, don't retry     |
| `doc_too_large`           | PUT body exceeded cap                                    | surface to user — can't be recovered        |
| `etag_mismatch`           | `If-Match` did not match                                 | pull → merge → push (see loop above)        |
| `not_found`               | GET/DELETE for a missing id                              | treat as empty remote state                 |
| `unsupported_media_type`  | PUT with non-octet-stream Content-Type                   | bug in client                               |
| `unauthorized`            | admin route with missing/wrong token                     | operator problem, clients don't hit /admin  |
| `bad_request`             | malformed admin JSON / other request shape errors        | bug in client                               |
| `internal`                | server-side error                                        | retry with exponential backoff              |

New codes may be added over time. Clients should treat an unknown
`error` as the generic equivalent of its HTTP status.

### Timeouts, retries, and idempotency

- **Connect timeout**: 10 s is plenty for any reachable server.
- **Read timeout on PUT**: the server allows 5 minutes. Mobile clients
  on flaky networks should be patient — PUT is idempotent for the
  same bytes.
- **Read timeout on GET**: 30 s is generous; 5 MiB over a mobile link
  is the worst case.
- **Retry policy**: exponential backoff with jitter on `5xx`, network
  errors, and `408`/`429` if the operator has added a proxy-level
  rate limiter. No retry on `4xx` except `412`, which follows the
  pull→merge→push loop above.
- **Idempotency**: `PUT` with the same bytes is idempotent. `DELETE`
  is idempotent. `GET` / `HEAD` are safe. Don't need idempotency keys.

### Authentication (or rather: the absence of it)

v1 has no authentication. Possession of the project id is read and
write access. This is fine for the intended deploy (server behind
TLS, ids are 128-bit random, shared only via share links) but it
means:

- Don't log ids in unprotected places.
- Don't put ids in URL query strings that might land in referrer
  headers.
- Share links carry the project key in the URL fragment
  (`#key=...&id=p_abc`). The fragment never reaches the server;
  clients parse it locally.

v2 will add HKDF-derived write tokens so read and write access can
diverge. The HTTP contract will extend, not replace, v1.

### CORS (web clients only)

The server sends permissive CORS headers by default:

```
Access-Control-Allow-Origin:    *
Access-Control-Allow-Methods:   GET, HEAD, PUT, DELETE, POST, OPTIONS
Access-Control-Allow-Headers:   Content-Type, If-Match, If-None-Match, Authorization
Access-Control-Expose-Headers:  ETag, Last-Modified, X-Deleted
Access-Control-Max-Age:         86400
```

`Access-Control-Expose-Headers` matters for web clients — without
`ETag` exposed, `fetch()` in a browser cannot read the ETag from a
cross-origin response. Native clients (iOS, Linux) ignore CORS.

Operators can lock the origin down with `TODARCHY_CORS_ORIGIN=https://app.example.com`.

### Worked examples

#### curl

```bash
BASE=http://localhost:8080
ID=p_demo

# Create
curl -X PUT --data-binary @ciphertext.bin \
     -H 'Content-Type: application/octet-stream' \
     -D /tmp/headers \
     "$BASE/doc/$ID"
ETAG=$(grep -i '^etag:' /tmp/headers | sed 's/[Ee]tag: //; s/\r//')

# Fetch
curl -o got.bin "$BASE/doc/$ID"

# Cheap poll
curl -o /dev/null -w '%{http_code}\n' \
     -H "If-None-Match: $ETAG" "$BASE/doc/$ID"
# → 304

# Conditional write
curl -X PUT --data-binary @new.bin \
     -H 'Content-Type: application/octet-stream' \
     -H "If-Match: $ETAG" \
     "$BASE/doc/$ID"
# → 204 on match, 412 on mismatch
```

#### Swift (URLSession sketch)

```swift
struct TodarchyClient {
    let base: URL

    func fetch(id: String, ifNoneMatch: String?) async throws -> (Data, String)? {
        var req = URLRequest(url: base.appendingPathComponent("doc/\(id)"))
        if let etag = ifNoneMatch { req.setValue(etag, forHTTPHeaderField: "If-None-Match") }
        let (data, resp) = try await URLSession.shared.data(for: req)
        let http = resp as! HTTPURLResponse
        switch http.statusCode {
        case 200: return (data, http.value(forHTTPHeaderField: "ETag") ?? "")
        case 304, 404: return nil
        default: throw TodarchyError.http(http.statusCode, data)
        }
    }

    func put(id: String, body: Data, ifMatch: String?) async throws -> String {
        var req = URLRequest(url: base.appendingPathComponent("doc/\(id)"))
        req.httpMethod = "PUT"
        req.setValue("application/octet-stream", forHTTPHeaderField: "Content-Type")
        if let etag = ifMatch { req.setValue(etag, forHTTPHeaderField: "If-Match") }
        req.httpBody = body
        let (data, resp) = try await URLSession.shared.data(for: req)
        let http = resp as! HTTPURLResponse
        switch http.statusCode {
        case 204: return http.value(forHTTPHeaderField: "ETag") ?? ""
        case 412: throw TodarchyError.etagMismatch
        case 413: throw TodarchyError.tooLarge
        default:  throw TodarchyError.http(http.statusCode, data)
        }
    }
}
```

#### Go / Rust / any HTTP client

Same shape: build a struct/client with `fetch(id, ifNoneMatch) -> (bytes, etag)?`
and `put(id, body, ifMatch) -> etag` methods. Map the status codes to
typed errors exactly as above. Everything else — retry, merge, persist
the ETag, debounce — lives above this layer.

### Common pitfalls

- **Forgetting the quotes.** `ETag` values are quoted. Send back what
  the server sent you verbatim; don't strip the quotes.
- **Using `Last-Modified` for conditionals.** It's informational.
  Always use `ETag` / `If-Match` / `If-None-Match`.
- **Treating `404` as an error.** For a brand-new project, `404` is
  the expected initial state.
- **Retrying `412`.** `412` is not a network failure — it's intended
  behavior. Always do `pull → merge → push` before retrying.
- **Setting `Content-Type: application/json` on PUT.** That will get
  you `415`. Use `application/octet-stream` or omit the header.
- **Ignoring CORS exposed headers in web clients.** Without them,
  `response.headers.get('ETag')` returns `null` on cross-origin
  fetches.
- **Polling from every device every few seconds.** With many clients
  this floods the server. 30 s is fine in v1; v2 removes the need
  entirely.
- **Storing the plaintext on the server.** Don't. The server will
  happily accept and serve it, but you've just handed the operator
  your tasks.

### Testing against a dev instance

Run the server locally with no persistence (memory-backed stores are
for tests; for dev, use a temp SQLite file):

```bash
git clone https://github.com/todarchy/todarchy-server
cd todarchy-server
TODARCHY_ADDR=:18080 \
TODARCHY_DB_PATH=/tmp/todarchy-dev.db \
TODARCHY_LOG_LEVEL=debug \
  go run ./cmd/server
```

Or via Docker:

```bash
docker run --rm -p 18080:8080 \
    -e TODARCHY_LOG_LEVEL=debug \
    ghcr.io/YOUR_USER/todarchy-server:latest
```

Then point your client at `http://localhost:18080`. Every request is
logged as a JSON line on stderr.

The integration smoke test the server itself uses (curl-based, hits
every endpoint) is a useful sanity check for your client infra too —
if you can't get a `curl` PUT/GET/If-Match/If-None-Match cycle to
work against your dev server, your client code won't either. See the
[worked examples](#worked-examples) above.

### Versioning and forward compatibility

- The v1 contract described here is frozen once shipped. Breaking
  changes will appear under `/v2/doc/...`.
- Clients MUST ignore unknown response headers and unknown JSON
  fields — the server may add both without bumping the version.
- Servers MUST ignore unknown request headers.
- v2 adds a WebSocket endpoint at `/ws` and per-project write tokens.
  Neither changes the HTTP contract for existing endpoints. A v1
  client will continue to work against a v2 server.

---

## Deploy

### Docker one-liner

```bash
docker run -d \
  --name todarchy \
  -p 8080:8080 \
  -v $PWD/data:/data \
  ghcr.io/YOUR_USER/todarchy-server:latest
```

### docker-compose (recommended)

```yaml
services:
  todarchy:
    image: ghcr.io/YOUR_USER/todarchy-server:latest
    restart: unless-stopped
    ports: ["8080:8080"]
    volumes: ["./data:/data"]
    environment:
      TODARCHY_DB_PATH: /data/todarchy.db
```

Put Caddy or nginx in front for TLS. [See `docker-compose.yml`](./docker-compose.yml).

### Fly.io

```bash
fly launch --image ghcr.io/YOUR_USER/todarchy-server:latest \
  --no-deploy --name my-todarchy
fly volumes create todarchy_data --size 1
# Mount /data in fly.toml, then:
fly deploy
```

### Bare metal / systemd

```bash
go install github.com/todarchy/todarchy-server/cmd/server@latest
```

`/etc/systemd/system/todarchy.service`:

```ini
[Unit]
Description=todarchy sync relay
After=network.target

[Service]
ExecStart=/usr/local/bin/todarchy-server
Environment=TODARCHY_DB_PATH=/var/lib/todarchy/todarchy.db
Environment=TODARCHY_ADDR=:8080
User=todarchy
Group=todarchy
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

### Configuration

All env vars, no config file:

| Variable                  | Default             | Purpose                                   |
| ------------------------- | ------------------- | ----------------------------------------- |
| `TODARCHY_ADDR`           | `:8080`             | HTTP listen address                       |
| `TODARCHY_DB_PATH`        | `/data/todarchy.db` | SQLite file path                          |
| `TODARCHY_MAX_DOC_BYTES`  | `5242880` (5 MiB)   | Reject PUTs larger than this              |
| `TODARCHY_CORS_ORIGIN`    | `*`                 | `Access-Control-Allow-Origin` value       |
| `TODARCHY_ADMIN_TOKEN`    | unset               | Enables `/admin/*` routes when set        |
| `TODARCHY_LOG_LEVEL`      | `info`              | `debug` \| `info` \| `warn` \| `error`    |

### Admin endpoints

Only mounted when `TODARCHY_ADMIN_TOKEN` is set. Send
`Authorization: Bearer <token>` on every call.

- `POST /admin/purge  {"older_than_days": 30}` → `204` with
  `X-Deleted: <count>`.
- `GET  /admin/stats` → `{"doc_count": n, "total_bytes": n, "oldest": "..."}`.

Do not expose `/admin/*` to the public internet without additional
network-level restrictions — the token is the only gate.

---

## Roadmap

- **v1 (now)**: HTTP blob store, SQLite persistence, CORS, admin
  endpoints.
- **v2**: WebSocket push at `/ws`, HKDF-derived write tokens, Swift
  and Linux client integration.

## License

[MIT](./LICENSE).
