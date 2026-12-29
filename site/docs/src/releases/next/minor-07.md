---
section: minor
---

- The Python client checks permissions as the TypeScript client does:
  `client.access.granted.retrieve(user, objects, action)` returns whether the policies
  of the user's role allow the action on every object.
