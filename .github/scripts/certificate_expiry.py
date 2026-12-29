#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# cspell:words clcerts enddate nameopt nokeys noout passin

"""Fails when a signing credential expires within WARN, has expired, or cannot be read.

Prints one line for each credential, with its type and its expiry only: the subject of a
certificate names a person or a team, and the logs are public. One error line then names
every credential that needs a person.

Usage: certificate_expiry.py. Reads each secret in CERTIFICATES, a base64-encoded .p12,
from the environment variable of the same name, and its password from <name>_PASSWORD.
Reads the end date of each credential in DATED, as YYYY-MM-DD, from <name>_EXPIRES.
Needs OpenSSL 3 or later.
"""

import base64
import binascii
import os
import re
import ssl
import subprocess
import sys
from collections.abc import Mapping
from datetime import UTC, datetime, timedelta
from functools import partial

WARN = timedelta(days=45)
# The type that the common name of the certificate in each secret starts with.
CERTIFICATES = {
    "APPLE_CERTIFICATE": "Developer ID Application",
    "APPLE_INSTALLER_CERTIFICATE": "Developer ID Installer",
}
# Credentials that do not hold their own expiry, and what each one is.
DATED = {
    "AZURE_CLIENT_SECRET": "Windows signing secret",
    "AZURE_IDENTITY_VALIDATION": "Windows signing identity",
}
_PEM = re.compile(
    rb"-----BEGIN CERTIFICATE-----.+?-----END CERTIFICATE-----", re.DOTALL
)


def _openssl(args: list[str], data: bytes, env: Mapping[str, str]) -> bytes:
    run = subprocess.run(["openssl", *args], input=data, env=env, capture_output=True)
    if run.returncode != 0:
        raise ValueError("cannot be read with its password")
    return run.stdout


def expiry(secret: str, kind: str, env: Mapping[str, str]) -> datetime:
    """Returns when the first certificate of kind in the .p12 of secret expires. Raises
    ValueError, with no part of the secret, when there is none."""
    password = f"{secret}_PASSWORD"
    if not env.get(secret):
        raise ValueError("has no value")
    if not env.get(password):
        raise ValueError("its password has no value")
    try:
        p12 = base64.b64decode(env[secret])
    except binascii.Error:
        raise ValueError("is not base64") from None
    # Keychain Access encrypts a .p12 with ciphers that OpenSSL 3 reads only with
    # -legacy.
    args = ["pkcs12", "-legacy", "-clcerts", "-nokeys", "-passin", f"env:{password}"]
    found = []
    for pem in _PEM.findall(_openssl(args, p12, env)):
        args = ["x509", "-noout", "-enddate", "-subject", "-nameopt", "multiline"]
        text = _openssl(args, pem, env).decode()
        if re.search(rf"^\s*commonName\s*= {re.escape(kind)}\b", text, re.MULTILINE):
            end = text.partition("notAfter=")[2].splitlines()[0]
            found.append(datetime.fromtimestamp(ssl.cert_time_to_seconds(end), UTC))
    if not found:
        raise ValueError(f"holds no {kind}")
    return min(found)


def recorded(name: str, env: Mapping[str, str]) -> datetime:
    """Returns the end date written down for name. Raises ValueError when there is
    none."""
    try:
        return datetime.strptime(env.get(f"{name}_EXPIRES", ""), "%Y-%m-%d").replace(
            tzinfo=UTC
        )
    except ValueError:
        raise ValueError("has no valid end date") from None


def judge(expires: datetime, *, now: datetime) -> tuple[bool, str]:
    """Returns whether the credential needs no person yet, and its state."""
    left = expires - now
    day = f"{expires:%Y-%m-%d}"
    if left <= timedelta():
        return False, f"expired {day}"
    return left > WARN, f"expires {day}, {left.days} days left"


def check(env: Mapping[str, str], *, now: datetime) -> tuple[bool, list[str]]:
    """Returns whether no credential needs a person, and one line for each. When one
    does, a last line names every credential to renew."""
    reads = {
        secret: (f"{kind} certificate", partial(expiry, secret, kind, env))
        for secret, kind in CERTIFICATES.items()
    }
    reads |= {s: (label, partial(recorded, s, env)) for s, label in DATED.items()}
    lines = []
    renew = []
    for secret, (label, read) in reads.items():
        try:
            good, state = judge(read(), now=now)
        except ValueError as e:
            good, state = False, str(e)
        lines.append(f"{label}: {state}")
        if not good:
            renew.append(secret)
    if renew:
        # The Slack digest shows only the first error of a job, cut at MAX_CAUSE of
        # triage_failures.py, so it leaves out the states.
        lines.append(f"::error::Renew these credentials: {', '.join(renew)}")
    return not renew, lines


def main() -> None:
    ok, lines = check(os.environ, now=datetime.now(UTC))
    print("\n".join(lines))
    if not ok:
        sys.exit(1)


if __name__ == "__main__":
    main()
