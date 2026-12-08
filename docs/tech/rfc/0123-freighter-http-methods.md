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
`/ranges/{range}/kv/{key}`. Each collection gets the standard methods that its service
has:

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
`HEAD` with the same header fields and no content (RFC 9110 §9.3.2), because Fiber
copies each `GET` route to `HEAD` (`DisableHeadAutoRegister` is false). A `GET` sends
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
encodes as `sy.query.unique_violation` (`gorp/unique.go:49`). Phase 6 adds `errors.Mark`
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
`client/py/synnax/status/client.py:53`). The Driver sets statuses through gRPC. §6 lists
each upsert. The `/api/v2` prefix lets old and new paths run together until §3 removes
`/api/v1`. After that, versions follow the Core minor again.

### 2.1 Routes that do not fit

- **Dispatch**: An action sequence with a `dispatch_key` echo. RFC 7396 cannot state
  array moves, inserts, or renames, and `PATCH` would need a media type for our format
  (RFC 5789 §2). It is the custom method `POST /{collection}/{key}:dispatch`.
- **Batch**: `POST /batch` stays one transaction over many routes. An entry names its
  route by its Oracle route name, such as `channel.dispatch`. `/api/v1/batch` keeps its
  path-named entries until Phase 11.
- **Streams**: `GET /frames:write`, `GET /frames:iterate`, `GET /frames:stream`, and
  `GET /arcs:lsp`. A WebSocket opens with a `GET` upgrade (RFC 6455 §4.1), whatever the
  stream writes. Fiber serves HTTP/1.1 only. A Core on HTTP/2 or HTTP/3 needs extended
  `CONNECT` (RFC 8441 §5, RFC 9220). The design sets no HTTP version (RFC 9205 §4.1).
  Fiber also copies the stream routes to `HEAD`, where a `HEAD` gets `426` from
  `stream_server.go:142`. So the router binds an explicit `HEAD` on each stream path
  that fails with `405` and `Allow: GET`. Fiber makes no copy for a path with an
  explicit `HEAD` (v3.7.0 `router.go:1638`).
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
`/ranges/{range}/kv/{key}`. Each parameter is a field of the request type.

- **Encoding**: A client writes integers in decimal and UUIDs in lowercase canonical
  form. It percent-encodes `:`, `/`, and every byte outside RFC 3986 `pchar` (RFC 3986
  §3.3). TypeScript uses `encodeURIComponent`, which also keeps the sub-delims `!'()*`.
  Python uses `quote(value, safe="")`, and Go a Freighter helper, because
  `url.PathEscape` keeps `:`.
- **Composite keys**: Nested segments, never a separator in one segment. A resource ID
  `channel:12` is `/resources/channel/12`.
