---
section: breaking
topic: HTTP
---

- `Method`, `Header`, and `QueryParam` move out of the `http` namespace of each client
  into the `http` namespace of X. Python: `from synnax.http import Header` raises
  `ImportError`, and `sy.http.Header` raises `AttributeError`. Use
  `from x.http import Header`. TypeScript: `http.Header`, `http.headerZ`, and
  `http.METHODS` from `@synnaxlabs/client` are type errors. Import `http` from
  `@synnaxlabs/x`. C++: use `x::http::Header` in place of `synnax::http::Header`.
