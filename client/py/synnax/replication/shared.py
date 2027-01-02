#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from dataclasses import dataclass
from typing import Protocol

from synnax import project
from synnax.replication.client import Client
from synnax.replication.types_gen import (
    ExistingProjectTarget,
    GlobalProjectTarget,
    GoneProjectTarget,
    MadeProjectTarget,
    ProjectPreview,
    ProjectTarget,
    Rule,
)


class _HasReplication(Protocol):
    @property
    def replication(self) -> Client: ...


@dataclass
class PathSender:
    """What one Core would send."""

    client: _HasReplication
    """A client of the Core that sends, as ``client.links.open`` returns it."""
    rule: Rule
    """The rule that the Core would get."""
    answers: list[ProjectPreview]
    """What ``preview_projects`` answers on that Core for the rule."""


@dataclass
class SharedPaths:
    """A project in which several Cores would write to the same paths."""

    to: ProjectTarget
    """The project on the Core that gets the copies."""
    count: int
    """How many paths more than one Core has."""
    first: str
    """The first of these paths. It starts below the project."""
    senders: list[int]
    """The positions of the Cores that have one of these paths, in ascending order."""


_TargetID = tuple[str, str]


def _target_id(to: ProjectTarget) -> _TargetID | None:
    match to:
        case GlobalProjectTarget():
            return "global", ""
        case MadeProjectTarget():
            return "made", to.name
        case ExistingProjectTarget():
            return "existing", str(to.key)
        case GoneProjectTarget():
            return None


@dataclass
class _Shared:
    to: ProjectTarget
    # The projects that go to the target, by the position of their Core.
    projects: dict[int, list[project.Key | None]]


def _shared(senders: list[PathSender]) -> list[_Shared]:
    targets: dict[_TargetID, _Shared] = {}
    for i, sender in enumerate(senders):
        for answer in sender.answers:
            if (target_id := _target_id(answer.to)) is None:
                continue
            target = targets.setdefault(target_id, _Shared(answer.to, {}))
            target.projects.setdefault(i, []).append(answer.project)
    return [t for t in targets.values() if len(t.projects) > 1]


def shared_paths(senders: list[PathSender]) -> list[SharedPaths]:
    """Returns the paths that more than one Core would write to: one entry for each
    project with such a path. Two Cores can share a project, but only one of them can
    have a path.

    It asks a Core for its paths only when another one has copies for the same project.
    It compares the new rules with each other. What is stored already shows in
    ``preview_projects``. It does not compare a channel of one Core with a folder of
    another, or the top of the Global tier with the top of a project.

    :param senders: The Cores, each with its rule and what it answered for the rule.
    :returns: One entry for each project with a path that more than one Core has.
    :raises AccessDeniedError: If the caller may not read what a rule copies.
    :raises LinkDown: If the link to one of the Cores is down.
    """
    shared = _shared(senders)
    paths: dict[tuple[int, project.Key | None], list[str]] = {}
    for i, sender in enumerate(senders):
        projects = [p for target in shared for p in target.projects.get(i, [])]
        if not projects:
            continue
        for answer in sender.client.replication.preview_paths(sender.rule, projects):
            paths[i, answer.project] = answer.paths
    found: list[SharedPaths] = []
    for target in shared:
        holders: dict[str, int] = {}
        both: dict[str, None] = {}
        cores: set[int] = set()
        for i, projects in target.projects.items():
            for path in (path for p in projects for path in paths[i, p]):
                holder = holders.setdefault(path, i)
                if holder != i:
                    both[path] = None
                    cores |= {holder, i}
        if both:
            found.append(
                SharedPaths(target.to, len(both), next(iter(both)), sorted(cores))
            )
    return found
