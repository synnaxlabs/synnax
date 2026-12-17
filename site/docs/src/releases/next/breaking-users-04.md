---
section: breaking
topic: Users
---

- The auth client holds one client per credential type: `client.auth.api_keys`
  (`apiKeys` in TypeScript), `client.auth.sessions`, `client.auth.passwords`, and, in
  TypeScript, `client.auth.oidc`. Python `create_key`, `retrieve_keys`, and
  `delete_keys` are now `api_keys.create`, `api_keys.retrieve`, and `api_keys.delete`,
  and `retrieve_sessions` and `delete_sessions` are now `sessions.retrieve` and
  `sessions.delete`. TypeScript moves `createKey`, `retrieveKeys`, `deleteKeys`,
  `retrieveSessions`, `deleteSessions`, `setPassword`, and the OpenID Connect link
  methods the same way. C++ moves `auth->delete_sessions` to `sessions.del`. The old
  name works until 0.64.
