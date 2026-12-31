#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Checks the C and C++ dependencies that Dependabot cannot read against OSV, and
prints the vulnerabilities as SARIF.

Usage: security_osv.py, from the repository root.

Checks each Git submodule by its commit, each Bazel module in BAZEL by its release
tag, the prebuilt wasmtime by its crate version, and the OpenSSL FIPS module and the
OpenSSL of the Console by the release tag of their source. OSV has no Git data for the
other Bazel modules. It leaves out the vulnerabilities in UNAFFECTED, and those in
ACCEPTED until their dates.
"""

import json
import re
import subprocess
import sys
import urllib.request
from dataclasses import dataclass
from datetime import UTC, date, datetime
from pathlib import Path
from typing import Any

OSV_URL = "https://api.osv.dev/v1/query"
# Bazel module name to its upstream repository and its release tag for a version.
BAZEL = {
    "cpp-httplib": ("https://github.com/yhirose/cpp-httplib.git", "v{}"),
    "curl": ("https://github.com/curl/curl.git", "curl-{}"),
    "grpc": ("https://github.com/grpc/grpc.git", "v{}"),
    "openssl": ("https://github.com/openssl/openssl.git", "openssl-{}"),
}
WASMTIME_VERSION = re.compile(r'^WASMTIME_VERSION = "([^"]+)"', re.MULTILINE)
FIPS = "vendor/openssl_fips.bzl"
FIPS_VERSION = re.compile(r'^VERSION = "([^"]+)"', re.MULTILINE)
CONSOLE_OPENSSL = "console/src-tauri/openssl-src/src/lib.rs"
CONSOLE_OPENSSL_VERSION = re.compile(r'^const VERSION: &str = "([^"]+)"', re.MULTILINE)
OPEN62541 = "vendor/open62541/open62541"
# The vulnerabilities that cannot affect what the repository ships, by the location of
# the dependency. Each value says why.
UNAFFECTED = {
    # OSV matches the whole OpenSSL source, and the module never moves to a fixed
    # version, so these would stay open. Only the module ships from this source, and the
    # advisory of each says that it is not affected.
    FIPS: {
        "CVE-2026-107493": "The module reads no PEM.",
        "CVE-2026-107494": "The module has no QUIC.",
        "CVE-2026-107496": "The module refuses a curve with a group order of 1.",
        "CVE-2026-120666": "The module has no AES-SIV.",
        "CVE-2026-121482": "The module checks no certificates.",
        "CVE-2026-124709": "The module has no QUIC.",
        "CVE-2026-35190": "The module has no TLS handshake.",
        "CVE-2026-84785": "The module has no QUIC.",
        "CVE-2026-84786": "The module has no DANE.",
        "CVE-2026-88822": "The module has no QUIC.",
        "CVE-2026-88823": "The module has no AES-GCM-SIV.",
        "CVE-2026-95691": "The module has no QUIC.",
        "CVE-2026-95692": "The module has no AES-GCM-SIV.",
    },
    # No 1.5 release has the fix. Remove an entry when the submodule moves to one.
    OPEN62541: {
        "CVE-2026-155822": "The Driver is only a client, and the bug is in the server.",
    },
}


@dataclass(frozen=True, kw_only=True)
class Acceptance:
    """Why a vulnerability can wait for a fix, and the last day that it may."""

    reason: str
    until: date


CCM = Acceptance(
    reason=(
        "Only a program that sets a CCM key before the length of the nonce is"
        " affected. OpenSSL's TLS never does, and no code that links OpenSSL calls CCM"
        " itself. No 3.5 release has the fix. SY-8622 moves the Driver and the Console"
        " to 3.5.11, and says what to do for the FIPS module, which cannot move."
    ),
    until=date(2027, 1, 29),
)
# The vulnerabilities that wait for a fix, by the location of the dependency. The scan
# reports each one again after its date. Remove an entry when its dependency moves to a
# release with the fix.
ACCEPTED = {
    "MODULE.bazel": {"CVE-2026-72896": CCM},
    FIPS: {"CVE-2026-72896": CCM},
    CONSOLE_OPENSSL: {"CVE-2026-72896": CCM},
}
BAZEL_DEP = re.compile(
    r'bazel_dep\(\s*name\s*=\s*"([^"]+)"\s*,\s*version\s*=\s*"([^"]+)"'
)


def tag(name: str, version: str) -> str:
    """Returns the upstream release tag of a Bazel module version."""
    version = re.sub(r"\.bcr\.\d+$", "", version)
    if name == "curl":
        version = version.replace(".", "_")
    return BAZEL[name][1].format(version)


def queries(
    module: str, fips: str, console: str, gitlinks: str
) -> list[tuple[str, str, dict[str, Any]]]:
    """Returns (location, dependency, OSV query) for each dependency to check."""
    found = []
    versions = dict(BAZEL_DEP.findall(module))
    if missing := sorted(BAZEL.keys() - versions.keys()):
        raise ValueError(f"MODULE.bazel has no version for {', '.join(missing)}")
    for name in sorted(BAZEL):
        package = {"name": BAZEL[name][0], "ecosystem": "GIT"}
        query = {"package": package, "version": tag(name, versions[name])}
        found.append(("MODULE.bazel", f"{name} {versions[name]}", query))
    if not (wasmtime := WASMTIME_VERSION.search(module)):
        raise ValueError("MODULE.bazel has no WASMTIME_VERSION")
    crate = {"name": "wasmtime", "ecosystem": "crates.io"}
    query = {"package": crate, "version": wasmtime[1]}
    found.append(("MODULE.bazel", f"wasmtime {wasmtime[1]}", query))
    if not (openssl := FIPS_VERSION.search(fips)):
        raise ValueError(f"{FIPS} has no VERSION")
    package = {"name": BAZEL["openssl"][0], "ecosystem": "GIT"}
    query = {"package": package, "version": tag("openssl", openssl[1])}
    found.append((FIPS, f"openssl-fips {openssl[1]}", query))
    if not (openssl := CONSOLE_OPENSSL_VERSION.search(console)):
        raise ValueError(f"{CONSOLE_OPENSSL} has no VERSION")
    query = {"package": package, "version": tag("openssl", openssl[1])}
    found.append((CONSOLE_OPENSSL, f"openssl {openssl[1]}", query))
    for line in gitlinks.splitlines():
        mode, commit, _, path = line.split(maxsplit=3)
        if mode == "160000":
            found.append((path, f"{path} {commit[:12]}", {"commit": commit}))
    return found


def affecting(
    path: str, vulns: list[dict[str, Any]], today: date
) -> list[dict[str, Any]]:
    """Returns the vulnerabilities that can affect what the repository ships, without
    the ones accepted on the day today."""
    accepted = {k for k, v in ACCEPTED.get(path, {}).items() if today <= v.until}
    left_out = UNAFFECTED.get(path, {}).keys() | accepted
    return [vuln for vuln in vulns if vuln["id"] not in left_out]


def query_osv(query: dict[str, Any], url: str = OSV_URL) -> list[dict[str, Any]]:
    request = urllib.request.Request(
        url,
        data=json.dumps(query).encode(),
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(request, timeout=60) as response:
        vulns: list[dict[str, Any]] = json.load(response).get("vulns", [])
    return vulns


def sarif(found: list[tuple[str, str, list[dict[str, Any]]]]) -> dict[str, Any]:
    results = [
        {
            "ruleId": vuln["id"],
            "level": "error",
            "message": {"text": f"{dependency}: {vuln.get('summary', '')}"},
            "locations": [{"physicalLocation": {"artifactLocation": {"uri": path}}}],
        }
        for path, dependency, vulns in found
        for vuln in vulns
    ]
    return {
        "version": "2.1.0",
        "runs": [{"tool": {"driver": {"name": "osv"}}, "results": results}],
    }


def main(url: str = OSV_URL) -> int:
    module = Path("MODULE.bazel").read_text()
    fips = Path(FIPS).read_text()
    console = Path(CONSOLE_OPENSSL).read_text()
    today = datetime.now(UTC).date()
    gitlinks = subprocess.check_output(["git", "ls-files", "-s"], text=True)
    found = [
        (p, d, affecting(p, query_osv(q, url), today))
        for p, d, q in queries(module, fips, console, gitlinks)
    ]
    print(json.dumps(sarif(found)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
