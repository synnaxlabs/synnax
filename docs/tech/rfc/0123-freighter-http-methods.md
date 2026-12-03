# 123 Freighter - HTTP methods

- **Author**: Patrick Dotson
- **Date**: 2026-12-03
- **Related**:
  [PR #9213 - SY-6895: RFC 0122 idempotency keys for create calls](https://github.com/synnaxlabs/synnax/pull/9213)

## 0 Summary

Each unary route declares its HTTP method beside its path, as
`"QUERY /channel/retrieve"`. Reads use `QUERY`, or `GET` when the request is empty.
Creates use `POST`, dispatches use `PATCH`, whole-record sets use `PUT`, and deletes use
`DELETE`. For one minor the Core also accepts `POST` on every route, so clients from the
last stable release keep working.

## 1 Motivation

Every unary request is a `POST` today. The Go router binds each unary route on `POST`
(`freighter/go/http/router.go:218`), and the Go, TypeScript, and Python clients send
`POST` (`freighter/go/http/unary_client.go:148`, `freighter/ts/src/http.ts:268`,
`freighter/py/freighter/http.py:292`). The method says nothing about the request, so:

- **Retries are blind**: A transport cannot tell a safe read from a create. urllib3
  retries only the methods it knows are idempotent, and never a `POST`.
- **Logs and proxies see one verb**: Access logs and proxy rules cannot tell a read from
  a delete.
- **Later work needs the verb**: The `Idempotency-Key` header of RFC 0122 (PR #9213)
  applies to `POST` and `PATCH`, and needs those methods to mean create and update.

## 2 Principles

1. **The method states the semantics**: Safe reads use a safe method, and each write
   uses the method whose RFC 9110 meaning matches it.
2. **The method lives with the path**: A route is one string, declared once on each
   side. No side derives a method from a naming convention.
3. **A wrong method fails loud**: After the compatibility window, a method that a route
   does not declare gets `405`.

## 3 Design

### 3.0 Method per route

| Route kind                                         | Method   | Count |
| -------------------------------------------------- | -------- | ----- |
| Read with a request body (`retrieve`, `read`, ...) | `QUERY`  | ~50   |
| Read with an empty request (`retrieve-builtins`)   | `GET`    | 4     |
| Create, import, upload, login, batch, other action | `POST`   | ~55   |
| Dispatch (an action sequence on one record)        | `PATCH`  | 37    |
| Whole-record set (`status/set`, `password/set`)    | `PUT`    | 3     |
| Delete                                             | `DELETE` | ~42   |

Counts come from the 194 unary routes in `core/pkg/transport/http/http.go`.

A dispatch applies a sequence of actions to one record, which is what RFC 5789 defines
`PATCH` to be. `PUT` is wrong for it: `PUT` replaces the whole record and must be
idempotent, and an action sequence is neither. `PUT` fits only routes that replace a
whole record. A route with no better fit, such as `license/activate` or `impact/apply`,
stays `POST`.

`batch` stays `POST` too. One batch runs creates, sets, dispatches, and deletes in one
transaction (`core/pkg/api/batch.go`), so no single method states it. A proxy rule on
`DELETE` does not see a delete inside a batch, and RFC 0122 keys a batch as a `POST`.

Reads with a body use `QUERY`, not `GET` with the request in the query string. Requests
are structured and often MessagePack, a URL caps at about 8 kB in common servers, and a
URL with filter values leaks into access logs. `GET` with Fiber also answers `HEAD`
(`router.go:1654` in Fiber v3.7.0), so `HEAD` needs no separate route. A `GET` or `HEAD`
carries no body and no `Content-Type`: the client sends none, and the unary server skips
its content-type check and decodes the zero value of the request. File downloads
(`imex/export`, `frame/read`) send a body, so they are `QUERY` reads too.

`connectivity/check` stays `POST` on both sides with no end date. It is the version
handshake: a client of any minor sends it, learns the Core version, and reports
"incompatible" instead of "unreachable".

### 3.1 How a route declares its method

A route target becomes `"METHOD /path"`, the pattern form of the Go `net/http`
`ServeMux`. On the Core, `unary(router, "QUERY /api/v1/channel/retrieve")` replaces
`unary(router, "/api/v1/channel/retrieve")`. In TypeScript, `UnaryClient.send` types the
target as `` `${Method} /${string}` ``, so a missing method is a compile error. Python
parses the target and raises on a missing or unknown method. Streams keep their bare
path.

The method does not live in Oracle. Oracle declares types, not routes, and route paths
are hand-written today in the Core and in each client. A route schema in Oracle would
end that four-way drift for paths and methods together; that is its own RFC.

### 3.2 Freighter

- **Go router**: `NewUnaryServer` takes the target and binds the route with
  `app.Add([]string{method}, path, handler)`. It replaces the `GET`-or-`POST` branch in
  `BindTo` (`router.go:145`). Fiber v3.7.0 defines `fiber.MethodQuery`; Go 1.27
  `net/http` has no `QUERY` constant, but accepts any token.
- **Go client**: `unaryClient.Send` sends the target's method. Only tests use it.
- **TypeScript**: `send`, `upload`, and `download` send the target's method. The fetch
  standard allows any token method and a body on all but `GET` and `HEAD`, so a `GET`
  sends no body. Node, Chromium (WebView2), and WebKit (the Tauri webviews on macOS and
  Linux) follow it. Methods are sent uppercase, because fetch does not normalize
  `patch`. `decodeError` decodes the error payload on any non-2xx status, not only on
  `400` (`freighter/ts/src/http.ts:427`).
- **Python**: `_request` sends the target's method. urllib3 2.8 accepts any method, and
  its default retry set holds `GET`, `PUT`, and `DELETE`, so it would resend those after
  a read timeout while the Core still runs the first request. Freighter sets
  `Retry(read=False)`: it retries only connect errors, on every method, and a read
  timeout stays `Timeout`, as it is for `POST` today.
- **C++ and gRPC**: No change. The C++ client and the Driver reach the Core over gRPC
  (`client/cpp/transport.h:34`), and gRPC sends every call as an HTTP/2 `POST` by
  definition.
- **WebSocket streams**: No change. A stream opens with a `GET` upgrade and has no
  per-message method.

### 3.3 `QUERY` support

`QUERY` is RFC 10008 (June 2026, Standards Track). A response to it can be cached, keyed
on the request content. The Core sets `Cache-Control: no-store` on every unary response,
because each response depends on the session and changes with each write.

`QUERY` is not CORS-safelisted. The Console sends from a `tauri://` origin, so it
preflights every request today because of its MessagePack `Content-Type`. The Fiber CORS
middleware allows `QUERY`, `PATCH`, `PUT`, and `DELETE` by default, and the Core sets
only `AllowOrigins` (`core/pkg/server/http.go:62`).

The real gap is intermediaries. A proxy or web application firewall made before RFC
10008 can reject a method it does not know. For those sites, a client option `postOnly`
sends each request as `POST` with `X-HTTP-Method-Override: <method>`. The Core accepts
that header on `POST` only, and only when it names the route's method. The option is off
by default.

### 3.4 Wrong methods

The router answers an undeclared method with `405` and an `Allow` header. The body is a
Freighter error payload. The Go and Python clients decode it as they decode any non-2xx
status, and the TypeScript client does after phase 4 (§3.2).

## 4 Compatibility

Stable clients send `POST` to every route, and the Console, TypeScript, and Python
packages report a Core of another minor as incompatible but still call it.

- **Release N** (the minor that ships phase 2): A router option `PostAliased` binds each
  route on `POST` too. The Core turns it on. The option defaults to `false`, so specs
  that build a router in test config fail on any client that still sends `POST`.
- **Release N+1**: The option goes. A stable client of N-1 gets `405` on every route but
  `connectivity/check`, and reports the Core as incompatible.
- **New client, old Core**: The client sends `QUERY` and gets `405`. Its version check
  already reports that Core as incompatible.
- **Drivers**: Not affected, since they use gRPC.

## 5 Prior art

Connect lets a method marked `NO_SIDE_EFFECTS` use `GET`, and sends every other call as
`POST`. Google's gRPC transcoding puts a verb and path on each method in the schema.
Twirp and JSON-RPC send only `POST`. We take the per-route declaration of transcoding,
but put it in the route string, since our routes have no schema.

## 6 Implementation phases

Phase 1 changes no behavior: every route declares `POST`. Phase 2 sets the real methods
with `PostAliased` on, so clients of the current minor keep working until phases 4 and 5
land. Phases 4 and 5 also add the `postOnly` option. Phase 6 merges in the N+1 cycle,
after release N ships.

| Phase | Scope                                           | Touches                                        | Depends on |
| ----- | ----------------------------------------------- | ---------------------------------------------- | ---------- |
| 1     | Declare an HTTP method on each Freighter route  | `freighter/go/http`, `core/pkg/transport/http` | -          |
| 2     | Bind Core routes on their real HTTP methods     | `freighter/go/http`, `core/pkg/transport/http` | 1          |
| 3     | Accept the method override header on POST       | `freighter/go/http`                            | 2          |
| 4     | Send declared HTTP methods from the TS client   | `freighter/ts/src`, `client/ts/src`            | 3          |
| 5     | Send declared HTTP methods from the Py client   | `freighter/py/freighter`, `client/py/synnax`   | 3          |
| 6     | Remove the POST alias from the Freighter router | `freighter/go/http`, `core/pkg/transport/http` | 4, 5       |

## 7 Open questions

1. Is a route schema in Oracle worth its own RFC now, or after this one lands?
2. Is `postOnly` needed at all, or do sites behind such proxies not exist yet?
