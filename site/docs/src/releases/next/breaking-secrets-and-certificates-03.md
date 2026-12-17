---
section: breaking
topic: Secrets and certificates
---

- TypeScript: change `client.secrets.set` to `client.secrets.create`. Use
  `secrets.replaceValue(key, value)` and `certificates.replacePem(key, pem)` to change a
  value or a PEM.
