#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import pytest
from scripts_common import write_files

from release_notes import InvalidNotes, join, load, main, render

FEATURE = "---\nsection: feature\n---\n\n### Change any symbol\n\nPick a new symbol.\n"


def minor(text: str) -> str:
    return f"---\nsection: minor\n---\n\n- {text}\n"


def breaking(topic: str, text: str) -> str:
    return f"---\nsection: breaking\ntopic: {topic}\n---\n\n- {text}\n"


class TestRender:
    """Tests the page that the notes join into."""

    def test_should_group_notes_by_section_in_a_stable_order(
        self, tmp_path: Path
    ) -> None:
        notes = write_files(
            tmp_path / "next",
            {
                "b-minor.md": minor("Second fix."),
                "a-minor.md": minor("First fix."),
                "z-colors.md": breaking("Colors", "Colors are references."),
                "a-arc.md": breaking("Arc", "Stages need inline."),
                "m-colors.md": breaking("Colors", "Labels take a reference."),
                "symbol.md": FEATURE,
            },
        )
        page = render(load(notes), "0.63.0")
        assert page == (
            '---\ntitle: "Version 0.63 release notes"\nversion: "0.63.0"\n'
            "breakingChanges: true\n---\n\n"
            'import { Hero } from "@synnaxlabs/site-common/hero";\n'
            'import { Video } from "@synnaxlabs/site-common/media/Media";\n'
            'import { Divider } from "@synnaxlabs/lyra/divider";\n'
            'import { mdxOverrides } from "@synnaxlabs/site-common/mdxOverrides";\n\n'
            "export const components = mdxOverrides;\n\n"
            "### Change any symbol\n\nPick a new symbol.\n\n"
            "<Divider.Divider x />\n\n"
            "### Minor improvements and bug fixes\n\n- First fix.\n- Second fix.\n\n"
            "<Divider.Divider x />\n\n"
            "### Breaking changes in 0.63\n\n"
            "#### Arc\n\n- Stages need inline.\n\n"
            "#### Colors\n\n- Labels take a reference.\n- Colors are references.\n"
        )

    def test_should_keep_the_heading_and_paragraphs_of_a_feature(
        self, tmp_path: Path
    ) -> None:
        notes = write_files(
            tmp_path / "next",
            {
                "b.md": "---\nsection: feature\n---\n\n### Second\n\nOne.\n\nTwo.\n",
                "a.md": FEATURE,
            },
        )
        page = render(load(notes), "0.63.0")
        assert "breakingChanges" not in page
        assert page.endswith(
            "### Change any symbol\n\nPick a new symbol.\n\n<Divider.Divider x />\n\n"
            "### Second\n\nOne.\n\nTwo.\n"
        )

    def test_should_take_the_title_and_opening_text_from_the_page_file(
        self, tmp_path: Path
    ) -> None:
        notes = write_files(
            tmp_path / "next",
            {
                "_page.md": '---\ntitle: "Symbols you can swap"\n'
                "desktopVersion: 1.3.0\n---\n\nSynnax v0.63 swaps symbols.\n",
                "fix.md": minor("A fix."),
            },
        )
        page = render(load(notes), "0.63.0")
        assert page.startswith(
            '---\ntitle: "Symbols you can swap"\nversion: "0.63.0"\n'
            'desktopVersion: "1.3.0"\n---\n'
        )
        assert page.endswith(
            "Synnax v0.63 swaps symbols.\n\n<Divider.Divider x />\n\n"
            "### Minor improvements and bug fixes\n\n- A fix.\n"
        )

    def test_should_render_only_the_head_for_an_empty_folder(
        self, tmp_path: Path
    ) -> None:
        notes = write_files(tmp_path / "next", {})
        assert render(load(notes), "0.63.0").endswith(
            "export const components = mdxOverrides;\n"
        )

    def test_should_refuse_a_version_that_is_not_x_y_z(self, tmp_path: Path) -> None:
        with pytest.raises(ValueError, match=r"X\.Y\.Z"):
            render(load(tmp_path), "0.63")

    def test_should_refuse_a_patch_version(self, tmp_path: Path) -> None:
        with pytest.raises(ValueError, match=r"published page of 0\.63"):
            render(load(tmp_path), "0.63.1")

    def test_should_sort_topics_without_case(self, tmp_path: Path) -> None:
        notes = write_files(
            tmp_path / "next",
            {"a.md": breaking("Channels", "One."), "b.md": breaking("arc", "Two.")},
        )
        page = render(load(notes), "0.63.0")
        assert page.index("#### arc") < page.index("#### Channels")


