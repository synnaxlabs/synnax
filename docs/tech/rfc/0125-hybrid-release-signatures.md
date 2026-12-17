# 125 Hybrid release signatures

- **Author**: Patrick Dotson
- **Date**: 2026-12-04
- **Related**: [RFC 0058 - Release workflow](0058-release-workflow.md),
  [RFC 0062 - Account and licensing](0062-account-and-licensing.md),
  [RFC 0102 - Deployment updates](0102-deployment-updates.md),
  [RFC 0133 - FIPS mode](0133-fips-mode.md)

## 0 Summary

Every release file gets a second signature, made with ML-DSA-87, next to the minisign
(Ed25519) signature it has today. A new Core and a new Console install a file only when
both signatures are valid. The minisign files do not change, so each stable release
still updates to the first release that adds the second signature.

_(Amended by [RFC 0133](0133-fips-mode.md), see §8: the Ed25519 half of a new verifier
is an Ed25519 statement, not the minisign signature.)_

## 1 Motivation

On 2026-12-02, ONCD, NSA, and CISA asked for a faster move to post-quantum cryptography.
Two paths install code with only an Ed25519 check:

- `synnax update` checks a minisign `.sig` file (`core/pkg/release/release.go:132-189`).
- The Console and Synnax Desktop updater checks the minisign `signature` field of the
  `latest.json` manifest (`tauri-plugin-updater` 2.14.1, `updater.rs:1893-1916`).

If Ed25519 breaks, an attacker can sign a false update for every install. License keys
already use ML-DSA (`core/pkg/service/license/key.go:26-66`).

## 2 Principles

1. **Both halves or nothing**: A verifier needs both signatures. It never falls back to
   one, because a fallback gives the protection of the weaker half.
2. **The old path stays the same, byte for byte**: Old verifiers read only the minisign
   files, so the new signature goes in new files and new fields.
3. **Store the shape first** (principle 10): The statement format below outlives the
   code that reads it.
4. **Friction against safety** (principle 12): A downgrade to a release that has no
   ML-DSA signature is refused, and the user installs it by hand.

## 3 Design

### 3.0 The ML-DSA statement

The ML-DSA half is a statement in the compact form of the license key
(`core/pkg/service/license/key.go:101-119`): three base64url parts with no padding.

```text
header    {"alg":"ML-DSA-87","kid":"1","typ":"synnax-release"}
payload   {"file":"synnax-v0.63.0-linux","version":"0.63.0","sha512":"<base64url>"}
signature ML-DSA-87 of "<header>.<payload>", pure mode, empty context
```

- **`file` and `version`**: The ML-DSA half binds the name and the version itself. The
  minisign trusted comment does this today, but only Ed25519 covers it. For a Core or
  Driver file, `file` is the asset name and `version` is `File.Version`. For a Console
  bundle, `file` is the asset name and `version` is the manifest `version` without its
  `v`, such as `0.63.0-2` (`publish-updater-manifest/action.yaml:69`); the Console
  compares it with `Update::version`.
- **`sha512`**: The SHA-512 hash of the file. Minisign hashes with BLAKE2b-512, so a
  break of one hash does not break both halves.
- **Pure mode, empty context**: Go `crypto/mldsa` and `aws-lc-rs` 1.19 sign whole
  messages only, and `aws-lc-rs` supports only the empty context. The `typ` field and
  the separate keys keep a release statement apart from a license key.

A verifier skips a statement whose `kid` it does not trust. It passes when one trusted
statement has `alg` `ML-DSA-87`, `typ` `synnax-release`, a valid signature, and the
`file`, `version`, and `sha512` of the file it downloaded.

### 3.1 Where the statement is stored

| Release file                | Minisign half (no change)    | ML-DSA half (new)                   |
| --------------------------- | ---------------------------- | ----------------------------------- |
| Core and Driver binaries    | `<name>.sig` release asset   | `<name>.mldsa` release asset        |
| Console and Desktop bundles | `signature` in `latest.json` | `ml_dsa_signature` in `latest.json` |

