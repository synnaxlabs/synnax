# 133 FIPS mode

- **Author**: Patrick Dotson
- **Date**: 2026-12-15
- **Related**: [RFC 0073 - Authentication](0073-authentication.md),
  [RFC 0062 - Account and licensing](0062-account-and-licensing.md),
  [RFC 0101 - Secrets and certificates](0101-secrets-and-certificates.md),
  [RFC 0125 - Hybrid release signatures](0125-hybrid-release-signatures.md)

## 0 Summary

In FIPS mode, the Core, the Driver, and the Console app do all their cryptography with
modules that NIST validated under FIPS 140-3. Every customer gets the same programs.
`--fips` turns the mode on, and so does an operating system in FIPS mode.
`--key-exchange=cnsa2` works in both modes.

The Core uses the Go Cryptographic Module v1.26.0 (certificate 5581). The Driver moves
from BoringSSL and Mbed TLS to OpenSSL, and uses the OpenSSL FIPS provider 3.5.9
(certificate 5586). The desktop Console uses the same one. Once a certificate covers Red
Hat's module on Red Hat Enterprise Linux 10, an operator can select that module for the
Driver there (§2.7).

## 1 Motivation

Federal agencies, and contractors that hold controlled information, must use validated
modules. The Application Security and Development STIG makes any other module a finding
(V-222572). Today no build uses one:

- `--fips` changes only the password hash
  (`core/pkg/service/auth/password/hash.go:277`), and locks out each user whose password
  is stored as Argon2id.
- `cnsa2` refuses to start in Go's FIPS mode (`core/pkg/security/cipher_suite.go:44`).

## 2 Design

### 2.0 One program with a switch

Vault, Teleport, and CockroachDB ship a separate FIPS build. Synnax does not: it would
double the release files and leave FIPS bugs to FIPS customers. No STIG rule that we
found asks for a separate build. When the normal mode can use the approved algorithm, it
does. Both modes refuse TLS with X25519 alone, ChaCha20, and RSA keys under 2048 bits:
real clients also offer P-256 and AES-GCM, and pay at most one more round trip. The
modes differ only here:

| Item                                   | Normal mode   | FIPS mode        |
| -------------------------------------- | ------------- | ---------------- |
| Argon2id and bcrypt password hashes    | checked (\*)  | refused          |
| License keys with Argon2id fingerprint | accepted (\*) | refused          |
| OPC UA `Basic256` and `Basic128Rsa15`  | accepted      | refused          |
| HTTP Digest login with MD5             | accepted      | refused          |
| Driver on NI Linux Real-Time           | runs          | refuses to start |

(\*) Until two minor releases after phase 3. Then the normal mode refuses them too, and
an administrator resets each password that did not convert. Old devices need the last
three rows, and no validated module was tested on NI Linux Real-Time.

Plain protocols, such as Modbus and OPC UA with no security, use no cryptography and
work in both modes. SHA-1 stays in certificate thumbprints, version 5 UUIDs, and the
WebSocket upgrade, where it protects nothing.

### 2.1 How FIPS mode turns on

| System FIPS mode | `--fips`       | Result           |
| ---------------- | -------------- | ---------------- |
| on               | not set, true  | FIPS mode        |
| on               | false          | Refuses to start |
| off              | true           | FIPS mode        |
| off              | not set, false | Normal mode      |

System FIPS mode is `/proc/sys/crypto/fips_enabled` on Linux and
`FIPSAlgorithmPolicy\Enabled` in the Windows registry. The Core, and a Driver that runs
alone, follow this table. The embedded Driver gets the mode from the Core.

A `false` from a flag, an environment variable, or a config file counts as set.
`synnax service install` writes every default to the file
(`core/cmd/service/config.go`), so it changes:

- **Install**: It writes `fips` only when the operator gives the flag. Otherwise the
  line stays out, so the Core follows the system's FIPS mode when it changes later. It
  also writes `config-version: 2`.
