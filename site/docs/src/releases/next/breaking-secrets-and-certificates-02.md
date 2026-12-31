---
section: breaking
topic: Secrets and certificates
---

- Python: change `client.secrets.set(name=..., value=...)` to
  `client.secrets.create(name=..., value=...)`. To change the value of a secret, call
  `client.secrets.replace_value(key, value)`. To change the PEM of a certificate, call
  `client.certificates.replace_pem(key, pem)`.
