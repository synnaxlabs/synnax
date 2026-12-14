#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
import tempfile
from collections.abc import Iterator

import pytest


@pytest.fixture(autouse=True)
def outside_actions(monkeypatch: pytest.MonkeyPatch) -> None:
    """Runs each test as if outside GitHub Actions, so gh_api.sh calls gh unchanged."""
    monkeypatch.delenv("GITHUB_ACTIONS", raising=False)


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
