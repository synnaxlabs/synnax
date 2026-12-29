---
section: breaking
topic: Secrets and certificates
---

- The Python and TypeScript clients remove `secrets.set` and `certificates.set`. Call
  `create` to make a secret or a certificate. A `create` with the key of one that exists
  fails with a validation error.
