#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import tempfile
import zipfile
from dataclasses import dataclass, field, replace
from pathlib import Path, PurePosixPath

from freighter import Empty, FileTransport, RequestTooLarge, UnaryClient
from synnax import impact, project
from synnax.exceptions import TooLargeError, ValidationError, _too_large
from synnax.impact import (
    TreeExportRequest,
    TreeSchemaResponse,
    UnitApplyParams,
    UnitFindRequest,
    UnitFindResponse,
    UnitLine,
    UnitPick,
    UnitPlan,
    UnitPlanParams,
)
from synnax.impact.client import _wire_picks
from synnax.tree import checkout as git
from synnax.tree.errors import GitError, UnknownProjectError
from x.fs import FilePath


@dataclass(frozen=True)
class _Upload:
    """What the plan and the apply of a unit send."""

    params: UnitPlanParams
    files: dict[str, bytes]
    base: dict[str, bytes]


@dataclass(frozen=True)
class Plan:
    """What the apply of one unit of a tree does. A unit is one project, or the records
    in no project.

    Attributes:
        unit: Is the folder of the unit in the tree, such as ``"projects/stand 3"``, or
            an empty string for the records in no project.
        project: Is the key of the project. None for the records in no project, and for
            a project that the apply makes.
        commit: Is the hash of the commit whose files the apply takes.
        base_commit: Is the hash of the commit that the unit applied last. None plans
            with no base: the plan deletes nothing, and each difference is a conflict.
        lines: Are the differences between the files and the Core, sorted by path. A
            line with no choice needs a pick before an apply.
        holders: Is the plan of the deletes, with the records that hold the deleted
            ones.
        warnings: Are what to look at before an apply.
    """

    unit: str
    project: project.Key | None
    commit: str
    base_commit: str | None
    lines: list[UnitLine]
    holders: impact.Plan
    warnings: list[str]
    _token: str = field(repr=False)
    _upload: _Upload = field(repr=False)


