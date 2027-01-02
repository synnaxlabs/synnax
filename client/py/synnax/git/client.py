#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass, field

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import impact, project as project_
from synnax.git import remote, unit
from synnax.impact.client import _one_per_path, _wire_picks


class _CommitRequest(BaseModel):
    message: str
    project: project_.Key | None = None
    paths: list[str] | None = None


class _CommitResponse(BaseModel):
    commit: str


class _PushResponse(BaseModel):
    push: remote.Push


@dataclass(frozen=True)
class PullPlan:
    """What the pull of one unit does. A unit is one project, or the Global tier.

    Attributes:
        path: Is the folder of the unit in the tree on the branch, such as
            ``"projects/stand 3"``, or an empty string for the Global tier.
        project: Is the key of the project. None for the Global tier, and when the Core
            has no project that the files belong to.
        candidates: Are the projects that the files may belong to, when the Core cannot
            tell. To pull into one of them, plan again with its key.
        commit: Is the hash of the commit whose files the pull applies.
        base_commit: Is the hash of the commit that the unit applied last. None plans
            with no base: the plan deletes nothing, and each difference is a conflict.
        lines: Are the differences between the files and the Core, sorted by path. A
            line with no choice needs a pick before a pull.
        holders: Is the plan of the deletes, with the records that hold the deleted
            ones.
    """

    path: str
    project: project_.Key | None
    candidates: list[project_.Key]
    commit: str
    base_commit: str | None
    lines: list[impact.UnitLine]
    holders: impact.Plan
    _token: str = field(repr=False)
    _request: impact.PullPlanRequest = field(repr=False)


@dataclass(frozen=True)
class RestorePlan:
    """What the restore of one unit does. A unit is one project, or the Global tier.

    Attributes:
        folder: Is the folder of the unit that the Core read at the commit, from the
            root of the repository.
        project: Is the key of the project. None for the Global tier, and for a project
            that the restore makes.
        commit: Is the hash of the commit whose files the restore applies.
        base_commit: Is the hash of the commit that the unit applied last, or None.
        lost_edits: Is how many lines take back an edit that no commit holds. To keep
            the edits in Git, commit them first.
        restored: Is the hash of the commit that the restore made. None in a plan, and
            when no file on the branch changed.
        lines: Are the differences between the files and the Core, sorted by path. A
            line with no choice needs a pick before a restore.
        holders: Is the plan of the deletes, with the records that hold the deleted
            ones.
    """

    folder: str
    project: project_.Key | None
    commit: str
    base_commit: str | None
    lost_edits: int
    restored: str | None
    lines: list[impact.UnitLine]
    holders: impact.Plan
    _token: str = field(repr=False)
    _request: impact.RestorePlanRequest = field(repr=False)


