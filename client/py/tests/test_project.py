#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import pickle
import zipfile
from pathlib import Path
from uuid import uuid4

import pydantic
import pytest

import freighter
import synnax as sy
from freighter import http as freighter_http
from synnax import project
from synnax.exceptions import NotFoundError, ValidationError
from x import filter
from x.strings import random_name
from x.testutil import assert_eventually, untyped


@pytest.mark.project
class TestProject:
    def test_create(self, client: sy.Synnax) -> None:
        """Should create a single project."""
        name = f"Test Project {uuid4()}"
        p = client.projects.create(name=name)
        assert p.key is not None
        assert p.name == name

    def test_create_from_object(self, client: sy.Synnax) -> None:
        """Should create a project from a Project object."""
        name = f"From Object {uuid4()}"
        p = client.projects.create(sy.project.Project(name=name))
        assert p.name == name

    def test_create_multiple(self, client: sy.Synnax) -> None:
        """Should create multiple projects."""
        multi_1 = f"Multi 1 {uuid4()}"
        multi_2 = f"Multi 2 {uuid4()}"
        projects = client.projects.create(
            [
                sy.project.Project(name=multi_1),
                sy.project.Project(name=multi_2),
            ]
        )
        assert len(projects) == 2
        assert projects[0].name == multi_1
        assert projects[1].name == multi_2

    def test_retrieve_by_key(self, client: sy.Synnax) -> None:
        """Should retrieve a project by key."""
        name = f"Retrieve Me {uuid4()}"
        created = client.projects.create(name=name)
        retrieved = client.projects.retrieve(key=created.key)
        assert retrieved.key == created.key
        assert retrieved.name == name

    def test_retrieve_by_keys(self, client: sy.Synnax) -> None:
        """Should retrieve multiple projects by keys."""
        p1 = client.projects.create(name=f"Project A {uuid4()}")
        p2 = client.projects.create(name=f"Project B {uuid4()}")
        projects = client.projects.retrieve(keys=[p1.key, p2.key])
        assert len(projects) == 2

    def test_retrieve_where(self, client: sy.Synnax) -> None:
        """Should keep projects that match a filter tree and the given keys."""
        p1 = client.projects.create(name=f"Where A {uuid4()}")
        p2 = client.projects.create(name=f"Where B {uuid4()}")
        where = project.Where(
            not_=project.Where(key=filter.Set[project.Key](eq=p1.key))
        )
        projects = client.projects.retrieve(where=where, keys=[p1.key, p2.key])
        assert [p.key for p in projects] == [p2.key]

    def test_retrieve_with_search_term(self, client: sy.Synnax) -> None:
        """Should search for projects by name."""
        prefix = f"searchable-project-{uuid4()}"
        client.projects.create(
            [
                sy.project.Project(name=f"{prefix}-1"),
                sy.project.Project(name=f"{prefix}-2"),
            ]
        )

        def check() -> None:
            results = client.projects.retrieve(search_term=prefix)
            assert len(results) >= 2
            assert all(prefix in p.name for p in results)

        assert_eventually(check)

    def test_retrieve_key_list(self, client: sy.Synnax) -> None:
        """Should return a list for a list of keys, even with one key."""
        a = client.projects.create(name=f"A {uuid4()}")
        res = client.projects.retrieve(key=[a.key])
        assert [r.key for r in res] == [a.key]

    def test_retrieve_plain_key_beside_fields(self, client: sy.Synnax) -> None:
        """Should return one project for a plain key beside other fields."""
        a = client.projects.create(name=f"A {uuid4()}")
        assert client.projects.retrieve(key=a.key, not_={"key": uuid4()}).key == a.key
        with pytest.raises(NotFoundError, match=r"Found no project where .+"):
            client.projects.retrieve(key=a.key, not_={"key": a.key})

    def test_retrieve_or(self, client: sy.Synnax) -> None:
        """Should retrieve the projects that match any filter in or_."""
        a = client.projects.create(name=f"A {uuid4()}")
        b = client.projects.create(name=f"B {uuid4()}")
        res = client.projects.retrieve(or_=[{"key": a.key}, {"key": [b.key]}])
        assert {r.key for r in res} == {a.key, b.key}

    def test_rename(self, client: sy.Synnax) -> None:
        """Should rename a project."""
        after_rename = f"After Rename {uuid4()}"
        p = client.projects.create(name=f"Before Rename {uuid4()}")
        client.projects.rename(p.key, after_rename)
        assert client.projects.retrieve(key=p.key).name == after_rename

    def test_dispatch(self, client: sy.Synnax) -> None:
        """Should apply actions to a project in order."""
        p = client.projects.create(name=f"Before {uuid4()}")
        client.projects.dispatch(
            p.key,
            [
                project.set(project.SetPayload(path=["name"], value="First")),
                project.set(project.SetPayload(path=["name"], value="Second")),
            ],
        )
        assert client.projects.retrieve(key=p.key).name == "Second"

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no project has the key."""
        with pytest.raises(NotFoundError):
            client.projects.rename(uuid4(), f"Missing {uuid4()}")

    def test_retrieve_missing_raises(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when retrieving a missing project by key."""
        with pytest.raises(NotFoundError):
            client.projects.retrieve(key=uuid4())

    def test_retrieve_rejects_author(self, client: sy.Synnax) -> None:
        """Should reject the removed author filter."""
        retrieve = untyped(client.projects.retrieve)
        with pytest.raises(pydantic.ValidationError, match="author"):
            retrieve(author=uuid4())

    def test_look_up_key_of_project(self, client: sy.Synnax) -> None:
        """Should return the key of the project."""
        p = client.projects.create(name=f"Lookup {uuid4()}")
        assert project.look_up_key(client._transport.unary, p) == p.key

    def test_look_up_key_of_project_passed_to_create(self, client: sy.Synnax) -> None:
        """Should accept a project that the caller made and create saved, and a copy."""
        p = project.Project(name=f"Lookup {uuid4()}")
        created = client.projects.create(p)
        ch = client.channels.create(
            name=random_name(), data_type="float32", virtual=True, project=created.key
        )
        for same in (
            p,
            p.model_copy(),
            pickle.loads(pickle.dumps(p)),
            project.Project.model_validate(p.model_dump()),
        ):
            assert client.channels.retrieve(ch.handle, project=same).key == ch.key

    def test_look_up_key_refuses_project_with_no_key(self, client: sy.Synnax) -> None:
        """Should refuse a project with no key."""
        p = client.projects.create(name=f"Lookup {uuid4()}")
        with pytest.raises(ValidationError, match=r"project .* has no key"):
            project.look_up_key(client._transport.unary, project.Project(name=p.name))

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete a project."""
        p = client.projects.create(name=f"To Delete {uuid4()}")
        client.projects.delete(p.key)
        with pytest.raises(NotFoundError):
            client.projects.retrieve(key=p.key)

    def test_delete_multiple(self, client: sy.Synnax) -> None:
        """Should delete multiple projects."""
        p1 = client.projects.create(name=f"Delete 1 {uuid4()}")
        p2 = client.projects.create(name=f"Delete 2 {uuid4()}")
        client.projects.delete([p1.key, p2.key])
        assert client.projects.retrieve(keys=[p1.key, p2.key]) == []


def _create_log(client: sy.Synnax, tmp_path: Path, proj: sy.Project, name: str) -> None:
    path = tmp_path / f"{name}.json"
    path.write_text(
        json.dumps(
            {
                "version": 1,
                "type": "log",
                "name": name,
                "channels": [],
                "remote_created": False,
                "timestamp_precision": 1,
                "show_channel_names": True,
                "show_receipt_timestamp": False,
            }
        )
    )
    client.imex.import_(path, parent=sy.project.resource_id(proj.key))


def _log_names(exported: Path) -> set[str]:
    with zipfile.ZipFile(exported) as archive:
        return {
            json.loads(archive.read(file))["name"]
            for file in archive.namelist()
            if "/logs/" in file
        }


@pytest.mark.project
@pytest.mark.imex
class TestProjectExportImport:
    def test_round_trip(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should import an exported project as a new project with the same
        contents."""
        name = f"Round Trip {uuid4()}"
        src = client.projects.create(name=name)
        log_names = {"Log A", "Log B", "Log C"}
        for log_name in log_names:
            _create_log(client, tmp_path, src, log_name)
        bundle = tmp_path / "bundle.zip"
        assert client.projects.export(src.key, bundle) == []
        assert _log_names(bundle) == log_names
        imported = client.projects.import_(bundle, rename_if_taken=True)
        assert imported.key != src.key
        assert imported.name == f"{name} (1)"
        assert client.projects.retrieve(key=imported.key).name == f"{name} (1)"
        reexported = tmp_path / "reexported.zip"
        client.projects.export(imported.key, reexported)
        assert _log_names(reexported) == log_names

    def test_export_same_bytes(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should give the same bytes for a project that did not change, with no time in
        them, and files that each person can read."""
        proj = client.projects.create(name=f"Same Bytes {uuid4()}")
        for i in range(8):
            _create_log(client, tmp_path, proj, f"Log {i}")
        first, second = tmp_path / "first.zip", tmp_path / "second.zip"
        client.projects.export(proj.key, first)
        client.projects.export(proj.key, second)
        assert first.read_bytes() == second.read_bytes()
        with zipfile.ZipFile(first) as archive:
            entries = archive.infolist()
        assert {entry.date_time for entry in entries} == {(1980, 1, 1, 0, 0, 0)}
        assert {entry.external_attr >> 16 for entry in entries} == {0o644}

    def test_import_names_from_file(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should name the project after the file when an export of an older Core has
        no name."""
        filename = f"From File {uuid4()}"
        nameless = tmp_path / f"{filename}.zip"
        with zipfile.ZipFile(nameless, "w") as archive:
            archive.writestr("manifest.json", '{"version":1,"type":"project"}')
        assert client.projects.import_(nameless).name == filename

    def test_export_missing_raises(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should raise NotFoundError when exporting a missing project."""
        dest = tmp_path / "missing.zip"
        with pytest.raises(NotFoundError):
            client.projects.export(uuid4(), dest)
        assert not dest.exists()

    def test_import_too_large(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should report both byte counts when the client refuses a bundle."""
        path = tmp_path / "large.zip"
        path.write_bytes(bytes(freighter.REQUEST_SIZE_LIMIT + 1))
        message = "the file has 4,194,305 bytes, and an import takes at most 4,194,304"
        with pytest.raises(sy.TooLargeError, match=message) as exc:
            client.projects.import_(path)
        assert isinstance(exc.value.__cause__, freighter.RequestTooLarge)
        assert exc.value.__cause__.size == path.stat().st_size

    def test_import_refused_by_core(
        self, client: sy.Synnax, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should report a 413 without guessing the bundle size limit."""
        size = freighter.REQUEST_SIZE_LIMIT + 1
        monkeypatch.setattr(freighter_http, "REQUEST_SIZE_LIMIT", size)
        path = tmp_path / "large.zip"
        path.write_bytes(bytes(size))
        message = r"^the Core or a proxy on the way refused the file as too large$"
        with pytest.raises(sy.TooLargeError, match=message) as exc:
            client.projects.import_(path)
        assert isinstance(exc.value.__cause__, freighter.RequestTooLarge)
        assert exc.value.__cause__.limit is None

    def test_import_no_export_raises(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should raise ValidationError when the archive is no export of a project."""
        bundle = tmp_path / "empty.zip"
        with zipfile.ZipFile(bundle, "w") as archive:
            archive.writestr("notes.txt", "not a project")
        with pytest.raises(sy.ValidationError, match=r"bundle holds no synnax\.json"):
            client.projects.import_(bundle)
