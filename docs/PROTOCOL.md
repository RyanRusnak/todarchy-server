# todarchy-server wire protocol

**Version:** v1 (frozen once shipped — breaking changes bump the path
prefix, e.g. `/v2/doc/...`).

The server is a dumb blob store. It never parses, decrypts, or
interprets request bodies. Everything below is about routing bytes, not
understanding them.

## Opaque ciphertext

Request bodies on `PUT /doc/:id` and response bodies on `GET /doc/:id`
are arbitrary byte sequences. In the reference client, these are
CryptoBox-framed ChaCha20-Poly1305 ciphertexts wrapping Automerge
documents. The server does not know, and must not attempt to know,
anything about their internal structure. Future clients may change the
framing (for example, add a version byte). Servers pass bytes through
unchanged.

## Identifier format

Project ids appear in the URL path:

```
^[A-Za-z0-9_\-]{1,64}$
```

Anything else — slashes, dots, percent-encoded segments, longer than
64 chars, shorter than 1 — is rejected with `400 malformed_id`. This
prevents path traversal and oversized-key attacks.

Clients should treat ids as opaque. In practice they are 22-character
URL-safe base64 prefixed with `p_` (e.g. `p_7jK2...`), but servers
make no assumptions.

## Endpoint table

| Method   | Path          | Success            | Notable failures                              |
| -------- | ------------- | ------------------ | --------------------------------------------- |
| `GET`    | `/doc/:id`    | `200` + body       | `304`, `400 malformed_id`, `404 not_found`    |
| `HEAD`   | `/doc/:id`    | `200` (no body)    | `304`, `400 malformed_id`, `404 not_found`    |
| `PUT`    | `/doc/:id`    | `204`              | `400 malformed_id`, `412 etag_mismatch`, `413 doc_too_large`, `415 unsupported_media_type` |
| `DELETE` | `/doc/:id`    | `204`              | `400 malformed_id`                            |
| `GET`    | `/healthz`    | `200 "ok"`         | —                                             |
| `POST`   | `/admin/purge`| `204` + `X-Deleted`| `401 unauthorized`, `400 bad_request`         |
| `GET`    | `/admin/stats`| `200` JSON         | `401 unauthorized`                            |

`DELETE` of a missing doc is `204`, not `404` — safe for idempotent
retries.

Admin routes are only mounted when `TODARCHY_ADMIN_TOKEN` is set.

## Headers

### ETag

Every stored doc has an ETag:

```
ETag = "\"" + hex(SHA256(body)) + "\""
```

Strong, quoted, deterministic. Same bytes → same ETag. The server
returns the ETag on `200`, `204`, and (absent) `304`. Clients persist
the ETag alongside each blob they download.

### If-Match (PUT)

Optimistic concurrency. When present:

- If the header equals the server's current ETag for this id, the PUT
  is accepted and a new ETag is returned.
- If the header is any other value — including `"*"` when the doc
  doesn't exist — the server responds `412 etag_mismatch`.
- `If-Match: "*"` against an existing doc always matches.
- Omitting `If-Match` means "latest-writer-wins"; the server always
  accepts.

Clients should use `If-Match` for every update they produce from a
local change. The sync layer handles the `412` by fetching the server's
current blob, merging, and retrying.

### If-None-Match (GET)

Conditional fetch. When the header matches the server's current ETag,
the response is `304 Not Modified` with no body. `If-None-Match: "*"`
always returns `304` if the doc exists. Clients use this to poll
cheaply.

### Last-Modified

Informational, RFC 1123 UTC. Not used for conditional requests — ETag
is the source of truth. Present on `200` and `204` responses for
`/doc/:id`.

### Content-Type (request)

`PUT` should set `Content-Type: application/octet-stream`. A missing
header is accepted. Any other non-empty value is rejected with
`415 unsupported_media_type`.

### Content-Type (response)

- `GET /doc/:id` → `application/octet-stream`
- `GET /healthz` → `text/plain; charset=utf-8`
- Error responses and `/admin/stats` → `application/json; charset=utf-8`

### Size limits

PUT bodies larger than `TODARCHY_MAX_DOC_BYTES` (default 5 MiB) are
rejected with `413 doc_too_large`. This is enforced both by the
declared `Content-Length` (when present) and by a streaming read limit
so chunked uploaders can't bypass it.

## Error envelope

Every non-success status except `304` and `204` carries a JSON body:

```json
{"error": "short_code", "message": "human-readable detail"}
```

Stable short codes:

- `malformed_id`
- `doc_too_large`
- `etag_mismatch`
- `not_found`
- `unsupported_media_type`
- `unauthorized`
- `bad_request`
- `internal`

Clients branch on `error`, log `message`. New codes may be added; old
codes never change meaning.

## CORS

Permissive by default:

```
Access-Control-Allow-Origin:  *
Access-Control-Allow-Methods: GET, HEAD, PUT, DELETE, POST, OPTIONS
Access-Control-Allow-Headers: Content-Type, If-Match, If-None-Match, Authorization
Access-Control-Expose-Headers: ETag, Last-Modified, X-Deleted
Access-Control-Max-Age: 86400
```

Operators tighten `TODARCHY_CORS_ORIGIN` if they want to pin the
allowed origin.

## Admin

Admin endpoints require `Authorization: Bearer <TODARCHY_ADMIN_TOKEN>`
and are only mounted when that env var is set.

### `POST /admin/purge`

Request body:

```json
{"older_than_days": 30}
```

Response: `204 No Content` with `X-Deleted: <n>` showing how many docs
were removed. `older_than_days` must be `> 0`.

### `GET /admin/stats`

Response body:

```json
{"doc_count": 123, "total_bytes": 456789, "oldest": "2026-03-01T00:00:00Z"}
```

## Forward compatibility

- Clients MUST ignore unknown response headers and unknown JSON fields.
- Servers MUST ignore unknown request headers.
- Breaking changes get a new path prefix (e.g. `/v2/doc/...`). Clients
  negotiate by trying the newer prefix first and falling back to the
  older one on `404`.

## v2 preview (WebSocket subscriptions)

Not implemented in v1. Sketched here so clients can plan:

```
GET /ws
  (WebSocket upgrade)

→ {"type":"subscribe","ids":["p_abc","p_def"]}
← {"type":"changed","id":"p_abc","etag":"\"<new-etag>\""}
← {"type":"ping","t":1730000000000}
```

The server sends `changed` — body stays on HTTP. Clients do a normal
`GET` (with `If-None-Match` carrying their known etag) to pick up the
new bytes. This keeps the WS protocol tiny and the server stateless
about body contents.