- **Older installs**: A service config file with no `config-version` comes from an older
  install, which wrote `fips: false` whether or not anyone chose it. In that file,
  `false` counts as not set, and the Core logs that the line can go. The Core reads only
  the file, so this works before the second start, on a file that the Core cannot write.
  A `false` in any other config file counts as set.

Go reads its FIPS setting before `main`, so the Core starts itself again with
`fips140=on` in `GODEBUG`. It does this before it opens logs, the data folder, or a
socket. If the second start is not in FIPS mode, the Core exits.

- **Linux and macOS**: `exec` keeps the process ID, so containers and systemd see one
  process.
- **Windows**: There is no `exec`. The first process stays as a parent that holds the
  service and passes on standard input, stop requests, and the exit code. A job object
  stops the child when the parent dies. This has not run on Windows yet.

### 2.2 The Core's module

Every Core build sets `GOFIPS140=v1.26.0`, and `//go:debug fips140=off` keeps the normal
mode as the default. The alias `certified` selects v1.0.0 in Go 1.27, which has no
ML-DSA. Go 1.27.5 is the first 1.27 release with the validated v1.26.0.

In a spike on macOS, the normal mode gained 23 kB and no significant change in AES-GCM
or handshake time. FIPS mode starts about 60 ms later, and a `SecP384r1MLKEM1024`
handshake takes 14% longer. The module runs its self-tests only in FIPS mode.

Specs run with `fips140=on`. Go's stricter `fips140=only` is a testing tool that panics
on the SHA-1 of a WebSocket upgrade and does not see `golang.org/x/crypto`. A lint rule
limits imports of that package instead.

### 2.3 FIPS mode with CNSA 2.0

In FIPS mode, Go picks `TLS_AES_128_GCM_SHA256` first and has no setting for it. The
list is in `crypto/tls/defaults_fips140.go`, outside the module. A build overlay
replaces that file, so `cnsa2` can limit the list to `TLS_AES_256_GCM_SHA384`. In the
spike, the module's packages stayed byte-identical.

