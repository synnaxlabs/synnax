#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Renames the shared Claude logins to login-<account>, once.

    uv run rename_logins.py          # prints what it would do, and changes nothing
    uv run rename_logins.py --apply  # renames the logins

Run it with the scaler switch off and every seat stopped, so that no seat holds a
login. For each login in RENAMES, it creates the new secret with the value and tags of
the old one, then schedules the old one for deletion with a recovery window of
RECOVERY_DAYS. The value stays in memory: the script never prints it or writes it to
disk. It is safe to run again: a login that is already renamed is skipped."""

import argparse
import re
from collections.abc import Sequence
from typing import Any, Protocol

import boto3
from mypy_boto3_secretsmanager.type_defs import TagTypeDef

from logins import PREFIX

RENAMES = {
    "claude-1-patrick.claude": "login-patrick-claude",
    "claude-2-patrickdotson11": "login-patrickdotson11",
    "claude-3-patrick.claude2": "login-patrick-claude2",
    "claude-4-teddy": "login-teddy",
    "claude-5-patrick": "login-patrick",
    "claude-6-bobbyjoe": "login-bobbyjoe",
    "claude-7-beyonce": "login-beyonce",
    # The owner of this login is not known.
    "review-2": "login-unknown",
}
RECOVERY_DAYS = 30
NAME = re.compile(r"login-[a-z0-9-]+")


class Errors(Protocol):
    @property
    def ResourceNotFoundException(self) -> type[Exception]: ...


class Secrets(Protocol):
    """The Secrets Manager calls rename() makes."""

    @property
    def exceptions(self) -> Errors: ...

    def describe_secret(self, *, SecretId: str) -> Any: ...

    def get_secret_value(self, *, SecretId: str) -> Any: ...

    def create_secret(
        self,
        *,
        Name: str,
        SecretString: str,
        Tags: Sequence[TagTypeDef],
    ) -> object: ...

    def delete_secret(self, *, SecretId: str, RecoveryWindowInDays: int) -> object: ...


def _describe(secrets: Secrets, name: str) -> Any | None:
    """The secret of the login name, or None when it does not exist or is deleted."""
    try:
        secret = secrets.describe_secret(SecretId=f"{PREFIX}{name}")
    except secrets.exceptions.ResourceNotFoundException:
        return None
    return None if "DeletedDate" in secret else secret


def rename(secrets: Secrets, old: str, new: str, *, apply: bool) -> str:
    """Renames the login old to new, and returns one line that says what it did, or
    would do when not apply.

    :raises ValueError: when new is not login-<account>, old is missing, a seat holds
    old, or new exists with another value.
    """
    if not NAME.fullmatch(new):
        raise ValueError(f"{new}: login names are login-<account>")
    source = _describe(secrets, old)
    target = _describe(secrets, new)
    if source is None:
        if target is None:
            raise ValueError(f"{old}: no such login")
        return f"{old} -> {new}: already renamed"
    tags: dict[str, str] = {t["Key"]: t["Value"] for t in source.get("Tags", [])}
    if "holders" in tags:
        raise ValueError(f"{old}: a seat holds it, stop every seat first")
    keys = ", ".join(sorted(tags))
    if target is None:
        action = f"create with the value and tags ({keys})"
    else:
        action = "already created"
    line = f"{old} -> {new}: {action}, delete the old one in {RECOVERY_DAYS} days"
    if not apply:
        return line
    value = secrets.get_secret_value(SecretId=source["ARN"])["SecretString"]
    if target is None:
        name = f"{PREFIX}{new}"
        copied: list[TagTypeDef] = [{"Key": k, "Value": v} for k, v in tags.items()]
        # Every login uses the default key, as seat.sh stores it.
        secrets.create_secret(Name=name, SecretString=value, Tags=copied)
    elif secrets.get_secret_value(SecretId=target["ARN"])["SecretString"] != value:
        raise ValueError(f"{new}: exists with another value")
    secrets.delete_secret(SecretId=source["ARN"], RecoveryWindowInDays=RECOVERY_DAYS)
    return line


def main() -> None:
    p = argparse.ArgumentParser(description=(__doc__ or "").split("\n", 1)[0])
    p.add_argument("--apply", action="store_true", help="rename, not only print")
    apply = p.parse_args().apply
    # The fleet controller and the jobs read the logins in this region.
    secrets = boto3.client("secretsmanager", region_name="us-east-1")
    if not apply:
        print("Dry run: nothing changes. Run with --apply to rename.")
    for old, new in RENAMES.items():
        print(rename(secrets, old, new, apply=apply))


if __name__ == "__main__":
    main()
