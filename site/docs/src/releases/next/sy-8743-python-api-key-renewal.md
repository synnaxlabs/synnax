---
section: minor
---

- The Python client can renew its API key before the key expires, so a script keeps its
  streams open. Give `sy.Synnax` a `save_api_key` function that saves the new token.
  Without one, the client logs a warning before the key expires. See
  [Renew an API key before it expires](/reference/client/connect#renew-an-api-key-before-it-expires).
