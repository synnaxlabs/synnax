---
section: breaking
topic: HTTP
---

- A header now needs a name that is a token and a value with no control character other
  than a space or a tab, a query parameter needs a name, and a path cannot hold a query,
  a fragment, or whitespace. The path and the names of the headers and query parameters
  now sit in the HTTP request of an ICD message, where a check of the ICD reports one
  that breaks these rules. The Core still refuses to save an HTTP read or write task
  that breaks them, unless the task broke them before the edit. Python and TypeScript
  refuse an empty name of a header or a query parameter of a health check, such as
  `http.Header(name="")`. They take a request parameter with an empty name, which the
  Core then refuses.
