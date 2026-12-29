---
section: breaking
topic: Users
---

- `users.retrieve` no longer takes `username` or `usernames`. To find a user by
  username, call `client.auth.passwords.retrieve`. `users.change_username` and
  `users.changeUsername` keep their signatures. A 0.62 client gets an error when it
  changes a username or looks up a user by username.