class TestLoad:
    """Tests the validation of the note files."""

    def test_should_hold_no_notes_when_the_folder_is_missing(
        self, tmp_path: Path
    ) -> None:
        assert load(tmp_path / "next").notes == []

    @pytest.mark.parametrize(
        ("text", "message"),
        [
            ("- No front matter.\n", "must start with a --- front matter line"),
            ("---\nsection: minor\n\n- Open.\n", "no closing --- line"),
            ("---\nsection minor\n---\n\n- Bad.\n", "is not key: value"),
            ("---\nsection: patch\n---\n\n- Bad.\n", "section must be one of"),
            ("---\n---\n\n- Bad.\n", "section must be one of"),
            ("---\nsection: minor\nkind: fix\n---\n\n- Bad.\n", "unknown"),
            ("---\nsection: minor\nsection: minor\n---\n\n- Bad.\n", "twice"),
            ("---\nsection:\n---\n\n- Bad.\n", "has no value"),
            ("---\nsection: breaking\n---\n\n- Bad.\n", "needs a topic"),
            ("---\nsection: minor\ntopic: Arc\n---\n\n- Bad.\n", "takes a topic"),
            ("---\nsection: minor\n---\n\nNot a list.\n", "a minor note is a list"),
            ("---\nsection: feature\n---\n\nNo heading.\n", "### heading"),
            ("---\nsection: feature\n---\n\n### Only a heading\n", "### heading"),
        ],
    )
    def test_should_fail_loudly_on_bad_front_matter_or_body(
        self, tmp_path: Path, text: str, message: str
    ) -> None:
        notes = write_files(
            tmp_path / "next", {"bad.md": text, "good.md": minor("Fine.")}
        )
        with pytest.raises(InvalidNotes) as e:
            load(notes)
        assert len(e.value.errors) == 1
        assert e.value.errors[0].startswith(f"{notes / 'bad.md'}: ")
        assert message in e.value.errors[0]

    @pytest.mark.parametrize("version", ["1.3.0", "1.3.0-rc.1"])
    def test_should_accept_a_desktop_version_the_docs_schema_accepts(
        self, tmp_path: Path, version: str
    ) -> None:
        notes = write_files(
            tmp_path / "next",
            {"_page.md": f"---\ndesktopVersion: {version}\n---\n", "a.md": FEATURE},
        )
        assert load(notes).desktop_version == version

    @pytest.mark.parametrize("version", ["v1.3", "1.3", "v1.3.0", "1.3.0+build"])
    def test_should_fail_on_a_desktop_version_the_docs_schema_rejects(
        self, tmp_path: Path, version: str
    ) -> None:
        notes = write_files(
            tmp_path / "next",
            {"_page.md": f"---\ndesktopVersion: {version}\n---\n", "a.md": FEATURE},
        )
        with pytest.raises(InvalidNotes) as e:
            load(notes)
        assert e.value.errors == [
            f"{notes / '_page.md'}: desktopVersion must be X.Y.Z, not {version!r}"
        ]

    def test_should_fail_on_topics_that_differ_only_in_case(
        self, tmp_path: Path
    ) -> None:
        notes = write_files(
            tmp_path / "next",
            {
                "a.md": breaking("Channels", "One."),
                "b.md": breaking("channels", "Two."),
            },
        )
        with pytest.raises(InvalidNotes) as e:
            load(notes)
        assert e.value.errors == [
            f"{notes / 'b.md'}: topic 'channels' must be 'Channels'"
        ]

    def test_should_report_every_bad_file(self, tmp_path: Path) -> None:
        notes = write_files(
            tmp_path / "next",
            {"a.md": "- Bare.\n", "b.txt": "text", "_other.md": minor("Bad.")},
        )
        with pytest.raises(InvalidNotes) as e:
            load(notes)
        assert len(e.value.errors) == 3


