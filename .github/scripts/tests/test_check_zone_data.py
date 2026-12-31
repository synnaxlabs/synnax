#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import re
import runpy
import urllib.request
from pathlib import Path

import pytest

from check_zone_data import GENERATOR, ROOT, VERSION, main, pinned


class TestPinned:
    def test_should_read_the_release_of_the_repository(self) -> None:
        release = pinned((ROOT / GENERATOR).read_text())
        assert re.fullmatch(r"\d{4}[a-z]", release)

    def test_should_fail_when_the_generator_pins_no_release(self) -> None:
        with pytest.raises(ValueError, match="pins no IANA release"):
            pinned("package main\n")


class TestMain:
    @pytest.fixture
    def root(self, tmp_path: Path) -> Path:
        path = tmp_path / GENERATOR
        path.parent.mkdir(parents=True)
        path.write_text('const (\n\trelease = "2026e"\n)\n')
        return tmp_path

    def test_should_pass_the_newest_release(
        self, root: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert main(root, lambda: "2026e\n") == 0
        assert "newest IANA release, 2026e" in capsys.readouterr().out

    def test_should_fail_when_a_newer_release_is_out(
        self, root: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        assert main(root, lambda: "2026f\n") == 1
        error = capsys.readouterr().err
        assert "::error::The time zone data is IANA 2026e, and 2026f is out" in error

    def test_should_fail_when_the_answer_is_not_a_release(self, root: Path) -> None:
        with pytest.raises(ValueError, match="holds no release name"):
            main(root, lambda: "<html>")

    def test_should_ask_iana_for_the_newest_release(
        self, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        release = pinned((ROOT / GENERATOR).read_text())
        answers = {VERSION: f"{release}\n".encode()}
        monkeypatch.setattr(
            urllib.request, "urlopen", lambda url, timeout: io.BytesIO(answers[url])
        )
        with pytest.raises(SystemExit) as stop:
            runpy.run_path(
                str(ROOT / ".github/scripts/check_zone_data.py"), run_name="__main__"
            )
        assert stop.value.code == 0
        assert f"newest IANA release, {release}" in capsys.readouterr().out