- **Server**: Freighter maps `{key}` to Fiber's `:key` and escapes a custom method's `:`
  as `\:`. A Fiber v3.7.0 test routes `/channels/12:dispatch` and
  `/channels:batchDelete` correctly. Fiber passes parameters raw, and
  `GET /channels/12:dispatch` matches `GET /channels/{key}`, so Freighter rejects a raw
  `:` or `/` in a parameter with `freighter.not_found`. It unescapes each parameter once
  and decodes it onto the request after the body, so a path value wins.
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
hand-written request types at startup. gRPC is out of scope.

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
| `200`  | None, from the handler                                                                                                                                                                                                                                       | A read, update, or dispatch, and a delete with a response body (§2.0)                                                       | 5      | RFC 9110 §15.3.1              |
| `201`  | None, from the handler                                                                                                                                                                                                                                       | A create (§2.0), with `Location` for one record                                                                             | 5      | RFC 9110 §15.3.2              |
| `202`  | None, from the handler                                                                                                                                                                                                                                       | A task write that the Driver applies later (task writes, below)                                                             | 21     | RFC 9110 §15.3.3              |
| `204`  | None, from the handler                                                                                                                                                                                                                                       | A delete with an empty response (§2.0)                                                                                      | 5      | RFC 9110 §15.3.5              |
| `304`  | None, from the handler                                                                                                                                                                                                                                       | A `GET` whose `If-None-Match` matches the `ETag` (§2.7)                                                                     | 16     | RFC 9110 §13.1.2, §15.4.5     |
| `400`  | `freighter.decode`                                                                                                                                                                                                                                           | The codec, Fiber, or a `QUERY` with no `Content-Type` cannot decode it                                                      | 6      | RFC 9110 §15.5.1, RFC 10008   |
| `401`  | `sy.auth`, `sy.auth.invalid-credentials`, `sy.auth.missing_credentials`, `sy.auth.invalid_token`, `sy.auth.session_ended`, `sy.auth.expired_token`                                                                                                           | No valid credentials, with `WWW-Authenticate: Bearer`                                                                       | 6      | RFC 9110 §15.5.2, RFC 6750 §3 |
| `403`  | `sy.auth.access_denied`, `sy.license`, `sy.license.missing`, `sy.license.expired`, `sy.license.edition`, `sy.license.fingerprint`, `sy.license.too_many`                                                                                                     | The subject lacks access, or the license does not allow the request                                                         | 6      | RFC 9110 §15.5.4              |
| `404`  | `sy.query.not_found`, `freighter.not_found`                                                                                                                                                                                                                  | No record, or no route for the path (§2.3), sent by the router                                                              | 6      | RFC 9110 §15.5.5              |
| `405`  | `freighter.method_not_allowed`                                                                                                                                                                                                                               | Sent by Fiber, with `Allow`, for a method that the route does not have                                                      | 6      | RFC 9110 §15.5.6              |
| `406`  | `freighter.not_acceptable`                                                                                                                                                                                                                                   | Sent by the unary server: no codec matches `Accept`                                                                         | 6      | RFC 9110 §15.5.7              |
| `408`  | `freighter.timeout`                                                                                                                                                                                                                                          | Sent by Fiber                                                                                                               | 6      | RFC 9110 §15.5.9              |
| `409`  | `sy.query.unique_violation`, `sy.auth.repeated-username`, `sy.validation.provider_linked`, `sy.validation.account_linked`, `sy.control.unauthorized`, `sy.control.subject_taken`, `sy.impact.plan_changed`, `sy.status.owned`, RFC 0122 `ErrInProgress` type | A key, name, or link that exists (§2.0), a control authority conflict, a changed impact plan, or an owned status at a `PUT` | 6      | RFC 9110 §15.5.10             |
| `410`  | `sy.gone`                                                                                                                                                                                                                                                    | A removed `/api/v1` path (`/api/v1` errors, below)                                                                          | 11     | RFC 9110 §15.5.11             |
| `412`  | `sy.precondition`                                                                                                                                                                                                                                            | An `If-Match` mismatch (§2.7)                                                                                               | 16     | RFC 9110 §15.5.13             |
| `413`  | `freighter.content_too_large`                                                                                                                                                                                                                                | Sent by Fiber over the app limit, or by the unary server (§2.7)                                                             | 6, 15  | RFC 9110 §15.5.14             |
| `415`  | `freighter.unsupported_media_type`                                                                                                                                                                                                                           | Sent by the unary or stream server: no codec matches `Content-Type`                                                         | 6      | RFC 9110 §15.5.16             |
| `422`  | `sy.validation`, `sy.validation.path`, `sy.query.invalid_parameters`, `sy.query.unsupported`, `arc`, `sy.license.invalid`, RFC 0122 `ErrMismatch` type                                                                                                       | A decoded body that fails a field rule (§2.0, §2.2), an Arc that does not compile, or a license key that is not valid       | 6      | RFC 9110 §15.5.21             |
| `426`  | `freighter.upgrade_required`                                                                                                                                                                                                                                 | Sent by the stream server for a request with no WebSocket upgrade                                                           | 6      | RFC 9110 §15.5.22             |
| `429`  | `sy.rate_limited`                                                                                                                                                                                                                                            | A rate limit, with `Retry-After`, when the Core gets one                                                                    | Future | RFC 6585 §4                   |
| `431`  | `freighter.header_too_large`                                                                                                                                                                                                                                 | Sent by Fiber                                                                                                               | 6      | RFC 6585 §5                   |
| `500`  | `sy.internal`, `sy.query`, `freighter.eof`, `freighter.stream_closed`, `roach`, `unknown`                                                                                                                                                                    | A panic, a stream-only type on a unary route, or an error that no provider encodes                                          | 6      | RFC 9110 §15.6.1              |
| `501`  | None, sent by Fiber with no body                                                                                                                                                                                                                             | A method that Fiber does not know                                                                                           | Today  | RFC 9110 §15.6.2              |
| `503`  | `sy.unavailable`; `freighter.interrupted` from Phase 6                                                                                                                                                                                                       | Startup and shutdown, with `Retry-After` (§2.7), or a request that shutdown stopped                                         | 6, 18  | RFC 9110 §15.6.4              |
| `507`  | `sy.storage.full`                                                                                                                                                                                                                                            | A write fails because the disk is full (full disk, below)                                                                   | 22     | RFC 4918 §11.5                |

