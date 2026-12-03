# 122 Idempotency keys for create calls

- **Author**: Patrick Dotson
- **Date**: 2026-12-02
- **Related**: [RFC 0073 - Authentication](0073-authentication.md),
  [RFC 0113 - Driver](0113-driver-core-outages.md),
  [PR #9129 - SY-6895: Make rack and API key creates safe to retry](https://github.com/synnaxlabs/synnax/pull/9129),
  [PR #9130 - SY-6895: Send a saved enrollment ID when the Driver enrolls](https://github.com/synnaxlabs/synnax/pull/9130)

## 0 Summary

A client can send a random 32-byte idempotency key with a create call. The Core stores a
record of the first success in the same Gorp transaction as the create. A retry with the
same key gets the first response back and writes nothing. The Driver uses one key per
enrollment, so a lost response or a restart no longer makes a second rack and an orphan
API key.

## 1 Motivation

The Driver enrolls with two creates: a rack, then an API key for that rack. When the
Core commits a create but the response is lost, the Driver retries and the Core creates
again. The result is a second rack and an API key that no one holds (SY-6895).

#9129 and #9130 fix this with one field for each entity: a rack `enrollment` UUID (rack
v4 schema and migration) and a caller-chosen API key `secret`. Each new create that must
be safe to retry would need its own field, schema version, and lookup. The problem is
general to every create call, so the fix belongs in one general place.

## 2 Principles

1. **One mechanism for all creates**: An endpoint opts in at its wiring site. No entity
   schema changes.
2. **The record commits with the create**: A crash cannot keep one without the other.
3. **The Core cannot read a stored response**: Only the holder of the key can decrypt
   it, so stored API key tokens stay as safe as the token hashes.
4. **Only successes are stored**: A failed create rolls back, and a retry runs it again.

## 3 Design

### 3.0 The wire

The client sends the key as the Freighter param `Idempotency-Key`, base64url, 32 bytes.
Params already cross HTTP as headers and gRPC as metadata (`freighter/go/http/http.go`,
`freighter/go/grpc/context.go:61`), the same path as `Authorization`. The Core reads it
in either case, as `tryParseToken` does (`core/pkg/api/auth/middleware.go:113`). A key
that is not 32 bytes is a validation error. Creates are unary, so WebSocket streams do
not need it.

A param, not a request field, because a field changes the schema of every create. The TS
client already takes per-call params (`freighter/ts/src/unary.ts:29`). The C++ and
Python unary clients do not; each gets an optional params argument.

### 3.1 The Core

Every write endpoint already runs in one Gorp transaction opened by `bind.Write`
(`core/pkg/api/bind/write.go`). An endpoint opts in with `bind.Keyed(s, path, apply)`,
where `path` is a stable name from the `Path*` constants in `core/pkg/api/batch.go`. For
a keyed call, inside the transaction:

1. Derive with HKDF-SHA256 from the key, salted with the subject and the path: a record
   ID, a response key, and a request MAC key.
2. Look up the record. When one exists and has not expired, compare the MAC of the
   request. A match checks access again (below), then returns the decrypted response and
   writes nothing. A mismatch is a validation error: the key was used for another
   request.
3. Otherwise run `apply` and the RBAC check as today. Then store the record: the MAC of
   the request, the access the check needed, the response encrypted with AES-256-GCM,
   and the expiry.

The record is written after the RBAC check, so the check never sees it. A keyed param on
an endpoint that did not opt in is a validation error, never a silent no-op.

**Concurrent duplicates wait.** Gorp runs the transactions of one DB one at a time. A
transaction takes the DB lock alone in `OpenTx` (`gorp/gorp.go:89`) and releases it only
in `end`, after its writes are visible or rolled back (`gorp/gorp.go:477`). `bind.Write`
opens its transaction on that DB (`core/pkg/api/bind/write.go`). So a second call with
the same key blocks in `OpenTx` until the first ends, then finds its record and replays.
No per-record lock, no conflict retry, no "in flight" error.

**RBAC.** The subject is in the salt, so a key replays only for the subject that made
the record. A replay enforces again the access that the first call needed, against the
committed policies, with the same enforcer as `bind.check`. When the subject lost that
access between the two calls, the replay fails with access denied and returns nothing.
The cost is one RBAC check.

**The response key never stays on the Core.** The secret service encrypts under a key
that the Core holds (`core/pkg/service/secret/encryption.go:145`); that would let a copy
of the DB and key file show API key tokens. A key derived from the idempotency key does
not.

### 3.2 Storage and expiry

The record is a new Gorp table, `idempotency.Record`, in `core/pkg/service/idempotency`,
with its schema in `schemas/synnax/idempotency.oracle`. It is not a resource. The
nearest analog is the session table, swept by `auth.Service.Run`
(`core/pkg/service/auth/service.go:154`); the idempotency service runs the same way.

- **TTL** (`--idempotency-ttl`, default 30 days): An expired record is treated as
  absent. A retry after expiry runs the create again, which is the old behavior. 30 days
  is longer than any Driver outage we plan for (RFC 0113), at a small cost.
- **Sweep**: Deletes expired records every TTL / 24.
- **Max response** (`--idempotency-max-response`, default 1 MB): A keyed call whose
  response is larger fails with a validation error before commit.

A rack create record is about 400 bytes. Creates are rare next to telemetry, so a month
of records is small.

The target architecture is a single Core. The record shares the Gorp DB of the create,
so it gets the same guarantees as the create in any topology.

### 3.3 Which endpoints opt in

Rack create and API key create opt in first. Another create opts in when all its effects
commit with the transaction. A create with work outside it, such as the `prepare` step
of `bind.WritePrepared`, opts in only when that work has no side effects. Batch can opt
in as a unit.

### 3.4 The Driver

Before its first attempt, the Driver saves one random 32-byte enrollment key in its
state file, as #9130 saves its enrollment. It sends that key on both the rack create and
the API key create. The Core salts with the path, so one key serves both calls; the
Driver needs no per-call derivation. A successful enrollment clears the key.

| Case                        | Behavior                                                       |
| --------------------------- | -------------------------------------------------------------- |
| Lost response               | The retry replays the same rack, or the same key and token     |
| Driver restart              | The saved key replays the same way                             |
| API key create denied       | Delete the new rack and clear the key, so a retry starts fresh |
| Replay denied               | Clear the key and return access denied, as today               |
| Damaged saved state         | Warn, start a new key; at most one orphan rack                 |
| Host name changed mid-retry | Mismatch error; clear the key and start again                  |
| Retry after the TTL         | A second rack, as today; the Driver logs it                    |

A replay returns the first response, not the current state. That is why access denied
must clear the key: a replay would return the rack that the Driver deleted.

### 3.5 End state for #9129 and #9130

#9129 is replaced: no rack `enrollment` field, no rack v4, no `MatchEnrollments`, no
`CreateWithSecret` or `auth.SecretToken`, no gRPC `secret`. Of #9130, the saved
enrollment, its clear on success, the delete only on access denied, and the warning on
damaged state survive. The ID and secret become one key, sent as a param.

## 4 Implementation phases

Each phase adds behavior that no caller uses until a later phase, so none needs a flag.

- **Phase 1** (about 300 lines, `review/human`): New stored shape and settings.
- **Phase 2** (about 250 lines, `review/human`): The replay path and its tests.
- **Phase 3** (about 100 lines, `review/bot`): Optional params on the C++ unary client.
- **Phase 4** (about 100 lines, `review/human`): C++ client API.
- **Phase 5** (about 200 lines, `review/human`): Rework of #9130.
- **Phase 6** (about 150 lines, `review/human`): TS and Python client API.

| Phase | Scope                                                | Touches                                                      | Depends on |
| ----- | ---------------------------------------------------- | ------------------------------------------------------------ | ---------- |
| 1     | Add the idempotency record table and sweep           | `schemas/synnax`, `core/pkg/service/idempotency`, `core/cmd` | -          |
| 2     | Replay keyed rack and API key creates                | `core/pkg/api/bind`, `core/pkg/api`                          | 1          |
| 3     | Send per-call params from the C++ unary client       | `freighter/cpp`                                              | -          |
| 4     | Take an idempotency key in C++ rack and key creates  | `client/cpp/rack`, `client/cpp/auth/apikey`                  | 3          |
| 5     | Send a saved enrollment key when the Driver enrolls  | `driver/rack`                                                | 2, 4       |
| 6     | Take an idempotency key in the TS and Python clients | `client/ts`, `client/py`, `freighter/py`                     | 2          |

Compatibility: The param is optional, so old clients work. An old Core ignores the
param, so a new Driver against an old Core behaves as today.

## 5 Resolved decisions

**5.0 A general key, not one field per entity.** #9129 and #9130 work, but each new
create would need its own field, schema version, and lookup. The trade is real: the
fields need no new table and no expiry.

**5.1 A param, not a request field.** A field would touch every create schema in four
languages. The trade is real: a param is not in the typed request, so the client API
must expose it on purpose.

**5.2 Wait, not 409, on a concurrent duplicate.** The Gorp write lock gives it for free.
Stripe and the IETF draft return 409 because their stores have no such lock.

**5.3 No `enroll` endpoint now.** One atomic call still loses its response, so it still
needs a key. It could later make enrollment one call, but it is a Driver-only endpoint
that the general key makes optional.

**5.4 Replay checks access again.** Skipping the check would let a subject whose create
permission was revoked still get the response, an API key token included, for the whole
TTL. The trade is real: a Driver whose user lost access mid-enrollment gets access
denied on replay, and its rack stays until an admin deletes it.

**5.5 Prior art.** Stripe sends `Idempotency-Key`, stores the first response for at
least 24 hours, and errors on a changed body. The IETF draft
`draft-ietf-httpapi-idempotency-key-header` names the header and returns 422 on a
mismatch. AWS takes a `ClientToken` and returns `IdempotentParameterMismatch` on a
changed request. We align on all three, and differ only in a longer default TTL and an
encrypted response.

## 6 What this RFC does not cover

- Idempotency for updates, deletes, or streams.
- Retries of delivered calls in the Freighter breaker.

## 7 Open questions

- The default TTL: 30 days, or 7 days.
- The default max response: 1 MB.
