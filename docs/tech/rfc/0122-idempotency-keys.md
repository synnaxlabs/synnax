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

Every create bound with `bind.Write` gets an optional `idempotency_key` in its request,
an Oracle `uuid` chosen by the client. Session, password, and secret grant creates do
not. A create takes a batch, and the key covers the whole batch. Updates and deletes do
not take a key. A request type gains the field in the phase that converts its create,
and a client sends a key only to a create whose type has it.

### 2.1 The Gorp idempotency index

Gorp gives every table an idempotency index, implemented once in `gorp`. An entry maps a
scope and a key to the keys of the entities the create returns, in response order, a
request hash, and a creation time. It lives under `gorp.idempotency.<table>`, outside
every entity scan of the table, and is written in the create's transaction, so the two
commit together. `Create` gets `Idempotent(scope, key, hash)` to write it, and `Table`
gets a lookup that returns the entity keys and hash. Gorp knows nothing of subjects: the
Core passes the subject as the scope, so two users' equal keys do not collide.

### 2.2 Create and replay

The API layer hashes the request with HMAC-SHA256 under a key derived with HKDF from the
persisted `SecretsKey` (`core/pkg/service/layer.go:164`), so the hash survives restarts,
without the key and `dispatch_key`, so a stored hash cannot test guesses of a secret
value or password. It passes the subject, key, and hash to the service writer's create.
In its transaction the writer:

1. Looks up the key. On a miss, it creates as today and writes the index entry.
2. On a hit with another hash, returns a validation error.
3. On a hit with the same hash, retrieves the stored keys from its own table, typed, and
   returns them without a write. A deleted entity is a not-found error, as with any
   read. A replay writes nothing, so each converted create response implements
   `bind.Returns`, and `bind.Write` checks retrieve access on the returned keys.

The TS client makes a new `dispatch_key` on every call
(`client/ts/src/rack/client.ts:253`), so the hash leaves it out. A replay sends no
action broadcast, so a client settles a keyed create on its response. A concurrent
duplicate waits: a Gorp transaction holds the DB lock alone (`gorp/gorp.go:89`), so it
finds the first entry. A failed create rolls back whole and leaves no entry.

### 2.3 API key create

The Core stores only the hash of an API key secret, so it cannot return the first token.
The replay of an API key create rotates the secret of the same key and returns the new
token. The first token never reached the client, so nothing that holds it breaks.

### 2.4 Storage

- **TTL** (`--idempotency-ttl`, default 30 days): Every TTL / 24, a Core routine calls a
  Gorp sweep that deletes older entries from each open table's index, like the session
  sweep (`core/pkg/service/auth/service.go:154`). A retry after that creates again. The
  docs publish the TTL.

An entry is about 80 bytes plus one entity key per created entity.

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

| Phase | Scope                                                      | Touches                                                                                                                                                                            | Depends on              |
| ----- | ---------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------- |
| 1     | Add an idempotency index to every Gorp table               | `gorp`                                                                                                                                                                             | -                       |
| 2     | Hash keyed requests and sweep expired idempotency entries  | `core/pkg/api/bind`, `core/pkg/service`, `core/cmd`, `site/docs`                                                                                                                   | 1                       |
| 3     | Take an idempotency key on rack and API key creates        | `core/pkg/service/rack`, `core/pkg/service/auth/apikey`, `core/pkg/api/rack`, `core/pkg/api/auth/apikey`, `core/pkg/transport/grpc`                                                | 2                       |
| 4     | Take an idempotency key on channel, range, and KV creates  | `core/pkg/api/channel`, `core/pkg/api/ranger`, `core/pkg/api/ranger/kv`                                                                                                            | 2                       |
| 5     | Take an idempotency key on workspace creates               | `core/pkg/api/project`, `core/pkg/api/schematic`, `core/pkg/api/lineplot`, `core/pkg/api/panel`, `core/pkg/api/log`, `core/pkg/api/table`, `core/pkg/api/view`, `core/pkg/api/icd` | 2                       |
| 6     | Take an idempotency key on label, group, and color creates | `core/pkg/api/label`, `core/pkg/api/group`, `core/pkg/api/color`, `core/pkg/api/enumeration`, `core/pkg/api/arc`                                                                   | 2                       |
| 7     | Take an idempotency key on device and task creates         | `core/pkg/api/device`, `core/pkg/api/task`, `core/pkg/api/ni`, `core/pkg/api/labjack`, `core/pkg/api/ethercat`                                                                     | 2                       |
| 8     | Take an idempotency key on server and broker creates       | `core/pkg/api/opcua`, `core/pkg/api/modbus`, `core/pkg/api/http`, `core/pkg/api/kafka`, `core/pkg/api/mqtt`                                                                        | 2                       |
| 9     | Take an idempotency key on secret and certificate creates  | `core/pkg/api/secret`, `core/pkg/api/certificate`                                                                                                                                  | 2                       |
| 10    | Take an idempotency key on user, access, and Sift creates  | `core/pkg/api/user`, `core/pkg/api/access`, `core/pkg/api/sift`                                                                                                                    | 2                       |
| 11    | Send an idempotency key in C++ rack and key creates        | `client/cpp/rack`, `client/cpp/auth/apikey`                                                                                                                                        | 3                       |
| 12    | Send saved enrollment keys when the Driver enrolls         | `driver/rack`                                                                                                                                                                      | 11                      |
| 13    | Send an idempotency key on every create in TS and Python   | `client/ts`, `client/py`                                                                                                                                                           | 3, 4, 5, 6, 7, 8, 9, 10 |

Phases 4 to 10 also touch the service writer of each create.

## 4 Open questions

- Whether a replay of an API key create needs update access on that key, or only the
  create access of the first call.
