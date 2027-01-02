#  Copyright 2027 Synnax Labs, Inc.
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

from pydantic import BaseModel

from freighter import Empty, HTTPClient, RequestTooLarge, UnaryClient
from synnax import impact, project
from synnax.exceptions import TooLargeError, ValidationError, _too_large
from synnax.imex import ExportedFiles, UnnamedLink
from synnax.impact import (
    CopyApplyParams,
    CopyApplyResponse,
    CopyPick,
    CopyPlanParams,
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
from synnax.impact.client import _one_per_path, _wire_picks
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
class Export:
    """What an export did to the files of a tree.

    Attributes:
        not_written: Are the paths of the files of the tree that the export did not
            write, sorted. With projects, they include those in the old folder of a
            project with a new name, when the project was applied from that folder.
        unnamed: Are the links that the files leave out, since no path names the record
            of the link alone. An apply to the same Core keeps them, and another Core
            gets none.
    """

    not_written: list[str]
    unnamed: list[UnnamedLink]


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


@dataclass(frozen=True)
class CopyPlan:
    """What the copy of a project from its archive does, as far as a person must know or
    pick it.

    Attributes:
        lines: Are the devices of the archive, and each other record with a link that
            the Core has no match for, sorted by path. The copy leaves out a device
            whose choice is ``"keep"``. A confirmed device whose line has no choice
            needs its rack in the pick too.
    """

    lines: list[UnitLine]
    _token: str = field(repr=False)
    _source: Path = field(repr=False)
    _params: CopyPlanParams = field(repr=False)


class Client:
    """Writes the records of the Core to the files of a tree, and applies those files
    back from a Git checkout.
    """

    _client: UnaryClient
    _files: HTTPClient
    _projects: project.Client

    def __init__(
        self,
        *,
        client: UnaryClient,
        files: HTTPClient,
        projects: project.Client,
    ) -> None:
        """
        :param client: Finds the project of a unit, and retrieves the schemas.
        :param files: Moves the files of a tree. The Core can need long for a large
            tree, so it must have no read timeout.
        :param projects: Retrieves projects by name.
        """
        self._client = client
        self._files = files
        self._projects = projects

    def export(
        self,
        root: FilePath,
        *,
        projects: project.Key | str | list[project.Key] | list[str] | None = None,
        global_: bool = False,
        prune: bool = False,
    ) -> Export:
        """Writes the records of the Core to the tree at root, one JSON file per record.
        It overwrites the file of a record, with the changes in it that are in no
        commit. With neither projects nor global_, it writes every record.

        :param root: The folder of the tree. The export makes it when it does not exist.
        :param projects: The project or the projects to write, by key or name.
        :param global_: Whether to write the records in no project.
        :param prune: Whether to delete each file of the tree that the export did not
            write. The record of such a file is one that a person deleted in the Core,
            one that an apply left out, or one that the export wrote to another file. It
            does not delete the files of a tree in a folder of root.
        :returns: The files that the export did not write, and the links that the files
            leave out.
        :raises NotFoundError: If a project does not exist.
        :raises AccessDenied: If the caller cannot retrieve one of the records, or a
            record that a file links to.
        :raises ValidationError: If prune would delete the files of a folder that is not
            the root of a tree, or if the Core sends a file that is not in the tree.
            Then it writes nothing.
        """
        if prune and not (Path(root) / git.FORMAT_FILE).is_file():
            others = _not_written(Path(root), set(), set(), every=True)
            if len(others) > 0:
                raise ValidationError(
                    f"{root} is not the root of a tree, which holds {git.FORMAT_FILE}, "
                    f"and it holds other files, such as {others[0]}. Export to it with "
                    "no prune first."
                )
        keys = list[project.Key]()
        if projects is not None:
            given = projects if isinstance(projects, list) else [projects]
            keys = [self._project_key(p) for p in given]
        root = Path(root)
        res = self._files.send(
            "/impact/tree/export",
            TreeExportRequest(projects=keys, global_=global_),
            ExportedFiles,
        )
        _write(root, res.files)
        written = set(res.files)
        old = self._old_folders(root, written, keys)
        gone = _not_written(root, written, old, every=not keys and not global_)
        if prune:
            for path in gone:
                _delete(root, path)
        return Export(not_written=gone, unnamed=res.unnamed)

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
            lambda p: _is_sent(p, unit.unit) or git.is_project_file(p),
        )
        files = {p: c for p, c in found_files.items() if _is_sent(p, unit.unit)}
        names = git.project_names(found_files)
        if unit.unit != "" and unit.unit not in names:
            what = f"no {git.PROJECT_FILE}"
            if f"{unit.unit}/{git.PROJECT_FILE}" in files:
                what = f"a {git.PROJECT_FILE} that is not JSON with a name"
            raise ValidationError(
                f"At the commit {unit.commit[:7]}, {unit.unit} has {what}"
            )
        found = self._find(unit.unit, names, project, new_project)
        base_commit, base = None, dict[str, bytes]()
        if found.commit is not None and not no_base:
            base_commit = found.commit
            base = _read_base(unit, found.commit, found.commit_path or "")
        upload = _Upload(
            params=UnitPlanParams(
                path=unit.unit,
                project=found.project,
                commit=unit.commit,
                base_commit=base_commit,
                picks=_one_per_path(picks),
                holder_picks=_wire_picks(holder_picks),
            ),
            files=files,
            base=base,
        )
        warnings = []
        ignored = [
            path
            for path in unit.ignored()
            if not git.is_hidden(path) and _holds_record(unit.root / path)
        ]
        if len(ignored) > 0:
            warnings.append(
                f"Git ignores {', '.join(ignored)}, so the files there are in no "
                "commit and the plan does not have them. Look in .gitignore."
            )
        if base_commit is not None and not unit.builds_on(base_commit):
            warnings.append(
                f"The unit was last applied at the commit {base_commit[:7]}, which is "
                f"not in the history of {unit.commit[:7]}. The apply takes back each "
                "change that only that commit has."
            )
        if unit.is_published() is False:
            warnings.append(
                f"The commit {unit.commit[:7]} is not on the default branch of the "
                "remote, so it can get lost, such as in a squash merge."
            )
        return self._send("/impact/unit/plan", upload, warnings)

    def apply(self, plan: Plan) -> Plan:
        """Makes the records of the Core match the files of plan, with the picks that
        the plan was made with, in one transaction. It deploys nothing: a running task
        goes on with its old config. It stops a running task that it deletes.

        :returns: The plan that was applied.
        :raises PlanChangedError: If the plan is no longer the same, before any write.
        :raises ValidationError: If a line of the plan needs a pick, or if a record that
            holds a deleted one refuses the delete.
        :raises AccessDenied: If the caller cannot make each change.
        """
        params = UnitApplyParams.model_validate(
            {**dict(plan._upload.params), "token": plan._token}
        )
        upload = replace(plan._upload, params=params)
        return self._send("/impact/unit/apply", upload, plan.warnings)

    def plan_copy(
        self,
        source: FilePath,
        *,
        picks: list[CopyPick] | None = None,
        rename_if_taken: bool = False,
    ) -> CopyPlan:
        """Plans the copy of the project in a zip archive that ``projects.export``
        wrote. It writes nothing.

        :param source: The path of the archive.
        :param picks: The picks for the devices of the archive, at most one for each
            path. The copy leaves out a device with no pick.
        :param rename_if_taken: Whether a project whose name is taken gets the first
            free number, such as ``"Stand 4 (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The plan, which ``apply_copy`` takes.
        :raises TooLargeError: If the archive is too large for one request.
        :raises ValidationError: If the archive is no export of a project, or if a file
            or a pick cannot be applied.
        """
        source = Path(source)
        params = CopyPlanParams(
            filename=source.name,
            rename_if_taken=rename_if_taken,
            picks=_one_per_path(picks),
        )
        res = self._send_copy("/impact/copy/plan", source, params, impact.CopyPlan)
        return CopyPlan(
            lines=res.lines, _token=res.token, _source=source, _params=params
        )

    def apply_copy(self, plan: CopyPlan) -> project.Project:
        """Makes a new project from the archive of plan, with the picks that the plan
        was made with, in one transaction. ``projects.import_`` does the same with no
        pick, so it makes no device.

        :returns: The new project.
        :raises PlanChangedError: If the plan is no longer the same, before any write.
        :raises ValidationError: If a device needs a pick of its rack.
        :raises AccessDenied: If the caller cannot make each record.
        """
        params = CopyApplyParams.model_validate(
            {**dict(plan._params), "token": plan._token}
        )
        return self._send_copy(
            "/impact/copy/apply", plan._source, params, CopyApplyResponse
        ).project

    def _send_copy[R: BaseModel](
        self, target: str, source: Path, params: CopyPlanParams, response: type[R]
    ) -> R:
        with tempfile.TemporaryDirectory() as folder:
            body = Path(folder) / "copy.zip"
            with zipfile.ZipFile(body, "w") as archive:
                archive.writestr(
                    "params.json",
                    params.model_dump_json(by_alias=True, exclude_none=True),
                )
                archive.write(source, "import.zip")
            try:
                return self._files.upload(target, body, response)
            except RequestTooLarge as e:
                raise TooLargeError(_too_large("file", e)) from e

    def _old_folders(
        self, root: Path, written: set[str], keys: list[project.Key]
    ) -> set[str]:
        """Returns the folders of the tree at root that hold a project of keys and that
        the export did not write, such as the one with the old name of the project.
        """
        if len(keys) == 0:
            return set()
        files = dict[str, bytes]()
        for file in root.glob(f"*/*/{git.PROJECT_FILE}"):
            path = file.relative_to(root).as_posix()
            if path not in written and file.is_file():
                files[path] = file.read_bytes()
        # The Core refuses two folders with one name, so each goes in its own request.
        return {
            folder
            for folder, name in git.project_names(files).items()
            if self._find(folder, {folder: name}, None, True).project in keys
        }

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
        if len(found.candidates) == 0:
            raise UnknownProjectError(
                f"The Core has no project that {unit} belongs to. Pick a project, or "
                "make a new one.",
                [],
            )
        raise UnknownProjectError(
            f"The Core cannot tell which project {unit} belongs to. Pick a project, or "
            "make a new one.",
            self._projects.retrieve(keys=found.candidates),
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
                res = self._files.upload(target, body, UnitPlan)
            except RequestTooLarge as e:
                raise TooLargeError(_too_large("unit", e)) from e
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


def _is_sent(path: str, unit: str) -> bool:
    """Returns whether a plan of unit sends the file at path in a tree: a file of the
    unit, or the format of the tree.
    """
    return path == git.FORMAT_FILE or git.in_unit(path, unit)


def _read_base(unit: git.Checkout, commit: str, folder: str) -> dict[str, bytes]:
    """Returns the files of the unit at the commit that it applied last."""
    name = unit.unit or "The root of the tree"
    if not unit.has(commit):
        fetch = "git fetch --unshallow" if unit.is_shallow() else "git fetch"
        raise GitError(
            f"{name} was last applied at commit {commit}, which this checkout does not "
            f"have. Get it with `{fetch}`. When no remote has the commit now, plan "
            "with no base."
        )
    base = unit.read(commit, lambda p: git.in_unit(p, folder), folder)
    if len(base) == 0:
        raise GitError(
            f"{name} was last applied from the folder {folder or '.'} at commit "
            f"{commit}, which holds no files there. Plan with no base."
        )
    if folder != "":
        base |= unit.read(commit, lambda p: p == git.FORMAT_FILE, git.FORMAT_FILE)
    return base


def _not_written(
    root: Path, written: set[str], old: set[str], *, every: bool
) -> list[str]:
    """Returns the paths of the files with a record in the tree at root that an export
    did not write, sorted. It looks only in the units of written and in the folders old,
    unless the export wrote every unit, and in no tree in a folder of root.
    """
    # A disk that ignores case can hold a written file by another case of its name.
    same = {_identity(root / p) for p in written}
    projects = old | {
        str(PurePosixPath(p).parent) for p in written if git.is_project_file(p)
    }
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
        folders[:] = [
            name
            for name in folders
            if not name.startswith(".")
            and not (Path(folder) / name / git.FORMAT_FILE).is_file()
        ]
        for name in names:
            file = Path(folder) / name
            path = file.relative_to(root).as_posix()
            if (
                path not in written
                and git.is_tree_file(path)
                and exported(path)
                and file.is_file()
                and _identity(file) not in same
                and _has_record(file)
            ):
                out.append(path)
    return sorted(out)


def _identity(file: Path) -> tuple[int, int]:
    """Returns what is the same for every path of file on the disk."""
    found = file.stat()
    return found.st_dev, found.st_ino


def _holds_record(path: Path) -> bool:
    """Returns whether path is a file with a record, or a folder with one in its first
    two levels. A deeper look would read each file of a folder such as node_modules.
    """
    files = [path] if path.is_file() else [*path.glob("*"), *path.glob("*/*")]
    return any(
        git.is_tree_file(file.name) and file.is_file() and _has_record(file)
        for file in files
    )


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


def _write(root: Path, files: dict[str, str]) -> None:
    """Writes each text of files to its path in the tree at root. It writes nothing when
    a path is outside root.
    """
    top = os.path.abspath(root)
    for path in files:
        if not Path(os.path.abspath(root / path)).is_relative_to(top):
            raise ValidationError(f"The Core sent a file outside the tree: {path}")
    for path, text in files.items():
        file = root / path
        file.parent.mkdir(parents=True, exist_ok=True)
        # A text write changes the line ends on Windows.
        file.write_bytes(text.encode())


def _delete(root: Path, path: str) -> None:
    """Deletes the file at path in the tree at root, and each folder that it empties."""
    file = root / path
    file.unlink()
    for folder in file.parents:
        if folder == root or any(folder.iterdir()):
            return
        folder.rmdir()
