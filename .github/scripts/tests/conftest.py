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


@pytest.fixture
def key() -> Iterator[tuple[list[str], str]]:
    """A gpg command with a fresh key pair, and the armored private key."""
    # A short home, since the gpg-agent socket path has a length limit.
    with tempfile.TemporaryDirectory(dir="/tmp") as home:
        gpg = ["gpg", "--homedir", home, "--batch", "--quiet", "--passphrase", ""]
        uid = "Report <report@example.com>"
        # RSA, since libgcrypt 1.12.0 on Ubuntu 26.04 at random rejects a Curve25519
        # key that gpg-agent imports, with "Bad secret key".
        generate = [*gpg, "--quick-gen-key", uid, "rsa2048", "encr", "never"]
        subprocess.run(generate, check=True, capture_output=True)
        export = [*gpg, "--pinentry-mode", "loopback", "--armor"]
        yield gpg, subprocess.check_output([*export, "--export-secret-keys"], text=True)
        subprocess.run(["gpgconf", "--homedir", home, "--kill", "all"], check=True)
