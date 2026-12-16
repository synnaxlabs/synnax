# 133 FIPS mode

- **Author**: Patrick Dotson
- **Date**: 2026-12-15
- **Related**: [RFC 0073 - Authentication](0073-authentication.md),
  [RFC 0062 - Account and licensing](0062-account-and-licensing.md),
  [RFC 0101 - Secrets and certificates](0101-secrets-and-certificates.md),
  [RFC 0125 - Hybrid release signatures](0125-hybrid-release-signatures.md)

## 0 Summary

In FIPS mode, the Core and the Driver do all their cryptography with modules that NIST
validated under FIPS 140-3. There is one Core and one Driver for every customer, and
`--fips` selects the mode. On a computer whose operating system is in FIPS mode, the
Core selects it alone. The normal mode uses the same modules' code and the same stored
formats, so the two modes differ only where FIPS refuses something that customers use
today. FIPS mode and `--key-exchange=cnsa2` work together.

The Core uses the Go Cryptographic Module v1.26.0 (certificate 5581). The Driver moves
from BoringSSL and Mbed TLS to OpenSSL, with the OpenSSL FIPS provider 3.5.9
(certificate 5586) or the module of Red Hat Enterprise Linux 9 (certificate 5573).

## 1 Motivation

- **Government sites need it**: Federal agencies, and contractors that hold controlled
  information, must use validated modules. The Application Security and Development STIG
  makes a module that is not on the NIST list a finding (V-222572).
- **`--fips` covers only passwords today**: It selects PBKDF2
  (`core/pkg/service/auth/password/hash.go:277`). No build uses a validated module.
- **It locks users out**: With `--fips` on, the Core refuses each Argon2id hash, so a
  user who set a password in the normal mode cannot log in.
- **It excludes CNSA 2.0**: `cnsa2` refuses to start in Go's FIPS mode
  (`core/pkg/security/cipher_suite.go:44`).

## 2 Vocabulary

- **Module**: The part of a cryptography library that NIST validated, at one version.
- **FIPS mode**: The mode of the Core and the Driver in which only a module does
  cryptography.
- **System FIPS mode**: The setting of the operating system:
  `/proc/sys/crypto/fips_enabled` on Linux, and `FIPSAlgorithmPolicy\Enabled` in the
  Windows registry.
- **Secrets key**: The key that protects stored secrets (RFC 0101).

## 3 Principles

1. **The modes are almost the same**: When the normal mode can use the approved
   algorithm, it does. Each difference in §4.6 has a reason.
2. **No exceptions in FIPS mode**: An algorithm that FIPS does not approve never
   protects anything, old data included.
3. **Fail at start**: When FIPS mode cannot run, the process exits and says why. It
   never continues in the normal mode.
4. **Warn one release early**: A release that can refuse something comes after a release
   that names it.

## 4 Design

### 4.0 The Core's module

Every Core build sets `GOFIPS140=v1.26.0`, which links the frozen module in both modes.
`//go:debug fips140=off` in `core/main.go` keeps the normal mode as the default. The
alias `certified` is not used: in Go 1.27 it selects v1.0.0, which has no ML-DSA. Go
1.27.5 is the first 1.27 release with the validated v1.26.0.

With the mode off, a spike on macOS found 23 kB more binary and no significant change in
AES-GCM or handshake time. With it on, the Core starts about 60 ms later, a handshake
with `SecP384r1MLKEM1024` takes 14% longer, and a 64-byte AES-GCM call takes about twice
as long.

The Core does not use `fips140=only`. Go documents it as a testing tool, it panics on
the SHA-1 of a WebSocket upgrade, and it does not see Argon2id or BLAKE2b in
`golang.org/x/crypto`. Specs run in `fips140=on` instead, and a lint rule limits imports
of `golang.org/x/crypto` to a reviewed list.

### 4.1 How FIPS mode turns on

Go reads its FIPS setting once, before `main`. The Core decides the mode after it loads
its settings and before it opens logs, the data folder, or a socket:

| System FIPS mode | `--fips`       | Result           |
| ---------------- | -------------- | ---------------- |
| on               | not set, true  | FIPS mode        |
| on               | false          | Refuses to start |
| off              | true           | FIPS mode        |
| off              | not set, false | Normal mode      |

When the result is FIPS mode and `crypto/fips140.Enabled()` is false, the Core starts
itself again with `fips140=on` added to `GODEBUG`. A second start that is still not in
FIPS mode is an error, so the Core cannot loop.

- **Linux and macOS**: `exec` replaces the process, so the process ID, the arguments,
  and standard input stay. Containers and systemd see one process.
