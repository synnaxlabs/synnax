---
section: breaking
topic: HTTP
---

- The Core ignores a session token or an API key in a URL, because proxies log URLs. A
  TypeScript client older than 0.63 can put the token there when it opens a stream, so
  upgrade the client of your web apps with the Core. The other clients send the token in
  a header and keep working.
