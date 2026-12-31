---
section: breaking
topic: Users
---

- The API key routes move from `auth/key/*` to `auth/api-key/*`. A 0.62 client gets an
  error when it creates, lists, or deletes an API key.