The overlay also replaces the `go:linkname` workaround of the normal mode
(`core/pkg/security/cipher_suite.go:26`). A build tag marks builds that have it:
releases and the TLS jobs in CI. In any other build, `cnsa2` refuses to start. The build
fails when a Go update changes the original file. The overlay goes away when Go supports
CNSA 2.0 (golang/go#79406).

### 2.4 Passwords

Both modes store PBKDF2 with HMAC-SHA-512, 220,000 iterations, a 16-byte salt, and a
64-byte output. That count is OWASP's minimum now; the code uses 220,000, and a hash
with the earlier 210,000 converts too. A password converts at the user's next login, as
today.

Argon2id resists graphics cards better, so each stored hash is also encrypted with
AES-256-GCM, as NIST SP 800-63B-4 recommends. Argon2id inside PBKDF2 would run an
algorithm that is not approved on a real password.

- **Key**: A random data key of its own, stored encrypted under the secrets key, as
  `openCipher` does for secrets (`core/pkg/service/secret/encryption.go:152`). The
  password's key is the associated data.
- **Limit**: The secrets key is in the data folder by default, so a copy of the whole
  folder has only PBKDF2. The docs tell customers to move it with `--secrets-key-file`.
- **Migration**: It encrypts every stored hash, Argon2id and bcrypt included.
- **Rehash**: `rehash` compares the stored ciphertext, so it never overwrites a password
  that changed during the login (`core/pkg/service/auth/password/service.go:282`).
- **Lost secrets key**: `--reset-secrets-key` starts the Core with a new key. It clears
  the value of each stored secret and each password hash, but keeps each record, so
  `ProvisionRoot` finds the root user and sets its password from the start settings
  (`core/pkg/service/user/root.go:29`), or a generated one when they have none. The root
  user sets the others. A delete of the secrets would fail, since devices name them
  through `gorp.Restrict` references. A rack that reads a cleared secret gets an error
  that names it and says to set it again. The reset runs only when the key cannot open
  `sy_secret_data_key` or `sy_password_data_key`; else the flag does nothing and the
  Core logs a warning to remove it. Without the flag, a mismatch refuses start with an
  error that names it.

### 2.5 License keys

A license key can hold fingerprints of one computer, today Argon2id of each MAC address.
Scheme 2 is PBKDF2 with HMAC-SHA-512, the same salt, 220,000 iterations, and a 32-byte
output. The portal signs it for a Core that sends it. In the normal mode, the activation
link carries both fingerprints, so the portal does not count a second computer.

FIPS mode refuses a scheme 1 key and shows the activation link, which opens on any
computer. A key with no fingerprint works in both modes.

### 2.6 Core updates

RFC 0125 requires two signatures on an update. The minisign one hashes with BLAKE2b, so
each release also signs the ML-DSA-87 statement, which covers the file with SHA-512,
with Ed25519. A new key, kept as a GitHub secret like the others, makes it. Both modes
check the Ed25519 and ML-DSA-87 signatures, so principle 1 of RFC 0125 §2 still holds.
Releases keep the minisign file for older Cores, and RFC 0125 gets an amendment.

### 2.7 The Driver's module

OpenSSL 3.5 replaces BoringSSL and Mbed TLS in both modes, tests included. Neither has a
validated module that covers Windows and ML-KEM, and a second Driver for FIPS would
leave three libraries to maintain. A spike built the whole Driver on macOS with only
OpenSSL. Linux and Windows are not proven yet.

| Cost in the normal mode, Apple M3 Max     | BoringSSL  | OpenSSL    |
| ----------------------------------------- | ---------- | ---------- |
| Handshake, ML-KEM-1024, P-384 certificate | 0.65 ms    | 1.04 ms    |
| AES-256-GCM, 16 KiB                       | 8,110 MB/s | 8,339 MB/s |
| AES-256-GCM, 256 B                        | 4,127 MB/s | 2,835 MB/s |
| Driver size                               | 79.5 MB    | 82.4 MB    |

OpenSSL refuses a certificate whose name holds invalid UTF-8, so the Driver reports that
cause. FIPS mode needs its own group list, because OpenSSL rejects a whole list that
holds X25519 (`freighter/cpp/grpc/grpc.h:49`).

| Computer                       | Module in FIPS mode                      |
| ------------------------------ | ---------------------------------------- |
| Windows, Ubuntu, Debian, macOS | OpenSSL 3.5.9, shipped                   |
| Red Hat Enterprise Linux 10    | OpenSSL 3.5.9, with a log line           |
| Other Linux                    | OpenSSL 3.5.9, with a log line           |
| NI Linux Real-Time             | None, because no module was tested on it |

The log line says that NIST did not test the module on that system.

The shipped module is the default on every system. Red Hat has its own module, and an
assessor can prefer a module that NIST tested on the operating system. Its certificate
(5573) covers only Red Hat Enterprise Linux 9, whose glibc is too old for the Driver.
Red Hat lists version 10 as pending (https://access.redhat.com/compliance/fips).

Phase 20 waits for a certificate that covers version 10. It then adds a setting that
selects Red Hat's module, and chooses the name of the setting. An upgrade changes
nothing for an operator who does not set it. With the setting:

- **Start**: The Driver refuses to start when the system is not Red Hat Enterprise Linux
  10, when system FIPS mode is off, or when Red Hat's module does not load. That module
  counts as validated only in system FIPS mode. The Driver never changes to the shipped
  module by itself.
- **Connection**: Red Hat's module has no ML-KEM or ML-DSA, so the Driver offers a group
  list without ML-KEM. A Core with `hybrid`, `cnsa2`, or an ML-DSA certificate then
  fails the TLS handshake. The Driver learns this only from the handshake, so its error
  for a failed handshake names the setting as a possible cause.
- **Embedded Driver**: The Core has the same setting and passes it in the config file
  that it writes for the Driver (`core/pkg/driver/driver.go:1090`). When the Driver
  refuses to start or cannot connect, the Core does not start and gives the Driver's
  error, as for any failed start of its Driver.

The shipped module is one library file, built from the 3.5.9 source as its security
policy says, and then frozen. The rest of OpenSSL still gets updates. The policy
requires `openssl fipsinstall` on each computer, which checks the module and writes
`fipsmodule.cnf`.

Users download one file for the Driver, so the Driver holds both the module and the
setup command, and no setup tool ships as a file. The setup command is OpenSSL's own
code for `openssl fipsinstall`, unchanged and linked into the Driver as the hidden
command `driver openssl fipsinstall`. It adds about 0.1 MB. It always ends its process,
so the Driver runs it as a second process, with absolute paths and with `OPENSSL_CONF`
set to an empty file.

- **Unpacking**: In FIPS mode, the Driver writes the shipped module to disk and runs the
  setup. Several Drivers can share the folder. OpenSSL finds a provider by its file
  name, so the module and its `fipsmodule.cnf` get a folder of their own, and the folder
  name holds a hash of the module. On Windows, the folder also holds the
  `vcruntime140.dll` that the module needs. Each file is written under a temporary name
  and renamed, as `extractBinary` does (`core/pkg/driver/driver.go:1106`). The setup
  runs again when the checksum does not match. The cleanup of old binaries removes the
  folder as one.
- **Loading on Windows**: Windows does not search the folder of `fips.dll` for the DLLs
  that it needs, so phase 18 must load `vcruntime140.dll` by its full path first.
- **Standalone Driver**: `install_service` runs the setup (`driver/daemon/daemon.h`).
- **Open question for an assessor**: The policy names the `openssl` program. It does not
  say whether another program with the same code may run the setup, or whether that code
  may be newer than the module (3.5.10 for the 3.5.9 module today). An assessor must
  confirm both. If another program may not, the Driver embeds the `openssl` program,
  unpacks it beside the module, and runs that.

The Driver ignores system OpenSSL settings, and exits when the module that it uses is
missing or fails its self-test.

### 2.8 The Console

Before phase 27, the Console's Rust side did TLS, hashing, and random through aws-lc-rs
(`console/src-tauri/src/tls_proxy.rs`). Its webview does the rest with WebCrypto, and
reaches a Core through the webview's TLS unless the Core uses `cnsa2` or a CA that a
person accepted (`tlsProxyOf` in `console/src/session/core/params.ts`). On Windows that
TLS is Chromium's BoringSSL, which does not run in FIPS mode.

- **Module**: Every Console build uses the OpenSSL FIPS provider 3.5.9 of phase 17 in
  both modes and drops aws-lc-rs. TLS goes through `rustls-openssl`, which has no ML-DSA
  certificates, so `console/src-tauri/src/crypto.rs` adds them. The SHA-512 and
  ML-DSA-87 check of update statements (`console/src-tauri/src/release/statement.rs`)
  moves to the `openssl` crate, since the module has both. NIST tested the module on
  Windows, macOS, Ubuntu, and Debian. On other Linux, Red Hat included, the Console logs
  the same line as the Driver. The AWS-LC FIPS module (certificates 5595 and 5596) was
  tested only on Amazon Linux 2023. The provider has ML-KEM-1024, so `cnsa2` still
  works. As in the Driver (§2.7), the program holds the module and the unchanged code of
  `openssl fipsinstall`, as the hidden command `synnax-console openssl fipsinstall`. The
  Console runs that command as a second process into its app data folder when the
  checksum does not match. A module in the bundle would not work on macOS, because the
  bundler signs each library again, which changes the frozen file. The proxy starts
  before the single-instance check (`open_tls_proxy` in
  `console/src-tauri/src/main.rs`), so two Console processes can run the setup at once:
  as in the Driver, a folder name holds a hash of the module, and each file is written
  under a temporary name and renamed. Like the Driver, the Console links its own OpenSSL
  3.5 statically, loads the provider from its app data folder, and ignores system
  OpenSSL settings, so a system OpenSSL 3.0 or Red Hat's module never takes its place.
  `openssl-sys` now builds OpenSSL 4, so the crate `console/src-tauri/openssl-src`
  builds 3.5 in its place.
- **Webview crypto**: The login challenge and its random values
  (`console/src/platform/core/oidc.ts`) move to a Rust command in both modes. The
  desktop Console keeps tokens in the system keychain, so it has no other WebCrypto use.
  The dev server and a Console in a plain browser keep WebCrypto.
- **Core traffic**: The desktop Console sends all TLS traffic to a Core through its TLS
  proxy in both modes, from the first request. A Core with no TLS (`insecure`) stays a
  direct connection. Phase 30 measures streaming through the proxy, with analytics
  running, against a direct connection before it merges.
- **Proxy modes**: Today the proxy has one connector, for `cnsa2`
  (`crypto::cnsa2_provider`). The request path gets the mode,
  `/<secret>/<mode>/<host>/<port>/<path>`, and the proxy builds a second connector with
  the module's default groups and suites. The mode is part of `Target`. Today a webview
  connection holds one upstream and replaces it when the target changes (`handle` in
  `tls_proxy.rs`). The proxy instead keeps a pool of upstreams for each target, so Core
  and analytics requests on one webview connection do not reopen TLS.
- **Proxy failure**: When the proxy does not start, `proxyStatusOf` blocks every TLS
  Core in both modes and shows the proxy's reason
  (`console/src/session/core/params.ts`). No Core traffic falls back to the webview's
  TLS, so the Console needs no per-Core FIPS flag.
- **Analytics**: Events go through the proxy too, in both modes, so they never use the
  webview's TLS (`start` in `console/src/app/analytics/start.ts`).
- **Other crypto**: The Linux keychain uses the plain Secret Service session, which has
  no 1024-bit DH. The build drops `ring`. The updater checks the Ed25519 and ML-DSA-87
  signatures of phase 8 (`console/src-tauri/src/release.rs`) before the plugin's
  minisign check, which is not relied on.

A Console in a plain browser, and the Python and TypeScript clients, use the
cryptography of the user's browser, Python, or Node, which we do not choose.

### 2.9 Proof for an assessor

- The Core and the Driver log the mode, what turned it on, and the module's name,
  version, and certificate.
- The connectivity check (`core/pkg/api/connectivity`) returns the same for the Core,
  and a rack stores it for its Driver (`schemas/synnax/rack.oracle:74`).
- The cryptography page lists each use of cryptography and its module. It says "uses a
  validated module", because NIST does not let a product call itself validated.

No assessor has seen this design. The second start in §2.1, the overlay in §2.3, the
setup that the Driver runs in §2.7, and the Console's proxy and setup in §2.8 need that
review.

### 2.10 Warnings

The release before FIPS mode warns at start when `--fips` is set or the system is in
FIPS mode. It names the users, license key, certificates, and devices that the next
release will refuse. In both modes, it names each certificate with a short RSA key and
logs each client that offers only X25519 or ChaCha20, because phase 25 refuses them in
both modes.

## 3 Scope

A Console in a plain browser, and the Python and TypeScript clients, are not covered
(§2.8).

## 4 Implementation phases

Phases 1 to 7 ship in one stable release. Phases 11, 12, 18, 19, 21, 23, and 25 refuse
something, so they merge for the next release or later. Phase 26 merges two minor
releases after phase 3. Phase 20 waits for Red Hat's certificate (§2.7), so phase 18
writes the log line and no phase depends on 20. Phase 20 also waits for phases 22 and
24, because it adds Red Hat's module to the report of §2.9 and to the FIPS docs. The
table can name only earlier phases, so its row shows 18 alone. Phase 20 refuses only
what its new setting selects, so it needs no warning release. Phases 8 to 10, 14 to 17,
and 27 to 29 can merge at any time. Phases 14 to 16 each run the Driver's tests on
Windows and Linux, and measure the cost on the real Driver, before they merge. Phase 14
moves every user of BoringSSL at once, and Mbed TLS does not clash with OpenSSL, so no
binary links two libraries with the same names. Phase 15 removes Mbed TLS, since its
last users move to OpenSSL there. The weekly OSV scan checks each Bazel module in
`security_osv.py`: phase 14 adds OpenSSL to it, phase 16 removes BoringSSL, and phase 17
adds the FIPS module.

| Phase | Scope                                                        | Touches                                                                                                                                                                                                                                                                                      | Depends on    |
| ----- | ------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------- |
| 1     | Update Go to 1.27.5                                          | `core/Dockerfile`, `core/go.mod`, `x/go/go.mod`, `alamos/go/go.mod`, `arc/go/go.mod`, `cesium/go.mod`, `freighter/go/go.mod`, `freighter/integration/go.mod`, `freighter/integration/Dockerfile`, `infra/agent-runner/provision.sh`, `x/go/exports/testdata`, `gorp/go.mod`, `oracle/go.mod` | -             |
| 2     | Encrypt stored password hashes                               | `core/pkg/service/auth/password`, `core/pkg/service/secret`, `core/pkg/service/layer.go`                                                                                                                                                                                                     | -             |
| 3     | Store passwords with PBKDF2 in both modes                    | `core/pkg/service/auth/password`, `site/docs/src/docs/reference/enterprise`                                                                                                                                                                                                                  | 2             |
| 4     | Recover from a lost secrets key                              | `core/cmd/start`, `core/pkg/service/secret`, `core/pkg/service/auth/password`                                                                                                                                                                                                                | 2             |
| 5     | Bind license keys with a PBKDF2 fingerprint                  | `core/pkg/service/license`, `site/portal/src`                                                                                                                                                                                                                                                | -             |
| 6     | Tell an unset `--fips` from `false`                          | `core/cmd/start`, `core/cmd/service`                                                                                                                                                                                                                                                         | -             |
| 7     | Warn about what FIPS mode will refuse                        | `core/cmd/start`, `core/pkg/security`, `core/pkg/service`                                                                                                                                                                                                                                    | 3, 5, 6       |
| 8     | Sign releases with Ed25519 as well                           | `.github/workflows/build.synnax.yaml`, `.github/workflows/release.yaml`, `.github/actions/publish-updater-manifest`, `core/pkg/release`, `docs/tech/rfc/0125-hybrid-release-signatures.md`                                                                                                   | -             |
| 9     | Build the Core with the validated Go module                  | `core/main.go`, `core/docker-build.sh`, `.github/workflows`                                                                                                                                                                                                                                  | 1             |
| 10    | Limit TLS 1.3 suites with a build overlay                    | `core/pkg/security`, `core/docker-build.sh`, `.github/workflows`                                                                                                                                                                                                                             | 9             |
| 11    | Start the Core in FIPS mode on Linux and macOS               | `core/cmd/start`, `core/cmd/service`, `core/pkg/service/license`, `core/pkg/release`                                                                                                                                                                                                         | 3, 5, 7, 8, 9 |
| 12    | Start the Core in FIPS mode on Windows                       | `core/cmd/start`, `core/cmd/start_windows.go`, `core/cmd/service`                                                                                                                                                                                                                            | 11            |
| 13    | Run the crypto specs in FIPS mode                            | `.github/workflows/test.go.yaml`, `core/pkg/security`, `core/pkg/server`, `.golangci.yaml`                                                                                                                                                                                                   | 10, 11        |
| 14    | Move gRPC, curl, and cpp-httplib to OpenSSL                  | `MODULE.bazel`, `.bazelrc`, `patches`, `freighter/cpp`, `vendor/registry/modules/cpp-httplib`, `.github/scripts/security_osv.py`, `.github/scripts/tests/test_security_osv.py`                                                                                                               | -             |
| 15    | Move open62541 in the Driver to OpenSSL, and remove Mbed TLS | `vendor/open62541`, `x/cpp/x509`, `MODULE.bazel`, `.bazelrc`                                                                                                                                                                                                                                 | 14            |
| 16    | Remove BoringSSL from the Driver                             | `MODULE.bazel`, `.bazelrc`, `patches`, `.github/scripts/security_osv.py`, `.github/scripts/tests/test_security_osv.py`                                                                                                                                                                       | 14, 15        |
| 17    | Build and ship the OpenSSL FIPS module                       | `MODULE.bazel`, `vendor/openssl_fips.bzl`, `driver/fips`, `x/cpp/process`, `.github/workflows/build.openssl-fips.yaml`, `.github/workflows/release.openssl-fips.yaml`, `.github/scripts/security_osv.py`, `.github/scripts/tests/test_security_osv.py`                                       | 16            |
| 18    | Start the Driver in FIPS mode                                | `driver/fips`, `driver/cmd`, `driver/daemon`, `freighter/cpp/grpc`                                                                                                                                                                                                                           | 7, 17         |
| 19    | Run the embedded Driver in FIPS mode                         | `core/pkg/driver`                                                                                                                                                                                                                                                                            | 11, 18        |
| 20    | Use the module of Red Hat Enterprise Linux 10                | `driver/cmd`, `driver/daemon`, `driver/fips`, `driver/rack`, `freighter/cpp/grpc`, `core/cmd/start`, `core/pkg/driver`, `site/docs/src/docs/reference/enterprise`                                                                                                                            | 18            |
| 21    | Refuse old OPC UA policies and MD5 in FIPS mode              | `driver/opcua`, `driver/http`                                                                                                                                                                                                                                                                | 18            |
| 22    | Report the FIPS state of the Core and the Driver             | `core/pkg/api/connectivity`, `schemas/synnax/rack.oracle`, `driver/rack`                                                                                                                                                                                                                     | 19, 21        |
| 23    | Turn on FIPS mode from the operating system                  | `core/cmd/start`                                                                                                                                                                                                                                                                             | 7, 12, 22     |
| 24    | Document FIPS mode                                           | `site/docs/src/docs/reference/enterprise`                                                                                                                                                                                                                                                    | 22, 23        |
| 25    | Refuse X25519 alone, ChaCha20, and short RSA keys            | `core/pkg/security`, `freighter/cpp/grpc`                                                                                                                                                                                                                                                    | 7, 10         |
| 26    | Refuse old hashes and license keys in both modes             | `core/pkg/service/auth/password`, `core/pkg/service/license`                                                                                                                                                                                                                                 | 3, 5          |
| 27    | Build the Console with the OpenSSL FIPS module               | `console/src-tauri/Cargo.toml`, `console/src-tauri/build.rs`, `console/src-tauri/src/tls_proxy.rs`, `console/src-tauri/src/release`, `console/src-tauri/tauri.conf.json`, `.github/workflows/build.synnax.yaml`, `.github/workflows/build.tauri.yaml`, `.github/workflows/ci.yaml`           | 17            |
| 28    | Move the Console's WebCrypto uses to Rust                    | `console/src-tauri/src`, `console/src/platform/core`                                                                                                                                                                                                                                         | 27            |
| 29    | Remove the Console's other unvalidated crypto                | `console/src-tauri/src/keychain.rs`, `console/src-tauri/src/release.rs`, `console/src-tauri/Cargo.toml`                                                                                                                                                                                      | 8, 27         |
| 30    | Send all Console traffic through the TLS proxy               | `console/src-tauri/src/tls_proxy.rs`, `console/src/session/core`, `console/src/platform/core`, `console/src/platform/shell`, `console/src/feature/auth`, `console/src/app/analytics`                                                                                                         | 22, 28, 29    |
