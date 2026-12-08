# 123 Freighter - Resource URLs and HTTP methods

- **Author**: Patrick Dotson
- **Date**: 2026-12-03
- **Related**:
  [PR #9213 - SY-6895: RFC 0122 idempotency keys for create calls](https://github.com/synnaxlabs/synnax/pull/9213)

## 0 Summary

The Core moves its HTTP API to resource URLs under `/api/v2`: `GET /channels/{key}`,
`QUERY /channels`, `POST /channels`, `PATCH /channels/{key}`, and
`DELETE /channels/{key}`. Bulk writes and actions are custom methods on `POST`, such as
`POST /channels:batchDelete`. Oracle declares every route once and generates the server
table and the client bindings. Errors get real status codes and
`application/problem+json`. The `/api/v1` routes stay, with `Deprecation` and `Sunset`
headers, until the first minor after their `Sunset` date, so each client breaks once.
Freighter moves from Fiber to `net/http`, and the Core serves HTTP/1.1, HTTP/2, and
HTTP/3, with streams over each.

## 1 Motivation

Every unary request is a `POST` to an RPC path (`freighter/go/http/router.go:218`), and
every error is a `400` (`freighter/go/http/unary_server.go:182`).

- **Methods carry no meaning**: A transport cannot retry a read, because `POST` is not
  idempotent (RFC 9110 §9.2.2), and logs cannot tell a read from a delete.
- **Methods need resource URLs**: `PUT`, `PATCH`, and `DELETE` act on the resource the
  URL names (RFC 9110 §9.3.4, §9.3.5, RFC 5789 §2). On `/channel/delete`, a `DELETE`
  would delete the endpoint.
- **Routes drift**: The Core (`core/pkg/transport/http/http.go`) and each client write
  the 198 paths by hand.
- **Errors hide their class**: RFC 9205 §4.6 asks for "the most applicable status code".

## 2 Design

### 2.0 URL scheme

The URL names the resource, and the method states the operation. The design uses only
RFC 9110 meanings and registered methods, status codes, and header fields (RFC 9205
§3.1, §4.5, §4.7).

A collection is a plural kebab-case noun: `/channels`, `/api-keys`, `/ni-devices`. A
record is `/{collection}/{key}`. A record owned by another nests under it:
`/ranges/{range}/kv-pairs/{key}`. A fixed segment can sit beside a key, as in
`GET /colors/builtins` beside `GET /colors/{key}`. The fixed segment wins, and no key
may equal one. Each collection with a fixed segment has UUID keys, which never do. Each
collection gets the standard methods that its service has:

| Operation          | Route                           | Today              | Response                       |
| ------------------ | ------------------------------- | ------------------ | ------------------------------ |
| Get one            | `GET /channels/{key}`           | `channel/retrieve` | `200`                          |
| Retrieve by filter | `QUERY /channels`               | `channel/retrieve` | `200`                          |
| Create             | `POST /channels`                | `channel/create`   | `201`, `202` for a task (§2.5) |
| Update fields      | `PATCH /channels/{key}`         | `channel/dispatch` | `200`                          |
| Apply actions      | `POST /channels/{key}:dispatch` | `channel/dispatch` | `200`                          |
| Delete one         | `DELETE /channels/{key}`        | `channel/delete`   | `200`                          |
| Delete many        | `POST /channels:batchDelete`    | `channel/delete`   | `200`                          |

A create keeps its list body, since RFC 9110 §9.3.3 lets one `POST` create several
records. It sets `Location` when it creates one. A delete answers `200` with its
response, such as the cascaded keys of a channel delete, and `204` when that is empty
(RFC 9110 §9.3.5). Delete-many is `POST :batchDelete`, because content in a `DELETE` has
no defined semantics and servers and proxies can reject it (RFC 9110 §9.3.5), and a key
list in the query string runs into URL length limits. Each `GET` route also answers
`HEAD` with the same header fields and no content (RFC 9110 §9.3.2): the router (§2.8)
binds `HEAD` with each unary `GET`, and `net/http` drops a `HEAD` body. A `GET` sends
the request's scalar options in the query string
(`GET /channels/12?include_status=true`). Structured options use `QUERY`. A custom
method is a `:verb` suffix in camel case (Google AIP-136, AIP-235): `POST` when it
writes, `GET` or `QUERY` when it only reads. Appendix §6 maps every current route.

`QUERY` (RFC 10008) carries the filter in the body, since filters are structured and
URLs get logged (RFC 10008 §4).

`POST /{collection}` creates records with server-assigned or client-assigned keys, and
fails on a key that exists. Each create uses Gorp `Exclusive()`
(`core/pkg/service/ranger/writer.go:53`). API keys, OIDC links, and sessions get a new
UUID on each create, so they cannot collide. A channel create with
`retrieve_if_name_exists` returns the existing record. When a client retries a create
after a lost response, a client-assigned key gets `409`, and a server-assigned key makes
a second record. The `Idempotency-Key` of RFC 0122 prevents both. `Exclusive()` fails
with `sy.validation` (`gorp/create.go:55`), while a unique index conflict already
encodes as `sy.query.unique_violation` (`gorp/unique.go:49`). Phase 8 adds `errors.Mark`
with `query.ErrUniqueViolation` to the `Exclusive()` error. The `/api/v2` handler checks
the mark with `errors.Is` before it encodes, and sends a marked error as
`sy.query.unique_violation` with `409` (RFC 9110 §15.5.10). So both conflicts get one
type. The codec's `CheapIs` does not see marks, so `/api/v1` keeps `sy.validation` and
`400`. `PUT /{collection}/{key}` is only for a service that upserts by a client key,
because `PUT` creates or replaces its target and is idempotent (RFC 9110 §9.3.4). Only a
status with no owner does this. `PUT /statuses/{key}` writes the status at the path key
(§2.3) and replaces every field but its labels, which change through their own routes
(`status/writer.go:146`). A body with an owner fails with `422`. A stored status at that
key with an owner fails with `409` and `sy.status.owned`, and the problem body names
`/{owner collection}/{key}/status`. So a `PUT` never writes the status of an owner. An
owned status is a singleton under its owner, by the nesting rule above: `GET` and
`PUT /{owner collection}/{key}/status`, such as `/tasks/{key}/status`. The owners are
tasks, racks, devices and each typed device collection, Arcs, channels for calculations,
and certificates. `POST /statuses:batchSet` keeps today's owner lookup for the
TypeScript and Python clients (`client/ts/src/status/client.ts:264`,
`client/py/synnax/status/client.py:53`). The Driver sets statuses through gRPC.

Two more singletons take `PUT`. `PUT /arcs/{key}/task` replaces the Arc's task binding:
the body names the rack, performance, and auto start, and an absent field takes its
default, never the stored value. So a repeat sends the same task. `DELETE` on the path
unbinds the Arc and deletes its task, as a zero rack does today
(`core/pkg/api/arc/arc.go:276`), so a `PUT` with a zero rack fails with `422`.
`PUT /users/{user}/password` stores a new password, ends the sessions of the old one,
and opens a new session when the caller's ended
(`core/pkg/api/auth/password/password.go:291`). A repeat would fail its proof, which
names the replaced password, so a `PUT` whose new password already matches the stored
hash changes nothing and answers `200`. Two actions stay custom methods, because `PUT`
and `DELETE` do not fit them. `POST /enumerations/{key}:replace` moves every user of the
enumeration to another and deletes it (`core/pkg/api/enumeration/enumeration.go:204`),
which is neither a replace of the record nor idempotent.
`POST /schematic-symbols:deleteGroup` deletes a group and every symbol in it
(`core/pkg/service/schematic/symbol/group.go:23`), while `DELETE /groups/{key}` fails on
a group that holds a member it does not name (`core/pkg/api/group/group.go:190`). §6
lists each upsert. The `/api/v2` prefix lets old and new paths run together until §3
removes `/api/v1`. After that, versions follow the Core minor again.

### 2.1 Routes that do not fit

- **Dispatch**: An action sequence with a `dispatch_key` echo. RFC 7396 cannot state
  array moves, inserts, or renames, and `PATCH` would need a media type for our format
  (RFC 5789 §2). It is the custom method `POST /{collection}/{key}:dispatch`.
- **Batch**: `POST /batch` stays one transaction over many routes. An entry names its
  route by its Oracle route name, such as `channel.dispatch`. `/api/v1/batch` keeps its
  path-named entries until Phase 13.
- **Streams**: Each path names the session that the stream opens: `/frames/writer`,
  `/frames/streamer`, `/frames/iterator`, and `/arcs/language-server`. Frames have no
  record keys, and `language-server` is a fixed segment (§2.0). A WebSocket opens with a
  `GET` upgrade on HTTP/1.1 (RFC 6455 §4.1) and with an extended `CONNECT` on HTTP/2 and
  HTTP/3 (RFC 8441 §5, RFC 9220 §3), whatever the stream writes. The router binds both
  on each stream path, and no `HEAD`, so a `HEAD` gets `405` with `Allow: GET, CONNECT`
  (§2.8).
- **`connectivity/check`**: Every client minor sends it to learn the Core version and
  report "incompatible". `POST /api/v1/connectivity/check` stays with no end date,
  beside `GET /connectivity`.
- **Singletons and actions**: `GET /auth-methods`, `QUERY /license`,
  `POST /license:activate`, `POST /sessions:renew` (the caller's session), and the rest
  in §6.

### 2.2 `PATCH`

`PATCH /{collection}/{key}` takes `application/merge-patch+json` (RFC 7396) on each
record that has a dispatch route and a `Set` action that is or extends `patch.Set`.
Passwords have only `SetUsername`, and policies and roles have no dispatch, so none of
them gets `PATCH`. The Core turns each leaf of the patch into one `patch.Set` on that
path and applies them in one dispatch. A path outside the `@patch` fields, a `null` on a
required field, or an array that replaces a list with `@patch` entries fails with `422`
(RFC 5789 §2.2). The changes apply atomically, as RFC 5789 §2 requires. Merge patch is
JSON only, so a MessagePack client sends JSON here.

A `415` carries `Accept-Patch: application/merge-patch+json` (RFC 5789 §2.2), and so
does an `OPTIONS` on the record (RFC 5789 §3.1). A merge patch sets values outright and
needs no known base, so it needs no `If-Match` (RFC 5789 §2).

### 2.3 Path parameters

A route template names its parameters with a type: `/channels/{key}`,
`/ranges/{range}/kv-pairs/{key}`. Each parameter is a field of the request type.

- **Encoding**: A client writes integers in decimal and UUIDs in lowercase canonical
  form. It percent-encodes `:`, `/`, and every byte outside RFC 3986 `pchar` (RFC 3986
  §3.3). TypeScript uses `encodeURIComponent`, which also keeps the sub-delims `!'()*`.
  Python uses `quote(value, safe="")`, and Go a Freighter helper, because
  `url.PathEscape` keeps `:`.
- **Composite keys**: Nested segments, never a separator in one segment. A resource ID
  `channel:12` is `/resources/channel/12`.
- **Server**: The router (§2.8) matches `r.URL.EscapedPath()` one segment at a time. A
  segment that ends in `:verb` matches only the custom method route, so
  `/channels/12:dispatch` never matches `GET /channels/{key}`, and a raw `:` or `/` in a
  parameter fails with `freighter.not_found`. It unescapes each parameter once and
  decodes it onto the request after the body, so a path value wins.
- **Clients**: The generated binding reads each parameter from the request, writes it to
  the path, and leaves it out of the body. A `GET` or `DELETE` sends no body and no
  `Content-Type` (RFC 9110 §9.3.1, §9.3.5). Fetch throws on a `GET` with a body.

### 2.4 Route declarations in Oracle

A new `routes` declaration names each route, its method, its path template, and its
request and response types:

```oracle
routes channel {
    get      "GET /channels/{key channel.Key}"   RetrieveRequest APIChannel
    retrieve "QUERY /channels"                   RetrieveRequest RetrieveResponse
    dispatch "POST /channels/{key channel.Key}:dispatch" DispatchRequest DispatchResponse
}
```

The nearest analog is `filter`, which already generates retrieve requests
(`schemas/synnax/channel.oracle:434`). Oracle generates the Go route table that
`core/pkg/transport/http/http.go` holds by hand, and typed TypeScript and Python
bindings, so no path stays hand-written. Handlers stay hand-written and bind by route
name. Oracle checks path parameters against request types it owns. The Go table checks
hand-written request types at startup. A route name is the service and the operation in
camel case: `channel.batchDelete`, `frame.writer`, `range.kvPair.get`, `arc.task.set`,
`user.password.set`. gRPC is out of scope.

### 2.5 Responses

- **Status codes**: The table lists every status that the Core sends on `/api/v2`, the
  Freighter type that produces it, and the phase that adds it. It names every type that
  `api.NewErrorCodec` registers today (`core/pkg/api/errors.go`). The status function of
  RFC 0122 matches the exact type, never a prefix, so `sy.validation.provider_linked`
  can answer `409` while `sy.validation` answers `422`. Only `unknown`, the type of an
  error that no provider encodes (`x/go/errors/encode.go:81`), falls to the default,
  `500`. Only a request that cannot be decoded gets `400`.

| Status | Type                                                                                                                                                                                                                                                         | When                                                                                                                        | Phase  | Spec                          |
| ------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------- | ------ | ----------------------------- |
| `200`  | None, from the handler                                                                                                                                                                                                                                       | A read, update, or dispatch, and a delete with a response body (§2.0)                                                       | 7      | RFC 9110 §15.3.1              |
| `201`  | None, from the handler                                                                                                                                                                                                                                       | A create (§2.0), with `Location` for one record                                                                             | 7      | RFC 9110 §15.3.2              |
| `202`  | None, from the handler                                                                                                                                                                                                                                       | A task write that the Driver applies later (task writes, below)                                                             | 21     | RFC 9110 §15.3.3              |
| `204`  | None, from the handler                                                                                                                                                                                                                                       | A delete with an empty response (§2.0)                                                                                      | 7      | RFC 9110 §15.3.5              |
| `304`  | None, from the handler                                                                                                                                                                                                                                       | A `GET` whose `If-None-Match` matches the `ETag` (§2.7)                                                                     | 18     | RFC 9110 §13.1.2, §15.4.5     |
| `400`  | `freighter.decode`                                                                                                                                                                                                                                           | The codec or a `QUERY` with no `Content-Type` cannot decode it                                                              | 8      | RFC 9110 §15.5.1, RFC 10008   |
| `401`  | `sy.auth`, `sy.auth.invalid-credentials`, `sy.auth.missing_credentials`, `sy.auth.invalid_token`, `sy.auth.session_ended`, `sy.auth.expired_token`                                                                                                           | No valid credentials, with `WWW-Authenticate: Bearer`                                                                       | 8      | RFC 9110 §15.5.2, RFC 6750 §3 |
| `403`  | `sy.auth.access_denied`, `sy.license`, `sy.license.missing`, `sy.license.expired`, `sy.license.edition`, `sy.license.fingerprint`, `sy.license.too_many`                                                                                                     | The subject lacks access, or the license does not allow the request                                                         | 8      | RFC 9110 §15.5.4              |
| `404`  | `sy.query.not_found`, `freighter.not_found`                                                                                                                                                                                                                  | No record, or no route for the path (§2.3), sent by the router                                                              | 8      | RFC 9110 §15.5.5              |
| `405`  | `freighter.method_not_allowed`                                                                                                                                                                                                                               | Sent by the router (§2.8), with `Allow`, for a method that the path does not bind                                           | 8      | RFC 9110 §15.5.6              |
| `406`  | `freighter.not_acceptable`                                                                                                                                                                                                                                   | Sent by the unary server: no codec matches `Accept`                                                                         | 8      | RFC 9110 §15.5.7              |
| `409`  | `sy.query.unique_violation`, `sy.auth.repeated-username`, `sy.validation.provider_linked`, `sy.validation.account_linked`, `sy.control.unauthorized`, `sy.control.subject_taken`, `sy.impact.plan_changed`, `sy.status.owned`, RFC 0122 `ErrInProgress` type | A key, name, or link that exists (§2.0), a control authority conflict, a changed impact plan, or an owned status at a `PUT` | 8      | RFC 9110 §15.5.10             |
| `410`  | `sy.gone`                                                                                                                                                                                                                                                    | A removed `/api/v1` path (`/api/v1` errors, below)                                                                          | 13     | RFC 9110 §15.5.11             |
| `412`  | `sy.precondition`                                                                                                                                                                                                                                            | An `If-Match` mismatch (§2.7)                                                                                               | 18     | RFC 9110 §15.5.13             |
| `413`  | `freighter.content_too_large`                                                                                                                                                                                                                                | The body passes the route limit (§2.7)                                                                                      | 8, 17  | RFC 9110 §15.5.14             |
| `415`  | `freighter.unsupported_media_type`                                                                                                                                                                                                                           | Sent by the unary or stream server: no codec matches `Content-Type`                                                         | 8      | RFC 9110 §15.5.16             |
| `422`  | `sy.validation`, `sy.validation.path`, `sy.query.invalid_parameters`, `sy.query.unsupported`, `arc`, `sy.license.invalid`, RFC 0122 `ErrMismatch` type                                                                                                       | A decoded body that fails a field rule (§2.0, §2.2), an Arc that does not compile, or a license key that is not valid       | 8      | RFC 9110 §15.5.21             |
| `426`  | `freighter.upgrade_required`                                                                                                                                                                                                                                 | Sent by the stream server for a request with no WebSocket upgrade                                                           | 8      | RFC 9110 §15.5.22             |
| `429`  | `sy.rate_limited`                                                                                                                                                                                                                                            | A rate limit, with `Retry-After`, when the Core gets one                                                                    | Future | RFC 6585 §4                   |
| `431`  | None, sent by `net/http` with no problem body                                                                                                                                                                                                                | The header fields pass the limit of §2.8                                                                                    | Today  | RFC 6585 §5                   |
| `500`  | `sy.internal`, `sy.query`, `freighter.eof`, `freighter.stream_closed`, `roach`, `unknown`                                                                                                                                                                    | A panic, a stream-only type on a unary route, or an error that no provider encodes                                          | 8      | RFC 9110 §15.6.1              |
| `503`  | `sy.unavailable`; `freighter.interrupted` from Phase 8                                                                                                                                                                                                       | Startup and shutdown, with `Retry-After` (§2.7), or a request that shutdown stopped                                         | 8, 20  | RFC 9110 §15.6.4              |
| `507`  | `sy.storage.full`                                                                                                                                                                                                                                            | A write fails because the disk is full (full disk, below)                                                                   | 22     | RFC 4918 §11.5                |

- **Status rules**: The unary server marks a decode error as `freighter.decode` only
  when its chain holds no `sy.validation`, so a validator that runs during decode still
  answers `422`. The `freighter/go/http` provider declares the `freighter.*` types. A
  `304` sends the same `ETag` and `Cache-Control` that a `200` would (RFC 9110 §15.4.5).
  The browser cache never sends `If-None-Match`, because of `no-store`, so only a client
  that keeps its own copy gains. `net/http` answers a request that it cannot parse, and
  a `431`, before the router runs and with a text body, so clients treat those as
  transport errors. A `502` comes only from a proxy.
- **Task writes**: A v2 write answers `202` when its transaction creates a task or
  changes the rack or config of one, because the Driver applies the task later and
  reports the result in the task status. This covers `POST /tasks`, task `PATCH` and
  `:dispatch`, `PUT /arcs/{key}/task`, an Arc `PATCH` or `:dispatch` that rewrites the
  config of a bound task (`core/pkg/service/arc/writer.go:373`), and a `POST /batch`
  whose transaction does any of these. The body is the one a `200` or `201` would send,
  and a create still sets `Location`. The task writer marks the transaction, and the v2
  handler reads the mark. A write that only deletes tasks answers `200`, since no status
  follows: a task or Arc delete, and `DELETE /arcs/{key}/task`. Task commands get no
  `202`: they are frames on `sy_task_cmd`, not routes.
- **Full disk**: `x/go/io/fs` exports `ErrDiskFull` and an `errors.Provider` that
  encodes as `sy.storage.full` any error that holds `ENOSPC`, or `ERROR_DISK_FULL` or
  `ERROR_HANDLE_DISK_FULL` on Windows. Cesium has no exported disk-full error:
  `checkpoint.ErrDiskFull` is internal and limits a count of logs. A stream write
  reports a full disk in the stream, as today.
- **`/api/v1` errors**: This rule is the only one for `/api/v1`. Every error body is
  `{type, data}`, never a problem. A served route answers `400` for every error. In
  release N+1, a removed path answers `410` with `sy.gone` and its v2 routes in `data`.
  From release N+2, a removed path answers `404`. In release N, each response sends
  `Deprecation` and `Sunset` (§3).
- **Problem details**: A `/api/v2` error body is `application/problem+json` (RFC 9457).
  `type` is `https://docs.synnaxlabs.com/errors/<freighter type>`. It resolves from the
  start, because RFC 9457 §3.1.1 encourages resolvable type URIs, and a later switch
  would change each problem's identity. Each URI serves a page that tells what the error
  means and what to do (RFC 9457 §3.1.1). `status` equals the response status (RFC 9457
  §3.1.2). The Freighter `data` is an extension member. Clients strip the prefix to find
  the Freighter error.
- **Error decoding**: A client decodes a non-2xx body as a problem only when its
  `Content-Type` is `application/problem+json`. Any other non-2xx body becomes a generic
  transport error that carries the status, because a proxy or load balancer can send its
  own `502` or `503` (RFC 9205 §4.6).
- **Method and media type**: The router answers `405` with `Allow` (RFC 9110 §15.5.6)
  and a problem body. The unary server fails with `415` and `406`. A `QUERY` route sends
  `Accept-Query` (RFC 10008 §3) and fails a request with no `Content-Type` with `400`
  and `freighter.decode` (RFC 10008 §2.1). The router answers `OPTIONS` with `Allow`,
  `Accept-Query`, and `Accept-Patch`.
- **Caching**: `GET` and `QUERY` responses can be stored (RFC 9111 §3, RFC 10008 §2.7),
  and each one depends on the session. The Core sends `Cache-Control: no-store` (RFC
  9111 §5.2.2.5) and no `Content-Location` for `QUERY` results. §2.7 adds `ETag`.

### 2.6 Clients and CORS

- **TypeScript**: Sends methods in uppercase, because fetch normalizes `PUT` and
  `DELETE` but not `PATCH`. Fetch forbids only `CONNECT`, `TRACE`, and `TRACK`, so
  `QUERY` works.
- **Python**: urllib3 2.8 accepts any method. By default it retries `GET`, `PUT`, and
  `DELETE` after a read timeout, while the Core still runs the first request. Freighter
  sets `Retry(read=False)`, so a read timeout stays `Timeout` and runs once.
- **`queryDisabled`**: For a proxy that rejects `QUERY`, this client option sends
  `QUERY /channels` as `POST /channels:query` with the same body. The Core binds that
  alias on every `QUERY` route (RFC 9205 §4.5.1). A `QUERY` with a `:verb`, such as
  `/resources:search`, falls back to `POST` on the same path.

The Tauri Console is cross-origin, and its `Content-Type` and `Authorization` are not
CORS-safelisted, so the browser preflights every request. The preflight cache is keyed
by URL and method. Each of the 198 fixed paths pays one preflight per cache lifetime.
Resource URLs add one per record: the first `GET /channels/12` or `:dispatch` on a
record costs one more round trip, under 1 ms on a LAN and 20 to 100 ms to a remote Core.
The Console keeps its hot paths on fixed URLs: `QUERY` on a collection for reads, and
`POST /batch` for dispatches. The Core sets `Access-Control-Max-Age` to 7200 s, the
Chromium cap that WebView2 uses, and lists the seven methods it binds. WKWebView and
WebKitGTK cap the age at 600 s. Today `core/pkg/server/http.go:61` sets no max age, so
the browser uses 5 s (Fetch §4.8). The web Console that the Core serves is same-origin.

### 2.7 Server profile

- **Trace context**: The Core reads W3C Trace Context `traceparent` and `tracestate`
  (Trace Context §3.2, §3.3). Today the Freighter Alamos middleware cannot read them:
  its carrier puts `alamos-` before each key (`keyF`,
  `freighter/go/alamos/alamos.go:122`), and `Params` holds canonical header names, such
  as `Traceparent` (`freighter/go/http/http.go:85`). Phase 14 changes the carrier to
  read and write the W3C names with no prefix, and to match them without regard to case.
  The Core also sets a tracer with `propagation.TraceContext`, which only tests set
  today (`alamos/go/testutil/instrumentation.go:95`), and adds the middleware to the
  router. Each problem body carries the trace ID in the extension member `trace_id` (RFC
  9457 §3.2).
- **HSTS**: Off by default. The Core setting `hsts_enabled` (`--hsts-enabled`) turns it
  on, and then each response over TLS sends `Strict-Transport-Security: max-age=86400`,
  with no `includeSubDomains` and no `preload`. A browser ignores the field over plain
  HTTP (RFC 6797 §8.1), so an insecure Core sends nothing. The policy applies to every
  port of the host (RFC 6797 Appendix B). After a browser notes it, a certificate error
  has no bypass (RFC 6797 §8.4, §12.1). So for one day, a host with other plain HTTP
  services, a Core restarted with `--insecure`, or a changed self-signed certificate
  fails to load. A browser notes no policy for an IP address host (RFC 6797 §8.1.1) or
  over a connection with certificate errors (RFC 6797 §8.1).
- **Compression**: A unary response over 1 kB uses `zstd` (RFC 8878 §7.2) or `gzip`, as
  `Accept-Encoding` selects (RFC 9110 §12.5.3), and sends `Vary: Accept-Encoding` (RFC
  9110 §12.5.5). Browsers decode `zstd` from Chrome 123, Firefox 126, and Safari 26.3
  (MDN). Today only streaming unary responses use `gzip` (`unary_server.go:226`). Frame
  streams stay uncompressed. A route whose response carries a secret, such as a login, a
  session renewal, a password change, or an API key create, is not compressed, because
  of BREACH (RFC 7457 §2.6). The Oracle route declaration marks those routes. Only
  `/api/v2` routes compress, so the hand-written `/api/v1` secret routes
  (`auth/session/create`, `auth/session/renew`, `auth/api-key/create`, `secret/*`) stay
  as they are today.
- **Body limit**: The Core sets no limit today, so Fiber uses 4 MiB (v3.7.0
  `app.go:659`). `net/http` has no body limit, so the default route limit stays 4 MiB,
  set as `--http-body-limit`. Frame writes use streams, with their own 256 MiB limit
  (`router.go:49`). Only imports need more: the largest schematic in the fixtures is 222
  kB (`schematic/versions/v7/testdata/v5_operator.json`), and a project holds many.
  - **Route limit**: Each unary route has a body limit, which is the default unless the
    route sets its own. The Oracle route declaration gives the import routes
    (`POST /projects:import`, `POST /schematic-symbols:importGroup`,
    `POST /icds:import`, `POST /imex:import`) the limit `--http-import-body-limit`
    (default 64 MiB). The phase measures a large real project export before it fixes
    that default.
  - **Read after auth**: `net/http` reads no body before the handler. The unary server
    decodes the body in its finalizer, after the middleware chain and so after auth
    (`unary_server.go:143`), through `http.MaxBytesReader` at the route limit. A
    `Content-Length` over the limit, or a longer read, answers `413` (RFC 9110 §15.5.14)
    with `freighter.content_too_large`. So a caller with no session makes the Core
    buffer no body.
  - **Specs**: A body over 4 MiB, with and without `Content-Length`, gets `413` on the
    login route and on another route that is not an import. A body over 4 MiB passes on
    an import route after auth, and gets `401` with no session.
- **ETag and If-Match**: A `GET`, `PUT`, or `PATCH` response sends a strong `ETag` (RFC
  9110 §8.8.3), a hash of the stored encoding of the record, since Gorp keeps no record
  version. A `PUT`, `PATCH`, or `DELETE` with `If-Match` compares it in the write
  transaction, and a mismatch fails with `412` and `sy.precondition` (RFC 9110 §13.1.1,
  §15.5.13). `Cache-Control: no-store` forbids storage, not validators (RFC 9111
  §5.2.2.5).
- **Idempotency-Key**: RFC 0122 specifies it.
- **Console security headers**: `setSecurityHeaders` (`core/pkg/console/console.go:167`)
  sends `X-Content-Type-Options: nosniff` and, on HTML, a CSP with
  `frame-ancestors 'none'`. It adds `Referrer-Policy: no-referrer`. The CSP fits what
  the Console loads: module workers from `'self'` (`pluto/src/aether/store.ts:262`,
  `pluto/src/code/Provider.tsx:34`), so `worker-src 'self'` and no `blob:`; WASM, so
  `'wasm-unsafe-eval'`; and `connect-src` with `data: http: https: ws: wss:`, because
  Monaco fetches the Arc grammar as `data:` URLs (`pluto/src/code/language.ts:78`) and
  the Console can reach any Core. The phase removes `'unsafe-eval'` if the Console runs
  without it. The Tauri Console has its own CSP (`console/src-tauri/tauri.conf.json`).
- **Overload**: During startup and shutdown, the Core answers `503` with
  `sy.unavailable` and `Retry-After` (RFC 9110 §15.6.4, §10.2.3) before any handler
  runs, so a client retries it for any method. A `503` with `freighter.interrupted` has
  no `Retry-After`, because the handler ran and the request can have taken effect. A
  client retries it only for a safe or idempotent request (RFC 9110 §9.2), a `QUERY`
  sent as `POST` included, or for a request with an `Idempotency-Key` (RFC 0122). The
  clients key the retry on the problem `type` (§2.5), not on the status. They wait as
  `Retry-After` says, or 1 s when it is absent, at most 10 s each time and 3 times in
  total.
  - **Specs**: A `POST` with no `Idempotency-Key` runs again after `sy.unavailable` and
    runs once after `freighter.interrupted`. A `GET`, and a `POST` with an
    `Idempotency-Key`, run again after `freighter.interrupted`.

### 2.8 HTTP versions

The Core serves HTTP/1.1, HTTP/2, and HTTP/3 from one handler tree. HTTP/2 is the
baseline, HTTP/1.1 the fallback, and HTTP/3 an upgrade that a client finds through
`Alt-Svc`. TCP stays, because some networks block UDP (RFC 9114 §3.1).

| Core     | TCP port                                                                 | UDP, same port |
| -------- | ------------------------------------------------------------------------ | -------------- |
| Secure   | TLS 1.3; ALPN `h2`, then `http/1.1`; gRPC on `h2` by content type        | HTTP/3 (QUIC)  |
| Insecure | HTTP/1.1 and HTTP/2 with prior knowledge; gRPC on HTTP/2 by content type | None           |

#### 2.8.0 Server

- **`net/http`, not Fiber**: fasthttp has no HTTP/2 (fasthttp issue 144) or HTTP/3
  (fasthttp issue 1973), so Fiber has neither. `adaptor.FiberApp` copies each request
  into a fasthttp context and cannot hand a handler the stream, so extended `CONNECT`
  cannot run through it. quic-go's `http3.Server` takes an `http.Handler`
  (`http3/server.go:167`), as `net/http` does. So Freighter serves `net/http`, and one
  handler serves every version.
- **Cost of the move**: Fiber is in 14 Go files outside tests. Every Core route binds in
  one place (`Router.BindTo`, `freighter/go/http/router.go:132`), and auth, license,
  `restrict`, and the session cookie are Freighter middleware, which gRPC also runs. So
  the move changes none of the about 210 route handlers and no Freighter middleware. It
  rewrites `freighter/go/http`, `core/pkg/server/http.go`, `core/pkg/console`,
  `core/pkg/transport/http/cookie.go`, and `freighter/integration`. CORS moves to a
  `net/http` middleware, pprof to `net/http/pprof`, and Fiber's debug `monitor` page
  goes. TLS state comes through `ConnContext` from the `*tls.Conn` under the
  `*cmux.MuxConn`, since `r.TLS` is nil behind the mux.
- **Router**: `http.ServeMux` takes a method in a pattern, and a wildcard is a whole
  segment, so it cannot match `/channels/{key}:dispatch`. Freighter's router matches the
  generated route table (§2.4) itself, one escaped segment at a time, with the `:verb`
  suffix as part of the match. It binds `HEAD` with each unary `GET`, `GET` and
  `CONNECT` on each stream route, and answers `404` and `405` with `Allow` through the
  problem function (§2.5). Its fallback serves the Console (§5).
- **Matchers**: The secure mux (`core/pkg/server/server.go:241`) and the root mux of an
  insecure Core put gRPC first, through
  `cmux.HTTP2MatchHeaderFieldPrefixSendSettings("content-type", "application/grpc")`,
  and send the rest to `net/http` with `cmux.Any()`. The `SendSettings` form writes the
  server SETTINGS before it reads the headers. gRPC C++ waits for them before it calls a
  connection ready (`chttp2_connector.cc:270`), and so does grpc-go, so the Driver needs
  this form (cmux README). The Core's fork, `cockroachdb/cmux`, has only
  `HTTP2HeaderField`, an exact match that writes nothing (`matchers.go:109`), so Phase
  23 moves the Core and Freighter to `soheilhy/cmux` v0.1.5, which has
  `MatchWithWriters`. The `*cmux.MuxConn` assertions in `freighter/go/grpc/tls.go:62`
  and in the Phase 2 `ConnContext` move with it.
- **The extra SETTINGS**: The matcher writes its SETTINGS on every HTTP/2 connection,
  also on one that then goes to `net/http`. The client acknowledges both that frame and
  the SETTINGS of `net/http`, and `net/http` closes a connection that acknowledges more
  than it sent (`ack_mystery`, `net/http/internal/http2/server.go:1624`). So the
  listener that `net/http` serves wraps each HTTP/2 connection and drops the first
  SETTINGS acknowledgement from the client. It reads frame headers only until that
  frame, then passes bytes through. The wrapper keeps the `*cmux.MuxConn` it wraps, and
  `ConnContext` unwraps it first, so each HTTP/2 request still carries the TLS state
  that the session cookie reads for its name and `Secure`
  (`core/pkg/transport/http/cookie.go:80`, `120`). grpc-go accepts the extra
  acknowledgement, as the cmux README setup shows. A spec opens HTTP/2 through the
  matcher as a browser does, with ALPN `h2` and `http/1.1`, and sends 100 requests on
  it.
- **gRPC through `net/http`**: gRPC's `ServeHTTP` on the `net/http` server would remove
  the matcher. grpc-go marks it experimental with no plan to make it stable (grpc-go
  issue 7566) and measured it about 2 times slower (grpc-go issue 586), and the gRPC
  keepalive policy that the Driver relies on (`core/pkg/server/grpc.go:82`) would not
  apply. With `cmux.Any()` last, the `HTTP1Fast` method list no longer gates `QUERY` and
  `PATCH` on these muxes. The plain HTTP/1.1 redirect of a secure Core keeps
  `HTTP1Fast`.
- **ALPN**: `core/pkg/security/secure.go:139` lists `http/1.1` then `h2`, and Go picks
  the server's first match (`crypto/tls` `negotiateALPN`). Phase 23 puts `h2` first in
  the same PR as the gRPC matcher, or browser HTTP/2 reaches gRPC. The `net/http` server
  sets `Protocols` HTTP/1 and `SetUnencryptedHTTP2`, because the mux hands it a
  decrypted connection, not a `*tls.Conn`. Only the secure mux reaches it on a secure
  Core, so the wire still carries TLS.
- **Insecure Core**: It has no TLS, so no ALPN and no QUIC (RFC 9001 §4.2). It serves
  HTTP/1.1, and HTTP/2 with prior knowledge (RFC 9113 §3.3) for clients that are not
  browsers, such as a proxy that ends TLS and speaks HTTP/2 to the Core. No browser
  speaks cleartext HTTP/2. A cleartext gRPC connection and a cleartext HTTP/2 connection
  both open with the same preface, so the content-type matcher splits them as on the
  secure mux. Go does not serve the `Upgrade: h2c` form.
- **HTTP/3**: Each listener also binds UDP on its port and runs an `http3.Server` with a
  clone of its TLS config, `NextProtos` `h3` (RFC 9114 §3.1). The TLS 1.3 minimum and
  the hybrid key exchange setting carry over. HTTP/3 is always on for a secure Core.
  Each TCP response sends `Alt-Svc: h3=":<port>"; ma=86400` (RFC 7838 §3). The router
  sets it, not quic-go `SetQUICHeaders`, whose 30 days would keep a moved port cached
  for a month (`http3/server.go:399`). A client that cannot reach UDP stays on TCP.

#### 2.8.1 Streams

A Freighter stream is a WebSocket on every version, so the message format and the
clients' stream code stay. Only the handshake changes.

| Version  | Handshake                                            | Stream under the WebSocket       |
| -------- | ---------------------------------------------------- | -------------------------------- |
| HTTP/1.1 | `GET` with `Upgrade: websocket` (RFC 6455 §4)        | The hijacked TCP connection      |
| HTTP/2   | `CONNECT` with `:protocol` `websocket` (RFC 8441 §4) | The request body and response    |
| HTTP/3   | `CONNECT` with `:protocol` `websocket` (RFC 9220 §3) | The QUIC stream (`HTTPStreamer`) |

- **Go**: Go 1.27 sends `SETTINGS_ENABLE_CONNECT_PROTOCOL` only when the process starts
  with `GODEBUG=http2xconnect=1`. The package reads `os.Getenv` in its `init`
  (`net/http/internal/http2/http2.go:48`), and the build rejects it as a `//go:debug`
  setting. Go 1.28 adds `HTTP2Config.EnableConnectProtocol` (golang/go issue 53208, CL
  776300). Phase 25 waits for the Core to move to Go 1.28 and sets that field, so no
  launcher has to set the environment. The handler sees `r.Method` `CONNECT` and the
  `:protocol` header, and reads and writes `r.Body` and `w` at the same time.
- **quic-go**: `http3.Server` always sends the setting (v0.66.0 `http3/server.go:505`).
  The handler sees `CONNECT` with `r.Proto` `websocket`, and `http3.HTTPStreamer` hands
  it the QUIC stream after a `Flush`.
- **Library**: `coder/websocket` v1.8.16, `gorilla/websocket`, and `fasthttp/websocket`
  accept only an HTTP/1.1 `GET` and need `http.Hijacker` (`coder/websocket`
  `accept.go:129`). None builds a connection over a stream in its public API. HTTP/2
  support in `coder/websocket` is an open experimental PR (#539). `gobwas/ws` v1.5.0
  reads and writes frames on any `io.Reader` and `io.Writer` (`wsutil/helper.go:212`),
  so the stream server moves to it and does the three handshakes itself.
- **Fallback**: Chromium sends a WebSocket over HTTP/2 only on an HTTP/2 connection that
  is already open and sent the setting, and opens a new HTTP/1.1 connection otherwise
  (chromestatus 6251293127475200). It retries over HTTP/1.1 only after `RST_STREAM` with
  `HTTP_1_1_REQUIRED`, and fails the WebSocket on any other answer
  (`http_network_transaction.cc`, `websocket_http2_handshake_stream.cc`). A Go handler
  cannot send that code, so the stream server answers an extended `CONNECT` as it
  answers an upgrade, and a `415` or `404` fails the WebSocket as on HTTP/1.1. Browsers
  without RFC 9220 never send a WebSocket over HTTP/3. So the HTTP/1.1 WebSocket on TCP
  stays for every client.

#### 2.8.2 Limits

HTTP/2 lets a client open and cancel streams faster than a server can finish them
(CVE-2023-44487 Rapid Reset, CVE-2025-8671 MadeYouReset). The Core sets these limits.
Each is a field of the HTTP branch with a default, as `GRPCBranch.MaxConcurrentStreams`
is (`core/pkg/server/grpc.go:45`), not a flag:

| Limit              | Value                               | Where                                                                                              |
| ------------------ | ----------------------------------- | -------------------------------------------------------------------------------------------------- |
| Concurrent streams | 250                                 | `HTTP2Config.MaxConcurrentStreams`, quic-go `MaxIncomingStreams`                                   |
| Header bytes       | 100 kB                              | `Server.MaxHeaderBytes`, `http3.Server.MaxHeaderBytes`; today's read buffer                        |
| Header table       | 4 kB                                | `HTTP2Config.MaxDecoderHeaderTableSize`, the default                                               |
| Header read time   | 5 s                                 | `Server.ReadHeaderTimeout`                                                                         |
| Idle connection    | 2 min                               | `Server.IdleTimeout`, `http3.Server.IdleTimeout`; today's value                                    |
| Ping after silence | 15 s, close after 20 s              | `HTTP2Config.SendPingTimeout`, `PingTimeout`; the gRPC values                                      |
| Receive window     | 1 MiB per stream and per connection | `MaxReceiveBufferPerStream`, `MaxReceiveBufferPerConnection`, the defaults; Phase 25 measures them |
| Body               | 4 MiB, 64 MiB for imports           | The route limit (§2.7)                                                                             |

Go runs at most the stream limit of handlers on one connection, queues four times as
many, and closes the connection past that with `ENHANCE_YOUR_CALM`
(`net/http/internal/http2/server.go:2253`). A stream reset before its handler ends still
holds its slot, so MadeYouReset finds no gap (CERT VU#767506 lists Go as not affected).
quic-go frees a stream's credit when the stream ends, even while its handler runs, and
`http3.Server` does not use `RequireStreamCreditRelease` (v0.65.0). So the Core's HTTP/3
handler holds a slot of its own, 250 for each QUIC connection, and answers a request
past it with `H3_REQUEST_REJECTED` (RFC 9114 §8.1). TLS 1.3 stays the only version
(`core/pkg/security/secure.go:139`).

#### 2.8.3 Clients

Each client takes the newest version that it and the Core both offer, and falls back
alone. No client gets a dependency that a user must install.

| Client                      | HTTP/2           | HTTP/3               | Streams                                      |
| --------------------------- | ---------------- | -------------------- | -------------------------------------------- |
| Console, WebView2 (Windows) | ALPN             | `Alt-Svc`, public CA | HTTP/2 on an open connection, else HTTP/1.1  |
| Console, WKWebView (macOS)  | ALPN             | `Alt-Svc`            | HTTP/2 and HTTP/3 (Safari 26), else HTTP/1.1 |
| Console, WebKitGTK (Linux)  | ALPN (libsoup 3) | None                 | HTTP/1.1                                     |
| TypeScript in Node          | ALPN, Phase 28   | None                 | HTTP/1.1                                     |
| Python                      | None             | None                 | HTTP/1.1                                     |
| Driver and C++ client       | gRPC, as today   | None                 | gRPC                                         |

- **Console**: It uses the fetch and WebSocket of its webview, so it changes no code.
  Chromium sends a WebSocket over HTTP/2 only on an open HTTP/2 connection
  (chromestatus 6251293127475200) and keeps WebSockets over HTTP/3 off
  (`kEnableWebsocketsOverHttp3`, `net/base/features.cc`). WebKitGTK forces HTTP/1.1 for
  a WebSocket and has no HTTP/3 (libsoup `soup-session.c`, NEWS). Safari 26 sends
  WebSockets over HTTP/2 and HTTP/3. Phases 25 and 27 check that WKWebView does the
  same.
- **TypeScript in Node**: Today `defaultConnector` uses Node's global fetch and
  WebSocket unless a proxy variable is set, and loads undici only for a proxy or a CA
  certificate (`freighter/ts/src/connector.ts:229`, `client/ts/src/client.ts:428`). That
  undici dispatcher sets `allowH2: false`, because WebSockets over HTTP/2 are
  experimental in undici (`connector.ts:123`). The global path takes the HTTP version of
  the undici that Node bundles: 6 or 7 on Node 22 and 24, with HTTP/2 off, and 8 on Node
  26, with HTTP/2 on for fetch and WebSocket. Phase 28 sends every Node fetch and dial
  through the package's own undici, so the version does not depend on Node: fetch
  through a dispatcher with `allowH2: true`, and WebSockets through one with
  `allowH2: false` until undici marks WebSockets over HTTP/2 stable. undici has no
  HTTP/3 (undici issue 5471).
- **Python**: urllib3's HTTP/2 is experimental, applies to the whole process, and offers
  only `h2` in ALPN, so a proxy that speaks only HTTP/1.1 fails
  (`urllib3/http2/__init__.py`). httpx needs the `h2` extra and would be a second
  transport. The `websockets` library speaks only HTTP/1.1. So Python stays on HTTP/1.1.
- **Driver and C++ client**: Freighter C++ has only a gRPC transport
  (`freighter/cpp/grpc`), which already runs on HTTP/2. gRPC has no HTTP/3 (grpc-go
  issue 9103).
- **Private CAs**: Chromium refuses QUIC when the chain ends at a root that the user or
  the OS added (`ERR_QUIC_CERT_ROOT_NOT_KNOWN`, `proof_verifier_chromium.cc`), and no
  policy lifts it. It then uses TCP and marks HTTP/3 broken for 5 minutes, doubling to 2
  days (`broken_alternative_services.cc`). Firefox turns HTTP/3 off when it finds a
  third-party root (`network.http.http3.disable_when_third_party_roots_found`). So on a
  typical on-prem Core with a private CA, the Windows Console and Chromium and Firefox
  browsers stay on HTTP/2 over TCP, with no error. The Console does not force QUIC with
  `--origin-to-force-quic-on`: the switch takes a fixed origin at start, removes the TCP
  fallback, and replaces wry's default switches. HTTP/3 helps a Core with a publicly
  trusted certificate, and the macOS Console if Apple accepts the root. Phase 26 checks
  that on macOS.
- **Insecure Core**: Browsers and the TypeScript and Python clients use HTTP/1.1, since
  no browser speaks cleartext HTTP/2 (caniuse). A proxy or a Go client can use HTTP/2
  with prior knowledge.

#### 2.8.4 Measurement

Each phase measures on the bench host against `main` before it ships, with p50, p99, and
max. A read stays within 10 to 15 % of `main` (`docs/agents/architecture.md`).

- **Phase 2**: `net/http` against fasthttp on HTTP/1.1. Unary latency and requests per
  second for a small channel retrieve at 1, 16, and 64 clients. Frame write throughput
  and frame stream latency.
- **Phase 23**: The Console's unary calls on HTTP/2 against HTTP/1.1, on a LAN and at 50
  ms RTT. Driver frame writes through the gRPC matcher against `cmux.Any()`.
- **Phase 25**: Frame write throughput and stream latency on HTTP/2 against an HTTP/1.1
  WebSocket, alone and beside a unary load on the same connection.
- **Phase 26**: Unary latency on HTTP/3 against HTTP/2, at 50 ms RTT with 0 % and 1 %
  loss.
- **Phase 27**: Phase 25 again on HTTP/3.
- **Phase 28**: Unary latency of the TypeScript client in Node on HTTP/2 against
  HTTP/1.1, at 1 and 64 concurrent calls.

## 3 Compatibility

- **Release N**: The Core serves `/api/v1` and `/api/v2`. Each `/api/v1` response sends
  `Deprecation` with the build date of release N as a Structured Field Date (RFC 9745
  §2.1), and `Sunset` 90 days later as an HTTP-date (RFC 8594 §3, RFC 9745 §4). The
  TypeScript and Python clients of N use `/api/v2` only.
- **Release N+1**: The first minor after the `Sunset` date removes `/api/v1`, except
  `connectivity/check`. Each removed path answers as the `/api/v1` error rule says
  (§2.5). Phase 13 generates the path table once from the release N router: it pairs
  each v1 path with the v2 routes that serve the same `api.Transport` field. A client of
  N-1 reports the Core as incompatible through `connectivity/check`. Release N+2 drops
  the table.
- **New clients against an old Core**: `/api/v2` is a `404`, and the version check
  already reports that Core as incompatible.
- **Driver and C++ client**: No change. They use gRPC (`client/cpp/transport.h:34`),
  which the content-type matcher still finds on each Core mode (Phases 23 and 24).
- **HTTP versions**: Each side picks the newest version that both offer, so no pair of
  releases breaks. A client that offers only `http/1.1` in ALPN, ignores `Alt-Svc`, or
  sends no extended `CONNECT` gets today's HTTP/1.1 and WebSockets from a new Core. A
  new client gets the same from an old Core, which offers `http/1.1` first, sends no
  `Alt-Svc`, and sends no `SETTINGS_ENABLE_CONNECT_PROTOCOL`. A browser that fails on
  QUIC marks HTTP/3 broken for that origin and goes on over TCP (RFC 9114 §3.1).

## 4 Prior art

Google AIP-131 to AIP-136 and AIP-231 to AIP-235 give the collection scheme and `:verb`
methods, and `google.api.http` declares routes in the schema, as §2.4 does. Microsoft
uses `PATCH` with JSON Merge Patch. Zalando requires verb-free URLs (rule 141), problem
JSON (rule 176), and `Deprecation` and `Sunset` (rule 189).

Caddy v2.11 serves h1, h2, and h3 by default, sends `Alt-Svc` through quic-go, and
accepts WebSockets over HTTP/2 (with `GODEBUG=http2xconnect=1`) and HTTP/3
(`modules/caddyhttp/server.go:546`, Caddy issue 7309), as §2.8 does. nginx limits HTTP/2
to 128 streams, calls its HTTP/3 module experimental, and carries WebSockets only over
HTTP/1.1 (nginx Trac 1992).

## 5 Implementation phases

Phases 1 and 2 move Freighter and the Core from Fiber to `net/http` (§2.8): Phase 1 adds
the `net/http` router beside `BindTo`, and Phase 2 cuts the Core over and removes Fiber.
Phases 3 to 6 add machinery that nothing uses yet. Phase 7 binds `/api/v2` beside
`/api/v1`. Phase 13 merges in the N+1 cycle. Phases 14 to 20 build the §2.7 profile, and
each one is one small PR. Phases 21 and 22 send `202` and `507`. Phases 23 to 27 add
HTTP/2, HTTP/3, and streams over each (§2.8). Each of them, and Phase 2, ships only
after its §2.8.4 measurement.

| Phase | Scope                                                  | Touches                                                                                                                                                                                                                                                                                                                                                                               | Depends on |
| ----- | ------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Serve the Freighter router through `net/http`          | `freighter/go/http`, `freighter/integration`, `x/go/testutil`                                                                                                                                                                                                                                                                                                                         | -          |
| 2     | Move the Core HTTP server and Console off Fiber        | `core/pkg/server`, `core/pkg/console`, `core/pkg/transport/http`, `core/pkg/api/auth`, `core/cmd/start`, `freighter/go/http`                                                                                                                                                                                                                                                          | 1          |
| 3     | Add methods and path params to the Go router           | `freighter/go/http`                                                                                                                                                                                                                                                                                                                                                                   | 1          |
| 4     | Add methods and path params to the TS client           | `freighter/ts/src`                                                                                                                                                                                                                                                                                                                                                                    | -          |
| 5     | Add methods and path params to the Py client           | `freighter/py/freighter`                                                                                                                                                                                                                                                                                                                                                              | -          |
| 6     | Add the Oracle routes declaration                      | `oracle`                                                                                                                                                                                                                                                                                                                                                                              | -          |
| 7     | Declare and bind the v2 routes on the Core             | `schemas/synnax`, `core/pkg/transport/http`, `core/pkg/api`, `core/pkg/server`                                                                                                                                                                                                                                                                                                        | 3, 6       |
| 8     | Send problem details and status codes on v2            | `x/go/errors`, `x/go/query`, `x/go/validate`, `x/go/control`, `gorp`, `freighter/go`, `freighter/go/recovery`, `freighter/go/http`, `freighter/integration`, `core/pkg/api`, `core/pkg/service/status`, `core/pkg/service/auth`, `core/pkg/service/auth/oidc`, `core/pkg/service/license`, `core/pkg/transport`, `core/pkg/server`, `core/pkg/console`, `core/cmd/start`, `site/docs` | 7          |
| 9     | Accept JSON Merge Patch on v2 records                  | `core/pkg/api`, `oracle`                                                                                                                                                                                                                                                                                                                                                              | 7          |
| 10    | Send Deprecation and Sunset on v1 routes               | `core/pkg/transport/http`                                                                                                                                                                                                                                                                                                                                                             | 7          |
| 11    | Move the TS client and Console to v2 routes            | `client/ts/src`, `freighter/ts/src`, `console/src`                                                                                                                                                                                                                                                                                                                                    | 4, 8       |
| 12    | Move the Py client to v2 routes                        | `client/py/synnax`, `freighter/py/freighter`                                                                                                                                                                                                                                                                                                                                          | 5, 8       |
| 13    | Replace the v1 routes with `410` answers               | `core/pkg/transport/http`, `core/pkg/api`, `freighter/go/http`, `site/docs`                                                                                                                                                                                                                                                                                                           | 10, 11, 12 |
| 14    | Accept trace context and return trace IDs              | `alamos/go`, `freighter/go/alamos`, `freighter/go/http`, `core/cmd/start`                                                                                                                                                                                                                                                                                                             | 8          |
| 15    | Add an opt-in HSTS setting for TLS responses           | `core/pkg/server`, `core/cmd/start`                                                                                                                                                                                                                                                                                                                                                   | -          |
| 16    | Compress unary responses with zstd and gzip            | `freighter/go/http`, `oracle`, `schemas/synnax`                                                                                                                                                                                                                                                                                                                                       | 7          |
| 17    | Set a configurable unary body limit                    | `core/pkg/server`, `core/pkg/transport/http`, `freighter/go/http`, `oracle`, `schemas/synnax`, `core/cmd/start`                                                                                                                                                                                                                                                                       | 7, 8       |
| 18    | Send ETag, check If-Match, and answer `304`            | `gorp`, `core/pkg/api`, `freighter/go/http`, `site/docs`                                                                                                                                                                                                                                                                                                                              | 7, 8       |
| 19    | Add Referrer-Policy and tighten the Console CSP        | `core/pkg/console`                                                                                                                                                                                                                                                                                                                                                                    | -          |
| 20    | Answer 503 with Retry-After at startup and shutdown    | `core/pkg/server`, `core/pkg/api`, `freighter/ts/src`, `freighter/py/freighter`, `site/docs`                                                                                                                                                                                                                                                                                          | 8          |
| 21    | Answer `202` on task writes                            | `core/pkg/service/task`, `core/pkg/service/arc`, `core/pkg/api`, `freighter/go/http`                                                                                                                                                                                                                                                                                                  | 8          |
| 22    | Answer `507` when the disk is full                     | `x/go/io/fs`, `core/pkg/api`, `site/docs`                                                                                                                                                                                                                                                                                                                                             | 8          |
| 23    | Serve HTTP/2 and route gRPC by content type            | `core/pkg/server`, `core/pkg/security`, `core/go.mod`, `freighter/go/grpc`, `freighter/go/go.mod`                                                                                                                                                                                                                                                                                     | 2, 20      |
| 24    | Serve HTTP/2 with prior knowledge on an insecure Core  | `core/pkg/server`                                                                                                                                                                                                                                                                                                                                                                     | 23         |
| 25    | Carry streams over HTTP/2 extended CONNECT             | `freighter/go/http`, `core/pkg/server`, `core/go.mod`                                                                                                                                                                                                                                                                                                                                 | 23         |
| 26    | Serve HTTP/3 over QUIC and advertise it in Alt-Svc     | `core/pkg/server`, `core/pkg/security`, `core/cmd/start`, `freighter/go/http`                                                                                                                                                                                                                                                                                                         | 23         |
| 27    | Carry streams over HTTP/3 extended CONNECT             | `freighter/go/http`, `core/pkg/server`                                                                                                                                                                                                                                                                                                                                                | 25, 26     |
| 28    | Send every Node call through the TS client dispatchers | `freighter/ts/src`                                                                                                                                                                                                                                                                                                                                                                    | 23         |

The `net/http` and HTTP version phases are done when:

- **Phase 1**: The Freighter HTTP specs and `freighter/integration` pass on the
  `net/http` router for unary calls and streams, with the stream server on a WebSocket
  library that frames over a reader and writer.
- **Phase 2**: The Core imports no Fiber or fasthttp, every Core and Console spec
  passes, and the §2.8.4 Phase 2 numbers stay within the bar.
- **Phase 23**: The Console and the TypeScript client in a browser negotiate `h2`. The
  Driver's C++ gRPC client and the Go gRPC client connect through the matcher. A spec
  opens a connection that sends no headers until it gets SETTINGS and sees gRPC answer.
  Each §2.8.2 limit has a spec, such as 251 open streams on one connection. A secure
  HTTP/2 request sets a `Secure` session cookie with the same name as on HTTP/1.1.
- **Phase 24**: On an insecure Core, a Go client with prior knowledge gets HTTP/2, the
  Driver's C++ gRPC client still connects, and an HTTP/1.1 client still works.
- **Phase 25**: The Core builds with Go 1.28. A Go client opens each stream route over
  HTTP/2 extended `CONNECT`, a Chromium page does the same, and a client that sends an
  HTTP/1.1 upgrade still gets a WebSocket.
- **Phase 26**: A Go HTTP/3 client gets every unary route over UDP, each TCP response
  sends `Alt-Svc`, and a client with UDP blocked still works over TCP.
- **Phase 27**: A Go HTTP/3 client opens each stream route over RFC 9220.
- **Phase 28**: On Node 22, 24, and 26, with and without a proxy or a CA certificate,
  the TypeScript client gets `h2` for unary calls and HTTP/1.1 for streams, and still
  works against a Core that offers only HTTP/1.1.

Phase 7 also sets `Cache-Control`, `Accept-Query`, `OPTIONS`, and the CORS settings. It
adds `QUERY` and `PATCH` to each `cmux.HTTP1Fast` matcher
(`core/pkg/server/server.go:240`, `http.go:46`, `simple_http.go:54`): the default list
omits them, so a connection that opens with one reaches gRPC until Phase 23 puts gRPC
first. A test opens a fresh connection with each method. Phase 7 splits by service when
it passes a few hundred lines. Phase 11 checks a `QUERY` with a body in each Tauri
webview (WebView2, WKWebView, WebKitGTK). Phase 8 adds the error pages: an `errors`
content collection with one Markdown page per Freighter type, served by
`site/docs/src/pages/errors/[type].astro`. Each `errors.Provider`
(`x/go/errors/encode.go`) gains a `Types` field that lists its exported type constants.
`Codec.Types` returns their union plus `errors.TypeUnknown`, the Codec's fallback
(`x/go/errors/encode.go:81`). `TypeRoach` is internal only.

The router writes every error body through one function, which maps a Freighter error by
the status function. Today three paths bypass it, and Phase 8 makes each return an error
instead: `writeError` (`unary_server.go:180`) writes handler errors as `400`, and
`SendStatus` writes the unary `415` and `406` (`unary_server.go:130`, `134`) and the
stream `415` (`stream_server.go:155`, `159`). The router's own `404`, `405`, and `426`
go through the same function. A `freighter/go/http` provider, listed in
`api.NewErrorCodec`, declares the `freighter.*` types of §2.5. On a `/api/v1` path the
function follows the §2.5 `/api/v1` error rule. After a WebSocket opens, errors travel
in the stream as today. The Console catch-all (`core/pkg/console/console.go:137`,
`GET /*`) answers an unmatched `GET /api/v2/...` with `200` and `index.html`. Phase 2
moves it to the router's fallback, which serves `index.html` only for a `GET` outside
`/api/` and otherwise answers the router's `404` or `405`. A `GET` for a path with a
file extension that the build lacks still gets `404`, as `console.go:141` does today,
since a module worker handed HTML fails with no message. A `core/pkg/console` spec
checks that `GET /assets/missing.js` and `GET /api/v2/missing` answer `404` and that
`GET /channels` answers `index.html`. The page test walks `api.NewErrorCodec().Types()`
(`core/pkg/api/errors.go`), the Core's one wiring site, and fails when a type has no
page. A `core/pkg/api` spec walks the same list and fails when the status function has
no explicit status for a type, so a new type cannot fall to `500` unseen. Phases 11 and
12 test that a non-2xx response with an HTML or empty body becomes a transport error
with its status.

## 6 Appendix: route map

`/api/v2` replaces `/api/v1`. "CRUD" is the §2.0 set: create, get, retrieve, and both
deletes. "Dispatch" adds `PATCH` and `:dispatch`. Upserts: a status with no owner by key
(`PUT /statuses/{key}`), an owned status through its owner (`GET` and
`PUT /{key}/status` on `/tasks`, `/racks`, `/devices`, each typed device collection,
`/arcs`, `/channels`, and `/certificates`), many statuses by owner lookup
(`POST /statuses:batchSet`), a user's password (`PUT /users/{user}/password`), and an
Arc's task (`PUT /arcs/{key}/task`). "Other routes" paths are relative to the
collection.

| Today (`/api/v1/...`)                                                                                                                                                                | `/api/v2` collection                        | Standard                         | Other routes                                                                         |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------- | -------------------------------- | ------------------------------------------------------------------------------------ |
| `channel`                                                                                                                                                                            | `/channels`                                 | CRUD, dispatch                   | `GET :countLimited`                                                                  |
| `user`, `group`, `range`, `project`                                                                                                                                                  | `/users`, `/groups`, `/ranges`, `/projects` | CRUD, dispatch                   | `PUT /users/{user}/password`, `QUERY /projects:export`, `POST /projects:import`      |
| `range/kv`                                                                                                                                                                           | `/ranges/{range}/kv-pairs`                  | CRUD, dispatch                   |                                                                                      |
| `schematic`, `lineplot`, `panel`, `log`, `table`, `label`, `view`                                                                                                                    | plural nouns                                | CRUD, dispatch                   |                                                                                      |
| `schematic/symbol`                                                                                                                                                                   | `/schematic-symbols`                        | CRUD, dispatch                   | `GET /builtins`, `QUERY :exportGroup`, `POST :importGroup`, `POST :deleteGroup`      |
| `color`                                                                                                                                                                              | `/colors`                                   | CRUD, dispatch                   | `GET /builtins`                                                                      |
| `enumeration`                                                                                                                                                                        | `/enumerations`                             | CRUD, dispatch                   | `GET /builtins`, `POST /{key}:replace`                                               |
| `icd`                                                                                                                                                                                | `/icds`                                     | CRUD, dispatch                   | `QUERY :check`, `POST :import`                                                       |
| `rack`, `task`, `device`                                                                                                                                                             | `/racks`, `/tasks`, `/devices`              | CRUD, dispatch                   |                                                                                      |
| `ni/device`, `ni/chassis`, `labjack/device`, `opcua/server`, `modbus/server`, `http/server`, `mqtt/broker`, `kafka/cluster`, `ethercat/master`, `ethercat/slave`, `sift/environment` | `/ni-devices`, `/ni-chassis`, ...           | CRUD, dispatch                   |                                                                                      |
| `arc`                                                                                                                                                                                | `/arcs`                                     | CRUD, dispatch                   | `QUERY /calculations`, `PUT` and `DELETE /{key}/task`, stream `GET /language-server` |
| `arc/directory`                                                                                                                                                                      | `/arc-directories`                          | CRUD, dispatch                   |                                                                                      |
| `secret`, `certificate`                                                                                                                                                              | `/secrets`, `/certificates`                 | CRUD, dispatch                   | `POST /secret-grants`                                                                |
| `status`                                                                                                                                                                             | `/statuses`                                 | get, retrieve, deletes, dispatch | `PUT /{key}`, `POST :batchSet`                                                       |
| `access/policy`, `access/role`                                                                                                                                                       | `/policies`, `/roles`                       | CRUD                             |                                                                                      |
| `auth/session`                                                                                                                                                                       | `/sessions`                                 | CRUD                             | `POST :renew`                                                                        |
| `auth/api-key`                                                                                                                                                                       | `/api-keys`                                 | CRUD                             |                                                                                      |
| `auth/oidc` (link, retrieve, unlink)                                                                                                                                                 | `/oidc-links`                               | CRUD                             |                                                                                      |
| `auth/password`                                                                                                                                                                      | `/passwords`                                | create, get, retrieve            | `POST /{key}:dispatch`                                                               |
| `auth/methods`                                                                                                                                                                       | `/auth-methods`                             | `GET`                            |                                                                                      |
| `license`                                                                                                                                                                            | `/license`                                  | `QUERY`                          | `POST :activate`, `POST :deactivate`                                                 |
| `frame`                                                                                                                                                                              | `/frames`                                   | `QUERY` (read)                   | `POST :deleteRange`, streams `GET /writer`, `/streamer`, `/iterator`                 |
| `control/retrieve`                                                                                                                                                                   | `/control-states`                           | `QUERY`                          |                                                                                      |
| `resource`                                                                                                                                                                           | `/resources/{type}/{key}`                   | get, retrieve                    | `QUERY :search`                                                                      |
| `impact`                                                                                                                                                                             | `/impact`                                   |                                  | `QUERY :plan`, `POST :apply`                                                         |
| `imex`                                                                                                                                                                               | `/imex`                                     |                                  | `QUERY :export`, `POST :import`                                                      |
| `batch`, `connectivity/check`                                                                                                                                                        | `/batch`, `/connectivity`                   |                                  | `POST /batch`; `GET /connectivity` (§2.1)                                            |
