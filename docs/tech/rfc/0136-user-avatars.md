# 136 User avatars

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-21
- **Related**: [RFC 0073 - Authentication](0073-authentication.md)

Plan review: 2026-12-21, the shape holds with fixes in place (a `subject` in place of a
user key, a hand-written link reference, delete checks, the invite login, and tighter
download rules).

## 0 Summary

A user gets a picture. A person uploads one in Settings, or the Core copies it from the
OpenID Connect provider they log in through. A person's own choice always beats the
provider's picture, and a person with no picture shows their initials. The picture is
its own record that points at its user. The top bar shows the logged-in user's avatar
beside the connection status, each with its own menu, and the login screens take the
same look.

## 1 Motivation

The Console shows a person only as text: in the top bar, in Settings, and in the Users
table. On a shared control room computer, an operator who sits down must read a name to
learn whose session is open, and an action under the wrong login is recorded against the
wrong person. An administrator who scans a list of users reads every line.

The Core badge also holds two unrelated things in one menu: who is logged in, and which
Core they are connected to.

## 2 Principles

1. **The person decides**: Nothing the provider sends replaces an upload or a removal.
2. **A picture never delays or fails a login**: The Core fetches it after the login.
3. **The Core trusts no image bytes**: It decodes and writes again every picture that it
   stores.
4. **No new outside request from the Console**: The Console loads pictures only from the
   Core, so its content security policy (`core/pkg/console/console.go:285`) stays as it
   is.

## 3 Design

### 3.0 The avatar record

A new schema, `schemas/synnax/avatar.oracle`, holds one stored type. Its shape lives in
`schemas/synnax/versions/avatar/v0.oracle`, as for every stored type.

```text
Avatar union on source Source extends Base { key, subject resource.ID }
    uploaded { image bytes }
    provider { image bytes, link oidc.LinkKey }
    removed  {}
```

- `subject` is a place link that cascades, the same as `subject` on a password
  (`schemas/synnax/password.oracle`), so an avatar is deleted with its user. `user` is
  the only type it allows for now. A project can join later as one more type, with no
  migration of stored avatars.
- `link` is a use link that cascades, so unlinking a provider account deletes the
  picture that came from it. A provider link has no resource type, and Oracle refuses a
  `@ref` to such a record (`refTables` in `oracle/plugin/go/query/ref.go`). So the
  avatar package registers this reference by hand with `gorp.NewKeyReference`, as
  `core/pkg/service/certificate/reference.go` does. The channel that announces changed
  links (`core/pkg/service/signals/references.go`) leaves provider links out.
- A subject holds at most one avatar. The writer replaces the one that exists, as the
  password writer does (`core/pkg/service/auth/password/writer.go`).
- `removed` records that the person wants initials. No record means that the person made
  no choice and no provider sent a picture.

The record names no user outside `subject`, so its package is `core/pkg/service/avatar`,
not a part of the user package.

The user record does not change, so nothing migrates, and a user list carries no image
bytes. The alternative, a shared image record with a key on the user, needs a new
version of the user record and a cleanup of images that nothing points to.

### 3.1 The image

The Core stores each picture as a 256 px square JPEG. Fourteen sample photos averaged 16
kB in that form, against 78 kB as PNG.

One function in the avatar package makes this form for uploads and provider pictures. It
reads the size before it decodes, refuses an image over 4096 px on a side, accepts JPEG,
PNG, GIF, and WebP, cuts the largest centered square, and encodes it. SVG is refused.
The new file holds no metadata, such as the place where a photo was taken. The standard
library cannot scale an image or read WebP, so the Core gains `golang.org/x/image`.

A 4096 px square takes up to about 400 MB while it decodes (a progressive CMYK JPEG), so
the package decodes one image at a time. An upload decodes before its write transaction
opens (`bind.WritePrepared`), so it never holds the write lock.

### 3.2 Access

The avatar table joins `HeldTables` (`core/pkg/api/auth/auth.go:34`), the records that a
user holds. The existing rules then apply with no new policy:

| Caller                              | Read | Change              |
| ----------------------------------- | ---- | ------------------- |
| The user                            | Yes  | Yes                 |
| Can retrieve the user               | Yes  | No                  |
| Can create, update, or delete users | Yes  | The matching change |

For another person's avatar, a first picture or removal needs `create` on that user, a
replacement needs `update`, and a reset needs `delete`. Of the built-in roles, only
Owner has these, so an Owner can remove an unsuitable picture.

The rules read the owner from the one place link of the record, so they hold for any
type that `subject` allows. The background write of a provider picture has no caller and
does not pass through them.

### 3.3 API and clients