Both hold one statement per line, so a rotation can sign with two keys (§3.5).

The plugin ignores unknown platform fields (`ReleaseManifestPlatform`,
`updater.rs:80-87`, no `deny_unknown_fields`), so an old Console reads the new manifest.
The Core's copy of the manifest drops unknown fields
(`core/pkg/console/update.go:37-40`), so its `platform` struct gains the field.

### 3.2 The Core

`release.Download` fetches `<name>.mldsa` (cap 32 kB; a statement is about 6.5 kB) with
the `.sig` file. It hashes the body with BLAKE2b-512 and SHA-512 in one pass, then
checks both halves. `Config` gains `MLDSAKeys`, keyed by `kid`, as `license.Anchors`
does. A missing `.mldsa` file fails with `ErrSignature` and says that the release
predates ML-DSA signatures.

### 3.3 The Console and Synnax Desktop

The plugin has no verification hook. Its config takes one minisign `pubkey` and
`requireSignedVersion` (`config.rs:106-150`). `Update::download` and `Update::install`
always run the private `verify_signature` with that key (`updater.rs:819-931`). The
`Update` exposes `raw_json`, `download_url`, and `version`.

So two Rust commands replace the plugin's download and install commands:

- `updater_download` takes the update `rid` and the progress channel. It calls
  `Update::download` (the minisign check), then checks the ML-DSA half with `aws-lc-rs`
  `signature::ML_DSA_87`. Only then does it keep the bytes, as a verified resource.
- `updater_install` takes that resource and calls `Update::install`.

`Updater.tsx:176-177` keeps its two steps, so `installMiddleware`, which stops the
embedded Core of Synnax Desktop (`console/src/feature/embedded/install.ts:19-27`), still
wraps only the install. The ML-DSA half comes from the platform entries whose minisign
`signature` equals `Update::signature`. Entries that share a file share its statement.
The Linux placeholder has no bundle, so it gets no statement. A lookup by `url` was
rejected: the placeholder and `darwin-aarch64` share a URL
(`publish-updater-manifest/action.yaml:80-85`). The capabilities keep only
`updater:allow-check` (`console/src-tauri/capabilities/migrated.json:63-65`), so the
webview cannot install past the ML-DSA check.

### 3.4 Upgrade from each stable release

| From                      | To                    | Check                                   | Result  |
| ------------------------- | --------------------- | --------------------------------------- | ------- |
| Core 0.62 `synnax update` | First hybrid release  | `.sig` only (`core/v0.62.0` release.go) | Passes  |
| Console or Desktop 0.62   | First hybrid release  | Plugin minisign only                    | Passes  |
| Hybrid Core or Console    | Later release         | Both halves                             | Passes  |
| Hybrid Core or Console    | Release before hybrid | No ML-DSA half                          | Refused |

The last row is a downgrade to an older minor (RFC 0102 §3.3). The root `AGENTS.md`
upgrade rule lets an older minor fail with a newer one. When the Core is older than the
first hybrid release, `find` (`console/src/platform/version/check.ts:94-107`) returns
`blocked` before any check, over TLS or not, and names the Console version to install by
hand. `synnax update` fails as §3.2 says. Signing (phase 2) ships before any verifier,
so every candidate of the first hybrid release has both halves.

### 3.5 Keys and signing

- **Ed25519 half**: The key (`7B5E66A4F279E515`) does not change. `TAURI_PRIVATE_KEY`
  and `TAURI_KEY_PASSWORD` are in the `release-signing` environment. The key is only in
  the sign jobs of `release.yaml` (`sign-console`, `sign-driver`, `sign-core`, and
  `sign-desktop`), which build nothing. `tauri build` fails with no key, so a signed
  Tauri build signs with a throwaway key, and the sign jobs sign the bundles again. CI,
  nightly, and integration runs build unsigned and never get the key.
