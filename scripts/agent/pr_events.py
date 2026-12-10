#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The GitHub event subscriptions of the `gh` login (`gh event`, a preview), and the
listener process of each one. An event only says that a PR changed: read the PR after
it."""

import json
import subprocess
import sys
from typing import Any

EVENTS = (
    "com.github.pull_request.review.submitted.v1",
    "com.github.pull_request.state.changed.v1",
    "com.github.pull_request.head.changed.v1",
    "com.github.pull_request.merge_conflict.v1",
    "com.github.pull_request.check_suite.status.changed.v1",
)
TIMEOUT = 60


class Refused(Exception):
    """GitHub refused a subscription, for example at the limit of the account or with
    the preview off."""


def _gh(*args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["gh", "event", "subscription", *args],
        capture_output=True,
        text=True,
        timeout=TIMEOUT,
    )


def subscriptions() -> list[dict[str, Any]]:
    """Every subscription of the login, with its id, resourceUrl, eventTypes, and
    expiresAt."""
    fields = "id,resourceUrl,eventTypes,expiresAt"
    proc = _gh("list", "--limit", "1000", "--json", fields)
    if proc.returncode != 0:
        raise Refused(" ".join(proc.stderr.split()))
    subs: list[dict[str, Any]] = json.loads(proc.stdout or "[]")
    return subs


def find(subs: list[dict[str, Any]], url: str) -> dict[str, Any] | None:
    """The subscription of url that delivers every event of EVENTS, so a listener
    reuses it instead of making a second one."""
    for sub in subs:
        if sub["resourceUrl"] == url and set(EVENTS) <= set(sub["eventTypes"]):
            return sub
    return None


def create(url: str) -> str:
    """Subscribes to EVENTS of url and returns the id. GitHub returns the active
    subscription when one exists."""
    proc = _gh("create", "--resource", url, "--event", ",".join(EVENTS))
    if proc.returncode != 0:
        raise Refused(" ".join(proc.stderr.split()))
    return proc.stdout.strip()


def delete(id: str) -> None:
    """Deletes a subscription, which frees a place under the limit of the account. A
    failure is left to the 24 hour expiry."""
    try:
        proc = _gh("delete", id)
    except (subprocess.SubprocessError, OSError) as e:
        print(f"could not delete subscription {id}: {e}", file=sys.stderr)
        return
    if proc.returncode != 0:
        error = " ".join(proc.stderr.split())
        print(f"could not delete subscription {id}: {error}", file=sys.stderr)


def listen(id: str) -> subprocess.Popen[str]:
    """Starts a listener that prints the type of each event of subscription id, one
    per line, until it is stopped. Its stderr gets a line each time the stream
    attaches, after which the PR must be read again."""
    return subprocess.Popen(
        ["gh", "event", "listen", "--subscription", id, "--follow", "--jq", ".type"],
        stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        bufsize=1,
    )
