#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from synnax import task
from synnax.link.backup.types_gen import TaskConfig
from synnax.link.types_gen import Key as LinkKey
from x.telem import CrudeTimeSpan, TimeSpan


class Task(task.StarterStopperMixin, task.JSONConfigMixin[TaskConfig], task.Protocol):
    """A task that keeps the newest backups of a linked Core on this one. When that Core
    is gone, an administrator of this Core downloads them with
    ``client.links.backups``. Its status tells when the newest backup was made, and why
    the last one failed.

    :param internal: An existing task for deserialization.
    :param name: A human-readable name for the task.
    :param link: The key of the link to the Core. A link has at most one backup task.
    :param interval: The time from the start of one backup to the next, one hour at
        least.
    :param keep: The number of backups to keep. A new one replaces the oldest.
    :param auto_start: Whether to start the task automatically when configured.
    """

    TYPE = "link_backup"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        name: str = "",
        link: LinkKey | None = None,
        interval: CrudeTimeSpan = 24 * TimeSpan.HOUR,
        keep: int = 7,
        auto_start: bool = False,
    ) -> None:
        if self._wrap(internal, name, TaskConfig):
            return
        if link is None:
            raise ValueError("a link backup task needs a link")
        self.config = TaskConfig(
            link=link,
            interval=TimeSpan(interval),
            keep=keep,
            auto_start=auto_start,
        )
