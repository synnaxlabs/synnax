# 122 Idempotency keys for create calls

- **Author**: Patrick Dotson
- **Date**: 2026-12-02
- **Related**: [RFC 0073 - Authentication](0073-authentication.md),
  [RFC 0113 - Driver](0113-driver-core-outages.md),
  [PR #9129 - SY-6895: Make rack and API key creates safe to retry](https://github.com/synnaxlabs/synnax/pull/9129),
  [PR #9130 - SY-6895: Send a saved enrollment ID when the Driver enrolls](https://github.com/synnaxlabs/synnax/pull/9130)

## 0 Summary

Every create request takes an optional `idempotency_key`. The Core records which
entities a keyed create made, in the same Gorp transaction as the create. A retry with
the same key reads those entities back and creates nothing. The Driver sends a key on
each enrollment create, so a lost response no longer makes a second rack and an orphan
API key (SY-6895).

## 1 Motivation

#9129 and #9130 fix SY-6895 with one field per entity: a rack `enrollment` UUID (rack
v4) and a caller-chosen API key `secret`. Every other create that must be safe to retry
would need the same again. One general key replaces both.

## 2 Design

### 2.0 The key

Every create request of a resource gets an optional `idempotency_key`, an Oracle `uuid`
chosen by the client. A create takes a batch, and the key covers the whole batch.
Updates and deletes do not take a key.

### 2.1 The record

One Gorp table, `idempotency.Record` in `core/pkg/service/idempotency`, holds a record
per keyed create: the key, the subject, the request type, a SHA-256 hash of the request,
the resource IDs it created, and its creation time. One table beats one per entity: it
is one implementation, `resource.ID` already names every entity, and a shared Gorp
transaction keeps the record and the create atomic.

### 2.2 Create and replay

A create binds with `bind.Create(s, create, replay)`, a sibling of `bind.Write`
(`core/pkg/api/bind/write.go`) that runs in the same transaction:

1. Look up the record by subject and key. A different subject never sees it.
2. No record: run the create, then store the record with the resource IDs that
   `gorp.ChangesOf` reports as created.
3. A record with another request type or hash: return a validation error.
4. A matching record: run the create's replay, which retrieves its entities by key in
   the stored order, and return them. A deleted entity is a not-found error, as with any
   read. The normal RBAC check runs on the replay as on any write.

The hash leaves out the key and `dispatch_key`, which the TS client makes new on every
call (`client/ts/src/rack/client.ts:253`). A replay sends no action broadcast, so a
client settles a keyed create on its response. A concurrent duplicate waits: a Gorp
transaction holds the DB lock alone (`gorp/gorp.go:89`), so it finds the first record. A
failed create rolls back whole and stores nothing.

### 2.3 API key create

The Core stores only the hash of an API key secret, so it cannot return the first token.
The replay of an API key create rotates the secret of the same key and returns the new
token. The first token never reached the client, so nothing that holds it breaks.

### 2.4 Storage

- **TTL** (`--idempotency-ttl`, default 30 days): A sweep deletes older records every
  TTL / 24, like the session sweep (`core/pkg/service/auth/service.go:154`). A retry
  after that creates again. The docs publish the TTL.

A record is about 100 bytes plus one resource ID per created entity.

### 2.5 The Driver

Before its first attempt, the Driver saves two keys in its state file, one for the rack
create and one for the API key create. Success clears them. A typed error from the Core
ends the enrollment: the Driver clears the keys, then deletes the rack it made. A
transport error keeps the keys, because the Core may have committed.

| Case                     | Behavior                                                         |
| ------------------------ | ---------------------------------------------------------------- |
| Lost response or restart | The retry gets the same rack, or the same API key with new token |
| Rack deleted since       | Not found; the Driver ends the enrollment and starts again       |
| Damaged saved state      | Warn and start with new keys; at most one orphan rack            |
| Retry after the TTL      | A second rack, with no signal                                    |

An old Core drops the unknown field. A new Driver against it does not delete the rack on
a transport error, so a retry can leave one orphan rack and API key.

#9129 goes completely. Of #9130, the saved enrollment, its clear on success, and the
warning on damaged state survive, with two keys in place of the ID and secret.

### 2.6 Prior art

Stripe, Brandur Leach's "Implementing Stripe-like idempotency keys in Postgres", IETF
`draft-ietf-httpapi-idempotency-key-header-09`, EC2 `ClientToken`, DynamoDB
`ClientRequestToken`, Google AIP-155, Adyen, Square, and PayPal.

| Decision        | Others                                                       | Ours                                 |
| --------------- | ------------------------------------------------------------ | ------------------------------------ |
| Where and what  | A UUID-like string; body: EC2, AIP-155, Square               | A UUID in the body                   |
| Scope           | Per user (Brandur), account (Adyen), region (EC2)            | Per subject                          |
| Mismatch        | Error: IETF 422, AWS `IdempotentParameterMismatch`           | Validation error                     |
| Concurrent call | 409: IETF, Brandur, Adyen                                    | Wait; the Gorp lock orders the calls |
| Replay returns  | Stored response: Stripe, AIP-155. Current state: PayPal, EC2 | Current state, read again            |
| Retention       | Stripe 24 h, Adyen 7 to 14 days, DynamoDB 10 min             | 30 days, for long Driver outages     |

We do not store responses as Stripe does: the entities are already stored, and a stored
API key response would hold a token in plain text.

## 3 Implementation phases

| Phase | Scope                                                    | Touches                                                                                                    | Depends on |
| ----- | -------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add the idempotency record table and replay in bind      | `schemas/synnax`, `core/pkg/service/idempotency`, `core/pkg/api/bind`, `core/cmd`, `site/docs`             | -          |
| 2     | Take an idempotency key on rack and API key creates      | `core/pkg/api/rack`, `core/pkg/api/auth/apikey`, `core/pkg/service/auth/apikey`, `core/pkg/transport/grpc` | 1          |
| 3     | Take an idempotency key on workspace and data creates    | `core/pkg/api`                                                                                             | 1          |
| 4     | Take an idempotency key on device and task creates       | `core/pkg/api`                                                                                             | 1          |
| 5     | Send an idempotency key in C++ rack and key creates      | `client/cpp/rack`, `client/cpp/auth/apikey`                                                                | 2          |
| 6     | Send saved enrollment keys when the Driver enrolls       | `driver/rack`                                                                                              | 5          |
| 7     | Send an idempotency key on every create in TS and Python | `client/ts`, `client/py`                                                                                   | 2, 3, 4    |

## 4 Open questions

- Whether a replay of an API key create needs update access on that key, or only the
  create access of the first call.
