---
section: breaking
topic: Users
---

- Python: `sy.user.New` is removed. Pass a `sy.User` to `users.create`, such as
  `users.create(user=sy.User(name=..., role=...))`. Its key is optional.
