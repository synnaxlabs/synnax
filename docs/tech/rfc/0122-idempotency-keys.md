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
same key gets the first response back and writes nothing. A retry that comes after the
record could have expired gets an error, not a second create, unless the client clock
steps back by more than a day. The Driver uses one key per enrollment, so a lost
response or a restart no longer makes a second rack and an orphan API key.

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

The client sends the key as the Freighter param `idempotency-key`: 32 bytes as unpadded
base64url (RFC 4648 §5, 43 characters, no `=`). Params already cross HTTP as headers and
gRPC as metadata (`freighter/go/http/http.go`, `freighter/go/grpc/context.go:61`), the
same path as the auth token. The name is lowercase because gRPC rejects uppercase
metadata keys, as the C++ client already knows for `authorization`
(`client/cpp/auth/auth.h:35`). The Core also accepts the HTTP form `Idempotency-Key`, as
`tryParseToken` does (`core/pkg/api/auth/middleware.go:113`). Any other key form or
length is a validation error. Creates are unary, so WebSocket streams do not need it.

With the key, the client sends `idempotency-age`: the time span since its first attempt
with that key, read twice from the client's own wall clock. Both readings come from one
clock, so its offset from the Core clock cancels out; a host with no NTP still works.
The Core uses the age to refuse a retry that comes after the record could have expired
(§3.2). A key without an age, or with a malformed age, is a validation error. The Core
reads a negative age, from a clock stepped back, as zero.

A param, not a request field, because a field changes the schema of every create. The TS
client already takes per-call params (`freighter/ts/src/unary.ts:29`). The C++ and
Python unary clients do not; each gets an optional params argument.

### 3.1 The Core

Every write endpoint already runs in one Gorp transaction opened by `bind.Write`
(`core/pkg/api/bind/write.go`). An endpoint opts in with `bind.Keyed(s, path, apply)`,
where `path` is a stable endpoint name. Phase 2 adds `PathRackCreate` and
`PathAPIKeyCreate` in their own constant block beside the batch paths in
`core/pkg/api/batch.go`, not in `batchRoutes`; a batch does not accept them. For a keyed
call, inside the transaction:

1. Refuse a call whose age is over the TTL with a validation error, and run nothing.
2. Derive with HKDF-SHA256 from the key, salted with the subject and the path: a record
   ID, a response key, and a request MAC key.
3. Look up the record. When the sweep has not deleted it, compare the MAC of the
   request. A match checks access again (below), then returns the decrypted response and
   writes nothing. A mismatch is a validation error: the key was used for another
   request.
4. Otherwise run `apply` and the RBAC check as today. Then store the record: the MAC of
   the request, the access the check needed, the response encrypted with AES-256-GCM,
   and the expiry.

The MAC leaves out the dispatch key of a request. The TS client makes a new one for each
call (`client/ts/src/rack/client.ts:253`), so a retry would never match. A request with
a dispatch key says so through an optional interface, as `bind.Copy` and `bind.Returns`
do. A replay sends no action broadcast, so a client settles a keyed create on its
response.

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

- **TTL** (`--idempotency-ttl`, default 30 days): A keyed call older than the TTL fails
  (§3.1 step 1), so a late retry does not create a second time without a signal, unless
  the client clock steps back by more than a day (below). 30 days is longer than any
  Driver outage we plan for (RFC 0113), at a small cost. The docs publish the TTL.
- **Sweep**: Every TTL / 24, deletes records older than the TTL plus one day. The extra
  day covers drift, time on the wire, and a client clock stepped back by less than a
  day, so a call that passes step 1 finds its record. A step back of more than a day can
  still rerun a late create.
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

Before its first attempt, the Driver saves one random 32-byte enrollment key and the
wall-clock time of that attempt in its state file, as #9130 saves its enrollment. It
sends that key on both the rack create and the API key create. The Core salts with the
path, so one key serves both calls; the Driver needs no per-call derivation. A
successful enrollment clears the key.

A replay returns the first response, not the current state, so it can name a rack that
was deleted since. One rule covers every such case: an error that the Core returned for
either create ends the enrollment. That is a typed error the Core encoded: validation,
not found, or access denied. A transport error (unreachable, a timeout, a dropped
connection, a cancel) does not end it, because the Core may have committed; the Driver
retries with the same key. The Driver clears the saved key first, then deletes the rack
this enrollment made, then returns the error. A delete that fails leaves at most one
orphan rack, which the Driver logs. The next attempt starts with a new key. Today
`enroll` already makes a new rack when the saved one is gone
(`driver/rack/remote.cpp:87`); this rule keeps that recovery.

| Case                        | Behavior                                                    |
| --------------------------- | ----------------------------------------------------------- |
| Lost response               | The retry replays the same rack, or the same key and token  |
| Driver restart              | The saved key replays the same way                          |
| Access denied on a create   | End the enrollment; the error returns as today              |
| Rack deleted before replay  | The API key create fails not found; end the enrollment      |
| Any other Core error        | End the enrollment                                          |
| Timeout or dropped call     | Keep the key and retry; the retry replays or creates once   |
| Host name changed mid-retry | Mismatch error; end the enrollment, at most one orphan rack |
| Damaged saved state         | Warn and start a new key; at most one orphan rack           |
| Retry after the TTL         | Refused; end the enrollment, at most one orphan rack        |

Clearing the key before the delete means a lost delete response cannot leave a key that
replays a dead rack.

### 3.5 Prior art by decision

