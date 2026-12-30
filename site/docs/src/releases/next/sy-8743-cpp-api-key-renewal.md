---
section: minor
---

- The C++ client can renew its API key before the key expires, so a program keeps its
  streams open. Create a `synnax::auth::renewer::Renewer` with the client and a function
  that saves the new token. Without that function, it logs a warning before the key
  expires.