Four routes, which name a subject as the password routes do:

- `avatar/set` takes a subject and image bytes.
- `avatar/remove` takes a subject and stores `removed`.
- `avatar/reset` takes a subject and deletes the record.
- `avatar/retrieve` takes subjects and returns their avatars. It implements `bind.Held`,
  so a subject that the caller cannot retrieve refuses the request.

An empty subject means the caller. The TypeScript and Python clients expose the routes
as `client.avatars`.

The Console crops a file (§3.7) and shrinks it before it sends it, because a phone photo
can pass the 4 MiB limit of a unary request (`freighter/go/http/router.go`) and a
browser applies the photo's rotation, which the Go decoder ignores. Bytes cross JSON as
base64, so a script can send an image of at most about 3 MB.

A change is announced through `PublishTable` (`core/pkg/service/signals/table.go`)
without the image, to the streams that can read the subject. `SetCheck` covers a new or
changed avatar. `DeleteChecks` covers a deleted one, and reads the subject from the
links that the record held, as a calculation does
(`core/pkg/service/calculation/service.go:304`). An avatar has no resource type, so the
default check fits neither.

The client holds the cache. On a change it reads that picture again if something shows
it. A deletion carries only the avatar's key, so the client finds the subject in its
cache. So one new picture does not send its bytes to every open Console.

### 3.4 Pictures from a provider

This changes RFC 0073 §4.2, which stores only `sub` and `name` from a login and discards
every provider token in the login.

1. `Verify` (`core/pkg/service/auth/oidc/service.go:413`) also keeps the `picture` claim
   and the access token in the account that it returns, in memory only. The Console
   already asks for the `profile` scope that covers the claim.
2. After the login's transaction commits, the OIDC service gives the stored link and the
   account to a hook in its configuration, which the avatar package supplies. The
   account downloads its own picture (`DownloadPicture`), so the token never leaves the
   OIDC package, and that package stores no picture. Two paths open a session and call
   it: `Authenticate`, and `RedeemInvite` (`core/pkg/api/auth/oidc/invite.go`), which
   does not go through `Authenticate`. Linking an account in Settings is not a login, so
   its picture comes at the next login.
3. The avatar service queues the work, and its `Run` does it. The login has already
   returned. A full queue drops the work with a warning, and the next login tries again.
   The token stays in memory until the work ends, and is never stored or logged.
4. The service stops here when the user has an `uploaded` or `removed` avatar, so a
   person's own choice costs no request.
5. When the ID token has no `picture`, the account asks the provider's userinfo
   endpoint. Okta, for example, can leave the claim out of the ID token. The answer
   counts only when its `sub` equals the one in the ID token, as OpenID Connect
   requires.
6. The account downloads the picture, and the service makes the stored form. In one
   transaction the service checks again for an `uploaded` or `removed` avatar, and
   writes only when the image or the link differs. A user or link deleted in the
   meantime fails the write, and the picture is dropped.

A failure logs a warning and keeps the picture that exists. A site with no route to the
picture's host shows initials. When the userinfo endpoint answers and names no picture,
the service deletes a `provider` avatar that came from the same link. A person with two
linked providers gets the picture of the last one they logged in through.

A provider entry gains `pictures-disabled`, `false` by default, beside
`user-creation-disabled` (`core/cmd/start/cmd.go:371`). It stops new copies and keeps
the pictures already stored.

**Download rules.** `x/go/http/outbound` holds the rules in an HTTP client. A picture
URL comes from outside, and other products had security holes here: CVE-2026-23603 in
Gitea and GHSA-hq46-gw2v-q86p in Immich let one reach internal services. The rules cover
the picture and the userinfo request.

- The URL uses HTTPS. HTTP is allowed only on the issuer's own host and port.
- The dialer checks the address after the name resolves, so a name that changes its
  address cannot pass. It allows only public unicast addresses. It refuses loopback,
  private, link-local, shared (`100.64.0.0/10`), unspecified, and multicast ones, also
  when they are written as IPv6. The exact host and port of the issuer and of the
  userinfo endpoint are exempt, for a provider that runs on site.
- Behind an HTTP proxy the Core cannot see the final address, so it refuses only literal
  addresses and leaves the rest to the proxy. The proxy's own address is exempt.
- At most 3 redirects, each under the same rules, 5 MB, and 10 s in total. `UserInfo` in
  `go-oidc` reads an answer of any size, so the client that it gets sets these limits.
- The access token goes only to the userinfo endpoint's host, and never follows a
  redirect to another host.

**Providers.** Google and GitLab list `picture` among their claims. Apple sends none.
Microsoft returns one fixed address on `graph.microsoft.com`, which is also the host of
its userinfo endpoint, so the token rule covers it with no special case.

