#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import sys
from collections.abc import Sequence
from typing import Any

import pytest
from mypy_boto3_secretsmanager.type_defs import TagTypeDef

import rename_logins
from logins import PREFIX
from rename_logins import NAME, RECOVERY_DAYS, RENAMES, main, rename

OLD = "claude-1-patrick.claude"
NEW = "login-patrick-claude"


class NotFound(Exception):
    pass


class Errors:
    ResourceNotFoundException = NotFound


class Store:
    """Stands in for Secrets Manager: the value and tags of each secret by name, and
    the secrets scheduled for deletion with their recovery window."""

    exceptions = Errors()

    def __init__(self) -> None:
        self.values: dict[str, str] = {}
        self.tags: dict[str, dict[str, str]] = {}
        self.deleted: dict[str, int] = {}
        self.reads = 0

    def put(self, name: str, value: str, **tags: str) -> None:
        self.values[f"{PREFIX}{name}"] = value
        self.tags[f"{PREFIX}{name}"] = tags

    def describe_secret(self, *, SecretId: str) -> dict[str, Any]:
        name = SecretId.removeprefix("arn:")
        if name not in self.values:
            raise NotFound(name)
        tags = [{"Key": k, "Value": v} for k, v in self.tags[name].items()]
        secret: dict[str, Any] = {"Name": name, "ARN": f"arn:{name}", "Tags": tags}
        if name in self.deleted:
            secret["DeletedDate"] = "2026-12-10"
        return secret

    def get_secret_value(self, *, SecretId: str) -> dict[str, str]:
        self.reads += 1
        return {"SecretString": self.values[SecretId.removeprefix("arn:")]}

    def create_secret(
        self,
        *,
        Name: str,
        SecretString: str,
        Tags: Sequence[TagTypeDef],
    ) -> None:
        self.values[Name] = SecretString
        self.tags[Name] = {t["Key"]: t["Value"] for t in Tags}

    def delete_secret(self, *, SecretId: str, RecoveryWindowInDays: int) -> None:
        self.deleted[SecretId.removeprefix("arn:")] = RecoveryWindowInDays


@pytest.fixture
def store() -> Store:
    s = Store()
    s.put(OLD, "sk-ant-oat01-x", project="synnax-agents", agent="claude", expires="9")
    return s


class TestRename:
    def test_should_copy_the_value_and_tags_then_delete_the_old_login(
        self, store: Store
    ) -> None:
        rename(store, OLD, NEW, apply=True)
        assert store.values[f"{PREFIX}{NEW}"] == "sk-ant-oat01-x"
        assert store.tags[f"{PREFIX}{NEW}"] == {
            "project": "synnax-agents",
            "agent": "claude",
            "expires": "9",
        }
        assert store.deleted == {f"{PREFIX}{OLD}": RECOVERY_DAYS}

    def test_should_change_and_read_nothing_on_a_dry_run(self, store: Store) -> None:
        line = rename(store, OLD, NEW, apply=False)
        assert line == (
            f"{OLD} -> {NEW}: create with the value and tags (agent, expires,"
            f" project), delete the old one in {RECOVERY_DAYS} days"
        )
        assert f"{PREFIX}{NEW}" not in store.values
        assert store.deleted == {}
        assert store.reads == 0

    def test_should_never_return_the_value(self, store: Store) -> None:
        assert "sk-ant" not in rename(store, OLD, NEW, apply=True)

    def test_should_skip_a_login_that_is_already_renamed(self, store: Store) -> None:
        rename(store, OLD, NEW, apply=True)
        assert rename(store, OLD, NEW, apply=True) == f"{OLD} -> {NEW}: already renamed"

    def test_should_delete_the_old_login_after_a_run_that_stopped_before_it(
        self, store: Store
    ) -> None:
        store.put(NEW, "sk-ant-oat01-x", agent="claude", expires="9")
        rename(store, OLD, NEW, apply=True)
        assert store.deleted == {f"{PREFIX}{OLD}": RECOVERY_DAYS}

    def test_should_refuse_when_the_new_login_has_another_value(
        self, store: Store
    ) -> None:
        store.put(NEW, "sk-ant-oat01-y", agent="claude", expires="9")
        with pytest.raises(ValueError, match="another value"):
            rename(store, OLD, NEW, apply=True)
        assert store.deleted == {}

    def test_should_refuse_a_login_that_a_seat_holds(self, store: Store) -> None:
        store.tags[f"{PREFIX}{OLD}"]["holders"] = "AROA:i-1"
        with pytest.raises(ValueError, match="a seat holds it"):
            rename(store, OLD, NEW, apply=True)
        assert f"{PREFIX}{NEW}" not in store.values

    def test_should_refuse_a_missing_login(self, store: Store) -> None:
        with pytest.raises(ValueError, match="no such login"):
            rename(store, "claude-9", "login-nobody", apply=True)

    def test_should_refuse_a_new_name_without_the_login_prefix(
        self, store: Store
    ) -> None:
        with pytest.raises(ValueError, match="login-<account>"):
            rename(store, OLD, "patrick.claude", apply=True)


def test_should_give_every_login_a_valid_and_unique_name() -> None:
    assert all(NAME.fullmatch(new) for new in RENAMES.values())
    assert len(set(RENAMES.values())) == len(RENAMES)


class TestMain:
    @pytest.fixture
    def full(self, monkeypatch: pytest.MonkeyPatch) -> Store:
        s = Store()
        for old in RENAMES:
            s.put(old, "sk-ant-oat01-x", agent="claude", expires="9")
        monkeypatch.setattr(rename_logins.boto3, "client", lambda *_, **__: s)
        return s

    def test_should_only_print_without_apply(
        self,
        full: Store,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        monkeypatch.setattr(sys, "argv", ["rename_logins.py"])
        main()
        out = capsys.readouterr().out.splitlines()
        assert out[0].startswith("Dry run")
        assert len(out) == len(RENAMES) + 1
        assert full.deleted == {}

    def test_should_rename_every_login_with_apply(
        self, full: Store, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(sys, "argv", ["rename_logins.py", "--apply"])
        main()
        assert set(full.deleted) == {f"{PREFIX}{old}" for old in RENAMES}
        assert all(f"{PREFIX}{new}" in full.values for new in RENAMES.values())
