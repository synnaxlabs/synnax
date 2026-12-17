---
section: breaking
topic: HTTP
---

- Endpoints can no longer use `TRACE` or `CONNECT`, and they can use `QUERY`. The update
  moves each stored endpoint that uses `TRACE` or `CONNECT` out of its task and logs a
  warning that names the task config and the endpoint. Python and TypeScript refuse
  `method="TRACE"`, and the Core refuses an import that uses either method.
