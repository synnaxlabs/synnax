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

from certificate_expiry import CERTIFICATES, check, expiry, judge
from triage_failures import MAX_CAUSE

SCRIPT = Path(__file__).resolve().parents[1] / "certificate_expiry.py"
APPLICATION = "Developer ID Application"
INSTALLER = "Developer ID Installer"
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
def expiries(env: dict[str, str]) -> list[datetime]:
    """When each certificate expires. The second one can expire some seconds later."""
    return [expiry(secret, kind, env) for secret, kind in CERTIFICATES.items()]


@pytest.fixture(scope="module")
def expires(expiries: list[datetime]) -> datetime:
    """The earlier expiry of the two certificates."""
    return min(expiries)


class TestJudge:
    @pytest.mark.parametrize(
        ("left", "good", "state"),
        [
            (timedelta(days=45, seconds=1), True, "expires 2027-04-07, 45 days left"),
            (timedelta(days=45), False, "expires 2027-04-07, 45 days left"),
            (timedelta(seconds=1), False, "expires 2027-04-07, 0 days left"),
            (timedelta(), False, "expired 2027-04-07"),
        ],
    )
    def test_should_need_a_person_from_45_days_left(
        self, left: timedelta, good: bool, state: str
    ) -> None:
        expires = datetime(2027, 4, 7, 22, 26, 24, tzinfo=UTC)
        assert judge(expires, now=expires - left) == (good, state)


class TestCheck:
    def test_should_read_the_expiry(self, expires: datetime) -> None:
        left = expires - datetime.now(UTC)
        assert timedelta(days=99) < left <= timedelta(days=100)

    def test_should_pass_when_no_certificate_needs_a_person(
        self, env: dict[str, str], expiries: list[datetime], expires: datetime
    ) -> None:
        ok, lines = check(env, now=expires - timedelta(days=60))
        assert ok
        application, installer = (
            f"expires {e:%Y-%m-%d}, 60 days left" for e in expiries
        )
        assert lines == [
            f"{APPLICATION} certificate: {application}",
            f"{INSTALLER} certificate: {installer}",
        ]

    def test_should_name_every_certificate_that_needs_a_person(
        self, env: dict[str, str], expiries: list[datetime], expires: datetime
    ) -> None:
        ok, lines = check(env, now=expires - timedelta(days=40))
        assert not ok
        application, installer = (
            f"expires {e:%Y-%m-%d}, 40 days left" for e in expiries
        )
        assert lines == [
            f"{APPLICATION} certificate: {application}",
            f"{INSTALLER} certificate: {installer}",
            f"::error::Renew these secrets: APPLE_CERTIFICATE ({application}), "
            f"APPLE_INSTALLER_CERTIFICATE ({installer})",
        ]
        assert len(lines[-1].removeprefix("::error::")) <= MAX_CAUSE

    def test_should_fail_after_the_expiry(
        self, env: dict[str, str], expiries: list[datetime]
    ) -> None:
        ok, lines = check(env, now=max(expiries))
        assert not ok
        assert f"APPLE_CERTIFICATE (expired {expiries[0]:%Y-%m-%d})" in lines[-1]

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
        error = "::error::Renew these secrets: APPLE_CERTIFICATE"
        assert lines[2:] == [f"{error} ({problem})"]

        both = {f"{secret}{suffix}": value for secret in CERTIFICATES}
        ok, lines = check({**env, **both}, now=now)
        assert not ok
        assert lines[2:] == [
            f"{error} ({problem}), APPLE_INSTALLER_CERTIFICATE ({problem})"
        ]
        assert len(lines[2].removeprefix("::error::")) <= MAX_CAUSE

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
        assert len(lines[2].removeprefix("::error::")) <= MAX_CAUSE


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
        assert len(result.stdout.splitlines()) == 2 + code
        assert result.stdout.count("::error::") == code
        for private in (OWNER, "TEAM", PASSWORD, application[:40]):
            assert private not in result.stdout
        assert list(work.iterdir()) == []
