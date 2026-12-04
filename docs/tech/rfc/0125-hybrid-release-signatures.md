# 125 Hybrid release signatures

- **Author**: Patrick Dotson
- **Date**: 2026-12-04
- **Related**: [RFC 0058 - Release workflow](0058-release-workflow.md),
  [RFC 0062 - Account and licensing](0062-account-and-licensing.md),
  [RFC 0102 - Deployment updates](0102-deployment-updates.md)

## 0 Summary

Every release file gets a second signature, made with ML-DSA-87, next to the minisign
(Ed25519) signature it has today. A new Core and a new Console install a file only when
both signatures are valid. The minisign files do not change, so each stable release
still updates to the first release that adds the second signature.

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
  minisign trusted comment does this today, but only Ed25519 covers it.
- **`sha512`**: The SHA-512 hash of the file. Minisign hashes with BLAKE2b-512, so a
  break of one hash does not break both halves.
- **Pure mode, empty context**: Go `crypto/mldsa` and `aws-lc-rs` 1.19 sign whole
  messages only, and `aws-lc-rs` supports only the empty context. The `typ` field and
  the separate keys keep a release statement apart from a license key.

A verifier rejects a statement when `alg` is not `ML-DSA-87`, `typ` is not
`synnax-release`, `kid` is not a trusted key, or `file`, `version`, or `sha512` do not
match the file it downloaded.

### 3.1 Where the statement is stored

| Release file                | Minisign half (no change)    | ML-DSA half (new)                   |
| --------------------------- | ---------------------------- | ----------------------------------- |
| Core and Driver binaries    | `<name>.sig` release asset   | `<name>.mldsa` release asset        |
| Console and Desktop bundles | `signature` in `latest.json` | `ml_dsa_signature` in `latest.json` |

The plugin ignores unknown platform fields (`ReleaseManifestPlatform`,
`updater.rs:80-87`, no `deny_unknown_fields`), so an old Console reads the new manifest.
The Core's copy of the manifest drops unknown fields
(`core/pkg/console/update.go:37-40`), so its `platform` struct gains the field.

### 3.2 The Core

`release.Download` fetches `<name>.mldsa` (cap 16 kB; the statement is about 6.5 kB)
with the `.sig` file. It hashes the body with BLAKE2b-512 and SHA-512 in one pass, then
checks both halves. `Config` gains `MLDSAKeys`, keyed by `kid`, as `license.Anchors`
does. A missing `.mldsa` file fails with `ErrSignature` and says that the release
predates ML-DSA signatures.

### 3.3 The Console and Synnax Desktop

The plugin has no verification hook. Its config takes one minisign `pubkey` and
`requireSignedVersion` (`config.rs:106-150`). `Update::download` and `Update::install`
always run the private `verify_signature` with that key (`updater.rs:819-931`). The
`Update` exposes `raw_json`, `download_url`, and `version`.

So a new Rust command, `updater_install`, replaces the plugin's download and install
commands. It takes the update by its `rid`, calls `Update::download` (the minisign
check), finds the platform entry whose `url` is `download_url`, checks its
`ml_dsa_signature` with `aws-lc-rs` `signature::ML_DSA_87`, and then calls
`Update::install`. `Updater.tsx:176-177` calls the command. The capabilities keep only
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
upgrade rule lets an older minor fail with a newer one. The Console shows its `blocked`
status and names the version to install by hand. Signing (phase 2) ships before any
verifier, so every candidate of the first hybrid release has both halves.

### 3.5 Keys and signing

- **Ed25519 half**: The key (`7B5E66A4F279E515`) does not change. It signs in
  `build.synnax.yaml:1192-1205` and `build.tauri.yaml:343-344`. Today `ci.yaml:1192` and
  `nightly.yaml:56` pass `TAURI_PRIVATE_KEY` to every CI and nightly run. Phase 2 moves
  it and `TAURI_KEY_PASSWORD` to the `release-signing` environment, and those runs build
  unsigned.
- **ML-DSA half**: A new ML-DSA-87 key. The owner makes the 32-byte seed with the
  signing tool on a trusted computer and stores it in the secret `RELEASE_ML_DSA_KEY` of
  a new `release-signing` environment, open only to `main` and `release/*`. Only the
  signing jobs of `release.yaml` get it. It never goes in a shell history or log.
- **Signing tool**: `core/cmd/release/sign`, a `main` package like
  `core/cmd/surface/dump`, with `release.Sign` beside the verifier, as `license.Sign`.