Open: Microsoft's documentation asks for a permission such as `User.Read` to read that
photo, and the Console asks only for `openid profile`. The default is no extra scope, so
a Microsoft user may show initials until they upload a picture.

### 3.5 The top bar

The Core badge (`console/src/feature/core/Badge.tsx`) becomes a pack of two outlined
buttons: the avatar, then the connection status icon. Neither shows text.

- **Account menu**: Picture, name, username, and role, then Profile, API keys, theme,
  keyboard shortcuts, and Log out.
- **Core menu**: State, address with a copy button, version, and license, then the
  Core's settings, Edit connection, and Disconnect. Disconnect ends the session, as Log
  out does.

Every avatar is a square, for a person and a project alike. A person with no picture
shows initials on a color, never a generic icon.

### 3.6 The screens before a project

- One island holds the theme toggle, the Settings gear once a person is logged in, and
  the badge at the far right. Before a login, the badge is only the status icon, with
  the Core's name and address on hover.
- The login card shows the Core's name and address. The Core list, the login form, and
  the projects share one card height. The login card grows only for login providers or
  an invite code.
- Log out returns to the header of the Projects card.
- A logout clears the saved username and display name
  (`console/src/platform/core/useLogOut.ts`), so the Core list names nobody. Two saved
  Cores at one address then look alike after a logout, unless they have different names.

### 3.7 The profile picture

Settings shows the picture with a standard outlined edit button at its corner. With no
picture, the button opens the file picker. With one, it opens a menu: Upload new picture
and Remove picture. A person with a linked provider account who uploaded or removed a
picture also sees "Use picture from provider", which calls `reset`. The Core kept no
token, so the provider's picture returns at the next login, and the entry says so.

A picked file opens a crop dialog before the upload. A square frame with the corners of
an avatar stays in place, and the person moves, zooms, and rotates the picture under it.
The dialog opens on the largest centered square, so one click accepts it. Moving the
frame over a still picture is the other common design, but there the kept part gets
smaller on screen as the person zooms in. The Core stores only the cropped square, so a
new crop starts from the file again.

## 4 What this RFC does not cover

- The control legend of a schematic. It finds a person by splitting text
  (`pluto/src/telem/control/Legend.tsx`), because a control subject carries no user key.
  That needs a wire change of its own.
- Images in schematics, which are shared documents (`docs/agents/domain-model.md`).
- Pictures for projects, racks, or roles. The record allows a project later (§3.0), but
  the access rules, the routes, and the Console offer pictures for users only.
- A company logo for the Core. It is not an avatar: it must be readable before a login,
  it can be wide or transparent, and it has no owner. It would be its own record.

## 5 Implementation phases

Three pull requests, each useful alone. Phase 1 shows initials for everyone. Phase 2
adds uploads. Phase 3 adds provider pictures.

- **Specs**: Phase 1 updates the badge, splash, logout, and login specs and the badge
  helpers in `integration/console/access.py` and `integration/console/cluster.py`. Phase
  2 tests each refused image, one avatar per subject, a subject that is not a user, the
  cascade, each line of the access table, and who receives each announcement, deletions
  included. It adds an avatar to the `HeldTables` spec. Phase 3 runs a test provider and
  pins each download rule, that a login does not wait, that an invite login copies the
  picture, that an unlink deletes it, and that an upload or a removal survives the next
  login.
- **Order**: Phase 2 has the `uploaded` and `removed` variants. The `provider` variant,
  `avatar/reset`, and "Use picture from provider" have no use before provider pictures,
  so Phase 3 adds them. A union gains a variant with no new version.
- **Compatibility**: The avatar is a new type at version 0, and no stored shape changes.
  The Console's session keeps its schema, because the fields that a logout clears are
  already optional or empty.

| Phase | Scope                                            | Touches                                                                                                                                                                           | Depends on |
| ----- | ------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Split the Core badge and restyle the login flow  | `console/src`, `lyra/src/avatar`, `integration/console`, `docs/agents/ux`                                                                                                         | -          |
| 2     | Let users upload a profile picture               | `schemas/synnax`, `core/pkg/service`, `core/pkg/api`, `core/pkg/transport`, `core/go.mod`, `client/ts`, `client/py`, `pluto/src/user`, `console/src`                              | 1          |
| 3     | Copy profile pictures from OpenID Connect logins | `schemas/synnax`, `core/pkg/service`, `core/pkg/api`, `core/pkg/transport`, `core/cmd/start`, `client/ts`, `client/py`, `console/src`, `site/docs`, `x/go/http`, `pluto/src/user` | 2          |