- **Windows**: Windows has no `exec`. The first process stays as a parent that passes on
  standard input, stop requests, and the exit code. A job object stops the child when
  the parent dies. Under the service manager, the parent holds the service and reports
  its state.

The embedded Driver gets the mode from the Core. A standalone Driver has the same
`--fips` setting and follows the same table.

### 4.2 Passwords

Both modes store a password as PBKDF2 with HMAC-SHA-512, 220,000 iterations, a 16-byte
salt, and a 64-byte output. 220,000 is the count that OWASP recommends now. The Core
already stores a password again at login when its hash is not current
(`core/pkg/service/auth/password/service.go`), so passwords convert as users log in. The
normal mode still checks Argon2id and bcrypt hashes. FIPS mode refuses them.

The stored hash is also encrypted with AES-256-GCM, as NIST SP 800-63B-4 recommends. The
key is a random data key of its own, which the database holds encrypted under the
secrets key, as `openCipher` does for secrets
(`core/pkg/service/secret/encryption.go:138`). The password's key is the associated
data, so a hash cannot move to another user. A migration encrypts every stored hash,
Argon2id and bcrypt included.

The encryption protects a copy of the database that has no secrets key. The key is in
the data folder by default, so the docs tell customers to move it with
`--secrets-key-file`.

- **Lost secrets key**: The Core refuses to start, as today. `--reset-secrets-key`
  starts it with a new key. It deletes the stored secrets and password hashes, names
  what it deletes in the log, and keeps users and all other data. `ProvisionRoot` then
  sets the root password from the start settings (`core/pkg/service/user/root.go:29`),
  and the root user sets the others.
- **Root user**: `ProvisionRoot` also writes a password whose stored hash FIPS mode
  refuses, so a Core with root credentials in its settings always has a login.

### 4.3 License keys

A license key can hold fingerprints of one computer: Argon2id of each MAC address.
Scheme 2 uses PBKDF2 with HMAC-SHA-512 and the same salt. Every Core computes it, and
the portal signs scheme 2 for a Core that sends it. In the normal mode, the activation
link carries both fingerprints, so the portal finds the existing activation and does not
count a second computer. A Core still accepts scheme 1 in the normal mode.

FIPS mode refuses a scheme 1 key with the activation link in the message. The link opens
on any computer, so a site with no internet access can use it. A key with no fingerprint
works in both modes.

### 4.4 Other uses in the Core

- **Core updates**: The ML-DSA-87 check of RFC 0125 is required already. The check of
  the older signature, which uses BLAKE2b, goes away. Releases keep that signature for
  older Cores.
- **SHA-1**: It stays in certificate thumbprints, version 5 UUIDs, and the WebSocket
  upgrade. These are identifiers or protocol constants and protect nothing. The
  cryptography page lists each one.

### 4.5 FIPS mode with CNSA 2.0

In FIPS mode, Go offers and picks `TLS_AES_128_GCM_SHA256` first and has no setting for
it. The list is in `crypto/tls/defaults_fips140.go`, outside the module. A build overlay
replaces that one file with a copy in which the Core can limit the list to
`TLS_AES_256_GCM_SHA384`. In the spike, `--fips --key-exchange=cnsa2` then used AES-256
and `SecP384r1MLKEM1024`, and the module's packages were byte-identical.