- **Where it signs**: The `sign` job of `build.synnax.yaml` (Core and Driver) and the
  `publish-updater-manifest` action (Console and Desktop bundles).
- **ML-DSA rotation**: Add the new public key to both key lists in one release. After
  that release is stable, switch the secret. Drop the old key one minor later. No bridge
  release is needed, because both verifiers hold a list.
- **Ed25519 rotation**: The plugin takes one `pubkey`, so the SY-6241 bridge release
  stays the process.
- **Leak of one key**: The other half still protects every install. This holds only
  while the two keys stay in separate secrets, and only release runs get either.

## 4 Prior art

- **IETF composite ML-DSA** (`draft-ietf-lamps-pq-composite-sigs`): Both component
  signatures must pass, over a prehash. Matches. It pairs Ed25519 with ML-DSA-65; we
  differ on purpose (§6.1).
- **TUF**: Several keys sign each role, and signed root metadata rotates keys. Differs
  on purpose: our key lists ship in the binary, and each release carries the next list.
- **OpenSSH `mlkem768x25519-sha256`** (key exchange, another domain): A hybrid that
  holds while one half holds. Matches the rule of §2.1.

## 5 Implementation phases

| Phase | Scope                                              | Touches                                                                                                                                                                                                                  | Depends on |
| ----- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1     | Add ML-DSA release statements and the signing tool | `core/pkg/release`, `core/cmd/release`                                                                                                                                                                                   | -          |
| 2     | Sign with ML-DSA and keep signing keys to releases | `.github/workflows/build.synnax.yaml`, `.github/workflows/build.tauri.yaml`, `.github/workflows/release.yaml`, `.github/workflows/ci.yaml`, `.github/workflows/nightly.yaml`, `.github/actions/publish-updater-manifest` | 1          |
| 3     | Carry the ML-DSA signature in the Core's manifest  | `core/pkg/console`                                                                                                                                                                                                       | -          |
| 4     | Require both signatures in `synnax update`         | `core/pkg/release`, `core/cmd/update`                                                                                                                                                                                    | 2          |
| 5     | Require both signatures in the Console updater     | `console/src-tauri`, `console/src/platform/version`                                                                                                                                                                      | 2, 3       |

Before phase 2 merges, the owner makes the key and the `release-signing` environment.
Compatibility: the first release with phases 4 and 5 is the first candidate checked by
hand from Core 0.62 (`synnax update --to`) and from Console 0.62; §3.4 holds for each.

## 6 Resolved decisions

1. **ML-DSA-87, not 65 or 44**: Size does not matter for a release file, and CNSA 2.0
   approves only ML-DSA-87. License keys use ML-DSA-44 because users type them.
2. **Separate files, not one combined file**: A combined file would break the old
   verifiers that read `.sig`. Both halves are always required (§2.1), so a stripped
   half fails and a binding composite adds nothing.
3. **Sign a statement, not the whole file**: No library in reach does HashML-DSA, and
   pure mode needs the whole file in memory. The statement adds a second hash family.
4. **Own install command, not a plugin fork**: A fork costs a rebase each plugin
   release. Upstream has no hook for a second check.
5. **No Ed25519-only fallback for old releases**: A fallback gives no post-quantum
   protection. The cost is a manual install for a downgrade past the cutover (§3.4), and
   it is accepted. Signing the shipped 0.62 Core files again was rejected: it does not
   help the Console, whose 0.62 manifests are inside 0.62 Cores.
6. **`aws-lc-rs`, not RustCrypto `ml-dsa` 0.1**: AWS-LC has the longer record. The cost
   is a C build in the Console. Not confirmed: that the Windows build needs no NASM;
   phase 5 checks it, and `ml-dsa` is the fallback.
7. **A GitHub environment secret, not a cloud KMS**: CI has no KMS link today, and a KMS
   adds a network call to each release. The trade is real: the seed can leave CI.
8. **Only release runs get a signing key**: Both keys live in `release-signing`, and CI
   and nightly runs build unsigned. Keeping the Ed25519 key in every CI run was
   rejected: each run is one more place it can leak.

## 7 Scope

The Driver self-update (RFC 0102 phase 10) is not built. When it is, it checks both
halves from the start, and its C++ library choice belongs to that phase. Apple and
Windows code signing, TLS, and license keys are other SY-7225 issues.
