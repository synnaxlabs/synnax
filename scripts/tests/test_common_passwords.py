#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import hashlib
import io
import tarfile
from collections import Counter
from pathlib import Path

import pytest

import common_passwords
from common_passwords import count_accounts, download, main, render, select


class TestCountAccounts:
    """Tests for reading the accounts per password."""

    def test_should_add_the_accounts_of_each_letter_case(self) -> None:
        lines = [b"     2 Password\n", b"    10 password\n", b"1  two  words "]
        assert count_accounts(lines) == {"password": 12, " two  words ": 1}

    def test_should_skip_lines_it_cannot_read(self) -> None:
        assert count_accounts([b"no count\n", b"3 \xff\xfe\n", b"\n"]) == {}


class TestSelect:
    """Tests for choosing the passwords to refuse."""

    def test_should_keep_words_inside_the_length_limits(self) -> None:
        words = ["a" * n for n in (14, 15, 256, 257)]
        accounts = Counter(dict.fromkeys(words, 3))
        assert select(words, accounts) == ["a" * 15, "a" * 256]

    def test_should_drop_words_that_few_accounts_use(self) -> None:
        accounts = Counter({"used-by-two-people": 2, "used-by-three-people": 3})
        words = ["used-by-two-people", "used-by-three-people", "used-by-no-other-leak"]
        assert select(words, accounts) == ["used-by-three-people"]

    def test_should_sort_lowercase_and_drop_duplicates(self) -> None:
        accounts = Counter({"passwordpassword": 9, "manchesterunited": 9})
        words = ["PasswordPassword", "ManchesterUnited", "passwordpassword"]
        assert select(words, accounts) == ["manchesterunited", "passwordpassword"]


class TestRender:
    """Tests for writing the file."""

    def test_should_put_the_license_before_the_first_empty_line(self) -> None:
        text = render(["one", "two"], "MIT License\n\nCopyright\n")
        comment, entries = text.split("\n\n")
        assert comment.endswith("# MIT License\n#\n# Copyright")
        assert all(line.startswith("#") for line in comment.split("\n"))
        assert entries == "one\ntwo\n"


class TestMain:
    """Tests for the download and the whole run."""

    def test_should_refuse_a_download_with_another_hash(self, tmp_path: Path) -> None:
        path = tmp_path / "words.txt"
        path.write_text("changed")
        with pytest.raises(ValueError, match="has the SHA-256 hash"):
            download(path.as_uri(), "0" * 64)

    def test_should_write_the_list(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        counts = b"      3 manchesterunited\n"
        archive = io.BytesIO()
        with tarfile.open(fileobj=archive, mode="w:gz") as tar:
            info = tarfile.TarInfo("rockyou-withcount.txt")
            info.size = len(counts)
            tar.addfile(info, io.BytesIO(counts))
        for name, body in (
            ("LICENSE", b"MIT License\n"),
            ("WORDS", b"ManchesterUnited\nsomebody-elses-one\n"),
            ("ACCOUNTS", archive.getvalue()),
        ):
            path = tmp_path / name
            path.write_bytes(body)
            monkeypatch.setattr(common_passwords, f"{name}_URL", path.as_uri())
            monkeypatch.setattr(
                common_passwords, f"{name}_SHA256", hashlib.sha256(body).hexdigest()
            )
        output = tmp_path / "common.txt"
        monkeypatch.setattr(common_passwords, "OUTPUT", output)
        main()
        lines = output.read_text().split("\n")
        assert lines[-4:] == ["# MIT License", "", "manchesterunited", ""]
