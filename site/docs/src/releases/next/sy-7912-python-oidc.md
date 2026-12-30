---
section: minor
---

- The Python client links a provider account to the caller with `client.auth.oidc.link`,
  and raises `ProviderLinked` or `AccountLinked` when the Core refuses the link, as the
  TypeScript client does.
