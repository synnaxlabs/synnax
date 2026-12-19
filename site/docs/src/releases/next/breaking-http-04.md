---
section: breaking
topic: HTTP
---

- A header now needs a name that is a token and a value with no control character other
  than a space or a tab, and a query parameter needs a name. The Core refuses an HTTP
  read or write config that breaks these rules, and Python and TypeScript refuse an
  empty name, such as `http.Header(name="")`.
