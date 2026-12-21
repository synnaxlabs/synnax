---
section: breaking
topic: HTTP
---

- An HTTP endpoint in code sends a message of its ICD whose `http` part holds the
  method, the path, and the names of the headers and query parameters. The endpoint
  gives their values with value bindings. A read endpoint drops `method`, `path`,
  `headers`, `query_params`, and `body`, and takes `request`, which sends a message
  whose `replies` hold each message that the endpoint reads. A write endpoint drops
  `method`, `path`, `headers`, and `query_params`. Python drops these fields with no
  error: the Core refuses a write task whose message has no `http` part, and a read
  endpoint with no request fails when the task starts. In TypeScript, they are type
  errors. The update moves the request of each stored task into its ICD.