class Client:
    """The clients of the Git resources in a Core, its commits, its pushes to and pulls
    from its Git remote, and its restores of old commits.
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

    def plan_pull(
        self,
        *,
        project: project_.Key | None = None,
        path: str = "",
        commit: str | None = None,
        new_project: bool = False,
        no_base: bool = False,
        picks: list[impact.UnitPick] | None = None,
        holder_picks: list[impact.Pick] | None = None,
    ) -> PullPlan:
        """Returns what a pull of one unit does with the picks. Writes nothing. A pull
        applies the files of the unit on the branch that the Core follows. With neither
        a project nor a path, the unit is the Global tier.

        :param project: The key of the project to pull.
        :param path: The folder to pull in the tree on the branch, such as
            ``"projects/stand 3"``. With none, the Core finds the folder of the project.
            With a path alone, the Core finds the project that the folder belongs to.
        :param commit: The full hash of the commit to pull, which the branch must hold.
            When None, the Core fetches the branch and takes its head. To plan again
            with picks, give the commit of the plan before.
        :param new_project: Whether the pull makes a new project when the Core has none
            that the files belong to.
        :param no_base: Whether to plan as if the unit never applied a commit: the plan
            deletes nothing, and each difference is a conflict.
        :param picks: The picks for the lines of the plan, at most one for each path.
        :param holder_picks: The picks for the records that hold a deleted one.
        :raises ValidationError: If a file cannot be applied, if the commit is not on
            the branch, if the folder holds no project, or if two picks name one path or
            record.
        :raises pydantic.ValidationError: If the commit is not a full hash.
        :raises PlanChangedError: If the unit applied or pushed a later commit of the
            branch than commit, since a pull never goes back.
        :raises NotFoundError: If the Core has no Git remote, if the project does not
            exist, if the branch has no tree or no folder of the project, or if the Core
            cannot get the commit that the unit applied last.
        :raises AccessDenied: If the caller cannot write the commit of the unit, or
            cannot retrieve a record of the plan.
        """
        req = impact.PullPlanRequest(
            project=project,
            path=path,
            commit=commit,
            new_project=new_project,
            no_base=no_base,
            picks=_one_per_path(picks),
            holder_picks=_wire_picks(holder_picks),
        )
        return self._send_pull("/impact/pull/plan", req)

    def pull(self, plan: PullPlan) -> PullPlan:
        """Makes the records of the unit match the files of plan, with the picks that
        the plan was made with, in one transaction. It deploys nothing: a running task
        goes on with its old config. It stops a running task that it deletes. A later
        commit on the branch does not change what it does.

        :returns: The plan that was applied.
        :raises PlanChangedError: If the plan is no longer the same, before any write.
        :raises ValidationError: If a line of the plan needs a pick, if a record that
            holds a deleted one refuses the delete, or if the plan has the folder of a
            project and neither a project nor new_project.
        :raises AccessDenied: If the caller cannot make each change.
        """
        req = impact.PullApplyRequest.model_validate(
            {**dict(plan._request), "commit": plan.commit, "token": plan._token}
        )
        return self._send_pull("/impact/pull/apply", req)

    def _send_pull(self, target: str, req: impact.PullPlanRequest) -> PullPlan:
        res = self._no_read_timeout.send(target, req, impact.PullPlan)
        return PullPlan(
            path=res.path,
            project=res.project,
            candidates=res.candidates,
            commit=res.commit,
            base_commit=res.base_commit,
            lines=res.lines,
            holders=res.holders,
            _token=res.token,
            _request=req,
        )

    def plan_restore(
        self,
        commit: str,
        *,
        project: project_.Key | None = None,
        folder: str | None = None,
        new_project: bool = False,
        picks: list[impact.UnitPick] | None = None,
        holder_picks: list[impact.Pick] | None = None,
    ) -> RestorePlan:
        """Returns what a restore of one unit does with the picks. Writes nothing. A
        restore takes the records of the unit back to how the commit has them. Each line
        takes the old file by default, also over a change that no commit holds, and a
        pick of ``"keep"`` leaves a record as it is. With neither a project nor a
        folder, the unit is the Global tier.

        :param commit: The full hash of the commit to restore, which the branch does not
            need to hold.
        :param project: The key of the project to restore.
        :param folder: The folder of the unit at the commit from the root of the
            repository, as the configuration of a range holds it. With none, the Core
            finds the unit below the folder that it follows. The folder of a project
            alone makes a new project.
        :param new_project: Whether the restore makes a new project for the folder of a
            project when there is no project key.
        :param picks: The picks for the lines of the plan, at most one for each path.
        :param holder_picks: The picks for the records that hold a deleted one.
        :raises ValidationError: If a file cannot be applied, if the folder is not the
            one of a unit, if two picks name one path or record, or if the caller is not
            a user.
        :raises pydantic.ValidationError: If the commit is not a full hash.
        :raises PullFirst: If the branch has another change of a file that the restore
            changes.
        :raises NotFoundError: If the Core has no Git remote, if the project does not
            exist, if the commit has no tree or no folder of the project, or if the Core
            cannot get the commit or the one that the unit applied last.
        :raises AccessDenied: If the caller cannot write the commit of the unit, or
            cannot retrieve a record of the plan or one that it links to.
        """
        req = impact.RestorePlanRequest(
            project=project,
            folder=folder,
            commit=commit,
            new_project=new_project,
            picks=_one_per_path(picks),
            holder_picks=_wire_picks(holder_picks),
        )
        return self._send_restore("/impact/restore/plan", req)

    def restore(self, plan: RestorePlan) -> RestorePlan:
        """Takes the records of the unit back to the files of plan, with the picks that
        the plan was made with, and commits the files that change with the caller as the
        author, in one transaction. The commit stays in the Core until a push. A record
        that comes back gets a new key. It deploys nothing: a running task goes on with
        its old config. It stops a running task that it deletes.

        :returns: The plan that was applied, with the hash of the commit.
        :raises PlanChangedError: If the plan is no longer the same, before any write.
        :raises ValidationError: If a line of the plan needs a pick, if a record that
            holds a deleted one refuses the delete, or if the plan has the folder of a
            project and neither a project nor new_project.
        :raises PullFirst: If the branch has another change of a file that the restore
            changes.
        :raises AccessDenied: If the caller cannot make each change.
        """
        req = impact.RestoreApplyRequest.model_validate(
            {**dict(plan._request), "token": plan._token}
        )
        return self._send_restore("/impact/restore/apply", req)

    def _send_restore(self, target: str, req: impact.RestorePlanRequest) -> RestorePlan:
        res = self._no_read_timeout.send(target, req, impact.RestorePlan)
        return RestorePlan(
            folder=res.folder,
            project=res.project,
            commit=res.commit,
            base_commit=res.base_commit,
            lost_edits=res.lost_edits,
            restored=res.restored,
            lines=res.lines,
            holders=res.holders,
            _token=res.token,
            _request=req,
        )