- **ML-DSA half**: A new ML-DSA-87 key. Its seed is 32 random bytes in base64, which the
  owner makes on a trusted computer (`openssl rand -base64 32`) and stores in the secret
  `RELEASE_ML_DSA_KEY` of the `release-signing` environment, open only to `main` and
  `release/*`. Only the ML-DSA signing jobs get it. It never goes in a shell history or
  log. The owner gets the public key from the seed with
  `openssl pkey -pubout -outform DER`, after wrapping the seed in a seed-only PKCS #8
  key; its last 2592 bytes are the raw key that `crypto/mldsa` reads.
- **Signing tool**: `core/cmd/release/sign`, a `main` package like
  `core/cmd/surface/dump`, with `release.Sign` beside the verifier, as `license.Sign`.
- **Where it signs**: A new `sign-ml-dsa` job in `build.synnax.yaml` (Core and Driver),
  and the manifest jobs of `release.yaml` that run `publish-updater-manifest` (Console
  and Desktop bundles). These jobs read only `RELEASE_ML_DSA_KEY` and run only the
  signing tool built from the checkout, so no job holds both keys. The `sign-ml-dsa` job
  downloads the binaries by exact name, so a rerun signs no `.sig` or `.mldsa` file.
  `sign-core` and `sign-driver` download by glob, so their sign step skips `*.mldsa` as
  it skips `*.sig`.
- **Environment**: A job that calls a reusable workflow cannot set `environment`. So
  each signing job sets it: the four Ed25519 sign jobs of `release.yaml` and the ML-DSA
  signing jobs. No build job runs in the environment, and `sign-ml-dsa` runs only when
  `inputs.sign_binaries` is true, so CI can call the builds from refs that the branch
  rule rejects.
- **ML-DSA rotation**: Add the new public key to both key lists in one release. From
  then on, CI signs with both keys (one statement each), so an install that skips that
  release, or a patch on an older `release/X.Y`, still checks. Stop signing with the old
  key when no supported train trusts only it. No bridge release is needed.
- **Ed25519 rotation**: The plugin takes one `pubkey`, so the SY-6241 bridge release
  stays the process.
- **Leak of one key**: The other half still protects every install. This holds only
  because no job gets both keys, and only release runs get either.

## 4 Prior art

- **IETF composite ML-DSA** (`draft-ietf-lamps-pq-composite-sigs`): Both component
  signatures must pass, over a prehash. Matches. It pairs Ed25519 with ML-DSA-65; we
  differ on purpose (§6.1).
- **TUF**: Several keys sign each role, and signed root metadata rotates keys. Differs
  on purpose: our key lists ship in the binary, and each release carries the next list.
- **OpenSSH `mlkem768x25519-sha256`** (key exchange, another domain): A hybrid that
  holds while one half holds. Matches the rule of §2.1.

## 5 Implementation phases

| Phase | Scope                                              | Touches                                                                                                             | Depends on |
| ----- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add ML-DSA release statements and the signing tool | `core/pkg/release`, `core/cmd/release`                                                                              | -          |
| 2     | Sign releases with ML-DSA                          | `.github/workflows/build.synnax.yaml`, `.github/workflows/release.yaml`, `.github/actions/publish-updater-manifest` | 1          |
| 3     | Carry the ML-DSA signature in the Core's manifest  | `core/pkg/console`                                                                                                  | -          |
| 4     | Require both signatures in `synnax update`         | `core/pkg/release`, `core/cmd/update`                                                                               | 2          |
| 5     | Require both signatures in the Console updater     | `console/src-tauri`, `console/src/platform/version`                                                                 | 2, 3       |

Before phase 2 merges, the owner makes the key and adds it to `release-signing`.
Compatibility: the first release with phases 4 and 5 is the first candidate checked by
hand from Core 0.62 (`synnax update <version>`) and from Console 0.62; §3.4 holds for
each.

## 6 Resolved decisions

1. **ML-DSA-87, not 65 or 44**: Size does not matter for a release file, and CNSA 2.0
   approves only ML-DSA-87. The Core accepts license keys signed with ML-DSA-44 or
   ML-DSA-87, and the portal moves to ML-DSA-87 after customers upgrade.
