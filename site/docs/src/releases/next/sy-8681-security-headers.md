---
section: minor
---

- The Core sends a `Referrer-Policy` header, so a link in the Console does not give the
  address of the Core to other sites. A Core that serves TLS can also send
  `Strict-Transport-Security`, with
  [`--hsts-max-age`](/reference/enterprise/cli-reference#start). It is off by default.