- **Status rules**: The unary server marks a decode error as `freighter.decode` only
  when its chain holds no `sy.validation`, so a validator that runs during decode still
  answers `422`. The `freighter/go/http` provider declares the `freighter.*` types, and
  its handler maps a `*fiber.Error` to the type of its code. Fiber's `400` for a
  malformed request becomes `freighter.decode`. Any other Fiber code becomes `unknown`
  and `500`. A `304` sends the same `ETag` and `Cache-Control` that a `200` would (RFC
  9110 §15.4.5). The browser cache never sends `If-None-Match`, because of `no-store`,
  so only a client that keeps its own copy gains. Fiber answers `501` before routing
  (v3.7.0 `router.go:1017`), so clients treat it as a transport error. A `502` comes
  only from a proxy.
- **Task writes**: A v2 write answers `202` when its transaction creates a task or
  changes the rack or config of one, because the Driver applies the task later and
  reports the result in the task status. This covers `POST /tasks`, task `PATCH` and
  `:dispatch`, `POST /arcs/{key}:updateTask`, an Arc `PATCH` or `:dispatch` that
  rewrites the config of a bound task (`core/pkg/service/arc/writer.go:373`), and a
  `POST /batch` whose transaction does any of these. The body is the one a `200` or
  `201` would send, and a create still sets `Location`. The task writer marks the
  transaction, and the v2 handler reads the mark. A write that only deletes tasks
  answers `200`, since no status follows: a task or Arc delete, and an unbind (rack
  `0`). Task commands get no `202`: they are frames on `sy_task_cmd`, not routes.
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
- **Method and media type**: Fiber answers `405` with `Allow` (RFC 9110 §15.5.6), and
  the router gives it a problem body. The unary server fails with `415` and `406`. A
  `QUERY` route sends `Accept-Query` (RFC 10008 §3) and fails a request with no
  `Content-Type` with `400` and `freighter.decode` (RFC 10008 §2.1). The router answers
  `OPTIONS` with `Allow`, `Accept-Query`, and `Accept-Patch`.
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
  `freighter/go/alamos/alamos.go:122`), and `Params` holds Fiber's canonical names, such
  as `Traceparent` (`freighter/go/http/http.go:85`). Phase 12 changes the carrier to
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
  session renewal, or an API key create, is not compressed, because of BREACH (RFC 7457
  §2.6). The Oracle route declaration marks those routes. Only `/api/v2` routes
  compress, so the hand-written `/api/v1` secret routes (`auth/session/create`,
  `auth/session/renew`, `auth/api-key/create`, `secret/*`) stay as they are today.
