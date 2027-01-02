# 73 Authentication

- **Author**: Patrick Dotson
- **Date**: 2026-10-01
- **Related**:
  [RFC 0045 - Serving Core on multiple listeners with per-listener certificates](0045-core-multi-listener-per-listener-certs.md),
  [RFC 0049 - Client connection lifecycle](0049-client-connection-lifecycle.md),
  [RFC 0063 - Synnax Desktop](0063-synnax-desktop.md),
  [RFC 0097 - Client access to Synnax Desktop](0097-desktop-client-access.md),
  [RFC 0133 - FIPS mode](0133-fips-mode.md)

## 0 Summary

Synnax authenticates one thing in one way: a user, with a username and password. So the
Driver logs in as a person, a rack has no identity, and a token cannot be revoked.

This RFC splits authentication into three records:

- A **subject** is whatever logs in: a user or a rack.
- A **credential** ties one subject to one method: a password, an API key, or a link to
  an OpenID Connect account. Each method keeps its own table.
- A **session** is what a login creates. Every request carries its token.

The service sees subjects only as IDs and reaches each method through one small
interface, so a new subject type or method does not change it. Authorization and audit
are out of scope: they receive a subject ID, as today.

## 1 Motivation

- **The Driver is not a person**: It logs in with a user's password and saves it to a
  world-writable file (`driver/rack/persist.cpp:17-22`). The embedded Driver gets the
  root password (`core/cmd/start/start.go:375`).
- **A rack has no identity**: The Driver stores a rack key and claims it at start
  (`driver/rack/remote.cpp:28-50`). Any user who can write racks can claim any rack.
- **One method**: The service checks a bcrypt hash and nothing else
  (`core/pkg/service/auth/service.go:90-113`). Customers ask for single sign-on, API
  keys, and smart cards.
- **No revocation**: The token is a signed JWT the Core does not store. A deleted user's
  token works for up to 24 hours, and there is no logout.
- **Clients keep the password**: Every client holds it, and the Console saves it to disk
  (`console/src/session/core/slice.ts:17-22`).

## 2 Prior art

