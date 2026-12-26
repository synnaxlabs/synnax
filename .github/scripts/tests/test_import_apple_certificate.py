#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

import pytest
from scripts_common import stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "import_apple_certificate.sh"

# Like macOS, the codesigning policy lists no identity that signs a package.
SECURITY = """#!/usr/bin/env bash
[ "$1" = find-identity ] || exit 0
echo '  1) AAAA "Developer ID Application: Synnax Labs Inc. (TEAM)"'
if [ "$4" = basic ] && [ -n "${HAS_INSTALLER:-}" ]; then
    echo '  2) BBBB "Developer ID Installer: Synnax Labs Inc. (TEAM)"'
fi
"""


def import_certificate(
    tmp_path: Path, **env: str
) -> tuple[subprocess.CompletedProcess[str], str]:
    github_env = tmp_path / "env"
    github_env.touch()
    result = subprocess.run(
        [str(SCRIPT)],
        cwd=tmp_path,
        env=stub_env(
            write_stubs(tmp_path / "bin", {"security": SECURITY}),
            APPLE_CERTIFICATE="Y2VydA==",
            APPLE_CERTIFICATE_PASSWORD="certificate-password",
            KEYCHAIN_PASSWORD="keychain-password",
            KEYCHAIN_NAME="build.keychain",
            GITHUB_ENV=str(github_env),
            **env,
        ),
        capture_output=True,
        text=True,
    )
    return result, github_env.read_text()


class TestImportAppleCertificate:
    """Tests for the import of a signing certificate."""

    @pytest.mark.parametrize(
        ("env", "identity"),
        [
            ({}, "Developer ID Application: Synnax Labs Inc. (TEAM)"),
            (
                {
                    "APPLE_CERTIFICATE_TYPE": "Developer ID Installer",
                    "HAS_INSTALLER": "1",
                },
                "Developer ID Installer: Synnax Labs Inc. (TEAM)",
            ),
        ],
    )
    def test_should_export_the_identity_of_the_type(
        self, tmp_path: Path, env: dict[str, str], identity: str
    ) -> None:
        result, exported = import_certificate(tmp_path, **env)
        assert result.returncode == 0, result.stderr
        assert exported == f"KEYCHAIN_NAME=build.keychain\nCERT_ID={identity}\n"

    def test_should_fail_when_the_certificate_has_another_type(
        self, tmp_path: Path
    ) -> None:
        result, exported = import_certificate(
            tmp_path, APPLE_CERTIFICATE_TYPE="Developer ID Installer"
        )
        assert result.returncode == 1
        assert "has no valid Developer ID Installer identity" in result.stderr
        assert exported == ""
