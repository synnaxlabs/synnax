# 122 Idempotency keys for create calls

- **Author**: Patrick Dotson
- **Date**: 2026-12-02
- **Related**: [RFC 0073 - Authentication](0073-authentication.md),
  [RFC 0113 - Driver](0113-driver-core-outages.md),
  [PR #9129 - SY-6895: Make rack and API key creates safe to retry](https://github.com/synnaxlabs/synnax/pull/9129),
  [PR #9130 - SY-6895: Send a saved enrollment ID when the Driver enrolls](https://github.com/synnaxlabs/synnax/pull/9130)

## 0 Summary

A create call can carry an `Idempotency-Key` header. The Core records which entities a
keyed create made, in the same Gorp transaction as the create. A retry with the same key
reads those entities back and creates nothing. The Driver sends a key on each enrollment
create, so a lost response no longer makes a second rack and an orphan API key
(SY-6895). #9129 and #9130 fixed this with one field per entity; one general key
replaces both. The design works on `/api/v1` as it is today.

## 1 Design

### 1.0 The header

The key is the `Idempotency-Key` header of
`draft-ietf-httpapi-idempotency-key-header-09`: a string chosen by the client, with a
UUIDv4 advised. Freighter params carry it on every transport: an HTTP header, and gRPC
metadata as `idempotency-key`, since gRPC allows only lowercase keys
(`client/cpp/auth/auth.h:35`). The Core reads both, as it does for `Authorization`
(`core/pkg/api/auth/middleware.go:113`). On `/api/v1`, every unary route is a `POST` to
its own path and every stream is a WebSocket upgrade on `GET`, so the method does not
tell a create from a read. This RFC defines replay only for creates. Every other route,
streams included, rejects the header (§1.2) until a later RFC defines its replay.

The draft defines the value as an RFC 9651 Structured Field String, so it is quoted:
`Idempotency-Key: "8e03978e-..."`. Every client sends the quoted form. The Core parses
it as an sf-string on both transports and rejects an unquoted value with a validation
error. No shipped client sends the header, so no bare form needs support.

The TS unary client already takes per-call params (`freighter/ts/src/unary.ts:29`); the
C++ and Python ones get an optional params argument. A create takes a batch, and the key
covers the batch.

### 1.1 The Gorp idempotency index

Gorp gives every table an idempotency index, implemented once in `gorp`. An entry maps a
scope and a key to the keys of the entities the create returns, in response order, a
request hash, a creation time, and optional data that only a table which sets
`IdempotencyData` stores (§1.4). An entry without data reads back the same, so the field
needs no migration. It lives under `gorp.idempotency.<table>`, outside every entity scan
of the table, and is written in the create's transaction, so the two commit together.
The Core passes the subject as the scope, so two users' equal keys do not collide.

### 1.2 Create and replay

A converted create binds with `bind.Create(s, t.RackCreate, create, replay)`, which
binds the handler and marks that one server as accepting keys. After the API layer binds
every server, `bind.RejectKeys` adds a Freighter middleware to each unary and stream
server without the mark, which rejects a request that carries the header with a
validation error. The check lives in the Core's bind package, not in Freighter, so it
does not depend on the HTTP server under Freighter. `bind.Create` hashes the request
with HMAC-SHA256, under a key derived with HKDF from the persisted `SecretsKey`
(`core/pkg/service/layer.go:174`), without `dispatch_key`. In the create's transaction:

1. A miss: the create runs as today and writes the index entry.
2. A hit with another hash: `idempotency.ErrMismatch`.
3. A hit with the same hash: the replay retrieves the stored keys from its own table and
   returns them, with no write. A deleted entity is a not-found error, as with any read.

A replay runs the same access checks as the first call, against the caller's access at
replay time: create access on the request, retrieve access on the response through
`bind.Returns`, which each converted response implements, and, on each subject the
create made a record for, the access that the create needed, unless that subject is the
caller. An API key's subject needs create and update. A key never grants access.

A replay returns current state, not a stored response; AIP-155 allows this when the
first response cannot be given again. The entities are already stored. The one part of a
response that no entity keeps is the API key token, which §1.4 stores sealed.

A failed or invalid create rolls back whole and leaves no entry. A replay sends no
action broadcast, so a client settles a keyed create on its response.

`bind.Create` keeps an in-memory set of the scope, request type, and key of each call in
flight, and removes it when the call ends. A second call with a key in the set gets
`idempotency.ErrInProgress` at once, without waiting on the Gorp lock, and retries.

### 1.3 Errors

| Case                    | Error                       |
| ----------------------- | --------------------------- |
| Required key missing    | Validation error            |
| Same key still running  | `idempotency.ErrInProgress` |
| Same key, other request | `idempotency.ErrMismatch`   |

No create requires a key yet. The errors travel as every error does today. The Freighter
HTTP server sends a 400 with the `{type, data}` body
(`freighter/go/http/unary_server.go:179`), gRPC carries the typed error, and each client
decodes it to a typed error. A client matches the error type, not an HTTP status. The
IETF draft advises 409 and 422 for these cases; `/api/v1` keeps one status for every
error, so a status per error waits for a later API version.

### 1.4 API key create

The Core stores only the hash of an API key secret, so a keyed API key create stores its
token in the index entry, as Stripe and the IETF draft store a response. AES-GCM seals
the token, with a random nonce and the API key as associated data, under a key derived
with HKDF from `SecretsKey` apart from the hash key. A replay opens it and returns the
same key and token, with no write, so two retries in flight cannot leave a token that
does not log in. The API key table sets `IdempotencyData`, so Gorp clears the sealed
token on every delete of the key, a cascade from its user or rack included. Gorp finds
the entries in the table's index that name the key, and a replay then gets a not-found
error. A replay needs create and update on the key's subject, unless the subject is the
caller, so a caller who lost that access cannot read the token. API keys have no action
broadcast, so it sends none.

### 1.5 Expiry

`--idempotency-ttl` sets how long an entry lives: 14 days by default, the top of Adyen's
range, to cover most Driver offline periods. The Core refuses a negative TTL when it
starts, an unset or zero TTL uses the default, and the docs publish it. The sweep
removes a sealed API key token with its entry. Every TTL / 24 (at least 1 s), a Core
routine runs a Gorp sweep that deletes older entries from each table's index. The Driver
drops its keys after 14 days (§1.6), so a shorter TTL lets a late Driver retry create a
second rack.

### 1.6 The Driver

Before its first attempt, the Driver saves two keys and the time in its state file, one
key for each create. Success clears them. A typed error from the Core ends the
enrollment: the Driver clears the keys, then deletes the rack it made. A transport error
or `ErrInProgress` keeps the keys and retries.

| Case                     | Behavior                                                                  |
| ------------------------ | ------------------------------------------------------------------------- |
| Lost response or restart | The retry gets the same rack, or the same API key and token               |
| Rack deleted since       | Not found; the Driver ends the enrollment and starts again                |
| Damaged saved state      | Warn and start with new keys; at most one orphan rack                     |
| Keys older than 14 days  | Start with new keys and warn that an earlier attempt may have left a rack |

An old Core ignores the header. A new Driver against it does not delete the rack on a
transport error, so a retry can leave one orphan rack and API key.

#9129 and #9130 are closed. Of #9130, the saved enrollment, its clear on success, and
the warning on damaged state come back in phase 9, with two keys in place of the ID and
secret.

## 2 Implementation phases

| Phase | Scope                                                       | Touches                                                                                                                                                                                                                                                                                                                                             | Depends on    |
| ----- | ----------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------- |
| 1     | Add an idempotency index to every Gorp table                | `gorp`                                                                                                                                                                                                                                                                                                                                              | -             |
| 2     | Send per-call params from C++ and Python unary clients      | `freighter/cpp`, `freighter/py`                                                                                                                                                                                                                                                                                                                     | -             |
| 3     | Read the idempotency key and replay keyed creates in bind   | `core/pkg/api`, `core/pkg/api/bind`, `core/pkg/service`, `core/cmd`, `site/docs`                                                                                                                                                                                                                                                                    | 1             |
| 4     | Make rack and API key creates idempotent                    | `gorp`, `core/pkg/service/rack`, `core/pkg/service/auth/apikey`, `core/pkg/api/rack`, `core/pkg/api/auth/apikey`                                                                                                                                                                                                                                    | 3             |
| 5     | Make data and workspace creates idempotent                  | `core/pkg/api/channel`, `core/pkg/api/ranger`, `core/pkg/api/project`, `core/pkg/api/schematic`, `core/pkg/api/lineplot`, `core/pkg/api/panel`, `core/pkg/api/log`, `core/pkg/api/table`, `core/pkg/api/view`, `core/pkg/api/icd`, `core/pkg/api/label`, `core/pkg/api/group`, `core/pkg/api/color`, `core/pkg/api/enumeration`, `core/pkg/api/arc` | 3             |
| 6     | Make device, task, and integration creates idempotent       | `core/pkg/api/device`, `core/pkg/api/task`, `core/pkg/api/ni`, `core/pkg/api/labjack`, `core/pkg/api/ethercat`, `core/pkg/api/opcua`, `core/pkg/api/modbus`, `core/pkg/api/http`, `core/pkg/api/kafka`, `core/pkg/api/mqtt`, `core/pkg/api/sift`                                                                                                    | 3             |
| 7     | Make secret, certificate, user, and role creates idempotent | `core/pkg/api/secret`, `core/pkg/api/certificate`, `core/pkg/api/user`, `core/pkg/api/access`                                                                                                                                                                                                                                                       | 3             |
| 8     | Send an idempotency key in C++ rack and key creates         | `client/cpp/rack`, `client/cpp/auth/apikey`                                                                                                                                                                                                                                                                                                         | 2, 4          |
| 9     | Send saved enrollment keys when the Driver enrolls          | `driver/rack`                                                                                                                                                                                                                                                                                                                                       | 8             |
| 10    | Send an idempotency key on every create in TS and Python    | `client/ts`, `client/py`                                                                                                                                                                                                                                                                                                                            | 2, 4, 5, 6, 7 |

Phases 5 to 7 also touch the service writer of each create.

## 3 Prior art

MDN `Idempotency-Key`, the IETF draft, Stripe, Brandur Leach's "Implementing Stripe-like
idempotency keys in Postgres", EC2 `ClientToken`, Google AIP-155, Adyen, and PayPal.

| Decision        | Others                                                       | Ours                                |
| --------------- | ------------------------------------------------------------ | ----------------------------------- |
| Where           | Header: IETF, Stripe, Adyen. Body: EC2, AIP-155              | Header                              |
| Scope           | Per user (Brandur), account (Adyen), region (EC2)            | Per subject                         |
| Mismatch        | IETF 422, AWS `IdempotentParameterMismatch`                  | `ErrMismatch`                       |
| Concurrent call | 409: IETF, Brandur, Adyen                                    | `ErrInProgress`                     |
| Replay returns  | Stored response: Stripe. Current state: PayPal, EC2, AIP-155 | Current state; sealed API key token |
| Retention       | Stripe 24 h, Adyen 7 to 14 days, DynamoDB 10 min             | 14 days                             |
