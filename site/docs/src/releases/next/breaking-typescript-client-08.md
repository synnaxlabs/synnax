---
section: breaking
topic: TypeScript client
---

- A browser hides why a request failed, so after a failed request the client sends two
  more requests to the Core to find the TLS setting and whether the browser trusts the
  certificate. The Core now adds a CORS header to its redirect to HTTPS, so a browser
  can see the redirect. No extra request goes through a `tlsProxy`.
