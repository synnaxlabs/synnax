---
section: breaking
topic: HTTP
---

- The Core ignores a session token or an API key in a URL, because proxies log URLs. A
  TypeScript client older than 0.62 puts the token there when it opens a stream, so its
  streams fail. Upgrade that client, and a desktop Console older than 0.61, with the
  Core. The Python and C++ clients never put the token in a URL.
