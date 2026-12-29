#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import zipfile
from collections.abc import Iterator
from pathlib import Path

import pytest

import synnax as sy
from tests.http_core import HTTPCore

PROJECT = "7d3c5a0e-54a5-4c43-9a4e-6f7a0d2f1b11"


@pytest.fixture
def core() -> Iterator[HTTPCore]:
    c = HTTPCore()
    yield c
    c.close()


@pytest.mark.project
def test_slow_core(core: HTTPCore, tmp_path: Path) -> None:
    """Should wait longer than the read timeout for an export and an import, and send
    each one once.
    """
    slow = core.slow()
    projects = sy.project.Client(client=slow.unary, files=slow.no_read_timeout)
    file = '{"type": "project", "version": 4, "name": "Stand 3"}'
    exported = {"files": {"project.json": file}, "unnamed": []}
    imported = {"project": {"key": PROJECT, "name": "Stand 3"}}
    core.replies += [(200, json.dumps(exported)), (200, json.dumps(imported))]
    bundle = tmp_path / "bundle.zip"
    assert projects.export(sy.project.Key(PROJECT), bundle) == []
    with zipfile.ZipFile(bundle) as archive:
        assert archive.read("project.json").decode() == file
    assert projects.import_(bundle).name == "Stand 3"
    assert [path.removeprefix("/api/v1") for path, _ in core.sent] == [
        "/project/export",
        "/project/import",
    ]


@pytest.mark.project
def test_export_unnamed(core: HTTPCore, tmp_path: Path) -> None:
    """Should return each link that the files leave out."""
    link = {
        "path": "projects/stand 3/panels/operations.json",
        "record": {"type": "panel", "key": "66f4d68c-c0f9-4f16-8e27-bc74fe070499"},
        "field": "root.tabs.0.resource",
        "target": {"type": "range", "key": "afdcb47f-6c66-4d9d-9cac-a66eb3cd7d04"},
    }
    unnamed = [{**link, "name": "Fill 1"}, link]
    core.replies.append((200, json.dumps({"files": {}, "unnamed": unnamed})))
    projects = sy.project.Client(client=core.http, files=core.http)
    expected = [sy.imex.UnnamedLink.model_validate(u) for u in unnamed]
    got = projects.export(sy.project.Key(PROJECT), tmp_path / "bundle.zip")
    assert got == expected
    assert [u.name for u in got] == ["Fill 1", None]
