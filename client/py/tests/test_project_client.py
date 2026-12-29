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