- **Body limit**: The Core sets no limit today, so Fiber uses 4 MiB (v3.7.0
  `app.go:659`). The app limit stays 4 MiB, set explicitly as `--http-body-limit`. Frame
  writes use streams, with their own 256 MiB limit (`router.go:49`). Only imports need
  more: the largest schematic in the fixtures is 222 kB
  (`schematic/versions/v7/testdata/v5_operator.json`), and a project holds many.
  - **Before routing**: The Core sets `StreamRequestBody`. fasthttp then reads a body up
    to the app limit before routing, and hands a larger body to the handler as a stream.
    So a caller with no session makes the Core buffer at most 4 MiB.
  - **Route limit**: Each unary route has a body limit, which is the app limit unless
    the route sets its own. The Oracle route declaration gives the import routes
    (`POST /projects:import`, `POST /schematic-symbols:importGroup`,
    `POST /icds:import`, `POST /imex:import`) the limit `--http-import-body-limit`
    (default 64 MiB). The phase measures a large real project export before it fixes
    that default.
  - **Read after auth**: The unary server decodes the body in its finalizer, after the
    middleware chain and so after auth (`unary_server.go:143`). When
    `Request.IsBodyStream()` is true, it reads `BodyStream()` through an
    `io.LimitReader` at the route limit plus one byte. A longer read answers `413` (RFC
    9110 §15.5.14) with `freighter.content_too_large`. It does not use `BodyRaw` for a
    stream, because `BodyRaw` applies the app limit and returns error text as the body
    (Fiber v3.7.0 `req.go:1868`). A chunked body with no `Content-Length` is cut off
    while it is read.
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
- **HTTP/2**: Comes before HTTP/3, with these limits:
  - fasthttp has no HTTP/2 (fasthttp issue 144). The secure mux sends HTTP/2 to a
    `net/http` server that serves the Fiber app through `adaptor.FiberApp`. The mux
    decrypts TLS and hands over a `*cmux.MuxConn` (`freighter/go/grpc/tls.go:62`), and
    `net/http` serves `h2` through `TLSNextProto` only on a `*tls.Conn`. So the server
    sets `Protocols.SetUnencryptedHTTP2` and serves the decrypted connection. Only the
    secure mux reaches it, so the wire still carries TLS.
  - `core/pkg/security/secure.go:139` lists `NextProtos` as `http/1.1` then `h2`, and Go
    uses the server's first match (`crypto/tls` `negotiateALPN`). So a browser gets
    HTTP/1.1 today, and only gRPC clients, which offer only `h2`, get HTTP/2. The phase
    puts `h2` first in the same PR as the gRPC matcher below. Otherwise browser HTTP/2
    goes to gRPC through `cmux.Any()`.
  - Browsers use HTTP/2 only over TLS with ALPN `h2` (RFC 9113 §3.2, caniuse). An
    insecure Core stays on HTTP/1.1. Cleartext `h2c` (RFC 9113 §3.3) would help only
    non-browser clients, so the Core does not add it.
  - Today the secure mux sends each non-HTTP/1.1 connection to gRPC (`cmux.Any()`,
    `core/pkg/server/grpc.go:64`). gRPC moves to a match on the first `content-type`
    header with `application/grpc` (`cmux.HTTP2HeaderField`), and the rest of HTTP/2
    goes to `net/http`. gRPC's `ServeHTTP` on one `net/http` server is the other option,
    but grpc-go marks it experimental and says that it lacks some features. A client
    that waits for the server SETTINGS before it sends headers stalls on a header
    matcher (cmux README, for Java). The phase tests the C++ gRPC client of the Driver
    against it.
  - Go 1.27 `net/http` has RFC 8441 extended CONNECT off by default
    (`GODEBUG=http2xconnect=1`, golang/go issue 71128), and the adaptor cannot hijack a
    connection. So streams stay on HTTP/1.1 WebSockets, although Chrome, Firefox, and
    Safari support RFC 8441.
  - The gain: one connection carries all unary calls of the Console. Chrome opens at
    most 6 HTTP/1.1 connections per host (`client_socket_pool_manager.cc`), and HTTP/2
    removes that limit and head-of-line blocking between requests. The phase measures
    the latency of the Console's unary calls over both before it ships.
  - Clients: the Console uses the fetch of its webview, which has HTTP/2. undici uses
    HTTP/2 through ALPN (`allowH2`, default `true`). httpx needs `http2=True` and the
    `httpx[http2]` extra. urllib3 needs `urllib3.http2.inject_into_urllib3()`. libcurl
    uses HTTP/2 over TLS by default with nghttp2 (`CURL_HTTP_VERSION_2TLS`).
