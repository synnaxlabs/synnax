# 122 Idempotency keys for create calls

- **Author**: Patrick Dotson
- **Date**: 2026-12-02
- **Related**: [RFC 0073 - Authentication](0073-authentication.md),
  [RFC 0113 - Driver](0113-driver-core-outages.md),
  [PR #9325 - [docs] Add RFC 0123 for resource URLs and HTTP methods](https://github.com/synnaxlabs/synnax/pull/9325),
  [PR #9129 - SY-6895: Make rack and API key creates safe to retry](https://github.com/synnaxlabs/synnax/pull/9129),
  [PR #9130 - SY-6895: Send a saved enrollment ID when the Driver enrolls](https://github.com/synnaxlabs/synnax/pull/9130)

## 0 Summary

A create call can carry an `Idempotency-Key` header. The Core records which entities a
keyed create made, in the same Gorp transaction as the create. A retry with the same key
reads those entities back and creates nothing. The Driver sends a key on each enrollment
create, so a lost response no longer makes a second rack and an orphan API key
(SY-6895). #9129 and #9130 fix this with one field per entity; one general key replaces
both.

## 1 Design

### 1.0 The header

The key is the `Idempotency-Key` header of
`draft-ietf-httpapi-idempotency-key-header-09`: a string chosen by the client, with a
UUIDv4 advised. Freighter params carry it on every transport: an HTTP header, and gRPC
metadata as `idempotency-key`, since gRPC allows only lowercase keys
(`client/cpp/auth/auth.h:35`). The Core reads both, as it does for `Authorization`
(`core/pkg/api/auth/middleware.go:113`). Creates are unary, so WebSocket streams do not
take it. Under RFC 0123 the header applies to `POST` (creates and custom write methods
such as `:dispatch` and `:batchDelete`) and `PATCH`. `PUT` and `DELETE` are idempotent
by method, and `GET` and `QUERY` are safe, so they reject it. This RFC defines replay
only for creates; every other route rejects the header (1.2) until a later RFC defines
its replay.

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
request hash, and a creation time. It lives under `gorp.idempotency.<table>`, outside
every entity scan of the table, and is written in the create's transaction, so the two
commit together. The Core passes the subject as the scope, so two users' equal keys do
not collide.

### 1.2 Create and replay

A converted create binds with `bind.Create(s, t.RackCreate, create, replay)`, which
binds the handler and adds the route's target to a set that the Core injects. A Core
middleware on every unary route, beside the one that reads `Authorization`, rejects the
header with a validation error when the target is not in the set. The set and the
handlers change in the same call, so no route drops a key. `freighter.UnaryServer` gets
a `Target` method, and each transport returns the value it puts in `Context.Target`: the
path on HTTP, the service name on gRPC. `bind.Create` hashes the request with
HMAC-SHA256, under a key derived with HKDF from the persisted `SecretsKey`
(`core/pkg/service/layer.go:164`), without `dispatch_key`. In the create's transaction:

1. A miss: the create runs as today and writes the index entry.
2. A hit with another hash: `idempotency.ErrMismatch`.
3. A hit with the same hash: the replay retrieves the stored keys from its own table and
   returns them, with no write; the API key replay (1.4) is the one exception. A deleted
   entity is a not-found error, as with any read.

**Access.** A replay runs the same checks as the first call, against the caller's access
at replay time: create access on the request, and retrieve access on the response
through `bind.Returns`, which each converted response implements. A key never grants
access.

A replay returns current state, not a stored response; AIP-155 allows this when the
first response cannot be given again. Stripe stores responses, but here the entities are
already stored, and a stored API key response would hold a token in plain text.

A failed or invalid create rolls back whole and leaves no entry. A replay sends no
action broadcast, so a client settles a keyed create on its response.

**In progress.** `bind.Create` keeps an in-memory set of the scope, request type, and
key of each call in flight, and removes it when the call ends. A second call with a key
in the set gets `idempotency.ErrInProgress` at once, without waiting on the Gorp lock,
and retries.

### 1.3 Errors

| Case                    | Error                       | HTTP |
| ----------------------- | --------------------------- | ---- |
| Required key missing    | Validation error            | 400  |
| Same key still running  | `idempotency.ErrInProgress` | 409  |
| Same key, other request | `idempotency.ErrMismatch`   | 422  |

No create requires a key yet. Today the Freighter HTTP server sends every error as a 400
(`freighter/go/http/unary_server.go:179`), and the TS client decodes a typed error only
from a 400 (`freighter/ts/src/http.ts:427`). On `/api/v2`, the server gets a status
function that the Core injects, with 400 as the default, and the TS client decodes a
typed error from any non-2xx status. Python already does. `/api/v1` keeps its 400 and
`{type, data}` body until it is removed. gRPC carries the typed error as today.

### 1.4 API key create

The Core stores only the hash of an API key secret. The replay of an API key create
rotates the secret of the same key and returns the new token. The first token never
reached the client, so nothing that holds it breaks. The rotation finishes the same
create, so it runs the create check of the first call, not an update check. API keys
have no action broadcast, so it sends none.

### 1.5 Expiry

`--idempotency-ttl`, default 14 days, the top of Adyen's 7 to 14 days. Every TTL / 24,
14 hours by default and never under one second, a Core routine calls a Gorp sweep that
deletes older entries from each table's index. 14 days covers most Driver offline
periods; a retry after that can still create a second rack. A TTL shorter than the
14-day retry window of the Driver can create a second rack. The Core rejects a TTL that
is not positive when it starts. The docs publish the TTL.

### 1.6 The Driver

Before its first attempt, the Driver saves two keys and the time in its state file, one
key for each create. Success clears them. A typed error from the Core ends the
enrollment: the Driver clears the keys, then deletes the rack it made. A transport error
or `ErrInProgress` keeps the keys and retries.

| Case                     | Behavior                                                                  |
| ------------------------ | ------------------------------------------------------------------------- |
| Lost response or restart | The retry gets the same rack, or the same API key with a new token        |
| Rack deleted since       | Not found; the Driver ends the enrollment and starts again                |
| Damaged saved state      | Warn and start with new keys; at most one orphan rack                     |
| Keys older than 14 days  | Start with new keys and warn that an earlier attempt may have left a rack |

An old Core ignores the header. A new Driver against it does not delete the rack on a
transport error, so a retry can leave one orphan rack and API key.

#9129 goes completely. Of #9130, the saved enrollment, its clear on success, and the
warning on damaged state survive, with two keys in place of the ID and secret.

## 2 Implementation phases

| Phase | Scope                                                       | Touches                                                                                                                                                                                                                                                                                                                                             | Depends on    |
| ----- | ----------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------- |
| 1     | Add an idempotency index to every Gorp table                | `gorp`                                                                                                                                                                                                                                                                                                                                              | -             |
| 2     | Map typed errors to HTTP status codes on `/api/v2`          | `freighter/go/http`, `freighter/ts`, `core/pkg/api`                                                                                                                                                                                                                                                                                                 | -             |
| 3     | Send per-call params from C++ and Python unary clients      | `freighter/cpp`, `freighter/py`                                                                                                                                                                                                                                                                                                                     | -             |
| 4     | Read the idempotency key and replay keyed creates in bind   | `freighter/go`, `core/pkg/api/bind`, `core/pkg/api/auth`, `core/pkg/service`, `core/cmd`, `site/docs`                                                                                                                                                                                                                                               | 1, 2          |
| 5     | Make rack and API key creates idempotent                    | `core/pkg/service/rack`, `core/pkg/service/auth/apikey`, `core/pkg/api/rack`, `core/pkg/api/auth/apikey`                                                                                                                                                                                                                                            | 4             |
| 6     | Make data and workspace creates idempotent                  | `core/pkg/api/channel`, `core/pkg/api/ranger`, `core/pkg/api/project`, `core/pkg/api/schematic`, `core/pkg/api/lineplot`, `core/pkg/api/panel`, `core/pkg/api/log`, `core/pkg/api/table`, `core/pkg/api/view`, `core/pkg/api/icd`, `core/pkg/api/label`, `core/pkg/api/group`, `core/pkg/api/color`, `core/pkg/api/enumeration`, `core/pkg/api/arc` | 4             |
| 7     | Make device, task, and integration creates idempotent       | `core/pkg/api/device`, `core/pkg/api/task`, `core/pkg/api/ni`, `core/pkg/api/labjack`, `core/pkg/api/ethercat`, `core/pkg/api/opcua`, `core/pkg/api/modbus`, `core/pkg/api/http`, `core/pkg/api/kafka`, `core/pkg/api/mqtt`, `core/pkg/api/sift`                                                                                                    | 4             |
| 8     | Make secret, certificate, user, and role creates idempotent | `core/pkg/api/secret`, `core/pkg/api/certificate`, `core/pkg/api/user`, `core/pkg/api/access`                                                                                                                                                                                                                                                       | 4             |
| 9     | Send an idempotency key in C++ rack and key creates         | `client/cpp/rack`, `client/cpp/auth/apikey`                                                                                                                                                                                                                                                                                                         | 3, 5          |
| 10    | Send saved enrollment keys when the Driver enrolls          | `driver/rack`                                                                                                                                                                                                                                                                                                                                       | 9             |
| 11    | Send an idempotency key on every create in TS and Python    | `client/ts`, `client/py`                                                                                                                                                                                                                                                                                                                            | 3, 5, 6, 7, 8 |

Phases 6 to 8 also touch the service writer of each create. Phase 2 starts after the RFC
0123 phase that adds `/api/v2`.

## 3 Prior art

MDN `Idempotency-Key`, the IETF draft, Stripe, Brandur Leach's "Implementing Stripe-like
idempotency keys in Postgres", EC2 `ClientToken`, Google AIP-155, Adyen, and PayPal.

| Decision        | Others                                                       | Ours                      |
| --------------- | ------------------------------------------------------------ | ------------------------- |
| Where           | Header: IETF, Stripe, Adyen. Body: EC2, AIP-155              | Header                    |
| Scope           | Per user (Brandur), account (Adyen), region (EC2)            | Per subject               |
| Mismatch        | IETF 422, AWS `IdempotentParameterMismatch`                  | 422                       |
| Concurrent call | 409: IETF, Brandur, Adyen                                    | 409                       |
| Replay returns  | Stored response: Stripe. Current state: PayPal, EC2, AIP-155 | Current state, read again |
| Retention       | Stripe 24 h, Adyen 7 to 14 days, DynamoDB 10 min             | 14 days                   |
