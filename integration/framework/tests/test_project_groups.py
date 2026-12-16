#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from types import SimpleNamespace

import pytest

from console.case import ConsoleCase
from tests.console.project.groups import ProjectGroups


class Pages:
    """Imports one page, then fails the next import."""

    def __init__(self) -> None:
        self.imported: list[str] = []
        self.deleted: list[str] = []

    def import_file(self, _: str, *, name: str) -> None:
        if self.imported:
            raise TimeoutError("import timed out")
        self.imported.append(name)

    def delete_many(self, names: list[str]) -> None:
        self.deleted.extend(names)


class Layout:
    def close_tab(self, _: str) -> None:
        pass


class TestProjectGroupsTeardown:
    """Cleans up after a run that stops while it creates its pages."""

    def test_should_delete_the_created_page_and_run_the_base_teardown(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        base: list[bool] = []
        monkeypatch.setattr(ConsoleCase, "setup", lambda _: None)
        monkeypatch.setattr(ConsoleCase, "teardown", lambda _: base.append(True))
        case = ProjectGroups.__new__(ProjectGroups)
        pages = Pages()
        console = SimpleNamespace(pages=pages, layout=Layout())
        monkeypatch.setattr(case, "console", console, raising=False)
        case.setup()
        with pytest.raises(TimeoutError):
            case.create_test_pages()
        case.teardown()
        assert pages.deleted == pages.imported
        assert base == [True]