class Client:
    """Writes the records of the Core to the files of a tree, and applies those files
    back from a Git checkout.
    """

    _client: UnaryClient
    _file_transport: FileTransport
    _projects: project.Client

    def __init__(
        self,
        *,
        client: UnaryClient,
        file_transport: FileTransport,
        projects: project.Client,
    ) -> None:
        self._client = client
        self._file_transport = file_transport
        self._projects = projects

    def export(
        self,
        root: FilePath,
        *,
        projects: project.Key | str | list[project.Key] | list[str] | None = None,
        global_: bool = False,
        prune: bool = False,
    ) -> list[str]:
        """Writes the records of the Core to the tree at root, one JSON file per record.
        It overwrites the file of a record, with the changes in it that are in no
        commit. With neither projects nor global_, it writes every record.

        :param root: The folder of the tree. The export makes it when it does not exist.
        :param projects: The project or the projects to write, by key or name.
        :param global_: Whether to write the records in no project.
        :param prune: Whether to delete each file whose record the Core does not have.
            Such a record can be one that a person deleted in the Core, or one that an
            apply left out.
        :returns: The paths of the files whose record the Core does not have.
        :raises NotFoundError: If a project does not exist.
        :raises AccessDenied: If the caller cannot retrieve one of the records.
        """
        keys = list[project.Key]()
        if projects is not None:
            given = projects if isinstance(projects, list) else [projects]
            keys = [self._project_key(p) for p in given]
        root = Path(root)
        with tempfile.TemporaryDirectory() as folder:
            dest = Path(folder) / "tree.zip"
            self._file_transport.download(
                "/impact/tree/export",
                TreeExportRequest(projects=keys, global_=global_),
                dest=dest,
            )
            with zipfile.ZipFile(dest) as archive:
                names = archive.namelist()
                archive.extractall(root)
        gone = _without_record(root, set(names), every=not keys and not global_)
        if prune:
            for path in gone:
                _delete(root, path)
        return gone

    def schema(self) -> str:
        """Returns the text of one JSON Schema for every JSON file of a tree, in the
        form that :meth:`export` writes with this version of the Core. An editor can use
        it to check a file as a person types.
        """
        return self._client.send(
            "/impact/tree/schema", Empty(), TreeSchemaResponse
        ).text

    def plan(
        self,
        path: FilePath,
        *,
        project: project.Key | str | None = None,
        new_project: bool = False,
        no_base: bool = False,
        picks: list[UnitPick] | None = None,
        holder_picks: list[impact.Pick] | None = None,
    ) -> Plan:
        """Returns what an apply of the unit at path does with the picks. Writes
        nothing. It reads the files of the commit that is checked out, and those of the
        commit that the unit applied last.

        :param path: The folder of a project in a tree, such as
            ``"rig/projects/stand 3"``, or the root of the tree for the records in no
            project.
        :param project: The project that the files belong to, by key or name. The Core
            finds it when None.
        :param new_project: Whether an apply makes a new project when the Core has none
            that the files belong to.
        :param no_base: Whether to plan as if the unit was never applied: the plan
            deletes nothing, and each difference is a conflict.
        :param picks: The picks for the lines of the plan, at most one for each path.
        :param holder_picks: The picks for the records that hold a deleted one.
        :raises ValidationError: If path is no unit of a tree, if a file cannot be
            applied, or if two picks name one path or record.
        :raises GitError: If a file of the unit has changes that are in no commit, or if
            the checkout lacks the commit that the unit applied last.
        :raises UnknownProjectError: If the Core cannot tell which project the files
            belong to, with neither project nor new_project.
        :raises AccessDenied: If the plan holds a record that the caller cannot
            retrieve.
        """
        unit = git.Checkout.open(path)
        unit.check_clean()
        found_files = unit.read(
            unit.commit,
            lambda p: git.in_unit(p, unit.unit) or git.is_project_file(p),
        )
        files = {p: c for p, c in found_files.items() if git.in_unit(p, unit.unit)}
        if unit.unit != "" and f"{unit.unit}/{git.PROJECT_FILE}" not in files:
            raise ValidationError(f"{unit.unit} has no {git.PROJECT_FILE}")
        found = self._find(
            unit.unit, git.project_names(found_files), project, new_project
        )
        base_commit, base = None, dict[str, bytes]()
        if found.commit is not None and not no_base:
            base_commit, base = found.commit, _read_base(unit, found)
        upload = _Upload(
            params=UnitPlanParams(
                path=unit.unit,
                project=found.project,
                commit=unit.commit,
                base_commit=base_commit,
                picks=_one_per_path(picks or []),
                holder_picks=_wire_picks(holder_picks),
            ),
            files=files,
            base=base,
        )
        warnings = []
        if unit.is_published() is False:
            warnings.append(
                f"The commit {unit.commit[:7]} is not on the default branch of the "
                "remote, so it can get lost, such as in a squash merge."
            )
        return self._send("/impact/unit/plan", upload, warnings)

    def apply(self, plan: Plan) -> Plan:
        """Makes the records of the Core match the files of plan, with the picks that
        the plan was made with, in one transaction. It deploys nothing: a running task
        goes on with its old config.

        :returns: The plan that was applied.
        :raises PlanChangedError: If the plan is no longer the same, before any write.
        :raises ValidationError: If a line of the plan needs a pick, or if a record that
            holds a deleted one refuses the delete.
        :raises AccessDenied: If the caller cannot make each change.
        """
        params = UnitApplyParams(**dict(plan._upload.params), token=plan._token)
        upload = replace(plan._upload, params=params)
        return self._send("/impact/unit/apply", upload, plan.warnings)

    def _project_key(self, of: project.Key | str) -> project.Key:
        if isinstance(of, project.Key):
            return of
        try:
            return project.Key(of)
        except ValueError:
            return self._projects.retrieve(name=of).key

    def _find(
        self,
        unit: str,
        names: dict[str, str],
        pick: project.Key | str | None,
        new_project: bool,
    ) -> UnitFindResponse:
        """Returns the project of the files in the folder unit and the commit that it
        applied last.
        """
        if unit == "" and (pick is not None or new_project):
            raise ValidationError("The root of a tree holds the records in no project.")
        req = UnitFindRequest(
            path=unit,
            projects=names,
            pick=None if pick is None else self._project_key(pick),
        )
        found = self._client.send("/impact/unit/find", req, UnitFindResponse)
        if unit == "" or found.project is not None or new_project:
            return found
        candidates = list[project.Project]()
        if len(found.candidates) > 0:
            candidates = self._projects.retrieve(keys=found.candidates)
        raise UnknownProjectError(
            f"The Core has no project that {unit} belongs to. Pick a project, or make "
            "a new one.",
            candidates,
        )

    def _send(self, target: str, upload: _Upload, warnings: list[str]) -> Plan:
        """Uploads the files of upload to target and returns the plan of the
        response.
        """
        params = upload.params
        with tempfile.TemporaryDirectory() as folder:
            body = Path(folder) / "unit.zip"
            with zipfile.ZipFile(body, "w", zipfile.ZIP_DEFLATED) as archive:
                archive.writestr(
                    "params.json",
                    params.model_dump_json(by_alias=True, exclude_none=True),
                )
                for path, content in upload.files.items():
                    archive.writestr(f"files/{path}", content)
                for path, content in upload.base.items():
                    archive.writestr(f"base/{path}", content)
            try:
                res = self._file_transport.upload(target, body, UnitPlan)
            except RequestTooLarge as e:
                raise TooLargeError(_too_large("file", e)) from e
        return Plan(
            unit=params.path,
            project=res.project,
            commit=params.commit,
            base_commit=params.base_commit,
            lines=res.lines,
            holders=res.holders,
            warnings=warnings,
            _token=res.token,
            _upload=upload,
        )