[Authentication, authorization, and auditing](https://bwlampson.site/69-SecurityRealIEEE/69-SecurityRealIEEE.htm)
share one value: the identity of the caller. Synnax has that seam already. The
middleware puts a subject ID on each request (`core/pkg/api/auth/middleware.go:40`), and
about 30 API files pass it to access control.

- **One interface per method**:
  [Kubernetes](https://github.com/kubernetes/apiserver/blob/master/pkg/authentication/authenticator/interfaces.go)
  and
  [Grafana](https://github.com/grafana/grafana/blob/main/pkg/services/authn/authn.go)
  run a set of authenticators that all return one identity type.
- **Credentials as their own records**:
  [Ory Kratos](https://www.ory.com/docs/kratos/concepts/credentials) gives an identity
  one or more credentials, unique within their type.
  [Vault](https://developer.hashicorp.com/vault/docs/concepts/identity) keeps one alias
  per auth method.
- **Exchange or direct**:
  [Vault](https://developer.hashicorp.com/vault/docs/concepts/tokens) and
  [Teleport](https://goteleport.com/docs/reference/architecture/authentication/) trade
  every proof for one internal credential.
  [GitHub](https://docs.github.com/en/rest/authentication/authenticating-to-the-rest-api),
  [Grafana](https://grafana.com/docs/grafana/latest/administration/service-accounts/),
  and [Stripe](https://docs.stripe.com/api/authentication) accept a key on each request.
  We exchange.
- **Stored or signed sessions**: A Vault token is stored and revoked at once. A signed
  Entra token stays
  [valid for an hour](https://learn.microsoft.com/en-us/entra/identity/conditional-access/concept-continuous-access-evaluation)
  whatever happens to the account. We store.
- **Live connections**: [SSH](https://www.rfc-editor.org/rfc/rfc4252) and
  [Kafka](https://github.com/apache/kafka/blob/trunk/clients/src/main/java/org/apache/kafka/common/config/internals/BrokerSecurityConfigs.java)
  check a connection when it opens and never again.
  [NATS](https://github.com/nats-io/nats-server/blob/main/server/client.go) closes it
  when the token expires.
  [OPC UA](https://reference.opcfoundation.org/Core/Part4/v105/docs/5.7.2) ends a
  session only when the client stops sending. We follow OPC UA, and
  [NIST SP 800-82r3](https://nvlpubs.nist.gov/nistpubs/SP/NIST.SP.800-82r3.pdf) lets a
  site relax session lock and termination where "immediate operator response is required
  in emergency situations".
- **Machine enrollment**:
  [Kubernetes](https://kubernetes.io/docs/reference/access-authn-authz/kubelet-tls-bootstrapping/),
  [Teleport](https://goteleport.com/docs/reference/deployment/join-methods/), and
  [Tailscale](https://tailscale.com/kb/1085/auth-keys) give a machine a short-lived
  enrollment token to trade for its own credential. We use the installer's session.
- **Smart cards**: A card login is a TLS client certificate plus a map from certificate
  to account. [Keycloak](https://www.keycloak.org/docs/latest/server_admin/index.html)
  and
  [Entra](https://learn.microsoft.com/en-us/entra/identity/authentication/concept-certificate-based-authentication-technical-deep-dive)
  do this and then act as an OpenID Connect provider. We rely on them.

## 3 Principles

1. **The service knows subjects only as IDs**: It never imports the user or rack
   packages.
2. **New subject types and methods plug in**: Neither changes the service.
3. **Every request carries a session token, and nothing else**: Passwords, API keys, and
   provider codes appear only at login.
4. **A person can interrupt a test, and a timer cannot**: Revocation closes a live
   stream. No clock does, except the expiry of an API key that has one (§4.1).
5. **Passwords are never saved to disk**: The exceptions are the root password in the
   Core start settings (§4.11) and the first password of a new Core (§4.7).

## 4 Design

### 4.0 Subjects

A subject is an existing record, named by its `resource.ID`, which access control
already takes as its subject. Each subject type accepts a fixed set of methods, a map
built in `core/pkg/service/layer.go` and passed to the service:

| Subject | `password` | `api_key` | `oidc` |
| ------- | ---------- | --------- | ------ |
| User    | Yes        | Yes       | Yes    |
| Rack    | No         | Yes       | No     |

### 4.1 Credentials

Each method has its own table and package, because the three need different fields.

```
Password struct {
    key      Key
    subject  resource.ID
    username string        // indexed, unique
    hash     bytes         // tagged with its algorithm, then encrypted
    created  timestamp
}

APIKey struct {
    key           Key
    subject       resource.ID
    hash          bytes        // SHA-384 of the secret, tagged
    previous_hash bytes        // set from a rotation to the next login
    name          string
    created       timestamp
    expires       timestamp    // the maximum for a key that never expires
    rotated       timestamp    // when the secret was set
    last_used     timestamp    // absent when the Core recorded no use
    created_by    resource.ID  // absent when the Core made the key
}

OIDCLink struct {
    key     Key
    user    user.Key
    issuer  string
    account string        // indexed with issuer, unique
    label   string        // the email or name, for display
}

Invite struct {
    key     Key
    user    user.Key
    hash    bytes         // SHA-384 of the secret, tagged
    expires timestamp
}
```

A subject holds one password, any number of API keys, and one link per issuer. A hash
never leaves the Core. `created` of a password and `rotated` of an API key are when the
secret was set, and they are the version of that credential (§4.4). `created` of an API
key stays as it was at its creation. An API key also records `created_by` and
`last_used`. The Core writes `last_used` in the transaction that stores a login or the
activity of a session, at most once an hour for each key. A link has no lifecycle of its
own, so it carries no date.

**Passwords.** The username lives here, so a rename edits one field. New passwords use
PBKDF2 with HMAC-SHA-512 in both modes, and the secrets key of the Core encrypts each
stored hash (RFC 0133). Each hash carries a tag for its algorithm, so existing bcrypt
and Argon2id hashes keep working: at login the Core checks with the tagged algorithm,
then stores the password again with PBKDF2.

The `fips` start setting, off by default, accepts only PBKDF2 hashes. With it on, a user
with an older hash cannot log in until an administrator sets the password again. RFC
0133 covers the rest of FIPS mode.

A new password has 15 to 256 characters and is not on a list of common passwords that
the Core holds. There are no rules for its characters and no forced change, as
[NIST SP 800-63B](https://pages.nist.gov/800-63-4/sp800-63b.html) says. An older
password that breaks these rules still logs in.

**Failed logins.** The Core checks every password proof and slows down the answer to a
wrong one. It counts failures by username, and by address (an IPv4 address or an IPv6
`/64` network). After 3 failures of a username or 20 of an address, the next answers
wait 1, 2, and then 4 seconds. A correct password clears the count of its username. The
count is the same for a username that does not exist.

Each check first takes a place: one of 4 for its username and address, and one of 16 for
its address. A wrong password keeps its places until its delay ends, also when the
client drops the request, so a client gains nothing when it does not wait. A correct one
frees them at once. A check that finds no free place waits up to 1.5 seconds, and then
runs without one, so nobody can lock a person out. API keys, session tokens, and
provider logins use no places and have no delay.

**API keys.** A key is `syk_`, the record key, and 32 random bytes. The Core finds the
record by its key and compares the hash. The key is shown once and acts as its subject
with no permissions of its own. A subject creates its own keys. A key for a rack takes
create and update on the rack, which Engineer holds. A key for a user takes create and
update on the user, which only Owner holds, because the holder can then act as that
user. The Console shows whether a key is in use by listing its live sessions.

The creator of a key asks for a lifetime, a time, or the longest expiry that the Core
allows. The `api-key-max-lifetime` start setting limits all three. Without it, the
longest expiry is none.

A client that holds a key can rotate it. The key gets a new secret and lasts as long as
before, and its sessions stay open. The old secret works until the new one logs in, so a
client that loses the answer can rotate again. An expired key ends its sessions and
closes their streams.

The Driver rotates a key that it saved before the key expires. A client library does the
same when the caller gives it the key and a function that saves a new token, also while
the script only holds a stream. It rotates when 20% of the lifetime is left, by default.
It uses the new token only after the save, so a failed save leaves the old token in use,
and it tries again. Without that function, the next start would have only the old token,
so the client logs a warning in place of the rotation. Clients that share a key must not
renew it: the first login with the new token locks out the others.

**OIDC links.** `issuer` is the issuer URL of the provider, so a provider can get a new
`name` in the settings and keep its links. `account` is the `sub` claim, the permanent
opaque ID the provider gives the person.

**Invites.** An invite gives a user their first login. Its code is `syi_`, the record
key, and 32 random bytes. It works once, for 24 hours, and a new invite of a user
replaces the old one. The person redeems it with a provider account, which links the
account, or with a username and password when the user has no password. The Core refuses
to create an invite that no accepted method can redeem.

### 4.2 OpenID Connect

A provider is an entry in the Core config file: a name, an issuer URL, a client ID, and
a client secret when the provider requires one. A change needs a restart.

Only the Console logs in this way, following
[RFC 8252](https://www.rfc-editor.org/rfc/rfc8252). It reads the provider's login
address from `auth/methods`, sends the browser there with a PKCE challenge, and receives
a code on a redirect: a loopback port for the desktop Console, its own page at the
Core's origin for the browser Console. The code and verifier are the proof. The Core
exchanges them with the provider, so it must reach it. An air-gapped site runs its own
provider. A site with smart cards puts the card check there.

The Core validates the ID token and reads two claims: `sub` becomes `account`, which the
[specification](https://openid.net/specs/openid-connect-core-1_0.html) says is never
reassigned, and `name` fills a new user's `name`. After the login, the Core also copies
the account's picture (RFC 0136 §3.4). It holds the access token in memory for that
copy, and stores no provider token.

1. The first login of an account creates no user. A provider setting turns user creation
   on, with the built-in Viewer role, so everyone in the provider's directory can then
   read the Core's data.
2. The Core never links a provider account to an existing user because an email or name
   matches. Grafana
   [warns against it](https://grafana.com/docs/grafana/latest/setup-grafana/configure-security/configure-authentication/),
   and it caused an
   [account takeover](https://grafana.com/blog/2023/06/22/grafana-security-release-for-cve-2023-3128/)
   there.
3. A logged-in user links their own provider account. With user creation off, only this
   or an invite lets an account in.

A provider can end the sessions of an account through
[back-channel logout](https://openid.net/specs/openid-connect-backchannel-1_0.html). It
sends a signed logout token to `/api/v1/auth/oidc/backchannel-logout`, which needs no
session. The Core makes each token check of the standard and revokes the sessions of the
link that `sub` names (§4.4), so a client does not log in again by itself. It remembers
the ID of each token it used until the age of the token refuses it, at most 10 minutes
from its issue time. Each Core node keeps this in memory. The Core stores no provider
session ID, so it refuses a token with only `sid`. Keycloak supports this, and Entra
does not.

### 4.3 The interface

```go
func (s *Service) LogIn(ctx context.Context, proof Proof) (Session, string, error)
func (s *Service) Authenticate(ctx context.Context, token string) (Session, error)
func (w Writer) Delete(ctx context.Context, keys ...SessionKey) error
```

`LogIn` turns a proof into a session and its token. The middleware calls `Authenticate`
on every request. `Writer.Delete` ends sessions in a transaction. None names a subject
type or a method. Each method implements:

```go
type Authenticator interface {
    // Authenticate checks the proof and returns the subject and the credential used.
    Authenticate(ctx context.Context, proof Proof) (Identity, error)
    // Version returns when the secret of the credential was set. It fails when the
    // credential is gone or no longer logs in.
    Version(
        ctx context.Context, snap gorp.Snapshot, credential uuid.UUID,
    ) (telem.TimeStamp, error)
}
```

`Proof` is an Oracle union on `Method`, like `Tab` in the panel schema. `Identity` is a
subject, a credential key, and the version of the credential. The service takes one
authenticator for each method in its config. A proof for a method with none is a
validation error. An unknown username and a wrong password return the same error.

Credential management is not in the interface, because the operations differ: a person
sets a password, creates a key, or links an account. Each method package has its own
writer. Each credential and session record refers to its subject, so Gorp deletes them
with the user or rack.

An API key is not accepted directly on a request, so the middleware makes one check and
a stream watches one thing. The costs: a tool that can only send a fixed header, such as
a Grafana data source, cannot connect, and a script that never logs out leaves a session
until the idle timeout. A direct key can be added later as one more lookup, chosen by
the token prefix.

### 4.4 Sessions

```
Session struct {
    key                Key
    hash               bytes        // SHA-384 of the token's secret, tagged
    subject            resource.ID
    credential         uuid
    credential_version timestamp    // of the credential at login
    last_active        timestamp
}
```

A session is a Gorp record, so it survives a restart. It replaces the JWT, which cannot
be revoked and gives a stream nothing to watch. The cost is one transaction per login.
`credential` and `credential_version` let a deleted, changed, or expired credential end
its sessions. The Core replaces a SHA-256 hash from an earlier release when its token is
next used.

A token is `sys_`, the session key, and 32 random bytes, the same layout as an API key.
That exceeds the [64 bit minimum](https://pages.nist.gov/800-63-4/sp800-63b.html) for a
session secret and the
[128 bit strength](https://nvlpubs.nist.gov/nistpubs/SpecialPublications/NIST.SP.800-57pt1r5.pdf)
NIST requires from 2031. The FIPS mode governs the generator and the hash.

The middleware puts the subject, the credential, and the session key on each request.
Handlers use the first two, so a request with no session can exist later.

A session ends in three ways:

1. **Revocation**: Logout deletes one session, and an administrator can delete any.
   Deleting a credential deletes its sessions. Deleting a subject deletes its
   credentials. Changing a password ends that password's other sessions. An
   administrator can also disable a user, which ends the user's sessions and refuses
   each login with `sy.auth.user_disabled`. The credentials stay, and work again when
   the user is enabled. A caller learns that a user is disabled only after a right
   proof. The root user cannot be disabled.
2. **Idle timeout**: No activity for 7 days, by default. Any request or open stream
   counts, and a client with nothing to send calls a renew endpoint. The Core tracks
   activity in memory and writes `last_active` only when the stored value is older than
   a quarter of the timeout: at most four writes per session per period.
3. **Key expiry**: A session that logged in with an API key ends when the key expires,
   and its streams close, also during a test. A rotation before that keeps the session
   open, so a client that must outlive its key renews the key (§4.1).

The timeout measures the client, not the person. An open Console holds streams, so it
never times out. When a client is gone and comes back, a Driver or script logs in again
with its key, and a Console user logs in by hand.

The Core tells a client when a person ended its session, because that end needs a
different answer. A client logs in again after an idle timeout. After a revocation, only
a person can log in again with a password, or the revocation would undo itself. An API
key logs in again after both, because it works until someone deletes it: to stop a rack
or a script, delete its key.

A revocation deletes the session and writes an ended session: its key, the hash of its
token, the reason (`revoked` or `password_changed`), and the time. A request with the
old token gets `sy.auth.invalid_token.session_revoked` or
`sy.auth.invalid_token.password_changed`. An older client reads both as
`sy.auth.invalid_token`, and logs in again as before. The sweep deletes an ended session
after one idle timeout. A client that was away for longer gets a plain
`sy.auth.invalid_token`, and logs in again if its credentials still work.

Every other end writes no ended session, so the old token gets a plain
`sy.auth.invalid_token`. These are a logout, the session that a caller replaces when it
sets its own password, an expired key, a method that `auth-methods` no longer accepts,
the disable of a user, and the delete of a user or a rack. The client asked for the
first two, and a new login with the same credential fails after the others.

An idle timeout writes none either. The first request after it gets
`sy.auth.expired_token` and deletes the session, and each later one gets a plain
`sy.auth.invalid_token`. When the sweep deletes the idle session first, every request
gets the plain error.

A session has no absolute lifetime of its own. So it can live forever, a stolen token
works while someone uses it, a person disabled at the provider keeps access until their
session is revoked or goes idle, and the
[NIST SP 800-63B](https://pages.nist.gov/800-63-4/sp800-63b.html) limits of 24 hours at
AAL2 and 12 at AAL3 are not met. A laptop left open is protected by its operating system
lock, and offboarding must disable or delete the Synnax user.

### 4.5 Streams

A stream opens with a session token, like any request, and the middleware checks it
once. The stream then watches its session and closes with an authentication error when
the session ends (§4.4). Nothing else closes it.

### 4.6 Accepted methods

The `auth-methods` start setting lists the methods the Core accepts. Default: all.

- A method that is off is refused at login and at credential creation. Its credentials
  stay and work again when it is turned on.
- `api_key` can be off, but racks have no other method. A Core with `api_key` off and
  the embedded Driver on refuses to start.
- The root user gets no exception.

### 4.7 The root user

The root user is the one user whose password the Core start settings own.

- It is a normal user record with `root_user` set, and can hold an API key or a provider
  link like anyone else.
- There is no default password. When the settings give none, a new Core makes a random
  one and writes it to the `root-password` file in its data directory, which only the
  user that runs the Core can read. The last line of the first start names the file. A
  Core in memory prints the password to standard error. Later starts keep the stored
  password.
- When the settings give a password, each start resets the root password to it
  (`core/pkg/service/user/root.go:33`). The API refuses to change, disable, or delete
  it.
- It exists for first access and recovery: anyone who can restart the Core can get in.
  It keeps the Owner role and cannot be deleted.

To run with passwords off: start with `password` on, log in as root, give Owner to a
provider user, and restart with `password` off. Recovery from a broken provider setup
works the same way.

### 4.8 Racks and the Driver

A Driver logs in as its rack with an API key. The session tells it which rack it is, so
it no longer stores a rack key.

- **`synnax-driver login`** asks for a host, username, and password, as today. It uses
  them once to log in, create the rack, and create its key. It saves only the key.
- **The Console** can create a rack and its key, for automated installs.
- **The embedded Driver** has one standing key. The Core creates it with the embedded
  rack, saves it in an owner-only file in its data directory, and reuses it at every
  start, making a new one only when the saved key is missing or refused.

A Driver that loses its key needs a person to run the login command again.

The built-in Host role (`core/pkg/service/access/rbac/builtin/builtin.go:111`) is
renamed to Driver, and the Core assigns it to each rack at creation. The role loses rack
create and delete. Limiting it to its own rack needs a policy per rack, which is access
control work.

### 4.9 User and rack schemas

```
User struct {
    key       Key
    name      string
    root_user bool = false
}
```

`username` moves to the password record, and the user endpoint does not return it. The
endpoint still finds users by username. `name` replaces `first_name` and `last_name`.
The migration joins the two and falls back to the username when both are empty. The rack
schema does not change.

### 4.10 API and clients

| Endpoint                           | Token | Purpose                                                           |
| ---------------------------------- | ----- | ----------------------------------------------------------------- |
| `auth/methods`                     | No    | Accepted methods, and each provider's login address and client ID |
| `auth/session/create`              | No    | Log in with a proof                                               |
| `auth/session/renew`               | Yes   | Report activity                                                   |
| `auth/session/retrieve`            | Yes   | List sessions                                                     |
| `auth/session/delete`              | Yes   | Log out or revoke                                                 |
| `auth/password/create`             | Yes   | Give a user its first password                                    |
| `auth/password/retrieve`           | Yes   | List usernames by user or username                                |
| `auth/password/dispatch`           | Yes   | Change a username                                                 |
| `auth/password/set`                | Yes   | Change a password                                                 |
| `auth/api-key/create`              | Yes   | Create an API key, returned once                                  |
| `auth/api-key/retrieve`            | Yes   | List API keys                                                     |
| `auth/api-key/delete`              | Yes   | Delete API keys                                                   |
| `auth/api-key/rotate`              | Yes   | Give the caller's API key a new secret                            |
| `auth/oidc/link`                   | Yes   | Link a provider account to the caller                             |
| `auth/oidc/retrieve`               | Yes   | List provider links                                               |
| `auth/oidc/unlink`                 | Yes   | Remove a provider link                                            |
| `auth/oidc/invite/create`          | Yes   | Invite a user, code returned once                                 |
| `auth/oidc/invite/retrieve`        | Yes   | List live invites                                                 |
| `auth/oidc/invite/delete`          | Yes   | Revoke invites                                                    |
| `auth/oidc/invite/redeem`          | No    | Link a provider account with an invite, and log in                |
| `auth/oidc/invite/redeem-password` | No    | Set a first password with an invite, and log in                   |

These replace `auth/login`, `auth/change-password`, and `user/change-username`. Changing
your own password needs the current one. Setting another user's needs permission.

A client takes one proof when it is built. Giving both is a validation error, except in
C++, where the key wins.

```ts
new Synnax({ host: "core.example.com", port: 9090, username: "jane", password: "..." });
new Synnax({ host: "core.example.com", port: 9090, apiKey: "syk_..." });
```

```python
sy.Synnax(host="core.example.com", port=9090, username="jane", password="...")
sy.Synnax(host="core.example.com", port=9090, api_key="syk_...")
sy.Synnax()  # the key that `sy login` saved to the keyring
```

```cpp
synnax::Synnax(synnax::Config{.host = "core.example.com", .api_key = "syk_..."});
```

Both make the same login call on the first request:

```json
{ "proof": { "method": "password", "username": "jane", "password": "..." } }
{ "proof": { "method": "api_key", "key": "syk_..." } }
```

The response holds the token and the subject. A client exposes the subject, and a user
record only when the subject is a user.

- **Client libraries** hold the proof in memory, log in again when a session ends as
  §4.4 allows, and delete their session when the client closes.
- **The desktop Console** keeps the token in the keychain and sends it in the
  `Authorization` header.
- **The browser Console** never sees the token. The Core sets it in a cookie that
  scripts cannot read, and the middleware accepts the header or the cookie, which also
  takes the token out of the WebSocket URL. The Core ignores a token in any URL.
- **Both Consoles** go to the login page when a session is dead, and gain a credentials
  list on user and rack pages.
- **Removing a Core** from the desktop Console deletes the saved token and ends its
  session on the Core. A Core that does not answer does not stop the removal.

### 4.11 What each component saves

| Component        | Saves                                                               | Where                                            |
| ---------------- | ------------------------------------------------------------------- | ------------------------------------------------ |
| Core             | Hashes of passwords, keys, and tokens                               | Database                                         |
| Core             | Root password, plain text                                           | Start flag, environment variable, or config file |
| Core             | First root password, plain text, when the settings give none        | Owner-only file in the Core data directory       |
| Core             | Provider client secret, plain text, when required                   | Config file                                      |
| Core             | API key of the embedded Driver                                      | Owner-only file in the Core data directory       |
| Driver           | API key of its rack                                                 | Owner-only state file                            |
| Console, desktop | Session token                                                       | Operating system keychain                        |
| Console, browser | Session token                                                       | A cookie scripts cannot read                     |
| Python CLI       | API key                                                             | Operating system keyring                         |
| Client libraries | Nothing                                                             |                                                  |
| Synnax Desktop   | API key for scripts (RFC 0097), and the login of the Synnax account | Operating system keychain                        |

The launch password of Synnax Desktop goes to its Core in an environment variable.

A root password given as a flag shows in the process list. The docs recommend the
environment variable or a config file only the Core's user can read.

### 4.12 Configuration changes

**Core**

| Setting                | Change                                    |
| ---------------------- | ----------------------------------------- |
| `username`             | Unchanged. Default: `synnax`              |
| `password`             | No default. A new Core makes a random one |
| `auth-methods`         | New. Default: all                         |
| `fips`                 | New. Default: false                       |
| `session-idle-timeout` | New. Default: 7 days                      |
| `api-key-max-lifetime` | New. No limit unless set                  |
| `oidc-providers`       | New. Config file only                     |

**Driver** (config file, `SYNNAX_DRIVER_` environment variables, and state file)

| Setting                                      | Change     |
| -------------------------------------------- | ---------- |
| `connection.username`, `connection.password` | Removed    |
| `connection.api_key`                         | New        |
| `remote_info.rack_key`                       | Removed    |
| State file permissions                       | Owner-only |

The config file the Core writes for the embedded Driver changes the same way.

**Client libraries**

| Library                            | Change                                                                         |
| ---------------------------------- | ------------------------------------------------------------------------------ |
| TypeScript `synnaxParamsZ`         | Adds `apiKey`. `username` and `password` become optional                       |
| Python `Synnax(...)` and `Options` | Adds `api_key`                                                                 |
| Python `sy login`                  | Creates an API key and saves it to the keyring, in place of the password       |
| C++ `synnax::Config`               | Adds `api_key`. `username` keeps its `synnax` default, and `password` has none |
| C interface `synnax_client_open`   | Gains an API key parameter, for LabVIEW                                        |

**Console**

| Setting                       | Change                                        |
| ----------------------------- | --------------------------------------------- |
| Saved Core record, `password` | Removed                                       |
| Session token                 | New. Keychain on desktop, cookie in a browser |

**Synnax Desktop**: No change.

### 4.13 Does it extend?

- **A service account**: One row in the subject map. The authentication service does not
  change.
- **A certificate**: A smart card without a provider adds one package with a table and
  an authenticator, and one `Proof` variant. It also needs the Core to request client
  certificates, which RFC 0045 §4.6 deferred.

## 5 What this RFC does not cover

- Roles, policies, and scoped API keys.
- Mapping a provider's `groups` claim to roles.
- The audit log.
- Smart cards without a provider, SAML, and LDAP.
- Second factors. One-time codes can be phished, and passkeys do not work on a Core
  reached by IP address or with an untrusted certificate. A site with strict rules
  requires the factor at its OpenID Connect provider and leaves `password` out of
  `auth-methods` (§4.6). API keys, those of users included, have no second factor.
- A Console screen lock after a person is inactive.
- FIPS mode beyond password hashing, which RFC 0133 covers.

## 6 Implementation phases

Each phase is one pull request into `main`.

- **Phase 1: Passwords.** The `Authenticator` interface, the password package, the
  migration from `SecureCredentials`, tagged hashes, and `fips`.
- **Phase 2: Sessions.** The session table, `Login`, `Authenticate`, `Logout`, the idle
  sweep, and the middleware. Deletes the `token` package.
- **Phase 3: Streams.** Close when their session ends, and count as activity.
- **Phase 4: Clients.** Session endpoints, and login, renewal, and logout in the three
  client libraries.
- **Phase 5: Console sessions.** Keychain, cookie, no saved password, and logout.
- **Phase 6: API keys.** The authenticator, the key endpoints, and client bindings.
- **Phase 7: Racks.** The Driver role, enrollment in `synnax-driver login`, and the
  embedded Driver key.
- **Phase 8: Console credentials.** The credentials list on user and rack pages.
- **Phase 9: Accepted methods.** `auth-methods`, `auth/methods`, and the login page.
- **Phase 10: OpenID Connect.** Provider settings, the authenticator, the Console login
  flow, and first-login users.
- **Phase 11: User record.** Moves `username` off the user record and merges the name
  fields.
- **Phase 12: Cleanup.** Removes the old login endpoint.

### 6.0 Compatibility

- Phase 1 migrates every stored credential. Nobody resets a password.
- Every existing token stops working at Phase 2. Clients log in again without help.
- The old `auth/login` endpoint keeps working for one stable release.
- No Driver config needs a manual edit. At its first start after the upgrade, a Driver
  with a username and password logs in once, creates an API key for the rack it already
  has, and saves the key to its state file. A key in the state file wins over a username
  and password, so a password left in a config file or environment variable is ignored,
  with a warning.
- The Console deletes its saved password after the first login with it succeeds. The
  Python CLI does the same, and creates and saves an API key in that step.
