# 123 Freighter - HTTP methods

- **Author**: Patrick Dotson
- **Date**: 2026-12-03
- **Related**:
  [PR #9213 - SY-6895: RFC 0122 idempotency keys for create calls](https://github.com/synnaxlabs/synnax/pull/9213)

## 0 Summary

Each unary route declares its HTTP method beside its path, as
`"QUERY /channel/retrieve"`. Reads use `QUERY`, or `GET` when the request is empty, and
also keep `POST` as the fallback that RFC 9205 §4.5.1 suggests. Writes stay `POST`.
Errors get real status codes and `application/problem+json` bodies, and every read
response sends `Cache-Control: no-store`.

## 1 Motivation

Every unary request is a `POST` today. The Go router binds each unary route on `POST`
(`freighter/go/http/router.go:218`), and the Go, TypeScript, and Python clients send
`POST` (`freighter/go/http/unary_client.go:148`, `freighter/ts/src/http.ts:268`,
`freighter/py/freighter/http.py:292`). Every error is a `400`
(`freighter/go/http/unary_server.go:182`). So:

- **Retries are blind**: A transport cannot tell a safe read from a create. RFC 9110
  §9.2.2 lets a client retry a safe method on its own, but never a `POST`.
- **Logs and proxies see one verb**: Access logs and proxy rules cannot tell a read from
  a write.
- **Errors hide their class**: A client cannot tell "not found" from "bad request"
  without decoding the body, against RFC 9205 §4.6 ("the most applicable status code").
- **Idempotency keys need the split**: RFC 0122 (PR #9213) puts its `Idempotency-Key` on
  writes. With every write on `POST` and every read on a safe method, the key is for
  `POST` alone.

## 2 Principles

1. **The method states the semantics**: A safe read uses a safe method. A method that
   names its target, such as `PATCH`, `PUT`, or `DELETE`, is used only where the URL
   names the record.
2. **The method lives with the path**: A route is one string, declared once on each
   side. No side derives a method from a naming convention.
3. **Generic HTTP stays generic**: Only registered methods, status codes, and header
   fields, with their registered meaning (RFC 9205 §3.1, §4.5, §4.6, §4.7).

## 3 Design

### 3.0 Method per route

| Route kind                                         | Method          | Count |
| -------------------------------------------------- | --------------- | ----- |
| Read with a request body (`retrieve`, `read`, ...) | `QUERY`, `POST` | ~50   |
| Read with an empty request (`retrieve-builtins`)   | `GET`, `POST`   | 4     |
| Every write: create, set, dispatch, delete, action | `POST`          | ~140  |

Counts come from the 194 unary routes in `core/pkg/transport/http/http.go`.

`QUERY` (RFC 10008, Standards Track) is safe and idempotent and carries the request in
the body. `GET` with the request in the URL is wrong here: requests are structured and
often MessagePack, and URLs get logged (RFC 10008 §4). File downloads (`imex/export`,
`frame/read`) are `QUERY` reads. `connectivity/check` stays `POST` only: it is the
version handshake that every client minor sends.

A read route keeps `POST` with no end date. RFC 9205 §4.5.1 says an application with
`POST` queries "ought to consider allowing both methods", and a proxy made before RFC
10008 can reject `QUERY`. A client option `queryDisabled` sends reads as `POST`. This
replaces a method override header, which is unregistered and overlays `POST` semantics,
against RFC 9205 §3.1 and §4.7.

### 3.1 Why writes stay `POST` on RPC paths

The paths are RPC style: `/channel/delete` with the keys in the body. RFC 9110 §9.3.4
and §9.3.5 and RFC 5789 §2 apply `PUT`, `DELETE`, and `PATCH` to the target resource,
which is the URL. On `/channel/delete`, a `DELETE` deletes the endpoint, not the
channels, and RFC 9110 §9.3.5 says a `DELETE` body has no defined meaning and can be
rejected. Our deletes, sets, and dispatches take a list of keys in the body, so they
have no single target URL.

`POST` means "process this content as the resource defines" (RFC 9110 §9.3.3). That is
an RPC call, and it is what Google AIP-136 and the Microsoft REST guidelines use for
actions. RFC 9205 does not require resource URLs; its §4.4 limits on fixed paths apply
to IETF protocols deployed on servers they do not own.

Resource URLs (`PATCH /channels/{key}`) would make the other methods correct, at the
cost of path parameters in Freighter and every client, and a bulk form for each write.
That is a route schema in Oracle, its own RFC, which takes the method too. Until then,
the read/write split carries the motivation of §1.

A dispatch is an action list in our own format. RFC 5789 allows that, but needs a
registered media type and `Accept-Patch` (§2.2, §3.1), and JSON Merge Patch (RFC 7396)
cannot state an action sequence. This is one more reason dispatch stays `POST`.

### 3.2 How a route declares its method

A route target becomes `"METHOD /path"`, the pattern form of the Go `net/http`
`ServeMux`. On the Core, `unary(router, "QUERY /api/v1/channel/retrieve")` replaces
`unary(router, "/api/v1/channel/retrieve")`. A `QUERY` or `GET` route binds `POST` too.
In TypeScript, `UnaryClient.send` types the target as `` `${Method} /${string}` ``, so a
missing method is a compile error. Python raises on a missing or unknown method. Streams
keep their bare path.

The `/api/v1` prefix stays: versions come from the Core minor, and nothing here breaks a
shape (RFC 9205 §4.16).

### 3.3 Freighter

- **Go router**: `NewUnaryServer` binds with `app.Add(methods, path, handler)` and
  replaces the `GET`-or-`POST` branch in `BindTo` (`router.go:145`). Fiber v3.7.0
  defines `fiber.MethodQuery`.
- **Go client**: Sends the target's method. Only tests use it.
- **TypeScript**: Sends the target's method in uppercase, because fetch normalizes only
  `DELETE`, `GET`, `HEAD`, `OPTIONS`, `POST`, and `PUT`. Fetch allows any token method,
  and a body on all but `GET` and `HEAD`, so a `GET` sends no body.
- **Python**: Sends the target's method. urllib3 2.8 accepts any method. Freighter sets
  `Retry(read=False)`: `GET` is in urllib3's default retry set, and a resent read after
  a timeout runs the query twice. A read timeout stays `Timeout`.
- **C++ and gRPC**: No change. The C++ client and the Driver use gRPC
  (`client/cpp/transport.h:34`), which sends every call as an HTTP/2 `POST`.

### 3.4 Responses

- **Status codes**: The status function of RFC 0122 maps Freighter error types:
  `sy.validation` to `400`, `sy.auth` to `401` or `403`, a not-found `sy.query` to
  `404`, RFC 0122's in-progress and mismatch errors to `409` and `422`, `sy.internal` to
  `500`. A `401` carries `WWW-Authenticate: Bearer`, which RFC 9110 §11.6.1 requires.
  The Core has no rate limit; when it gets one, it answers `429` with `Retry-After` (RFC
  6585 §4).
- **Problem details**: An error body is `application/problem+json` (RFC 9457). `type` is
  `tag:synnaxlabs.com,2026:<freighter type>`, an absolute URI as §3.1.1 advises, and
  `status` equals the response status (§3.1.2). The Freighter `data` is an extension
  member. Clients ask for it in `Accept`. A request without it gets the old `400` and
  `{type, data}` body, so stable clients keep working (§4). gRPC and WebSocket errors do
  not change.
- **Wrong method and media type**: Fiber answers `405` with `Allow` (RFC 9110 §15.5.6);
  the router puts a problem body on it. The unary server already answers `415` and `406`
  (`unary_server.go:130`, `134`). A `QUERY` route also sends `Accept-Query` with its
  request media types (RFC 10008 §3), and fails a request with no `Content-Type` (§2).
- **Caching**: `GET` and `QUERY` responses can be stored (RFC 10008 §2.7), and each one
  depends on the session and changes with every write. The Core sends
  `Cache-Control: no-store` on them (RFC 9111 §5.2.2.5). It sends no `ETag`, and no
  `Location` or `Content-Location` for `QUERY` results (RFC 10008 §2.3, §2.4).

### 3.5 CORS

The Tauri Console sends cross-origin from `tauri://localhost` or
`http://tauri.localhost`. Its MessagePack `Content-Type` and `Authorization` header are
not CORS-safelisted, so every request is preflighted today. `QUERY` adds no preflight:
the preflight cache is keyed by URL and method, and each route keeps one method.

The cost is the cache lifetime. The Core sets only `AllowOrigins`
(`core/pkg/server/http.go:62`), so Fiber sends no `Access-Control-Max-Age` and browsers
keep a preflight for 5 s. A route used less than every 5 s pays one more round trip each
time: under 1 ms on a LAN, and 20 to 100 ms to a remote Core. The Core sets `MaxAge` to
7200 s, the Chromium limit (Firefox allows 86400 s), and lists `AllowMethods` as `GET`,
`HEAD`, `POST`, and `QUERY`. The web Console that the Core serves is same-origin and
sends no preflight.

### 3.6 Streams and HTTP versions

Streams keep the RFC 6455 `GET` upgrade, since Fiber serves only HTTP/1.1. A Core on
HTTP/2 or HTTP/3 needs extended `CONNECT` for streams (RFC 8441, RFC 9220). The unary
methods work the same on every version, and the design sets none (RFC 9205 §4.1).

## 4 Compatibility

- **Stable clients against a new Core**: They send `POST` to every route, which every
  route still accepts. They send no problem-details `Accept`, so they get `400` and the
  old body.
- **New clients against an old Core**: A `QUERY` gets `405` from Fiber, and the version
  check already reports that Core as incompatible.
- **Release N+1**: The old error body goes. A stable client of N-1 is then an
  incompatible minor, and reports the errors it cannot decode as generic failures.
- **Drivers**: Not affected, since they use gRPC.

No route goes away, so the Core sends no `Deprecation` (RFC 9745) or `Sunset` (RFC 8594)
header.

## 5 Prior art

Google AIP-131 and AIP-136 use `GET` for reads and `POST` for custom methods, with
`PATCH` and `DELETE` only on resource names. Microsoft posts actions to
`/resource:action`. Zalando requires verb-free URLs (rule 141) and problem JSON (rule
176). We follow AIP-136 for RPC paths.

## 6 Implementation phases

Phase 1 changes no behavior. Phase 2 adds `QUERY` and `GET` beside `POST`, so no client
breaks. Phase 6 merges in the N+1 cycle, after release N ships.

| Phase | Scope                                          | Touches                                                           | Depends on |
| ----- | ---------------------------------------------- | ----------------------------------------------------------------- | ---------- |
| 1     | Declare an HTTP method on each Freighter route | `freighter/go/http`, `core/pkg/transport/http`                    | -          |
| 2     | Bind Core reads on QUERY and GET               | `freighter/go/http`, `core/pkg/transport/http`, `core/pkg/server` | 1          |
| 3     | Send problem details for negotiated errors     | `freighter/go/http`, `core/pkg/transport/http`                    | 1          |
| 4     | Send QUERY reads from the TS client            | `freighter/ts/src`, `client/ts/src`                               | 2, 3       |
| 5     | Send QUERY reads from the Py client            | `freighter/py/freighter`, `client/py/synnax`                      | 2, 3       |
| 6     | Remove the legacy Freighter HTTP error body    | `freighter/go/http`                                               | 4, 5       |

Phase 2 sets `Cache-Control`, `Accept-Query`, and the CORS settings. Phase 3 uses the
status function of RFC 0122 when it has landed, or adds it. Phase 4 checks a `QUERY`
with a body in each Tauri webview (WebView2, WKWebView, WebKitGTK).

## 7 Open questions

1. Is a route schema in Oracle, with resource URLs and `PATCH`/`DELETE`, worth its own
   RFC now?
2. Should `POST` on reads end after one minor, with `Deprecation` and `Sunset` headers,
   instead of staying as the fallback?
