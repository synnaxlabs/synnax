# Updater key rotation

Releases carry three signatures:

- **Minisign**: The Console and Synnax Desktop updaters trust one public key, `pubkey`
  in `console/src-tauri/tauri.conf.json`. The secrets `TAURI_PRIVATE_KEY` and
  `TAURI_KEY_PASSWORD` of the `release-signing` environment sign every Console, Desktop,
  Core, and Driver release with it. Cores before SY-7984 check the `.sig` file with this
  key too; later Cores do not read it.
- **Ed25519 statement**: `RELEASE_ED25519_KEY` signs it. The Core trusts each key in
  `release.DefaultConfig.Ed25519Keys` (`core/pkg/release/release.go`), by key ID, and
  the Console each key of `ED25519` in `console/src-tauri/src/release/statement.rs`.
- **ML-DSA-87 statement**: `RELEASE_ML_DSA_KEY` signs it. The Core trusts each key in
  `release.DefaultConfig.MLDSAKeys`, by key ID, and the Console each key of `ML_DSA` in
  the same file.

Only the signing jobs read the secrets: the builds never do.

## Rotate a statement key

A statement file holds one statement per line, so no bridge is needed.

1. Add the new public key under a new key ID to `Ed25519Keys` or `MLDSAKeys`, and to the
   Console's key list for that algorithm. Add the new seed as a second secret, and make
   the signing jobs sign with both keys, one statement each. Ship it.
2. Stop signing with the old key when no supported train trusts only it. Then remove the
   old key from the key lists and the old secret.

## Rotate the minisign key

An installed Console rejects an update that its own key cannot verify. So a new key must
first ship in a release that the old key signs. That release is the bridge.

Do the steps in order. Do not start a release that this list does not name until step 4
is done.

1. Make sure a Core from SY-7984 or later has shipped in a stable release, since it does
   not check the minisign key.
2. Merge the change of `pubkey` in `tauri.conf.json` to `main` just before the next
   stable minor. Dispatch that minor with `prerelease` off. No release candidate ships
   from `main` between the merge and this release.
3. Ship the change in the highest stable Desktop, so that every Desktop install updates
   to it. A Desktop minor in the release run of step 2 does this. If that run has no
   Desktop minor, cherry-pick the change onto the newest `release/desktop-X.Y` branch,
   and release a stable Desktop patch from it with `prerelease` off.
4. After the releases of steps 2 and 3 publish, set `TAURI_PRIVATE_KEY` and
   `TAURI_KEY_PASSWORD` of the `release-signing` environment to the new key.

## What breaks

- A release candidate that carries the new key, before step 4, strands the `next`
  channel. A stable release signed with the old key after a candidate that trusts only
  the new key is rejected.
- A release from a branch without the bridge, after step 4, cannot reach the installs of
  that branch. The older Console trains get no bridge, so their users reinstall from the
  download page to get updates. Desktop needs no bridge per train: every Desktop install
  updates to the highest stable Desktop on any train, so it reaches the bridge of
  step 3.
- A Console from before step 2 trusts only the old key, however it was installed. Its
  update source offers one Console: the Console that its connected Core embeds, or the
  highest stable Console on the docs site. So the Console can update to the bridge while
  that source offers it: until its Core moves past the step 2 release, or until a higher
  stable Console publishes after step 4. After that, its user reinstalls from the
  download page.
- A Console offers the Console of an older Core's minor as a downgrade when it connects
  to that Core over TLS. Before step 4 the old key signs that downgrade, so a Console
  from step 2 or later rejects it, and the user installs it by hand. After step 4 a
  downgrade signed with the new key installs, but the Console it installs is one of the
  Consoles in the item above.
- A Core before SY-7984 checks the `.sig` file with the old key. It must update to a
  Core from step 1 or later before step 4, or be updated by hand.
