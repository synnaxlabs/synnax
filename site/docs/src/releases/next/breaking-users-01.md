---
section: breaking
topic: Users
---

- `users.create` takes only a name, a role, and an optional key. It no longer takes a
  username or a password, and the new user cannot log in until it has one. Give it a
  password with `client.auth.passwords.create(username, password, subject=...)` in
  Python or `client.auth.passwords.create({ subject, username, password })` in
  TypeScript. In Python, `users.create(username=..., password=...)` raises `TypeError`.
  A 0.62 client that sends a name gets a user with no password, and one that sends no
  name gets a validation error.