- **HTTP/3**: The target, with these limits:
  - fasthttp has no HTTP/3 (fasthttp issue 1973). The Core adds a quic-go `http3.Server`
    beside the TCP listener, and the server serves the Fiber app through
    `adaptor.FiberApp`. A move off Fiber would rewrite every route for one transport, so
    the second server is the smaller step. Go has no public HTTP/3 yet (golang/go issue
    70914).
  - QUIC needs TLS 1.3 (RFC 9001 §4.2), so an insecure Core serves TCP only.
  - A browser finds HTTP/3 through `Alt-Svc` (RFC 7838, RFC 9114 §3.1.1) or an HTTPS DNS
    record (RFC 9460). Its first request uses TCP, and it falls back to TCP when a
    network blocks UDP (RFC 9114 §3.1). So HTTP/1.1 on TCP stays.
  - Chrome refuses QUIC for a certificate that chains to a local root
    (`ERR_QUIC_CERT_ROOT_NOT_KNOWN`), and Firefox does the same by default. A Core with
    a self-signed or private CA certificate stays on TCP in those browsers.
  - Chrome and Firefox do not support WebSockets over HTTP/3 (RFC 9220), and the adaptor
    cannot hijack a connection. So streams stay on TCP WebSockets.
  - Clients: the Console uses the fetch of its webview, which has HTTP/3 in WebView2 and
    WKWebView but not in WebKitGTK. Node undici, httpx, and urllib3 have no HTTP/3.
    libcurl has it with ngtcp2 (`CURL_HTTP_VERSION_3`).

  Phase 20 starts only when a Core with a publicly trusted certificate shows a measured
  gain over TCP.

## 3 Compatibility

- **Release N**: The Core serves `/api/v1` and `/api/v2`. Each `/api/v1` response sends
  `Deprecation` with the build date of release N as a Structured Field Date (RFC 9745
  §2.1), and `Sunset` 90 days later as an HTTP-date (RFC 8594 §3, RFC 9745 §4). The
  TypeScript and Python clients of N use `/api/v2` only.
- **Release N+1**: The first minor after the `Sunset` date removes `/api/v1`, except
  `connectivity/check`. Each removed path answers as the `/api/v1` error rule says
  (§2.5). Phase 11 generates the path table once from the release N router: it pairs
  each v1 path with the v2 routes that serve the same `api.Transport` field. A client of
  N-1 reports the Core as incompatible through `connectivity/check`. Release N+2 drops
  the table.
- **New clients against an old Core**: `/api/v2` is a `404`, and the version check
  already reports that Core as incompatible.
- **Driver and C++ client**: No change. They use gRPC (`client/cpp/transport.h:34`).

## 4 Prior art

Google AIP-131 to AIP-136 and AIP-231 to AIP-235 give the collection scheme and `:verb`
methods, and `google.api.http` declares routes in the schema, as §2.4 does. Microsoft
uses `PATCH` with JSON Merge Patch. Zalando requires verb-free URLs (rule 141), problem
JSON (rule 176), and `Deprecation` and `Sunset` (rule 189).

## 5 Implementation phases

Phases 1 to 4 add machinery that nothing uses yet. Phase 5 binds `/api/v2` beside
`/api/v1`. Phase 11 merges in the N+1 cycle. Phases 12 to 20 build the §2.7 profile, and
each one is one small PR. Phase 20 waits for the HTTP/3 gates in §2.7. Phases 21 and 22
send `202` and `507`.

