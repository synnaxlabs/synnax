#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from uuid import uuid4

import pytest

import freighter
import synnax as sy
from synnax.exceptions import create_registry


@pytest.mark.license
class TestLicenseClient:
    """Tests for the license client."""

    def test_retrieve(self, client: sy.Synnax) -> None:
        """Should report the Core's license state and host fingerprint."""
        info = client.license.retrieve()
        assert all(re.fullmatch(r"(2:)?[0-9a-f]{64}", h) for h in info.fingerprint)
        pbkdf2 = [h for h in info.fingerprint if h.startswith("2:")]
        assert len(pbkdf2) == len(info.fingerprint) - len(pbkdf2)
        assert (info.license is None) == (info.state == "missing")

    def test_activate_invalid_key(self, client: sy.Synnax) -> None:
        """Should refuse a license key that cannot be verified."""
        with pytest.raises(sy.InvalidLicense):
            client.license.activate("not-a-license-key")

    def test_deactivate_unknown(self, client: sy.Synnax) -> None:
        """Should change nothing when the Core does not hold the license."""
        before = client.license.retrieve()
        after = client.license.deactivate(uuid4())
        assert after.state == before.state
        assert after.license == before.license

    @pytest.mark.parametrize(
        ("type_", "exc"),
        [
            ("sy.license", sy.LicenseError),
            ("sy.license.missing", sy.MissingLicense),
            ("sy.license.expired", sy.ExpiredLicense),
            ("sy.license.invalid", sy.InvalidLicense),
            ("sy.license.edition", sy.LicenseEditionMismatch),
            ("sy.license.fingerprint", sy.LicenseFingerprintMismatch),
            ("sy.license.too_many", sy.LicenseLimitExceeded),
            ("sy.license.unknown", sy.LicenseError),
        ],
    )
    def test_decode(self, type_: str, exc: type[sy.LicenseError]) -> None:
        """Should decode each license error type the Core sends."""
        err = create_registry().decode(
            freighter.ExceptionPayload(type=type_, data="refused")
        )
        assert type(err) is exc
        assert str(err) == "refused"
