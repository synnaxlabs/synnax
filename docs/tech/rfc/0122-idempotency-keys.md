# 122 Idempotency keys for create calls

- **Author**: Patrick Dotson
- **Date**: 2026-12-02
- **Related**: [RFC 0073 - Authentication](0073-authentication.md),
  [RFC 0113 - Driver](0113-driver-core-outages.md),
  [PR #9129 - SY-6895: Make rack and API key creates safe to retry](https://github.com/synnaxlabs/synnax/pull/9129),
  [PR #9130 - SY-6895: Send a saved enrollment ID when the Driver enrolls](https://github.com/synnaxlabs/synnax/pull/9130)

## 0 Summary

A create request can carry an `idempotency_key`. The Core stores the first success in
the same Gorp transaction as the create, and a retry with the same key gets that
response back and writes nothing. The Driver sends one key per enrollment, so a lost
response no longer makes a second rack and an orphan API key (SY-6895).

## 1 Motivation

#9129 and #9130 fix SY-6895 with one field per entity: a rack `enrollment` UUID (rack
v4) and a caller-chosen API key `secret`. Every other create that must be safe to retry
would need the same again. One general key replaces both.

## 2 Design

### 2.0 The key

`idempotency.Key` is a new Oracle type in `schemas/synnax/idempotency.oracle`: 32 random
`bytes` from the client. It must be 32 bytes because it also derives the key that
encrypts the stored response (§2.2); a UUIDv4 has only 122 random bits.

A request type opts in with an optional `idempotency_key` field. Rack create and API key
create add it first, in their Go, TS, Python, and C++ request types and gRPC messages.
Another create adds it when all its effects commit in its transaction.

### 2.1 The Core

An opted-in endpoint binds with `bind.Keyed(s, path, apply)`, beside `bind.Write`
(`core/pkg/api/bind/write.go`). `path` is a new constant (`PathRackCreate`,
`PathAPIKeyCreate`) in its own block in `core/pkg/api/batch.go`, outside `batchRoutes`.
Every other write binder (`Write`, `WritePrepared`, `WriteRetrievable`,
`RehearseRetrievable`, `WriteUnchecked`) panics at construction when its request type
has the field, so a key is never ignored. Inside the transaction of a keyed call:

1. Derive with HKDF-SHA256 from the key, salted with the subject and `path`: a record
   ID, a response key, and a request MAC key.
2. If the record exists, compare the request MAC. On a match, check access again, then
   return the decrypted response and write nothing. On a mismatch, return a validation
   error.
3. Otherwise run `apply` and the RBAC check as today, then store the record.

The MAC leaves out `dispatch_key`, which the TS client makes new on every call
(`client/ts/src/rack/client.ts:253`). A replay sends no action broadcast, so a client
settles a keyed create on its response.

A concurrent duplicate waits: a Gorp transaction holds the DB lock alone from `OpenTx`
to `end` (`gorp/gorp.go:89`, `gorp/gorp.go:477`), so the second call finds the first
record. A failed create rolls back whole, so only successes are stored.

### 2.2 Storage

`idempotency.Record` is a Gorp table in `core/pkg/service/idempotency`, swept like
sessions (`core/pkg/service/auth/service.go:154`). It holds the request MAC, the access
the first call needed, the response under AES-256-GCM, and the creation time. The Core
cannot decrypt a response without the client's key, so a stored API key token is as safe
as its hash.

- **TTL** (`--idempotency-ttl`, default 30 days): The sweep deletes older records every
  TTL / 24. A retry after that runs the create again, with no signal. The docs publish
  the TTL.
- **Max response** (`--idempotency-max-response`, default 1 MB): A larger keyed response
  fails the call before commit.

A rack create record is about 400 bytes.

### 2.3 The Driver

Before its first attempt, the Driver saves one random key in its state file and sends it
on both creates; the path in the salt keeps the two records apart. Success clears it.

A typed error from the Core on either create ends the enrollment: the Driver clears the
key, then deletes the rack this enrollment made. A replay can name a deleted rack, and
this rule starts fresh. A transport error (unreachable, timeout, dropped call) keeps the
key, because the Core may have committed.

| Case                     | Behavior                                                    |
| ------------------------ | ----------------------------------------------------------- |
| Lost response or restart | The retry replays the same rack, or the same key and token  |
| Any typed Core error     | End the enrollment; at most one orphan rack if delete fails |
| Damaged saved state      | Warn and start a new key; at most one orphan rack           |
| Retry after the TTL      | A second rack, with no signal                               |

### 2.4 End state for #9129 and #9130

#9129 goes: no rack `enrollment`, rack v4, `CreateWithSecret`, or `auth.SecretToken`. Of
#9130, the saved enrollment, its clear on success, and the warning on damaged state
survive, with one key in place of the ID and secret.

## 3 Prior art

Stripe, Brandur Leach's "Implementing Stripe-like idempotency keys in Postgres", IETF
`draft-ietf-httpapi-idempotency-key-header-09`, EC2 `ClientToken`, DynamoDB
`ClientRequestToken`, Google AIP-155, OASIS Repeatable Requests (Azure), Adyen, Square,
and PayPal.

| Decision         | Others                                                          | Ours                                           |
| ---------------- | --------------------------------------------------------------- | ---------------------------------------------- |
| Where the key is | Header: Stripe, IETF, Adyen. Body: EC2, AIP-155, Square         | Body, so each request type opts in by schema   |
| Key size         | A string; UUIDv4 advised                                        | 32 bytes, since the key derives the cipher key |
| Scope            | Per user (Brandur), account (Adyen), region (EC2)               | Per subject and endpoint                       |
| Mismatch         | Error: IETF 422, AWS `IdempotentParameterMismatch`              | Validation error                               |
| Concurrent call  | 409: IETF, Brandur, Adyen                                       | Wait, since the Gorp lock orders the calls     |
| Stored outcomes  | Stripe stores 500s too, as outside effects may remain           | Successes only; a failed create leaves nothing |
| Replay returns   | First response: Stripe, AIP-155. Current state: PayPal, EC2     | First response; only it holds the token        |
| Retention        | Stripe 24 h, Adyen 7 to 14 days, DynamoDB 10 min                | 30 days, for long Driver outages               |
| Late retry       | Rerun as new: Stripe, DynamoDB. Refused: OASIS, by client clock | Rerun as new (§4.3)                            |
| At rest          | Plain (Brandur)                                                 | Encrypted under a key-derived key              |

## 4 Resolved decisions

**4.0 A body field, not a Freighter param.** A field is typed and states opt-in in the
schema; a param needs per-call params in every client. The trade is real: each opted-in
request type changes in four languages.

**4.1 Keep key-derived encryption.** Without it a UUID would do, but the Core would
store API key tokens in plain text. The trade is real: clients must make 32 random
bytes.

**4.2 Replay checks access again.** Otherwise a subject whose create access was revoked
still gets the stored token for the TTL. The trade is real: one RBAC check per replay.

**4.3 No late-retry refusal.** Refusing needs a time signal from the client, and a
Driver clock can be far off (`client/cpp/connection/checker.cpp:119`). The trade is
real: a retry 30 days after a lost response makes a second rack.

**4.4 No `enroll` endpoint.** One atomic call still loses its response, so it still
needs a key.

## 5 Implementation phases

| Phase | Scope                                                | Touches                                                                     | Depends on |
| ----- | ---------------------------------------------------- | --------------------------------------------------------------------------- | ---------- |
| 1     | Add the idempotency key type and record table        | `schemas/synnax`, `core/pkg/service/idempotency`, `core/cmd`                | -          |
| 2     | Replay keyed rack and API key creates                | `core/pkg/api/bind`, `core/pkg/api`, `core/pkg/transport/grpc`, `site/docs` | 1          |
| 3     | Send an idempotency key in C++ rack and key creates  | `client/cpp/rack`, `client/cpp/auth/apikey`                                 | 2          |
| 4     | Send a saved enrollment key when the Driver enrolls  | `driver/rack`                                                               | 3          |
| 5     | Take an idempotency key in the TS and Python clients | `client/ts`, `client/py`                                                    | 2          |

The field is optional, so old clients work. An old Core drops the unknown field. A new
Driver against it no longer deletes the rack on a transport error, so a retry can leave
one orphan rack and API key.

## 6 What this RFC does not cover

- Idempotency for updates, deletes, or streams.

## 7 Open questions

- The default max response: 1 MB.
