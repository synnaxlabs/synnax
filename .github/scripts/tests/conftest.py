#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import ipaddress
import socket
import subprocess
import tempfile
from collections.abc import Iterator
from typing import Any

import pytest


@pytest.fixture(autouse=True)
def outside_actions(monkeypatch: pytest.MonkeyPatch) -> None:
    """Runs each test as if outside GitHub Actions, so gh_api.sh calls gh unchanged."""
    monkeypatch.delenv("GITHUB_ACTIONS", raising=False)


# A closed local port. Each HTTP client a script starts sends its requests here, and
# fails at once.
_PROXY = "http://127.0.0.1:9"
_LOCAL = "127.0.0.1,::1,localhost"


def _loopback(host: str) -> bool:
    if host == "localhost":
        return True
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


@pytest.fixture(autouse=True)
def offline(monkeypatch: pytest.MonkeyPatch) -> None:
    """Fails every connection a test or its subprocesses make past this machine."""
    for name in ("http_proxy", "https_proxy", "all_proxy"):
        monkeypatch.setenv(name, _PROXY)
        monkeypatch.setenv(name.upper(), _PROXY)
    monkeypatch.setenv("no_proxy", _LOCAL)
    monkeypatch.setenv("NO_PROXY", _LOCAL)
    connect = socket.socket.connect

    def local_connect(sock: socket.socket, address: Any) -> None:
        inet = sock.family in (socket.AF_INET, socket.AF_INET6)
        if inet and not _loopback(address[0]):
            raise OSError(f"tests must not reach the network: {address}")
        connect(sock, address)

    monkeypatch.setattr(socket.socket, "connect", local_connect)


@pytest.fixture
def key() -> Iterator[tuple[list[str], str]]:
    """A gpg command with a fresh key pair, and the armored private key."""
    # A short home, since the gpg-agent socket path has a length limit.
    with tempfile.TemporaryDirectory(dir="/tmp") as home:
        gpg = ["gpg", "--homedir", home, "--batch", "--quiet", "--passphrase", ""]
        uid = "Report <report@example.com>"
        # RSA, since libgcrypt 1.12.0 at times rejects a valid imported Curve25519 key
        # as a bad secret key (GnuPG T8094).
        generate = [*gpg, "--quick-gen-key", uid, "rsa2048", "encr", "never"]
        subprocess.run(generate, check=True, capture_output=True)
        export = [*gpg, "--pinentry-mode", "loopback", "--armor"]
        yield gpg, subprocess.check_output([*export, "--export-secret-keys"], text=True)
        subprocess.run(["gpgconf", "--homedir", home, "--kill", "all"], check=True)