| Phase | Scope                                               | Touches                                                                                                                                                                                                                                                                                                                                                                                                 | Depends on |
| ----- | --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add methods and path params to the Go router        | `freighter/go/http`                                                                                                                                                                                                                                                                                                                                                                                     | -          |
| 2     | Add methods and path params to the TS client        | `freighter/ts/src`                                                                                                                                                                                                                                                                                                                                                                                      | -          |
| 3     | Add methods and path params to the Py client        | `freighter/py/freighter`                                                                                                                                                                                                                                                                                                                                                                                | -          |
| 4     | Add the Oracle routes declaration                   | `oracle`                                                                                                                                                                                                                                                                                                                                                                                                | -          |
| 5     | Declare and bind the v2 routes on the Core          | `schemas/synnax`, `core/pkg/transport/http`, `core/pkg/api`, `core/pkg/server`                                                                                                                                                                                                                                                                                                                          | 1, 4       |
| 6     | Send problem details and status codes on v2         | `x/go/errors`, `x/go/query`, `x/go/validate`, `x/go/control`, `gorp`, `freighter/go`, `freighter/go/recovery`, `freighter/go/http`, `freighter/integration`, `core/pkg/api`, `core/pkg/service/status`, `core/pkg/service/auth`, `core/pkg/service/auth/oidc`, `core/pkg/service/license`, `core/pkg/transport`, `core/pkg/server`, `core/pkg/console`, `core/cmd/start`, `site/docs`, `.golangci.yaml` | 5          |
| 7     | Accept JSON Merge Patch on v2 records               | `core/pkg/api`, `oracle`                                                                                                                                                                                                                                                                                                                                                                                | 5          |
| 8     | Send Deprecation and Sunset on v1 routes            | `core/pkg/transport/http`                                                                                                                                                                                                                                                                                                                                                                               | 5          |
| 9     | Move the TS client and Console to v2 routes         | `client/ts/src`, `freighter/ts/src`, `console/src`                                                                                                                                                                                                                                                                                                                                                      | 2, 6       |
| 10    | Move the Py client to v2 routes                     | `client/py/synnax`, `freighter/py/freighter`                                                                                                                                                                                                                                                                                                                                                            | 3, 6       |
| 11    | Replace the v1 routes with `410` answers            | `core/pkg/transport/http`, `core/pkg/api`, `freighter/go/http`, `site/docs`                                                                                                                                                                                                                                                                                                                             | 8, 9, 10   |
| 12    | Accept trace context and return trace IDs           | `alamos/go`, `freighter/go/alamos`, `freighter/go/http`, `core/cmd/start`                                                                                                                                                                                                                                                                                                                               | 6          |
| 13    | Add an opt-in HSTS setting for TLS responses        | `core/pkg/server`, `core/cmd/start`                                                                                                                                                                                                                                                                                                                                                                     | -          |
| 14    | Compress unary responses with zstd and gzip         | `freighter/go/http`, `oracle`, `schemas/synnax`                                                                                                                                                                                                                                                                                                                                                         | 5          |
| 15    | Set a configurable unary body limit                 | `core/pkg/server`, `core/pkg/transport/http`, `freighter/go/http`, `oracle`, `schemas/synnax`, `core/cmd/start`                                                                                                                                                                                                                                                                                         | 5, 6       |
| 16    | Send ETag, check If-Match, and answer `304`         | `gorp`, `core/pkg/api`, `freighter/go/http`, `site/docs`                                                                                                                                                                                                                                                                                                                                                | 5, 6       |
| 17    | Add Referrer-Policy and tighten the Console CSP     | `core/pkg/console`                                                                                                                                                                                                                                                                                                                                                                                      | -          |
| 18    | Answer 503 with Retry-After at startup and shutdown | `core/pkg/server`, `core/pkg/api`, `freighter/ts/src`, `freighter/py/freighter`, `site/docs`                                                                                                                                                                                                                                                                                                            | 6          |
| 19    | Serve HTTP/2 over TLS beside HTTP/1.1               | `core/pkg/server`, `core/pkg/security`, `core/cmd/start`, `freighter/go/http`                                                                                                                                                                                                                                                                                                                           | 18         |
| 20    | Serve HTTP/3 beside HTTP/1.1 and HTTP/2             | `core/pkg/server`, `core/cmd/start`, `freighter/go/http`                                                                                                                                                                                                                                                                                                                                                | 19         |
| 21    | Answer `202` on task writes                         | `core/pkg/service/task`, `core/pkg/service/arc`, `core/pkg/api`, `freighter/go/http`                                                                                                                                                                                                                                                                                                                    | 6          |
| 22    | Answer `507` when the disk is full                  | `x/go/io/fs`, `core/pkg/api`, `site/docs`                                                                                                                                                                                                                                                                                                                                                               | 6          |

Phase 5 also sets `Cache-Control`, `Accept-Query`, `OPTIONS`, and the CORS settings. It
adds `QUERY` and `PATCH` to each `cmux.HTTP1Fast` matcher
(`core/pkg/server/server.go:240`, `http.go:46`, `simple_http.go:54`): the default list
omits them, so a connection that opens with one reaches gRPC. A test opens a fresh
connection with each method. Phase 5 splits by service when it passes a few hundred
lines. Phase 9 checks a `QUERY` with a body in each Tauri webview (WebView2, WKWebView,
WebKitGTK). Phase 6 adds the error pages: an `errors` content collection with one
Markdown page per Freighter type, served by `site/docs/src/pages/errors/[type].astro`.
Each `errors.Provider` (`x/go/errors/encode.go`) gains a `Types` field that lists its
exported type constants. `Codec.Types` returns their union plus `errors.TypeUnknown`,
the Codec's fallback (`x/go/errors/encode.go:81`). `TypeRoach` is internal only.

