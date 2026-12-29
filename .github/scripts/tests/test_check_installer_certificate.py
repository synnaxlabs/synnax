#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parents[1] / "check_installer_certificate.sh"

CERTIFICATE = "APPLE_INSTALLER_CERTIFICATE"
PASSWORD = "APPLE_INSTALLER_CERTIFICATE_PASSWORD"


def check(
    tmp_path: Path, certificate: bool, password: bool, prerelease: bool
) -> tuple[int, str, str]:
    """Returns the exit code, the output, and the step output of the script."""
    step = tmp_path / "output"
    step.touch()
    result = subprocess.run(
        [str(SCRIPT)],
        env={
            **os.environ,
            "CERTIFICATE": str(certificate).lower(),
            "PASSWORD": str(password).lower(),
            "PRERELEASE": str(prerelease).lower(),
            "GITHUB_OUTPUT": str(step),
        },
        capture_output=True,
        text=True,
    )
    return result.returncode, result.stdout, step.read_text()


class TestCheckInstallerCertificate:
    """Tests for the release check of the installer certificate."""

    @pytest.mark.parametrize("prerelease", [True, False])
    def test_should_build_with_both_secrets(
        self, tmp_path: Path, prerelease: bool
    ) -> None:
        assert check(tmp_path, True, True, prerelease) == (0, "", "build=true\n")

    @pytest.mark.parametrize(
        ("certificate", "password", "missing"),
        [
            (False, False, f"no secret {CERTIFICATE} {PASSWORD}."),
            (False, True, f"no secret {CERTIFICATE}."),
            (True, False, f"no secret {PASSWORD}."),
        ],
    )
    def test_should_only_warn_a_candidate_and_stop_a_stable_release(
        self, tmp_path: Path, certificate: bool, password: bool, missing: str
    ) -> None:
        code, output, step = check(tmp_path, certificate, password, prerelease=True)
        assert (code, step) == (0, "build=false\n")
        assert output.startswith("::warning ")
        assert missing in output

        (tmp_path / "output").unlink()
        code, output, step = check(tmp_path, certificate, password, prerelease=False)
        assert (code, step) == (1, "")
        assert output.startswith("::error ")
        assert missing in output