The same overlay replaces the `go:linkname` workaround for the normal mode
(`core/pkg/security/cipher_suite.go:26`). The build compares the original file with a
stored hash and fails when a Go update changes it. The overlay goes away when Go
supports CNSA 2.0 (golang/go#79406).

### 4.6 What differs between the modes

| Item                               | Normal mode | FIPS mode                | Reason                  |
| ---------------------------------- | ----------- | ------------------------ | ----------------------- |
| X25519 alone, ChaCha20 in TLS      | accepted    | refused                  | Old clients use them    |
| RSA keys under 2048 bits           | accepted    | refused                  | Old devices use them    |
| Argon2id and bcrypt hashes         | checked     | refused                  | Passwords convert later |
| License keys of scheme 1           | accepted    | refused                  | Keys last until renewal |
| OPC UA `Basic256`, `Basic128Rsa15` | accepted    | refused, SHA-1 signature | Old devices use them    |
| HTTP Digest login with MD5         | accepted    | refused                  | Old devices use it      |
| Driver on NI Linux Real-Time       | runs        | refuses to start         | No module covers it     |

OPC UA with no security, Modbus, and other plain protocols use no cryptography, so FIPS
mode does not refuse them. The docs say that the network must protect them.

### 4.7 The Driver's module

OpenSSL 3.5 replaces BoringSSL and Mbed TLS everywhere, tests included. A spike built
the whole Driver on macOS with only OpenSSL. Three library changes are needed: a
two-target patch to gRPC, a flag for curl, and the OpenSSL backend of open62541.
`x/cpp/x509` is ported, and `patches/boringssl-verify-ml-dsa.patch` goes away. The costs
below are medians on an Apple M3 Max with both ends in one process.

| Cost in the normal mode                   | BoringSSL  | OpenSSL    |
| ----------------------------------------- | ---------- | ---------- |
| Handshake, ML-KEM-1024, P-384 certificate | 0.65 ms    | 1.04 ms    |
| AES-256-GCM, 16 KiB                       | 8,110 MB/s | 8,339 MB/s |
| AES-256-GCM, 256 B                        | 4,127 MB/s | 2,835 MB/s |
| Driver size                               | 79.5 MB    | 82.4 MB    |

OpenSSL refuses a certificate whose name holds invalid UTF-8, and Mbed TLS accepts it.
The Driver reports that cause by name. In FIPS mode, the Driver offers only
`SecP384r1MLKEM1024` and NIST curves, because OpenSSL rejects a whole list that holds
X25519 (`KEY_EXCHANGE_GROUPS`, `freighter/cpp/grpc/grpc.h:45`).

| Computer                           | Module in FIPS mode                                            |
| ---------------------------------- | -------------------------------------------------------------- |
| Windows, Ubuntu, Debian, macOS     | OpenSSL 3.5.9, shipped with the Driver                         |
| Red Hat Enterprise Linux 9         | Red Hat's, from the operating system                           |
| The same, with `hybrid` or `cnsa2` | OpenSSL 3.5.9, with a log line that NIST did not test it there |
| Other Linux                        | OpenSSL 3.5.9, with the same log line                          |
| NI Linux Real-Time                 | None: the Driver refuses to start                              |

Red Hat's module has no ML-KEM or ML-DSA, so it cannot serve `hybrid` or `cnsa2`. It
counts as validated only when the system is in FIPS mode. With `--fips` on a Red Hat
computer that is not, the Driver refuses to start and says to turn it on.

The shipped module is one library file (`fips.so`, `fips.dll`, or `fips.dylib`) built
from the 3.5.9 source with the steps of its security policy, and then frozen. The rest
of OpenSSL still gets updates. The policy needs `openssl fipsinstall` to run on each
computer. It checks the module and writes `fipsmodule.cnf`.

- **Embedded Driver**: The Core holds the module and the setup tool beside the Driver,
  extracts all three (`extractBinary`, `core/pkg/driver/driver.go:1089`), and runs the
  setup the first time.
- **Standalone Driver**: `install_service` (`driver/daemon/daemon.h`) runs the setup.

The Driver loads the module from that path and ignores system OpenSSL settings. It exits
when the provider is not available or its self-test fails.

### 4.8 Proof for an assessor

- **Log**: At start, the Core and the Driver log the mode, what selected it, and the
  module's name, version, and certificate.
- **Live state**: The connectivity check (`core/pkg/api/connectivity`) returns the mode
  and module of the Core. A rack stores those of its Driver beside `version`
  (`schemas/synnax/rack.oracle:74`).
- **Docs**: The cryptography page lists every use of cryptography with its module. It
  says "uses a validated module" with the certificate number, never "FIPS validated",
  which NIST does not allow for a product.

### 4.9 Warnings before the change

In the release before §4.1, a Core on a computer in system FIPS mode warns at start
about each thing that the next release will refuse: users with an old hash, a scheme 1
license key, and certificates with short RSA keys. It also logs each client that offers
only X25519.

## 5 Scope

Not covered: the Console and the browser, which use the TLS of the operating system or
browser; the Python and TypeScript clients, which use the cryptography of their
runtimes; and a list of dependencies for package scans, which needs its own issue.

## 6 Implementation phases

Phases 1 to 7 ship in one stable release. Phase 20 waits for the next one, so passwords
convert and the warnings reach customers first. Phases 8 to 19 can merge at any time,
because nothing selects FIPS mode without `--fips`. Phase 13 runs the Driver's tests on
Windows and Linux, and measures the cost in §4.7 on the real Driver, before it merges.

| Phase | Scope                                            | Touches                                                                                    | Depends on |
| ----- | ------------------------------------------------ | ------------------------------------------------------------------------------------------ | ---------- |
| 1     | Update Go to 1.27.5                              | `core/go.mod`, `x/go/go.mod`                                                               | -          |
| 2     | Encrypt stored password hashes                   | `core/pkg/service/auth/password`, `core/pkg/service/secret`, `core/pkg/service/layer.go`   | -          |
| 3     | Store passwords with PBKDF2 in both modes        | `core/pkg/service/auth/password`                                                           | 2          |
| 4     | Recover from a lost secrets key                  | `core/cmd/start`, `core/pkg/service/secret`                                                | 2          |
| 5     | Bind license keys with a PBKDF2 fingerprint      | `core/pkg/service/license`, `site/portal/src`                                              | -          |
| 6     | Remove the BLAKE2b check from Core updates       | `core/pkg/release`                                                                         | -          |
| 7     | Warn about what FIPS mode will refuse            | `core/cmd/start`, `core/pkg/security`                                                      | 3, 5       |
| 8     | Build the Core with the validated Go module      | `core/main.go`, `core/docker-build.sh`, `.github/workflows`                                | 1          |
| 9     | Limit TLS 1.3 suites with a build overlay        | `core/pkg/security`, `core/docker-build.sh`, `.github/workflows`                           | 8          |
| 10    | Start the Core in FIPS mode on Linux and macOS   | `core/cmd/start`, `core/pkg/service/license`                                               | 3, 5, 6, 8 |
| 11    | Start the Core in FIPS mode on Windows           | `core/cmd/start`, `core/cmd/service`                                                       | 10         |
| 12    | Run the crypto specs in FIPS mode                | `.github/workflows/test.go.yaml`, `core/pkg/security`, `core/pkg/server`, `.golangci.yaml` | 9, 10      |
| 13    | Move the Driver to OpenSSL                       | `MODULE.bazel`, `.bazelrc`, `patches`, `vendor/open62541`, `x/cpp/x509`, `freighter/cpp`   | -          |
| 14    | Build and ship the OpenSSL FIPS module           | `MODULE.bazel`, `.github/workflows/build.synnax.yaml`                                      | 13         |
| 15    | Start the Driver in FIPS mode                    | `driver/cmd`, `driver/daemon`, `freighter/cpp/grpc`                                        | 14         |
| 16    | Run the embedded Driver in FIPS mode             | `core/pkg/driver`                                                                          | 10, 15     |
| 17    | Use the module of Red Hat Enterprise Linux 9     | `driver/cmd`, `driver/daemon`                                                              | 15         |
| 18    | Refuse old OPC UA policies and MD5 in FIPS mode  | `driver/opcua`, `driver/http`                                                              | 15         |
| 19    | Report the FIPS state of the Core and the Driver | `core/pkg/api/connectivity`, `schemas/synnax/rack.oracle`, `driver/rack`                   | 16, 17, 18 |
| 20    | Turn on FIPS mode from the operating system      | `core/cmd/start`                                                                           | 7, 11, 19  |
| 21    | Document FIPS mode                               | `site/docs/src/docs/reference/enterprise`                                                  | 19, 20     |

## 7 Resolved decisions

1. **One program with a switch, not a FIPS download**: Vault, Teleport, CockroachDB, and
   GitLab ship separate builds, which are easier to explain to an assessor. They double
   the release files and leave FIPS-only bugs to FIPS customers. No STIG rule that we
   found asks for a separate build, and the STIGs for MongoDB, MySQL, and Tomcat check a
   setting.
2. **Follow the operating system, with no way out**: A warning alone lets a site miss
   it. `--fips=false` on such a computer would let a site leave its own policy. The cost
   is that an update can break a connection with no quick way back, so §4.9 comes first.
3. **PBKDF2 with encryption, not Argon2id inside PBKDF2**: Argon2id resists graphics
   cards better. FIPS mode would then run an algorithm that is not approved on a real
   password, which FIPS 140-3 guidance 2.4.A does not allow inside a module.
4. **No grace for old license keys**: Accepting scheme 1 in FIPS mode would break no
   customer, but it needs an exception to principle 2.
5. **OpenSSL in both modes**: A second Driver would keep today's speed in the normal
   mode, but the project would maintain three libraries and the Core would carry two
   Drivers. AWS-LC was tested only on Amazon Linux, the validated BoringCrypto versions
   have no Windows or ML-KEM, and no Mbed TLS module is validated.
6. **Red Hat's module first on Red Hat**: One module everywhere is simpler, but NIST did
   not test the OpenSSL module there.
7. **No FIPS mode on NI Linux Real-Time**: NI says its system has no FIPS mode, and no
   module that we found was tested on it. A site uses another computer for NI hardware.

## 8 Open questions

- **Assessor's view**: No assessor has seen this design. Three points need one: the
  module runs no self-test in the normal mode, the Core starts itself again, and the
  Core's first run counts as the setup step of §4.7.
- **Windows**: The second process of §4.1 and the OpenSSL module build have not run on
  Windows. Phases 11 and 14 prove them.