Fiber sets its `ErrorHandler` on the app config, not on a router. So `freighter/go/http`
exports `NewApp(fiber.Config, *errors.Codec)`, which sets the handler, and every app
comes from it. A `forbidigo` rule in `.golangci.yaml` bans `fiber.New` outside
`freighter/go/http`, so no app can miss the handler. Phase 6 moves every `fiber.New`
call in the repo: `core/pkg/server/http.go:56`, where `core/cmd/start/start.go` passes
the `api.NewErrorCodec` codec through a new `SecureHTTPBranch` field;
`freighter/integration/main.go:26`, which builds its codec there and passes it to both
`NewApp` and `http.BindTo`; and the specs in `freighter/go/http`,
`freighter/integration/http`, `core/pkg/api`, `core/pkg/console`, `core/pkg/transport`,
and `core/pkg/transport/http`. That one handler writes every error body. Today three
paths bypass it, and Phase 6 makes each return an error instead: `writeError`
(`unary_server.go:180`) writes handler errors as `400`, and `SendStatus` writes the
unary `415` and `406` (`unary_server.go:130`, `134`) and the stream `415`
(`stream_server.go:155`, `159`). The stream `426` (`stream_server.go:142`) already
returns `fiber.ErrUpgradeRequired`. Fiber's `serverErrorHandler` (v3.7.0 `app.go:1794`)
sends request faults such as `413`, `431`, and `408` to the same handler. The handler
maps a Freighter error by the status function and a `*fiber.Error` by its code. A
`freighter/go/http` provider, listed in `api.NewErrorCodec`, declares the `freighter.*`
types of §2.5. On a `/api/v1` path the handler follows the §2.5 `/api/v1` error rule.
After a WebSocket upgrade, errors travel in the stream as today. The Console catch-all
(`core/pkg/console/console.go:137`, `GET /*`) answers an unmatched `GET /api/v2/...`
with `200` and `index.html`, and its route turns an unmatched `POST /api/...` into a
`405`. Phase 6 replaces it with a last `app.Use` that serves `index.html` only for a
`GET` outside `/api/` and calls `Next` otherwise, so Fiber's own `404` or `405` reaches
the handler. A `GET` for a path with a file extension that the build lacks still gets
`404`, as `console.go:141` does today, since a module worker handed HTML fails with no
message. A `core/pkg/console` spec checks that `GET /assets/missing.js` and
`GET /api/v2/missing` answer `404` and that `GET /channels` answers `index.html`. The
page test walks `api.NewErrorCodec().Types()` (`core/pkg/api/errors.go`), the Core's one
wiring site, and fails when a type has no page. A `core/pkg/api` spec walks the same
list and fails when the status function has no explicit status for a type, so a new type
cannot fall to `500` unseen. Phases 9 and 10 test that a non-2xx response with an HTML
or empty body becomes a transport error with its status.

## 6 Appendix: route map

`/api/v2` replaces `/api/v1`. "CRUD" is the §2.0 set: create, get, retrieve, and both
deletes. "Dispatch" adds `PATCH` and `:dispatch`. Upserts: a status with no owner by key
(`PUT /statuses/{key}`), an owned status through its owner (`GET` and
`PUT /{key}/status` on `/tasks`, `/racks`, `/devices`, each typed device collection,
`/arcs`, `/channels`, and `/certificates`), many statuses by owner lookup
(`POST /statuses:batchSet`), and passwords by subject (`POST :set`). A password's key is
not the subject, so its upsert is not a `PUT`.

