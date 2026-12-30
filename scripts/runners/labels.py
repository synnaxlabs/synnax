#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Keeps the labels of each runner GitHub lists the same as those of its pool, so a
change to STARTS also reaches the runners that are registered. Stepped by controller.py
each poll."""

from collections.abc import Iterable

import synnax as sy

from common import instance_for
from github import GitHub
from log import Log
from pools import STARTS

# GitHub sets these itself.
DEFAULTS = {"self-hosted", "linux", "windows", "x64"}
# The most runners one step changes, so a change of a whole pool does not hold up a
# poll.
BATCH = 5
# A runner is not changed again for this long, whether or not the change worked.
RETRY = 1 * sy.TimeSpan.MINUTE


def custom(labels: Iterable[str]) -> set[str]:
    """The labels that GitHub does not set itself, in lower case."""
    return {label.casefold() for label in labels} - DEFAULTS


def pool_labels(runner: str, *, found: dict[str, dict]) -> set[str] | None:
    """The custom labels of the runner's pool, from the Name tag of its instance. None
    for a runner with no instance or an instance outside every pool."""
    iid = instance_for(runner, found=found)
    if iid is None:
        return None
    start = STARTS.get(found[iid]["tags"].get("Name", ""))
    return None if start is None else custom(start[1].split(","))


class Labels:
    def __init__(self, *, github: GitHub, log: Log) -> None:
        self.github = github
        self.log = log
        self.tried: dict[str, sy.TimeStamp] = {}

    def step(
        self,
        listed: dict[str, set[str]],
        *,
        found: dict[str, dict],
        now: sy.TimeStamp,
    ) -> None:
        """Sets the labels of up to BATCH runners whose labels differ from their pool's.
        Ends at the first failure, which it logs, so an outage of GitHub costs a poll
        one timeout.

        :param listed: The labels of each runner GitHub lists.
        """
        changed = 0
        for runner in sorted(listed):
            wanted = pool_labels(runner, found=found)
            if wanted is None or wanted == custom(listed[runner]):
                continue
            tried = self.tried.get(runner)
            if tried is not None and now.span(tried) < RETRY:
                continue
            self.tried[runner] = now
            try:
                self.github.set_labels(runner, wanted)
            except Exception as e:
                self.log.error(f"{runner} labels", e)
                return
            self.log(f"{runner} labels set to {', '.join(sorted(wanted))}")
            changed += 1
            if changed == BATCH:
                return
