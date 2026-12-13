#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
from pathlib import Path

import pytest

from synnax import config
from synnax.cli import logout
from synnax.cli.prompt import Prompt
from synnax.config import Cluster, Clusters, File
from synnax.exceptions import ConfigurationError
from synnax.options import Options
from tests.cli.test_clusters import block_config_writes
from tests.memory_keyring import MemoryKeyring, NoKeychain


def use_clusters(monkeypatch: pytest.MonkeyPatch, clusters: Clusters) -> None:
    monkeypatch.setattr(config, "default_clusters", lambda: clusters)


class Output:
    def __init__(self) -> None:
        self.out = io.StringIO()
        self.err = io.StringIO()


@pytest.fixture
def output(monkeypatch: pytest.MonkeyPatch) -> Output:
    o = Output()
    monkeypatch.setattr(logout, "Prompt", lambda: Prompt(out=o.out, err=o.err))
    return o


def save_login(tmp_path: Path) -> File:
    file = File(config_dir=tmp_path)
    Clusters(file, MemoryKeyring()).set(
        Cluster(options=Options(host="core.lab", port=9090, api_key="syk_k"))
    )
    return file


@pytest.mark.cli
class TestLogout:
    def test_deletes_the_saved_login(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        output: Output,
    ) -> None:
        """Should delete the saved Core and its key, and name the Core."""
        keyring = MemoryKeyring()
        clusters = Clusters(File(config_dir=tmp_path), keyring)
        clusters.set(
            Cluster(options=Options(host="core.lab", port=9090, api_key="syk_k"))
        )
        use_clusters(monkeypatch, clusters)
        assert logout.log_out()
        assert clusters.get() is None
        assert keyring.values == {}
        assert output.out.getvalue().startswith("Logged out of core.lab:9090.")

    def test_succeeds_with_nothing_saved(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        output: Output,
    ) -> None:
        """Should succeed and say that no Core is saved."""
        use_clusters(monkeypatch, Clusters(File(config_dir=tmp_path), NoKeychain()))
        assert logout.log_out()
        assert output.out.getvalue() == "No Core is saved. Nothing to log out of.\n"

    def test_fails_without_a_keychain(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        output: Output,
    ) -> None:
        """Should fail with the keychain message and keep the saved Core."""
        file = save_login(tmp_path)
        use_clusters(monkeypatch, Clusters(file, NoKeychain()))
        assert not logout.log_out()
        assert output.err.getvalue() == (
            "Cannot delete the login saved for core.lab:9090. No OS keychain is "
            "available in this session. Run `sy logout` in a session that has one, "
            "such as a desktop session on this computer.\n"
        )
        assert file.get("clusters.default") is not None

    def test_fails_when_the_config_cannot_be_written(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        output: Output,
    ) -> None:
        """Should fail with one line when the config file cannot be written."""
        file = save_login(tmp_path)
        block_config_writes(Clusters(file, MemoryKeyring()))
        use_clusters(monkeypatch, Clusters(file, MemoryKeyring()))
        assert not logout.log_out()
        assert output.err.getvalue().startswith("Cannot delete the saved login: ")

    def test_fails_when_the_config_cannot_be_read(
        self, monkeypatch: pytest.MonkeyPatch, output: Output
    ) -> None:
        """Should fail with the reason when the config file cannot be read."""

        def unreadable() -> Clusters:
            raise ConfigurationError("Cannot read config.json.")

        monkeypatch.setattr(config, "default_clusters", unreadable)
        assert not logout.log_out()
        assert output.err.getvalue() == "Cannot read config.json.\n"
