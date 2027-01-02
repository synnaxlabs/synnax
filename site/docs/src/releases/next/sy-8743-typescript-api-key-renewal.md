---
section: minor
---

- The TypeScript client can renew its API key before the key expires, so a script keeps
  its streams open. Give `Synnax` a `saveAPIKey` function that saves the new token.
  Without one, the client warns before the key expires. See
  [`saveAPIKey`](/reference/client/connect#typescript-save-api-key).
