#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# cspell:words inkey newkey noenc passout

import base64
import os
import subprocess
import sys
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest

from certificate_expiry import CERTIFICATES, DATED, check, expiry
from triage_failures import MAX_CAUSE

SCRIPT = Path(__file__).resolve().parents[1] / "certificate_expiry.py"
APPLICATION = "Developer ID Application"
INSTALLER = "Developer ID Installer"
AZURE = "Windows signing secret"
IDENTITY = "Windows signing identity"
ERROR = "::error::Renew these credentials: "
OWNER = "Example Owner"
PASSWORD = "example-password"


def openssl(*args: str) -> bytes:
    return subprocess.run(["openssl", *args], check=True, capture_output=True).stdout


def p12(path: Path, kind: str, *, days: int = 100, legacy: bool = True) -> str:
    """Returns a base64 .p12 with a new certificate of kind that expires in days."""
    path.mkdir()
    key, cert = path / "key.pem", path / "cert.pem"
    subject = f"/CN={kind}: {OWNER} (TEAM)"
    create = f"req -x509 -newkey rsa:2048 -noenc -days {days} -keyout {key} -out {cert}"
    openssl(*create.split(), "-subj", subject)
    export = f"pkcs12 -export -inkey {key} -in {cert} -passout pass:{PASSWORD}"
    exported = openssl(*export.split(), *(["-legacy"] if legacy else []))
    return base64.encodebytes(exported).decode()


def secrets(application: str, installer: str) -> dict[str, str]:
    return {
        **os.environ,
        "APPLE_CERTIFICATE": application,
        "APPLE_CERTIFICATE_PASSWORD": PASSWORD,
        "APPLE_INSTALLER_CERTIFICATE": installer,
        "APPLE_INSTALLER_CERTIFICATE_PASSWORD": PASSWORD,
        "AZURE_CLIENT_SECRET_EXPIRES": "2999-01-01",
        "AZURE_IDENTITY_VALIDATION_EXPIRES": "2999-01-01",
    }


@pytest.fixture(scope="module")
def env(tmp_path_factory: pytest.TempPathFactory) -> dict[str, str]:
    """Two certificates that expire in 100 days, one with each .p12 encryption."""
    root = tmp_path_factory.mktemp("certificates")
    return secrets(
        p12(root / "application", APPLICATION),
        p12(root / "installer", INSTALLER, legacy=False),
    )


@pytest.fixture(scope="module")
def ends(env: dict[str, str]) -> list[datetime]:
    """The expiry of each certificate. They can differ by some seconds."""
    return [expiry(secret, kind, env) for secret, kind in CERTIFICATES.items()]


@pytest.fixture(scope="module")
def expires(ends: list[datetime]) -> datetime:
    """The earlier expiry of the two certificates."""
    return min(ends)