2. **Separate files, not one combined file**: A combined file would break the old
   verifiers that read `.sig`. Both halves are always required (§2.1), so a stripped
   half fails and a binding composite adds nothing.
3. **Sign a statement, not the whole file**: No library in reach does HashML-DSA, and
   pure mode needs the whole file in memory. The statement adds a second hash family.
4. **Own download and install commands, not a plugin fork**: A fork costs a rebase each
   plugin release. Upstream has no hook for a second check.
5. **No Ed25519-only fallback for old releases**: A fallback gives no post-quantum
   protection. The cost is a manual install for a downgrade past the cutover (§3.4), and
   it is accepted. Signing the shipped 0.62 Core files again was rejected: it does not
   help the Console, whose 0.62 manifests are inside 0.62 Cores.
6. **`aws-lc-rs`, not RustCrypto `ml-dsa` 0.1**: AWS-LC has the longer record. The cost
   is a C build in the Console. Not confirmed: that the Windows build needs no NASM;
   phase 5 checks it, and `ml-dsa` is the fallback.
7. **A GitHub environment secret, not a cloud KMS**: CI has no KMS link today, and a KMS
   adds a network call to each release. The trade is real: the seed can leave CI.
8. **Only release runs get a signing key**: Both keys live in `release-signing`, and
   only its sign jobs read them. CI and nightly runs build unsigned. Keeping the Ed25519
   key in every CI run was rejected: each run is one more place it can leak.
9. **A list of statements, not one**: With one `kid` per file, the release that adds a
   key becomes a bridge that every install must pass through.

## 7 Scope

The Driver self-update (RFC 0102 phase 10) is not built. When it is, it checks both
halves from the start, and its C++ library choice belongs to that phase. Apple and
Windows code signing, TLS, and license keys are other SY-7225 issues.

## 8 Amendment: Ed25519 statements

Minisign hashes with BLAKE2b, which FIPS 140-3 does not approve. So RFC 0133 §2.6
replaces the Ed25519 half that a new verifier checks.

- **Statement**: Each release also signs the statement of §3.0 with Ed25519, in the same
  compact form, with the header `{"alg":"Ed25519","kid":"1","typ":"synnax-release"}` and
  the same payload. Pure Ed25519, over `<header>.<payload>`.
- **Storage**: A `<name>.ed25519` release asset for Core and Driver binaries, and
  `ed25519_signature` in `latest.json` for Console and Desktop bundles, next to the
  ML-DSA half of §3.1. Each holds one statement per line. The Core's copy of the
  manifest keeps the field.
- **Verifiers**: The Core checks the Ed25519 and the ML-DSA statements in both modes and
  no longer reads the `.sig` file. A missing or failed half fails with `ErrSignature`,
  as §2.1 requires. A release with no Ed25519 statement is refused, as §3.4 refuses one
  with no ML-DSA statement; the user installs it by hand. The Console moves to the same
  check in RFC 0133 phase 29.
- **Key**: A new Ed25519 key, separate from the minisign key. Its seed is 32 random
  bytes in base64 in the secret `RELEASE_ED25519_KEY` of `release-signing`. Its public
  key `wgkDiRGa4D0nkhcFBL81lK7EPCUzXLSZBrn7dwtSbpU=` has key ID `1`.
- **Signing jobs**: `sign-statements` in `build.synnax.yaml` runs one leg per algorithm
  for Core and Driver binaries; each leg reads only its own key. `sign-console` and
  `sign-desktop` sign the Ed25519 statements of the bundles next to their minisign
  signatures, so they hold only Ed25519 keys. The manifest jobs still read only the
  ML-DSA key. No job holds keys of both halves, so §3.5 still holds.
- **Old Cores and Consoles**: Releases keep the `.sig` files and the minisign
  `signature` field byte for byte, so §2.2 and the upgrade table of §3.4 still hold. Old
  verifiers skip the new files and fields.
