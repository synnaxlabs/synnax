#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence

from synnax import task
from synnax.link.copy.types_gen import Config, ProjectPair, Source
from synnax.link.types_gen import Key as LinkKey
from x.telem import CrudeTimestamp, Timestamp


class Task(task.StarterStopperMixin, task.JSONConfigMixin[Config], task.Protocol):
    """A task that copies stored channels to a linked Core and keeps the copies up to
    date. Each copy has the same path there. ``client.links.copies.plan`` shows the
    projects that a start creates and the paths that are not free. A Core has at most
    one copy task for each other Core.

    :param internal: An existing task for deserialization.
    :param name: A human-readable name for the task.
    :param link: The key of the link to the Core that gets the copy.
    :param sources: The channels to copy. None copies the whole Core, except its own
        metrics.
    :param projects: The projects picked on the other Core. The channels of any other
        project go to the project with its name.
    :param start: The time from which on samples are copied. None copies every stored
        sample.
    :param keeps_deleted: Whether the copy keeps the samples that a person deletes on
        this Core.
    :param auto_start: Whether to start the task automatically when configured.
    """

    TYPE = "link_copy"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        name: str = "",
        link: LinkKey | None = None,
        sources: Sequence[Source] | None = None,
        projects: Sequence[ProjectPair] = (),
        start: CrudeTimestamp | None = None,
        keeps_deleted: bool = False,
        auto_start: bool = False,
    ) -> None:
        if self._wrap(internal, name, Config):
            return
        if link is None:
            raise ValueError("a link copy task needs a link")
        self.config = Config(
            link=link,
            sources=[Source()] if sources is None else list(sources),
            projects=list(projects),
            from_=Timestamp(0 if start is None else start),
            keeps_deleted=keeps_deleted,
            auto_start=auto_start,
        )