class TestCheck:
    def test_should_read_the_expiry(self, expires: datetime) -> None:
        left = expires - datetime.now(UTC)
        assert timedelta(days=99) < left <= timedelta(days=100)

    def test_should_pass_with_more_than_45_days_left(
        self, env: dict[str, str], ends: list[datetime]
    ) -> None:
        ok, lines = check(env, now=min(ends) - timedelta(days=45, seconds=1))
        assert ok
        assert lines.pop().startswith(f"{IDENTITY}: expires 2999-01-01, ")
        assert lines.pop().startswith(f"{AZURE}: expires 2999-01-01, ")
        assert lines == [
            f"{APPLICATION} certificate: expires {ends[0]:%Y-%m-%d}, 45 days left",
            f"{INSTALLER} certificate: expires {ends[1]:%Y-%m-%d}, 45 days left",
        ]

    def test_should_fail_with_less_than_45_days_left(
        self, env: dict[str, str], ends: list[datetime]
    ) -> None:
        ok, lines = check(env, now=min(ends) - timedelta(days=44, hours=12))
        assert not ok
        assert lines == [
            f"{APPLICATION} certificate: expires {ends[0]:%Y-%m-%d}, 44 days left",
            f"{INSTALLER} certificate: expires {ends[1]:%Y-%m-%d}, 44 days left",
            *lines[2:4],
            f"{ERROR}APPLE_CERTIFICATE, APPLE_INSTALLER_CERTIFICATE",
        ]

    def test_should_fail_at_the_expiry(
        self, env: dict[str, str], ends: list[datetime]
    ) -> None:
        ok, lines = check(env, now=max(ends))
        assert not ok
        assert lines[0] == f"{APPLICATION} certificate: expired {ends[0]:%Y-%m-%d}"
        assert lines[1] == f"{INSTALLER} certificate: expired {ends[1]:%Y-%m-%d}"
        assert lines[-1] == f"{ERROR}APPLE_CERTIFICATE, APPLE_INSTALLER_CERTIFICATE"

    @pytest.mark.parametrize(
        ("index", "name", "label"),
        [
            (2, "AZURE_CLIENT_SECRET", AZURE),
            (3, "AZURE_IDENTITY_VALIDATION", IDENTITY),
        ],
    )
    @pytest.mark.parametrize(
        ("hours", "good", "state"),
        [
            (45 * 24 + 1, True, "expires 2027-03-01, 45 days left"),
            (45 * 24, False, "expires 2027-03-01, 45 days left"),
            (0, False, "expired 2027-03-01"),
        ],
    )
    def test_should_judge_a_recorded_end_date(
        self,
        env: dict[str, str],
        index: int,
        name: str,
        label: str,
        hours: int,
        good: bool,
        state: str,
    ) -> None:
        end = datetime(2027, 3, 1, tzinfo=UTC)
        dated = {**env, f"{name}_EXPIRES": "2027-03-01"}
        _, lines = check(dated, now=end - timedelta(hours=hours))
        assert lines[index] == f"{label}: {state}"
        assert (name in lines[-1]) is not good

    @pytest.mark.parametrize("value", ["", "soon", "2027-13-01"])
    def test_should_fail_without_a_valid_end_date(
        self, env: dict[str, str], expires: datetime, value: str
    ) -> None:
        dated = {**env, "AZURE_CLIENT_SECRET_EXPIRES": value}
        ok, lines = check(dated, now=expires - timedelta(days=60))
        assert not ok
        assert lines[2] == f"{AZURE}: has no valid end date"
        assert lines[4:] == [f"{ERROR}AZURE_CLIENT_SECRET"]

    def test_should_fit_every_credential_in_the_slack_digest(self) -> None:
        ok, lines = check({}, now=datetime.now(UTC))
        assert not ok
        names = ", ".join([*CERTIFICATES, *DATED])
        assert lines[-1] == f"{ERROR}{names}"
        assert len(lines[-1].removeprefix("::error::")) <= MAX_CAUSE

    @pytest.mark.parametrize(
        ("suffix", "value", "problem"),
        [
            ("", "", "has no value"),
            ("_PASSWORD", "", "its password has no value"),
            ("", "a", "is not base64"),
            ("", "aaaa", "cannot be read with its password"),
            ("_PASSWORD", "wrong", "cannot be read with its password"),
        ],
    )
    def test_should_name_every_certificate_it_cannot_read(
        self,
        env: dict[str, str],
        expires: datetime,
        suffix: str,
        value: str,
        problem: str,
    ) -> None:
        now = expires - timedelta(days=60)
        ok, lines = check({**env, f"APPLE_CERTIFICATE{suffix}": value}, now=now)
        assert not ok
        assert lines[0] == f"{APPLICATION} certificate: {problem}"
        assert lines[1].startswith(f"{INSTALLER} certificate: expires ")
        assert lines[4:] == [f"{ERROR}APPLE_CERTIFICATE"]

        both = {f"{secret}{suffix}": value for secret in CERTIFICATES}
        ok, lines = check({**env, **both}, now=now)
        assert not ok
        assert lines[4:] == [f"{ERROR}APPLE_CERTIFICATE, APPLE_INSTALLER_CERTIFICATE"]

    def test_should_fail_for_certificates_of_the_other_type(
        self, env: dict[str, str], expires: datetime
    ) -> None:
        swapped = {
            **env,
            "APPLE_CERTIFICATE": env["APPLE_INSTALLER_CERTIFICATE"],
            "APPLE_INSTALLER_CERTIFICATE": env["APPLE_CERTIFICATE"],
        }
        ok, lines = check(swapped, now=expires - timedelta(days=60))
        assert not ok
        assert lines[0] == f"{APPLICATION} certificate: holds no {APPLICATION}"
        assert lines[1] == f"{INSTALLER} certificate: holds no {INSTALLER}"


class TestScript:
    @pytest.mark.parametrize(("days", "code"), [(60, 0), (40, 1)])
    def test_should_exit_by_the_days_left_and_print_no_secret(
        self, tmp_path: Path, env: dict[str, str], days: int, code: int
    ) -> None:
        application = p12(tmp_path / "application", APPLICATION, days=days)
        work = tmp_path / "work"
        work.mkdir()
        result = subprocess.run(
            [sys.executable, str(SCRIPT)],
            cwd=work,
            env={**env, "APPLE_CERTIFICATE": application},
            capture_output=True,
            text=True,
        )
        assert result.returncode == code
        assert result.stderr == ""
        assert len(result.stdout.splitlines()) == 4 + code
        assert result.stdout.count("::error::") == code
        for private in (OWNER, "TEAM", PASSWORD, application[:40]):
            assert private not in result.stdout
        assert list(work.iterdir()) == []
