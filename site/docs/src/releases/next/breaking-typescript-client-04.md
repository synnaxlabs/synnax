---
section: breaking
topic: TypeScript client
---

- In Node.js and in a browser, a client that uses TLS against a Core that does not
  throws `NoTLS`. In Node.js, the message is "The Core at HOST:PORT does not use TLS. If
  it runs with --insecure, set insecure: true or SYNNAX_CLIENT_INSECURE=true." In a
  browser, it is "The Core at HOST:PORT does not use TLS. Connect without TLS."