def _one_per_path(picks: list[UnitPick]) -> list[UnitPick]:
    paths = set[str]()
    for pick in picks:
        if pick.path in paths:
            raise ValidationError(f"two picks for the path {pick.path}")
        paths.add(pick.path)
    return picks


def _read_base(unit: git.Checkout, found: UnitFindResponse) -> dict[str, bytes]:
    """Returns the files of the unit at the commit that it applied last."""
    commit, folder = found.commit or "", found.commit_path or ""
    name = unit.unit or "The root of the tree"
    if not unit.has(commit):
        raise GitError(
            f"{name} was last applied at commit {commit}, which this checkout does not "
            "have. Fetch the full history, such as with `git fetch --unshallow`. When "
            "no remote has the commit now, plan with no base."
        )
    base = unit.read(commit, lambda p: git.in_unit(p, folder), folder)
    if len(base) == 0:
        raise GitError(
            f"{name} was last applied from the folder {folder or '.'} at commit "
            f"{commit}, which holds no files there. Plan with no base."
        )
    return base


def _without_record(root: Path, written: set[str], *, every: bool) -> list[str]:
    """Returns the paths of the files with a record in the tree at root that an export
    did not write, sorted. It looks only in the units of written, unless the export
    wrote every one.
    """
    projects = {str(PurePosixPath(p).parent) for p in written if git.is_project_file(p)}
    # A tree always holds its format file, so that file alone is not the unit.
    rest = any(git.in_unit(p, "") for p in written - {git.FORMAT_FILE})

    def exported(path: str) -> bool:
        if every:
            return True
        if git.in_unit(path, ""):
            return rest
        return "/".join(path.split("/")[:2]) in projects

    out = []
    for folder, folders, names in os.walk(root):
        folders[:] = [name for name in folders if not name.startswith(".")]
        for name in names:
            file = Path(folder) / name
            path = file.relative_to(root).as_posix()
            if (
                path not in written
                and git.is_tree_file(path)
                and exported(path)
                and _has_record(file)
            ):
                out.append(path)
    return sorted(out)


def _has_record(file: Path) -> bool:
    """Returns whether file is one that an export writes, and not another JSON file."""
    if file.suffix != ".json" or file.name == "folder.json":
        return True
    try:
        fields = json.loads(file.read_bytes())
    except ValueError:
        return False
    return (
        isinstance(fields, dict)
        and isinstance(fields.get("type"), str)
        and isinstance(fields.get("version"), int)
    )


def _delete(root: Path, path: str) -> None:
    """Deletes the file at path in the tree at root, and each folder that it empties."""
    file = root / path
    file.unlink()
    for folder in file.parents:
        if folder == root or any(folder.iterdir()):
            return
        folder.rmdir()
