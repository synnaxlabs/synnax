#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

from conftest import Secrets
from logins import LIFETIME, MAX_HOLDERS, PREFIX, Login, Logins

NOW = 1_800_000_000
YEAR = 365 * 24 * 3600
NAME = f"{PREFIX}login-ada"


def logins(secrets: Secrets) -> Logins:
    return Logins(secrets=secrets, role="AROAROLE")


def stored() -> tuple[Secrets, Logins, Login]:
    """Returns the secrets that hold login login-ada, the logins that read them, and the
    login."""
    secrets = Secrets()
    secrets.tags[NAME] = {"agent": "claude", "expires": str(NOW)}
    logs = logins(secrets)
    return secrets, logs, logs.read()["login-ada"]


def login(
    *,
    expires: int,
    limited_until: int = 0,
    broken: bool = False,
    holders: list[str] | None = None,
) -> Login:
    return Login(
        name="login-ada",
        arn="a",
        agent="claude",
        expires=expires,
        limited_until=limited_until,
        broken=broken,
        holders=holders or [],
    )


class TestLogin:
    """Tests for whether a seat may start on a login."""

    def test_should_be_usable_before_it_expires(self) -> None:
        assert login(expires=NOW + 1).usable(now=NOW)

    def test_should_not_be_usable_once_it_expires(self) -> None:
        assert not login(expires=NOW).usable(now=NOW)

    def test_should_not_be_usable_while_limited(self) -> None:
        limited = login(expires=NOW + YEAR, limited_until=NOW + 1)
        assert not limited.usable(now=NOW)
        assert limited.usable(now=NOW + 1)

    def test_should_not_be_usable_when_broken(self) -> None:
        assert not login(expires=NOW + YEAR, broken=True).usable(now=NOW)

    def test_should_not_be_usable_with_the_most_holders(self) -> None:
        full = login(expires=NOW + YEAR, holders=["h"] * MAX_HOLDERS)
        assert not full.usable(now=NOW)

    def test_should_be_stored_a_lifetime_before_it_expires(self) -> None:
        assert login(expires=NOW + LIFETIME).stored == NOW


class TestLogins:
    """Tests for reading logins and writing their tags."""

    def test_should_list_the_logins_from_their_tags(self) -> None:
        secrets = Secrets()
        secrets.tags[f"{PREFIX}login-ada"] = {
            "agent": "claude",
            "expires": str(NOW),
            "limited-until": "5",
            "broken": "",
            "holders": "AROAROLE:i-1 AROAROLE:i-2",
        }
        secrets.tags[f"{PREFIX}login-bo"] = {"agent": "claude", "expires": str(NOW)}
        secrets.tags["other"] = {}
        assert logins(secrets).read() == {
            "login-ada": Login(
                name="login-ada",
                arn=f"arn:{PREFIX}login-ada",
                agent="claude",
                expires=NOW,
                limited_until=5,
                broken=True,
                holders=["AROAROLE:i-1", "AROAROLE:i-2"],
            ),
            "login-bo": Login(
                name="login-bo",
                arn=f"arn:{PREFIX}login-bo",
                agent="claude",
                expires=NOW,
            ),
        }

    def test_should_skip_a_login_deleted_after_the_list(self) -> None:
        secrets = Secrets()
        for name in ("login-ada", "login-bo", "login-cy"):
            secrets.tags[f"{PREFIX}{name}"] = {"agent": "claude", "expires": str(NOW)}
        secrets.deleted.add(f"{PREFIX}login-ada")
        secrets.gone.add(f"{PREFIX}login-bo")
        assert list(logins(secrets).read()) == ["login-cy"]

    def test_should_fail_on_a_login_without_an_expiry(self) -> None:
        secrets = Secrets()
        secrets.tags[f"{PREFIX}login-ada"] = {"agent": "claude"}
        with pytest.raises(KeyError):
            logins(secrets).read()

    def test_should_fail_on_a_login_with_an_expiry_that_is_not_whole(self) -> None:
        secrets = Secrets()
        secrets.tags[f"{PREFIX}login-ada"] = {"agent": "claude", "expires": "1.5"}
        with pytest.raises(ValueError, match="invalid literal"):
            logins(secrets).read()

    def test_should_name_a_holder_by_the_session_of_its_seat(self) -> None:
        assert logins(Secrets()).holder("i-1") == "AROAROLE:i-1"

    def test_should_write_and_clear_the_holders(self) -> None:
        secrets, logs, found = stored()
        logs.hold(found, holders=["AROAROLE:i-1", "AROAROLE:i-2"])
        assert secrets.tags[NAME]["holders"] == "AROAROLE:i-1 AROAROLE:i-2"
        logs.hold(found, holders=[])
        assert "holders" not in secrets.tags[NAME]
        assert found.holders == []

    def test_should_record_a_usage_limit(self) -> None:
        secrets, logs, found = stored()
        logs.limit(found, until=NOW + 60)
        assert secrets.tags[NAME]["limited-until"] == str(NOW + 60)
        assert found.limited_until == NOW + 60

    def test_should_record_a_rejected_token(self) -> None:
        secrets, logs, found = stored()
        logs.reject(found, at=NOW - 60)
        assert secrets.tags[NAME]["broken"] == str(NOW - 60)
        assert found.broken

    def test_should_keep_the_login_when_a_write_fails(self) -> None:
        secrets, logs, found = stored()
        secrets.failing = True
        with pytest.raises(PermissionError):
            logs.hold(found, holders=["AROAROLE:i-1"])
        with pytest.raises(PermissionError):
            logs.limit(found, until=NOW + 60)
        with pytest.raises(PermissionError):
            logs.reject(found, at=NOW - 60)
        assert found.holders == []
        assert found.limited_until == 0
        assert not found.broken
