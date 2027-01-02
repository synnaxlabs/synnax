#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import project as project_
from synnax.git import remote, unit


class _CommitRequest(BaseModel):
    message: str
    project: project_.Key | None = None
    paths: list[str] | None = None


class _CommitResponse(BaseModel):
    commit: str


class _PushResponse(BaseModel):
    push: remote.Push


class Client:
    """The clients of the Git resources in a Core, its commits, and the push to its Git
    remote.
    """

    _no_read_timeout: UnaryClient

    changes: unit.ChangesClient
    """Tells what the Core changed since the last commit to Git."""
    remotes: remote.Client
    """Connects the Core to the Git repository of its configuration."""
    units: unit.Client
    """Tells how far each project, and the Global tier, is behind Git."""

    def __init__(self, *, client: UnaryClient, no_read_timeout: UnaryClient) -> None:
        """
        :param client: Sends the requests that the Core answers by itself.
        :param no_read_timeout: Sends the requests that can wait for the Git host. The
            Core limits that wait, so this client must have no read timeout.
        """
        self._no_read_timeout = no_read_timeout
        self.changes = unit.ChangesClient(client=no_read_timeout)
        self.remotes = remote.Client(client=client)
        self.units = unit.Client(client=client)

    def commit(
        self,
        message: str,
        *,
        project: project_.Key | None = None,
        paths: list[str] | None = None,
    ) -> str:
        """Commits what the Core changed in one project, or in the Global tier, with the
        caller as the author. The commit stays in the Core until a push.

        :param message: Says what changed.
        :param project: The key of the project to commit. With none, the Core commits
            the Global tier.
        :param paths: The files to commit, as ``changes.retrieve`` gives them. When
            ``None``, the Core commits each added and changed file, and refuses when the
            caller cannot see one of them. An empty list commits nothing. A removed file
            stays in Git unless its path is here.
        :returns: The hash of the commit, or of the last one when there is no change.
        :raises PullFirst: If Git has another change of a file since the last commit of
            the project. The Core then commits nothing.
        :raises ValidationError: If the message is empty, or a path has no change.
        :raises NotFoundError: If the project does not exist, or the Core has no Git
            remote.
        :raises AccessDenied: If the caller cannot commit the project, or cannot
            retrieve a record of the commit or a record that one links to.
        """
        req = _CommitRequest(message=message, project=project, paths=paths)
        return self._no_read_timeout.send("/git/commit", req, _CommitResponse).commit

    def push(self) -> remote.Push:
        """Pushes the commits of the Core to the Git remote, with the caller as the
        author.

        When the branch on the Git host has other commits, the Core merges them first.
        When both sides changed the same file, or the host protects the branch, the
        commits go to a new branch.

        :returns: What became of the push.
        :raises NotFoundError: If the Core has no Git remote.
        :raises AccessDenied: If the caller cannot update the Git remote.
        """
        return self._no_read_timeout.send("/git/push", Empty(), _PushResponse).push
