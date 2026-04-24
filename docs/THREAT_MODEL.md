# Threat model

todarchy-server is a dumb, addressable blob store. Understanding what
that protects you from — and what it doesn't — is important before you
stand one up.

## What the server stores

For each project, a single encrypted blob addressed by an opaque id.
The bytes are ChaCha20-Poly1305 ciphertext produced by the client. The
server never sees the key, never sees the plaintext, and never parses
the Automerge document inside.

## Protects against

- **Server-side data theft.** An attacker who exfiltrates the SQLite
  file gets ciphertext only. Without the per-project symmetric key
  (carried in share-link URL fragments or derived client-side), the
  blobs are useless.
- **Passive network eavesdropping.** Provided you deploy behind TLS
  (via Caddy, Cloudflare, or a reverse proxy), in-flight bytes look
  the same as at-rest bytes: opaque.
- **Operator snooping.** A self-hoster or hosting provider who runs
  the server process cannot read your tasks. They can count blobs,
  observe timing, and see how big each blob is, but not what's in
  them.
- **Casual denial-of-service.** The body-size cap
  (`TODARCHY_MAX_DOC_BYTES`, default 5 MiB) and id-length validation
  bound the work a single request can cause. Put a real rate-limiting
  proxy in front for internet-facing deploys.

## Does NOT protect against

- **Share-link theft.** A todarchy share link carries the project key
  in its URL fragment. Anyone who obtains that link — from chat
  history, browser history, a leaked screenshot, a misconfigured
  referrer header — has full read/write access to that project on
  your server. Treat share links the way you'd treat a password.
- **Malicious or buggy operator.** The server cannot read your tasks,
  but it can:
  - Delete blobs (losing data if you have no backup).
  - Refuse to serve blobs (censorship / availability attack).
  - Return stale bytes (a rollback attack — clients should pin ETags
    and notice unexpected regressions, but a determined operator with
    full DB access can fabricate plausible ones).
  - Correlate traffic patterns over time: "the user with source IP X
    modifies project p_abc every weekday at 09:15."
- **Endpoint compromise.** If your device is compromised, the
  attacker has the key, not just the ciphertext. The server layer
  provides no protection against this.
- **Traffic analysis.** An on-path attacker — even over TLS — can see
  request sizes and timing. This leaks approximate change frequency
  and approximate document size per project.
- **Byzantine sync partners.** Two devices sharing a project trust
  each other. A malicious device in a shared project can push
  garbage that other devices will happily merge. The server enforces
  no semantic rules on blob contents.

## Recommended deploy

- **TLS everywhere.** Use Caddy (automatic Let's Encrypt), Cloudflare
  Tunnel, or nginx + certbot. Never expose the server over plain
  HTTP except on loopback.
- **Restrict disk quotas** on the data volume so a single project
  blob growing pathologically large can't fill the host.
- **Back up `/data`.** Stop the server (or use SQLite online backup)
  and copy `todarchy.db`. The server does not snapshot itself.
- **Run on a dedicated VPS**, not a shared host. Other workloads on
  the same machine can read your SQLite file if the file permissions
  slip.
- **Rotate the admin token** (`TODARCHY_ADMIN_TOKEN`) periodically if
  you mount admin endpoints. Do not expose `/admin/*` to the public
  internet without additional auth — the token is the only gate.
- **Log retention.** Request logs don't include body contents, but at
  `debug` level they include project ids. Treat them as mildly
  sensitive.

## What changes in v2

- **HKDF-derived write tokens.** v2 will add a per-project write
  credential, so knowing the project id alone is not enough to
  overwrite a blob. Read access still comes from the share-link key.
  This narrows the blast radius of a leaked id without forcing
  account-based identity.
- **WebSocket push.** Does not change the threat model — the server
  still doesn't see plaintext. It does add a persistent connection,
  which is easier to fingerprint than polling.
