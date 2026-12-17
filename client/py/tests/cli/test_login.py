#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import builtins
import getpass
import io
import socket
import sys
from pathlib import Path

import pytest

from synnax import config
from synnax.cli import connect, login
from synnax.cli.prompt import Prompt
from synnax.config import Clusters, File, PartialOptions
from tests.memory_keyring import MemoryKeyring


@pytest.mark.cli
class TestLogin:
    def test_masks_the_password_in_a_frontend_without_a_tty(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should ask for the password through getpass when a frontend such as
        Jupyter replaces input and getpass, and stdin is not a terminal."""
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        plain: list[str] = []
        masked: list[str] = []

        def frontend_input(prompt: str = "") -> str:
            plain.append(prompt)
            return "secret"

        def frontend_getpass(prompt: str = "Password: ") -> str:
            masked.append(prompt)
            return "secret"

        clusters = Clusters(File(config_dir=tmp_path), MemoryKeyring())
        monkeypatch.setattr(config, "default_clusters", lambda: clusters)
        monkeypatch.setattr(
            sys, "stdin", io.StringIO(f"127.0.0.1\n{port}\nsynnax\ny\n")
        )
        monkeypatch.setattr(builtins, "input", frontend_input)
        monkeypatch.setattr(getpass, "getpass", frontend_getpass)
        assert not login.log_in()
        assert masked == ["Password: "]
        assert plain == []

    @pytest.mark.parametrize("encoding", ["utf-8", "cp1252"])
    def test_reads_a_key_after_a_byte_order_mark(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, encoding: str
    ) -> None:
        """Should drop a UTF-8 byte order mark for each encoding of stdin."""
        keys: list[str] = []

        def record(_prompt: Prompt, _clusters: Clusters, given: PartialOptions) -> bool:
            keys.append(given["api_key"])
            return True

        clusters = Clusters(File(config_dir=tmp_path), MemoryKeyring())
        monkeypatch.setattr(config, "default_clusters", lambda: clusters)
        monkeypatch.setattr(connect, "log_in", record)
        stdin = io.BytesIO(b"\xef\xbb\xbfsyk_k\r\n")
        monkeypatch.setattr(sys, "stdin", io.TextIOWrapper(stdin, encoding=encoding))
        assert login.log_in(PartialOptions(host="h"), api_key_stdin=True)
        assert keys == ["syk_k"]

    def test_fails_on_a_key_that_is_not_utf8(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should fail, not raise, on a UTF-16 file, as Windows PowerShell writes."""
        clusters = Clusters(File(config_dir=tmp_path), MemoryKeyring())
        monkeypatch.setattr(config, "default_clusters", lambda: clusters)
        stdin = io.BytesIO("\ufeffsyk_k".encode("utf-16-le"))
        monkeypatch.setattr(sys, "stdin", io.TextIOWrapper(stdin, encoding="utf-8"))
        assert not login.log_in(PartialOptions(host="h"), api_key_stdin=True)