Sources: Stripe idempotent requests (`docs.stripe.com/api/idempotent_requests`), Brandur
Leach, "Implementing Stripe-like idempotency keys in Postgres"
(`brandur.org/idempotency-keys`), IETF `draft-ietf-httpapi-idempotency-key-header-09`,
AWS EC2 `ClientToken` and DynamoDB `ClientRequestToken`, Google AIP-155, Azure and OASIS
Repeatable Requests v1.0, Adyen, Square, and PayPal `PayPal-Request-Id`. Kubernetes
makes creates safe to retry with client-chosen names, which is the per-entity shape of
#9129.

| Decision            | What others do                                                                                                | Ours, and why                                                                                                                                                                                        |
| ------------------- | ------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Key and transport   | A client string in a header (Stripe up to 255, Adyen 64, IETF a String) or a body field (EC2 64, AIP-155 36)  | A header-like param, as Stripe and IETF. 32 random bytes, since the key also derives the cipher key                                                                                                  |
| Who makes the key   | The client, everywhere; UUIDv4 is the common advice                                                           | The client. UUIDv4 has 122 random bits, too few for a cipher key                                                                                                                                     |
| Scope               | Per user (Brandur), per account (Adyen), per region (EC2)                                                     | Per subject and endpoint. Adyen warns that its account scope lets credentials read each other's responses                                                                                            |
| Mismatch            | Error: IETF 422, EC2 and DynamoDB `IdempotentParameterMismatch`, Brandur 409, OASIS 400                       | A validation error with a clear message. A typed error, as AWS, waits for a caller that branches on it                                                                                               |
| Concurrent call     | 409 (IETF, Brandur, Adyen 704), DynamoDB `TransactionInProgressException`                                     | Wait. The Gorp write lock orders the calls; others have no such lock                                                                                                                                 |
| Stored outcomes     | Stripe v1 stores every response after execution begins, 500 included; Brandur stores terminal errors only     | Successes only. A failed create rolls back whole, so a rerun is correct; Stripe stores errors because external effects may remain                                                                    |
| What a replay sends | The first response (Stripe, AIP-155); the current state (PayPal, EC2)                                         | The first response. Only it holds the API key token                                                                                                                                                  |
| Retention           | Stripe 24 h or more, Brandur 24 to 72 h, Adyen 7 to 14 days, DynamoDB 10 min, Azure 5 min or more             | 30 days, published as IETF asks. Longer, for long Driver outages                                                                                                                                     |
| Late retry          | Most rerun as new (Stripe, DynamoDB); OASIS and Azure reject a request whose first-sent time is out of window | Reject, as OASIS, but on an age from one client clock, not a time compared across two clocks. Changed: a late retry was a silent duplicate; it still is after a client clock step back of over a day |
| Unsupported key     | Azure fails a request with the header on an endpoint without support                                          | A validation error, as Azure                                                                                                                                                                         |
| Response size cap   | None published                                                                                                | 1 MB, a setting                                                                                                                                                                                      |
| Access on replay    | OASIS authenticates first; none documents a new access check                                                  | Check again (§5.4). Stricter, because a replay can hold a token                                                                                                                                      |
| Encryption at rest  | None documented; Brandur stores the body as plain JSON                                                        | Encrypt under a key derived from the idempotency key                                                                                                                                                 |

### 3.6 End state for #9129 and #9130

#9129 is replaced: no rack `enrollment` field, no rack v4, no `MatchEnrollments`, no
`CreateWithSecret` or `auth.SecretToken`, no gRPC `secret`. Of #9130, the saved
enrollment, its clear on success, and the warning on damaged state survive. The delete
on access denied widens to the rule in §3.4. The ID and secret become one key, sent as a
param.

## 4 Implementation phases

Each phase adds behavior that no caller uses until a later phase, so none needs a flag.

- **Phase 1: Record table.** About 300 lines: the stored shape and the settings.
- **Phase 2: Replay.** About 250 lines: `bind.Keyed`, the two paths, the age check, the
  tests, and the published TTL.
- **Phase 3: C++ params.** About 100 lines: optional params on the unary client.
- **Phase 4: C++ client.** About 100 lines: a key on rack and API key creates.
- **Phase 5: Driver.** About 200 lines: the rework of #9130.
- **Phase 6: TS and Python clients.** About 150 lines, with the settle on response.

| Phase | Scope                                                | Touches                                                      | Depends on |
| ----- | ---------------------------------------------------- | ------------------------------------------------------------ | ---------- |
| 1     | Add the idempotency record table and sweep           | `schemas/synnax`, `core/pkg/service/idempotency`, `core/cmd` | -          |
| 2     | Replay keyed rack and API key creates                | `core/pkg/api/bind`, `core/pkg/api`, `site/docs`             | 1          |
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
TTL. The trade is real: a Driver whose user lost access mid-enrollment ends the
enrollment by the rule in §3.4. Its rack delete is likely denied too, so that rack stays
until an admin deletes it.

**5.5 Refuse a late retry, not rerun it.** Stripe and DynamoDB treat a key past its
window as new, so a late retry duplicates without a signal. OASIS Repeatable Requests
has the client send its first-sent time so the server can refuse instead. We send an age
instead: a Driver host clock can be far off (`client/cpp/connection/checker.cpp:119`),
and an age needs no agreement between clocks. The trade is real: one more param, and a
clock step on the client between attempts shifts the age by that step.

## 6 What this RFC does not cover

- Idempotency for updates, deletes, or streams.
- Retries of delivered calls in the Freighter breaker.

## 7 Open questions

- The default max response: 1 MB.