class TestJoin:
    """Tests the step that publishes the notes."""

    def test_should_write_the_page_and_delete_the_notes(self, tmp_path: Path) -> None:
        notes = write_files(
            tmp_path / "next", {"a.md": minor("A fix."), "f.md": FEATURE}
        )
        expected = render(load(notes), "0.63.0")
        page = join(notes, "0.63.0")
        assert page == tmp_path / "0-63-0.mdx"
        assert page.read_text() == expected
        assert not notes.exists()

    def test_should_delete_hidden_files_with_the_notes(self, tmp_path: Path) -> None:
        notes = write_files(
            tmp_path / "next",
            {"a.md": minor("A fix."), ".DS_Store": "x", ".gitkeep": ""},
        )
        join(notes, "0.63.0")
        assert (tmp_path / "0-63-0.mdx").exists()
        assert not notes.exists()

    def test_should_refuse_to_replace_a_page(self, tmp_path: Path) -> None:
        notes = write_files(tmp_path / "next", {"a.md": minor("A fix.")})
        (tmp_path / "0-63-0.mdx").write_text("old")
        with pytest.raises(FileExistsError):
            join(notes, "0.63.0")
        assert (notes / "a.md").exists()

    def test_should_refuse_an_empty_folder(self, tmp_path: Path) -> None:
        with pytest.raises(ValueError, match="holds no notes"):
            join(write_files(tmp_path / "next", {}), "0.63.0")

    def test_should_keep_the_notes_when_one_is_bad(self, tmp_path: Path) -> None:
        notes = write_files(
            tmp_path / "next", {"a.md": minor("Fine."), "b.md": "- Bare.\n"}
        )
        with pytest.raises(InvalidNotes):
            join(notes, "0.63.0")
        assert not (tmp_path / "0-63-0.mdx").exists()
        assert (notes / "a.md").exists()


class TestMain:
    """Tests the command line."""

    def test_check_should_exit_1_on_a_bad_note(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        notes = write_files(tmp_path / "next", {"a.md": "- Bare.\n"})
        assert main(["--dir", str(notes), "check"]) == 1
        assert "front matter" in capsys.readouterr().err

    def test_check_should_pass_valid_notes(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        notes = write_files(tmp_path / "next", {"a.md": minor("Fine.")})
        assert main(["--dir", str(notes), "check"]) == 0
        assert "1 release notes are valid" in capsys.readouterr().out

    def test_check_should_skip_hidden_files(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        notes = write_files(
            tmp_path / "next",
            {"a.md": minor("Fine."), ".DS_Store": "x", ".gitkeep": ""},
        )
        assert main(["--dir", str(notes), "check"]) == 0
        assert "1 release notes are valid" in capsys.readouterr().out

    def test_preview_should_print_the_page_and_write_nothing(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        notes = write_files(tmp_path / "next", {"a.md": minor("A fix.")})
        assert main(["--dir", str(notes), "preview", "--version", "0.63.0"]) == 0
        assert capsys.readouterr().out == render(load(notes), "0.63.0")
        assert (notes / "a.md").exists()
        assert not (tmp_path / "0-63-0.mdx").exists()

    def test_join_should_write_the_page(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        notes = write_files(tmp_path / "next", {"a.md": minor("A fix.")})
        assert main(["--dir", str(notes), "join", "--version", "0.63.0"]) == 0
        assert (tmp_path / "0-63-0.mdx").exists()
        assert "wrote" in capsys.readouterr().out

    def test_join_should_exit_1_on_a_bad_version(
        self, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        notes = write_files(tmp_path / "next", {"a.md": minor("A fix.")})
        assert main(["--dir", str(notes), "join", "--version", "v0.63"]) == 1
        assert "X.Y.Z" in capsys.readouterr().err

    def test_should_check_the_notes_in_the_repository(self) -> None:
        assert main(["check"]) == 0