| Today (`/api/v1/...`)                                                                                                                                                                | `/api/v2` collection                        | Standard                         | Other routes                                                                    |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------- | -------------------------------- | ------------------------------------------------------------------------------- |
| `channel`                                                                                                                                                                            | `/channels`                                 | CRUD, dispatch                   | `GET :countLimited`                                                             |
| `user`, `group`, `range`, `project`                                                                                                                                                  | `/users`, `/groups`, `/ranges`, `/projects` | CRUD, dispatch                   | `QUERY /projects:export`, `POST /projects:import`                               |
| `range/kv`                                                                                                                                                                           | `/ranges/{range}/kv`                        | CRUD, dispatch                   |                                                                                 |
| `schematic`, `lineplot`, `panel`, `log`, `table`, `label`, `view`                                                                                                                    | plural nouns                                | CRUD, dispatch                   |                                                                                 |
| `schematic/symbol`                                                                                                                                                                   | `/schematic-symbols`                        | CRUD, dispatch                   | `GET :builtins`, `QUERY :exportGroup`, `POST :importGroup`, `POST :deleteGroup` |
| `color`                                                                                                                                                                              | `/colors`                                   | CRUD, dispatch                   | `GET :builtins`                                                                 |
| `enumeration`                                                                                                                                                                        | `/enumerations`                             | CRUD, dispatch                   | `GET :builtins`, `POST /{key}:replace`                                          |
| `icd`                                                                                                                                                                                | `/icds`                                     | CRUD, dispatch                   | `QUERY :check`, `POST :import`                                                  |
| `rack`, `task`, `device`                                                                                                                                                             | `/racks`, `/tasks`, `/devices`              | CRUD, dispatch                   |                                                                                 |
| `ni/device`, `ni/chassis`, `labjack/device`, `opcua/server`, `modbus/server`, `http/server`, `mqtt/broker`, `kafka/cluster`, `ethercat/master`, `ethercat/slave`, `sift/environment` | `/ni-devices`, `/ni-chassis`, ...           | CRUD, dispatch                   |                                                                                 |
| `arc`                                                                                                                                                                                | `/arcs`                                     | CRUD, dispatch                   | `QUERY :calculations`, `POST :updateTask`, stream `GET :lsp`                    |
| `arc/directory`                                                                                                                                                                      | `/arc-directories`                          | CRUD, dispatch                   |                                                                                 |
| `secret`, `certificate`                                                                                                                                                              | `/secrets`, `/certificates`                 | CRUD, dispatch                   | `POST /secret-grants`                                                           |
| `status`                                                                                                                                                                             | `/statuses`                                 | get, retrieve, deletes, dispatch | `PUT /{key}`, `POST :batchSet`                                                  |
| `access/policy`, `access/role`                                                                                                                                                       | `/policies`, `/roles`                       | CRUD                             |                                                                                 |
| `auth/session`                                                                                                                                                                       | `/sessions`                                 | CRUD                             | `POST :renew`                                                                   |
| `auth/api-key`                                                                                                                                                                       | `/api-keys`                                 | CRUD                             |                                                                                 |
| `auth/oidc` (link, retrieve, unlink)                                                                                                                                                 | `/oidc-links`                               | CRUD                             |                                                                                 |
| `auth/password`                                                                                                                                                                      | `/passwords`                                | create, get, retrieve            | `POST /{key}:dispatch`, `POST :set`                                             |
| `auth/methods`                                                                                                                                                                       | `/auth-methods`                             | `GET`                            |                                                                                 |
| `license`                                                                                                                                                                            | `/license`                                  | `QUERY`                          | `POST :activate`, `POST :deactivate`                                            |
| `frame`                                                                                                                                                                              | `/frames`                                   | `QUERY` (read)                   | `POST :delete`, streams `GET :write`, `:iterate`, `:stream`                     |
| `control/retrieve`                                                                                                                                                                   | `/control-states`                           | `QUERY`                          |                                                                                 |
| `resource`                                                                                                                                                                           | `/resources/{type}/{key}`                   | get, retrieve                    | `QUERY :search`                                                                 |
| `impact`                                                                                                                                                                             | `/impact`                                   |                                  | `QUERY :plan`, `POST :apply`                                                    |
| `imex`                                                                                                                                                                               | `/imex`                                     |                                  | `QUERY :export`, `POST :import`                                                 |
| `batch`, `connectivity/check`                                                                                                                                                        | `/batch`, `/connectivity`                   |                                  | `POST /batch`; `GET /connectivity` (§2.1)                                       |
