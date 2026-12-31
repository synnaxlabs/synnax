#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


import json
import os
import re
import socket
import struct
import subprocess
import sys
import threading
import warnings
from collections.abc import Callable
from pathlib import Path
from typing import Any

import pytest

import synnax as sy
from freighter.exceptions import Unreachable
from synnax.config import (
    DESKTOP_NOT_RUNNING_MSG,
    KEYCHAIN_UNAVAILABLE_MSG,
    NO_CREDENTIALS_MSG,
    NO_HOME_MSG,
    NO_KEY_HELPER_MSG,
    OLD_DESKTOP_MSG,
    Cluster,
    Clusters,
    File,
    config_dirs,
    file,
    load_desktop_options,
    load_env_options,
    load_options,
)
from synnax.exceptions import ConfigurationError, ValidationError
from synnax.options import Options
from tests.memory_keyring import MemoryKeyring, NoKeychain

HELPER = Path("/opt/synnax/synnax-desktop-key")


def write_desktop_file(path: Path, *, port: int, helper: Path = HELPER) -> None:
    """Saves the address and the key helper the way Synnax Desktop does."""
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(
        json.dumps(
            {
                "host": "127.0.0.1",
                "port": port,
                "secure": False,
                "api_key_helper": str(helper),
            }
        ),
        encoding="utf-8",
    )


def write_helper(directory: Path) -> Path:
    """Writes a key helper that prints syk_k_s, and returns its path."""
    if sys.platform == "win32":
        helper = directory / "synnax-desktop-key.bat"
        helper.write_text("@echo syk_k_s\r\n", encoding="utf-8")
    else:
        helper = directory / "synnax-desktop-key"
        helper.write_text("#!/bin/sh\necho syk_k_s\n", encoding="utf-8")
        helper.chmod(0o755)
    return helper


class FakeHelper:
    """Stands in for the key helper of Synnax Desktop and records where it ran."""

    def __init__(
        self, returncode: int = 0, stdout: str = "syk_k_s\n", stderr: str = ""
    ) -> None:
        self.result = (returncode, stdout, stderr)
        self.paths: list[Path] = []

    def __call__(self, path: Path) -> subprocess.CompletedProcess[str]:
        self.paths.append(path)
        return subprocess.CompletedProcess([str(path)], *self.result)


def time_out(path: Path) -> subprocess.CompletedProcess[str]:
    raise subprocess.TimeoutExpired(str(path), 60)


def home_env(home: Path) -> dict[str, str]:
    """Returns the variables that point every config directory into home."""
    return {
        "HOME": str(home),
        "USERPROFILE": str(home),
        "APPDATA": str(home / "AppData" / "Roaming"),
        "LOCALAPPDATA": str(home / "AppData" / "Local"),
        "XDG_CONFIG_HOME": str(home / ".config"),
    }


@pytest.fixture
def clusters(tmp_path: Path) -> Clusters:
    return Clusters(File(config_dir=tmp_path), MemoryKeyring())


@pytest.fixture
def desktop_file(tmp_path: Path) -> Path:
    return tmp_path / "desktop.json"


class TestConfigDirs:
    @pytest.mark.parametrize(
        ("platform", "env", "current"),
        [
            ("linux", {}, ".config/synnax"),
            ("linux", {"XDG_CONFIG_HOME": "xdg"}, "xdg/synnax"),
            ("linux", {"XDG_CONFIG_HOME": "relative"}, ".config/synnax"),
            ("linux", {"XDG_CONFIG_HOME": ""}, ".config/synnax"),
            ("freebsd14", {}, ".config/synnax"),
            (
                "darwin",
                {"XDG_CONFIG_HOME": "xdg"},
                "Library/Application Support/Synnax",
            ),
            ("win32", {}, "AppData/Roaming/Synnax"),
            ("win32", {"APPDATA": "roaming"}, "roaming/Synnax"),
            ("win32", {"APPDATA": "relative"}, "AppData/Roaming/Synnax"),
            ("win32", {"LOCALAPPDATA": "local"}, "AppData/Roaming/Synnax"),
        ],
    )
    def test_dirs(
        self, platform: str, env: dict[str, str], current: str, tmp_path: Path
    ) -> None:
        """Should place the config directory where the operating system keeps config,
        then ~/.synnax.
        """
        # A relative value stays relative, and other values sit in the home.
        env = {
            k: v if v in ("", "relative") else str(tmp_path / v) for k, v in env.items()
        }
        assert config_dirs(tmp_path, env, platform) == (
            tmp_path / current,
            tmp_path / ".synnax",
        )

    @pytest.mark.parametrize(
        ("platform", "env", "current"),
        [
            ("win32", {}, "AppData/Local/Synnax"),
            ("win32", {"LOCALAPPDATA": "local"}, "local/Synnax"),
            ("win32", {"LOCALAPPDATA": "relative"}, "AppData/Local/Synnax"),
            ("win32", {"APPDATA": "roaming"}, "AppData/Local/Synnax"),
            ("linux", {"XDG_CONFIG_HOME": "xdg"}, "xdg/synnax"),
            ("darwin", {}, "Library/Application Support/Synnax"),
        ],
    )
    def test_local_dirs(
        self, platform: str, env: dict[str, str], current: str, tmp_path: Path
    ) -> None:
        """Should place files of this computer in %LOCALAPPDATA% on Windows, and in
        the config directory elsewhere.
        """
        env = {k: v if v == "relative" else str(tmp_path / v) for k, v in env.items()}
        assert config_dirs(tmp_path, env, platform, local=True) == (
            tmp_path / current,
            tmp_path / ".synnax",
        )

    def test_unknown_home(self) -> None:
        """Should ask for SYNNAX_CLIENT_HOST when the home is unknown."""
        with pytest.raises(ConfigurationError) as e:
            config_dirs(Path("~"), {}, "linux")
        assert str(e.value) == NO_HOME_MSG


class TestFile:
    def test_login_writes_only_the_config_dir(self, tmp_path: Path) -> None:
        """Should save a login only in the config directory."""
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        keyring = MemoryKeyring()
        clusters = Clusters(File(config_dir=current, legacy_dir=legacy), keyring)
        clusters.set(Cluster(options=Options(host="a.lab", port=9090, api_key="syk_a")))
        assert [p.name for p in current.iterdir()] == ["config.json"]
        assert not legacy.exists()

    def test_reads_the_legacy_file(self, tmp_path: Path) -> None:
        """Should load the legacy file when the config directory holds none."""
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        keyring = MemoryKeyring()
        old = Clusters(File(config_dir=legacy), keyring)
        old.set(Cluster(options=Options(host="old.lab", port=9090, api_key="syk_o")))
        cluster = Clusters(File(config_dir=current, legacy_dir=legacy), keyring).get()
        assert cluster is not None
        assert cluster.options.host == "old.lab"
        assert cluster.options.api_key == "syk_o"
        assert not current.exists()

    def test_prefers_the_config_dir(self, tmp_path: Path) -> None:
        """Should load the file in the config directory over a newer legacy file,
        and leave the legacy file on a write.
        """
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        File(config_dir=current).set("a", 2)
        File(config_dir=legacy).set("a", 1)
        stamp = (current / "config.json").stat().st_mtime_ns
        os.utime(legacy / "config.json", ns=(stamp + 10**9, stamp + 10**9))
        config = File(config_dir=current, legacy_dir=legacy)
        assert config.config == {"a": 2}
        config.set("a", 3)
        assert File(config_dir=legacy).config == {"a": 1}

    def test_logout_removes_a_legacy_login(self, tmp_path: Path) -> None:
        """Should write a new file without a login that only the legacy file holds
        when a logout deletes it, and leave the legacy file as it was.
        """
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        keyring = MemoryKeyring()
        old = Clusters(File(config_dir=legacy), keyring)
        old.set(Cluster(options=Options(host="old.lab", port=9090, api_key="syk_o")))
        before = (legacy / "config.json").read_bytes()
        config = File(config_dir=current, legacy_dir=legacy)
        config.set("clusters", {})
        assert File(config_dir=current).config == {"clusters": {}}
        after = Clusters(File(config_dir=current, legacy_dir=legacy), keyring)
        assert after.get() is None
        assert (legacy / "config.json").read_bytes() == before

    def test_carries_the_legacy_file_over(self, tmp_path: Path) -> None:
        """Should write the legacy entries and a new key to the config directory on
        the first save, and leave the legacy file as it was.
        """
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        File(config_dir=legacy).set("a", 1)
        before = (legacy / "config.json").read_bytes()
        File(config_dir=current, legacy_dir=legacy).set("b", 2)
        assert File(config_dir=current).config == {"a": 1, "b": 2}
        assert (legacy / "config.json").read_bytes() == before

    def test_missing_files_with_a_legacy_dir(self, tmp_path: Path) -> None:
        """Should load an empty config, and write nothing, when neither file
        exists.
        """
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        assert File(config_dir=current, legacy_dir=legacy).config == {}
        assert list(tmp_path.iterdir()) == []

    def test_does_not_read_the_legacy_file_when_the_config_dir_fails(
        self, tmp_path: Path
    ) -> None:
        """Should name the file in the config directory when it exists but cannot be
        read, and not load the legacy file.
        """
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        (current / "config.json").mkdir(parents=True)
        File(config_dir=legacy).set("a", 1)
        with pytest.raises(ConfigurationError, match="Cannot read") as e:
            File(config_dir=current, legacy_dir=legacy)
        assert str(current / "config.json") in str(e.value)
        assert str(legacy / "config.json") not in str(e.value)

    def test_names_an_unreadable_legacy_file(self, tmp_path: Path) -> None:
        """Should name the legacy file when only it exists and it cannot be read."""
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        (legacy / "config.json").mkdir(parents=True)
        with pytest.raises(ConfigurationError, match="Cannot read") as e:
            File(config_dir=current, legacy_dir=legacy)
        assert str(legacy / "config.json") in str(e.value)

    def test_failed_replace_changes_nothing(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should leave the saved file, the legacy file, and no other file when the
        file cannot be replaced.
        """
        current, legacy = tmp_path / "current", tmp_path / "legacy"
        File(config_dir=legacy).set("a", 1)
        config = File(config_dir=current, legacy_dir=legacy)

        def fail(src: str, dst: Path) -> None:
            raise PermissionError("replace")

        monkeypatch.setattr(file, "_replace", fail)
        with pytest.raises(PermissionError):
            config.set("a", 2)
        assert list(current.iterdir()) == []
        assert File(config_dir=legacy).config == {"a": 1}
        assert config.config == {"a": 1}

    def test_missing_file(self, tmp_path: Path) -> None:
        """Should load an empty config, and write nothing, when no file exists."""
        assert File(config_dir=tmp_path / ".synnax").config == {}
        assert list(tmp_path.iterdir()) == []

    def test_unreadable_file(self, tmp_path: Path) -> None:
        """Should name the file and the reason when the file cannot be read."""
        # A directory at the path cannot be read as a file, on any platform or user.
        (tmp_path / "config.json").mkdir()
        with pytest.raises(ConfigurationError, match="Cannot read") as e:
            File(config_dir=tmp_path)
        assert str(tmp_path / "config.json") in str(e.value)
        assert isinstance(e.value.__cause__, OSError)

    @pytest.mark.parametrize("content", [b"{", b"\xff"])
    def test_corrupt_file(self, content: bytes, tmp_path: Path) -> None:
        """Should name the file when it is not valid JSON."""
        (tmp_path / "config.json").write_bytes(content)
        with pytest.raises(ConfigurationError, match="not valid JSON") as e:
            File(config_dir=tmp_path)
        assert str(tmp_path / "config.json") in str(e.value)

    @pytest.mark.parametrize("content", ["[]", "null", '"text"'])
    def test_file_without_an_object(self, content: str, tmp_path: Path) -> None:
        """Should name the file when it holds JSON that is not an object."""
        (tmp_path / "config.json").write_text(content, encoding="utf-8")
        with pytest.raises(
            ConfigurationError, match="does not hold a JSON object"
        ) as e:
            File(config_dir=tmp_path)
        assert str(tmp_path / "config.json") in str(e.value)

    @pytest.mark.parametrize(
        "content",
        [
            {"clusters": None},
            {"clusters": []},
            {"clusters": {"default": []}},
            {"clusters": {"default": {}}},
            {"clusters": {"default": {"options": []}}},
            {"clusters": {"default": {"options": {"host": "a.lab"}}}},
            {"clusters": {"default": {"options": {"host": "a.lab", "port": "x"}}}},
        ],
    )
    @pytest.mark.parametrize("folder", ["current", "legacy"])
    def test_wrong_saved_login(
        self, content: dict[str, Any], folder: str, tmp_path: Path
    ) -> None:
        """Should name the file that was read when it holds a login of a wrong
        shape."""
        path = tmp_path / folder / "config.json"
        path.parent.mkdir()
        path.write_text(json.dumps(content), encoding="utf-8")
        clusters = Clusters(
            File(config_dir=tmp_path / "current", legacy_dir=tmp_path / "legacy"),
            MemoryKeyring(),
        )
        login = Cluster(options=Options(host="b.lab", port=9090, api_key="syk_b"))
        calls: list[Callable[[], object]] = [
            clusters.get,
            clusters.delete,
            lambda: clusters.set(login),
        ]
        for call in calls:
            with pytest.raises(ConfigurationError, match="Delete it") as e:
                call()
            assert str(path) in str(e.value)
        assert json.loads(path.read_text(encoding="utf-8")) == content

    def test_failed_write_keeps_the_file(self, tmp_path: Path) -> None:
        """Should leave the saved config whole, and no other file, when a write
        fails.
        """
        File(config_dir=tmp_path).set("a", 1)
        config = File(config_dir=tmp_path)
        with pytest.raises(TypeError):
            config.set("b", {"c": 2, "d": object()})
        assert File(config_dir=tmp_path).config == {"a": 1}
        assert [p.name for p in tmp_path.iterdir()] == ["config.json"]

    @pytest.mark.skipif(sys.platform != "win32", reason="Windows share modes")
    def test_write_while_another_handle_is_open(self, tmp_path: Path) -> None:
        """Should save once another process closes its brief handle on the file."""
        config = File(config_dir=tmp_path)
        config.set("a", 1)
        # Python opens files without FILE_SHARE_DELETE, as a virus scanner does.
        handle = open(tmp_path / "config.json", encoding="utf-8")
        threading.Timer(0.05, handle.close).start()
        config.set("a", 2)
        assert File(config_dir=tmp_path).config == {"a": 2}

    @pytest.mark.skipif(sys.platform == "win32", reason="POSIX file modes")
    def test_write_keeps_the_mode(self, tmp_path: Path) -> None:
        """Should keep the mode of the saved file."""
        config = File(config_dir=tmp_path)
        config.set("a", 1)
        (tmp_path / "config.json").chmod(0o644)
        config.set("a", 2)
        assert (tmp_path / "config.json").stat().st_mode & 0o777 == 0o644

    @pytest.mark.skipif(sys.platform == "win32", reason="symlinks need a privilege")
    def test_write_through_a_symlink(self, tmp_path: Path) -> None:
        """Should write to the target of a symlinked file and keep the link."""
        target = tmp_path / "dotfiles" / "config.json"
        target.parent.mkdir()
        target.write_text("{}", encoding="utf-8")
        (tmp_path / "config.json").symlink_to(target)
        File(config_dir=tmp_path).set("a", 1)
        assert (tmp_path / "config.json").is_symlink()
        assert json.loads(target.read_text(encoding="utf-8")) == {"a": 1}


class TestLoadDesktopOptions:
    @pytest.mark.parametrize("current", [True, False])
    def test_reads_the_config_dir_then_the_home(
        self, current: bool, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should read the file in the config directory, or else in ~/.synnax."""
        for k, v in home_env(tmp_path).items():
            monkeypatch.setenv(k, v)
        write_desktop_file(tmp_path / ".synnax" / "desktop.json", port=1)
        if current:
            write_desktop_file(config_dirs(local=True)[0] / "desktop.json", port=2)
        opts = load_desktop_options(run=FakeHelper())
        assert opts is not None
        assert opts.port == (2 if current else 1)

    def test_reads_a_newer_desktop_file_in_the_home(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should read ~/.synnax/desktop.json when Synnax Desktop 1.1 wrote it after
        the file in the config directory.
        """
        for k, v in home_env(tmp_path).items():
            monkeypatch.setenv(k, v)
        current = config_dirs(local=True)[0] / "desktop.json"
        legacy = tmp_path / ".synnax" / "desktop.json"
        write_desktop_file(current, port=2)
        write_desktop_file(legacy, port=1)
        stamp = current.stat().st_mtime_ns
        os.utime(legacy, ns=(stamp + 10**9, stamp + 10**9))
        opts = load_desktop_options(run=FakeHelper())
        assert opts is not None
        assert opts.port == 1

    def test_reads_the_home_when_the_config_dir_fails(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should read ~/.synnax when the file in the config directory cannot be
        read.
        """
        for k, v in home_env(tmp_path).items():
            monkeypatch.setenv(k, v)
        write_desktop_file(tmp_path / ".synnax" / "desktop.json", port=1)
        (config_dirs(local=True)[0] / "desktop.json").mkdir(parents=True)
        opts = load_desktop_options(run=FakeHelper())
        assert opts is not None
        assert opts.port == 1

    def test_reads_the_file_and_the_helper(self, desktop_file: Path) -> None:
        """Should read the address from the file and the API key from the helper that
        the file names.
        """
        write_desktop_file(desktop_file, port=4321)
        helper = FakeHelper()
        assert load_desktop_options(desktop_file, helper) == Options(
            host="127.0.0.1", port=4321, insecure=True, api_key="syk_k_s"
        )
        assert helper.paths == [HELPER]

    def test_runs_a_real_helper(self, desktop_file: Path, tmp_path: Path) -> None:
        """Should run the helper program and read the key that it prints."""
        write_desktop_file(desktop_file, port=4321, helper=write_helper(tmp_path))
        opts = load_desktop_options(desktop_file)
        assert opts is not None
        assert opts.api_key == "syk_k_s"

    def test_reads_utf8_text(self, desktop_file: Path) -> None:
        """Should decode the file as UTF-8 whatever the locale code page is."""
        cert = "C:\\Users\\Zoë\\ca.pem"
        desktop_file.parent.mkdir(parents=True, exist_ok=True)
        desktop_file.write_bytes(
            json.dumps(
                {
                    "host": "127.0.0.1",
                    "port": 4321,
                    "secure": True,
                    "ca_cert": cert,
                    "api_key_helper": str(HELPER),
                },
                ensure_ascii=False,
            ).encode("utf-8")
        )
        opts = load_desktop_options(desktop_file, FakeHelper())
        assert opts is not None
        assert opts.ca_cert == cert

    def test_none_without_a_file(self, desktop_file: Path) -> None:
        """Should return None when Synnax Desktop saved nothing."""
        assert load_desktop_options(desktop_file, FakeHelper()) is None

    def test_unreadable_file(self, desktop_file: Path) -> None:
        """Should name the file and the reason when the file exists but cannot be
        read.
        """
        # A directory at the path cannot be read as a file, on any platform or user.
        desktop_file.mkdir()
        with pytest.raises(ConfigurationError, match="Cannot read") as e:
            load_desktop_options(desktop_file, FakeHelper())
        assert str(desktop_file) in str(e.value)
        assert isinstance(e.value.__cause__, OSError)

    @pytest.mark.parametrize(
        "content",
        [
            [],
            "text",
            None,
            {"api_key_helper": str(HELPER)},
            {"api_key_helper": str(HELPER), "host": "127.0.0.1", "port": "abc"},
            {"api_key_helper": 5, "host": "127.0.0.1", "port": 9090},
        ],
        ids=["list", "string", "null", "no-address", "bad-port", "bad-helper"],
    )
    def test_wrong_shape(self, content: Any, desktop_file: Path) -> None:
        """Should name the file, and run no helper, when the file holds JSON that is
        not the options of a Core.
        """
        desktop_file.write_text(json.dumps(content), encoding="utf-8")
        helper = FakeHelper()
        with pytest.raises(ConfigurationError, match="does not hold the options") as e:
            load_desktop_options(desktop_file, helper)
        assert str(desktop_file) in str(e.value)
        assert helper.paths == []

    def test_wrong_shape_with_a_given_core(self, desktop_file: Path) -> None:
        """Should connect to a Core that the arguments name when desktop.json holds
        JSON that is not an object.
        """
        desktop_file.write_text("[]", encoding="utf-8")
        opts, embedded = load_options(
            host="127.0.0.1", port=1, api_key="syk_k_s", desktop_file=desktop_file
        )
        assert (opts.host, opts.port, embedded) == ("127.0.0.1", 1, False)

    @pytest.mark.parametrize("content", [b"{", b"\xff"])
    def test_corrupt_file(self, content: bytes, desktop_file: Path) -> None:
        """Should name the file when it is not valid JSON."""
        desktop_file.write_bytes(content)
        with pytest.raises(ConfigurationError, match="not valid JSON") as e:
            load_desktop_options(desktop_file, FakeHelper())
        assert str(desktop_file) in str(e.value)

    def test_older_file_with_a_key(self, desktop_file: Path) -> None:
        """Should ask for a newer Synnax Desktop, and not read a key from the file."""
        desktop_file.write_text(
            json.dumps(
                {"host": "127.0.0.1", "port": 1, "secure": False, "api_key": "syk_k"}
            ),
            encoding="utf-8",
        )
        with pytest.raises(ConfigurationError, match=OLD_DESKTOP_MSG):
            load_desktop_options(desktop_file, FakeHelper())

    def test_no_helper(self, desktop_file: Path) -> None:
        """Should ask for a newer Synnax Desktop when the file names no helper."""
        desktop_file.write_text(
            json.dumps({"host": "127.0.0.1", "port": 1, "secure": False}),
            encoding="utf-8",
        )
        with pytest.raises(ConfigurationError, match=NO_KEY_HELPER_MSG):
            load_desktop_options(desktop_file, FakeHelper())

    def test_missing_helper(self, desktop_file: Path, tmp_path: Path) -> None:
        """Should say that Synnax Desktop is not running when its helper is gone."""
        write_desktop_file(desktop_file, port=4321, helper=tmp_path / "missing")
        with pytest.raises(Unreachable, match=DESKTOP_NOT_RUNNING_MSG) as e:
            load_desktop_options(desktop_file)
        assert e.value.target == "127.0.0.1:4321"

    def test_helper_cannot_start(self, desktop_file: Path) -> None:
        """Should name the helper when it exists but cannot start."""
        write_desktop_file(desktop_file, port=4321)

        def deny(path: Path) -> subprocess.CompletedProcess[str]:
            raise PermissionError(13, "Permission denied")

        with pytest.raises(ConfigurationError, match="Cannot run the key helper") as e:
            load_desktop_options(desktop_file, deny)
        assert str(HELPER) in str(e.value)

    def test_failed_helper(self, desktop_file: Path) -> None:
        """Should give the error line of a helper that fails."""
        write_desktop_file(desktop_file, port=4321)
        helper = FakeHelper(1, "", "Synnax Desktop has saved no API key.\n")
        with pytest.raises(
            ConfigurationError,
            match="key helper of Synnax Desktop failed: Synnax Desktop has saved no",
        ):
            load_desktop_options(desktop_file, helper)

    def test_helper_with_no_key(self, desktop_file: Path) -> None:
        """Should fail when the helper exits with success and prints no key."""
        write_desktop_file(desktop_file, port=4321)
        with pytest.raises(ConfigurationError, match="printed no API key"):
            load_desktop_options(desktop_file, FakeHelper(stdout="\n"))

    def test_helper_times_out(self, desktop_file: Path) -> None:
        """Should fail with advice when the helper does not exit."""
        write_desktop_file(desktop_file, port=4321)
        with pytest.raises(ConfigurationError, match="did not exit"):
            load_desktop_options(desktop_file, time_out)


ENV = {"SYNNAX_CLIENT_HOST": "core.lab", "SYNNAX_CLIENT_API_KEY": "syk_env"}


class TestLoadEnvOptions:
    def test_empty_without_variables(self) -> None:
        """Should set nothing when no variable is set."""
        assert load_env_options({}) == {}

    def test_all_variables(self) -> None:
        """Should read every variable."""
        assert load_env_options(
            {
                **ENV,
                "SYNNAX_CLIENT_PORT": "9091",
                "SYNNAX_CLIENT_INSECURE": "FALSE",
                "SYNNAX_CLIENT_CA_CERT": "~/ca.crt",
            }
        ) == {
            "host": "core.lab",
            "api_key": "syk_env",
            "port": 9091,
            "insecure": False,
            "ca_cert": os.path.expanduser("~/ca.crt"),
        }

    def test_one_variable(self) -> None:
        """Should read one variable without the others."""
        assert load_env_options({"SYNNAX_CLIENT_API_KEY": "syk_env"}) == {
            "api_key": "syk_env"
        }

    def test_strips_values(self) -> None:
        """Should strip whitespace, such as the newline that ends a secret file."""
        assert load_env_options(
            {"SYNNAX_CLIENT_HOST": " core.lab\n", "SYNNAX_CLIENT_INSECURE": "true "}
        ) == {"host": "core.lab", "insecure": True}

    @pytest.mark.parametrize(
        "name",
        [
            "SYNNAX_CLIENT_HOST",
            "SYNNAX_CLIENT_PORT",
            "SYNNAX_CLIENT_API_KEY",
            "SYNNAX_CLIENT_INSECURE",
            "SYNNAX_SECURE",
        ],
    )
    def test_blank_is_unset(self, name: str) -> None:
        """Should treat a value of only whitespace as unset."""
        assert load_env_options({name: "  "}) == {}

    @pytest.mark.parametrize(
        ("value", "insecure"),
        [("1", True), ("yes", True), ("0", False), ("false", False), ("no", False)],
    )
    def test_insecure_values(self, value: str, insecure: bool) -> None:
        """Should read the true and false spellings of SYNNAX_CLIENT_INSECURE."""
        assert load_env_options({"SYNNAX_CLIENT_INSECURE": value}) == {
            "insecure": insecure
        }

    @pytest.mark.parametrize(
        ("env", "message"),
        [
            ({"SYNNAX_CLIENT_PORT": "abc"}, "SYNNAX_CLIENT_PORT must be a port"),
            ({"SYNNAX_CLIENT_PORT": "0"}, "SYNNAX_CLIENT_PORT must be a port"),
            ({"SYNNAX_CLIENT_PORT": "65536"}, "SYNNAX_CLIENT_PORT must be a port"),
            (
                {"SYNNAX_CLIENT_INSECURE": "maybe"},
                "SYNNAX_CLIENT_INSECURE must be true or false",
            ),
            ({"SYNNAX_SECURE": "maybe"}, "SYNNAX_SECURE must be true or false"),
            (
                {"SYNNAX_CLIENT_INSECURE": "true", "SYNNAX_CLIENT_CA_CERT": "/ca.crt"},
                "^SYNNAX_CLIENT_CA_CERT requires TLS; leave SYNNAX_CLIENT_INSECURE out "
                "or set it to false$",
            ),
            (
                {"SYNNAX_SECURE": "false", "SYNNAX_CLIENT_CA_CERT": "/ca.crt"},
                "^SYNNAX_CLIENT_CA_CERT requires TLS; leave SYNNAX_SECURE out or set "
                "it to true$",
            ),
        ],
        ids=[
            "port-text",
            "port-zero",
            "port-high",
            "insecure",
            "secure",
            "ca-insecure",
            "ca-not-secure",
        ],
    )
    def test_invalid(self, env: dict[str, str], message: str) -> None:
        """Should name the variable that is wrong."""
        with pytest.raises(ValidationError, match=message):
            load_env_options(env)

    @pytest.mark.parametrize("name", ["SYNNAX_CLIENT_PORT", "SYNNAX_PORT"])
    def test_invalid_port_names_its_variable(self, name: str) -> None:
        """Should name the variable that supplied the port, new or deprecated."""
        with warnings.catch_warnings():
            warnings.simplefilter("ignore", DeprecationWarning)
            with pytest.raises(ValidationError, match=f"^{name} must be a port"):
                load_env_options({name: "abc"})

    @pytest.mark.parametrize(
        ("tls", "expected"),
        [
            ({"SYNNAX_CLIENT_INSECURE": "true"}, {"insecure": True}),
            ({"SYNNAX_SECURE": "false"}, {"secure": False}),
        ],
        ids=["insecure", "secure"],
    )
    def test_insecure_ignores_deprecated_ca_cert(
        self, tls: dict[str, str], expected: dict[str, Any]
    ) -> None:
        """Should ignore SYNNAX_CA_CERT without TLS, with no warning, since it can be
        the Core's.
        """
        with warnings.catch_warnings(record=True) as record:
            warnings.simplefilter("always")
            assert load_env_options({**tls, "SYNNAX_CA_CERT": "/ca.crt"}) == expected
        assert not [w for w in record if "SYNNAX_CA_CERT" in str(w.message)]

    @pytest.mark.parametrize(
        ("alias", "value", "expected"),
        [
            ("SYNNAX_HOST", "core.lab", {"host": "core.lab"}),
            ("SYNNAX_PORT", "9091", {"port": 9091}),
            ("SYNNAX_API_KEY", "syk_env", {"api_key": "syk_env"}),
            ("SYNNAX_CA_CERT", "/ca.crt", {"ca_cert": "/ca.crt"}),
        ],
    )
    def test_deprecated_name(
        self, alias: str, value: str, expected: dict[str, Any]
    ) -> None:
        """Should read a deprecated name set alone, with a DeprecationWarning."""
        name = alias.replace("SYNNAX_", "SYNNAX_CLIENT_")
        with pytest.warns(DeprecationWarning, match=f"{alias} is deprecated.*{name}"):
            assert load_env_options({alias: value}) == expected

    @pytest.mark.parametrize(
        "alias", ["SYNNAX_HOST", "SYNNAX_PORT", "SYNNAX_API_KEY", "SYNNAX_CA_CERT"]
    )
    def test_new_name_wins(self, alias: str) -> None:
        """Should take the new name over a different deprecated value, with no warning,
        since the old name can hold a value meant for the Core.
        """
        name = alias.replace("SYNNAX_", "SYNNAX_CLIENT_")
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            assert load_env_options({name: "9091", alias: "9092"}) == (
                load_env_options({name: "9091"})
            )

    def test_deprecated_warning_names_the_caller(self) -> None:
        """Should attribute the DeprecationWarning to the caller's line."""
        line = sys._getframe().f_lineno + 2
        with pytest.warns(DeprecationWarning, match="SYNNAX_HOST") as record:
            load_env_options({"SYNNAX_HOST": "core.lab"})
        assert (record[0].filename, record[0].lineno) == (__file__, line)


class TestOptions:
    @pytest.mark.parametrize(("secure", "insecure"), [(False, True), (True, False)])
    def test_deprecated_secure(self, secure: bool, insecure: bool) -> None:
        """Should take secure as the inverse of insecure, and warn."""
        with pytest.warns(DeprecationWarning, match="stop working in Synnax 0.64"):
            opts = Options.model_validate({"host": "h", "port": 1, "secure": secure})
        assert opts.insecure == insecure

    def test_read_secure(self) -> None:
        """Should read secure as the inverse of insecure, and warn."""
        opts = Options(host="h", port=1, insecure=True)
        with pytest.warns(DeprecationWarning, match="stop working in Synnax 0.64"):
            assert not opts.secure

    def test_warning_names_the_caller(self) -> None:
        """Should attribute the DeprecationWarning to the line that gives secure."""
        line = sys._getframe().f_lineno + 2
        with pytest.warns(DeprecationWarning, match="stop working") as record:
            Options.model_validate({"host": "h", "port": 1, "secure": False})
        assert (record[0].filename, record[0].lineno) == (__file__, line)

    @pytest.mark.parametrize("insecure", [True, False])
    def test_agreeing_insecure_and_secure(self, insecure: bool) -> None:
        """Should take insecure and the deprecated secure when they agree, with no
        warning.
        """
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            opts = Options.model_validate(
                {"host": "h", "port": 1, "insecure": insecure, "secure": not insecure}
            )
        assert opts.insecure == insecure

    @pytest.mark.parametrize("insecure", [True, False])
    def test_disagreeing_insecure_and_secure(self, insecure: bool) -> None:
        """Should reject insecure and the deprecated secure when they disagree."""
        with pytest.raises(ValidationError, match="disagree"):
            Options.model_validate(
                {"host": "h", "port": 1, "insecure": insecure, "secure": insecure}
            )


SAVED = Options(
    host="saved.lab",
    port=1,
    api_key="syk_saved",
    ca_cert="/saved/ca.crt",
)


class TestLoadOptions:
    @pytest.mark.parametrize(
        ("field", "arg", "env", "expected"),
        [
            ("host", "arg.lab", {"SYNNAX_CLIENT_HOST": "env.lab"}, "arg.lab"),
            ("host", None, {"SYNNAX_CLIENT_HOST": "env.lab"}, "env.lab"),
            ("port", 1, {"SYNNAX_CLIENT_PORT": "2"}, 1),
            ("port", None, {"SYNNAX_CLIENT_PORT": "2"}, 2),
            ("port", None, {}, 9090),
            ("api_key", "syk_arg", {"SYNNAX_CLIENT_API_KEY": "syk_env"}, "syk_arg"),
            ("api_key", None, {"SYNNAX_CLIENT_API_KEY": "syk_env"}, "syk_env"),
            ("insecure", True, {"SYNNAX_CLIENT_INSECURE": "false"}, True),
            ("insecure", None, {"SYNNAX_CLIENT_INSECURE": "true"}, True),
            ("insecure", None, {"SYNNAX_CLIENT_INSECURE": "false"}, False),
            ("insecure", None, {}, False),
            ("ca_cert", "/arg.crt", {"SYNNAX_CLIENT_CA_CERT": "/env.crt"}, "/arg.crt"),
            ("ca_cert", None, {"SYNNAX_CLIENT_CA_CERT": "/env.crt"}, "/env.crt"),
            ("ca_cert", "", {"SYNNAX_CLIENT_CA_CERT": "/env.crt"}, "/env.crt"),
            ("ca_cert", None, {}, None),
        ],
    )
    def test_field_order(
        self,
        clusters: Clusters,
        desktop_file: Path,
        field: str,
        arg: object,
        env: dict[str, str],
        expected: object,
    ) -> None:
        """Should take each field from the argument, then the variable, then the
        default.
        """
        args: dict[str, Any] = {"host": "h", "api_key": "syk_k"}
        args.pop(field, None)
        if arg is not None:
            args[field] = arg
        opts, _ = load_options(
            **args, env=env, clusters=clusters, desktop_file=desktop_file
        )
        assert getattr(opts, field) == expected

    def test_host_in_code_with_env_key(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should connect to the host in code with the key in SYNNAX_CLIENT_API_KEY."""
        opts, embedded = load_options(
            host="rig",
            port=9090,
            env={"SYNNAX_CLIENT_API_KEY": "syk_env"},
            clusters=clusters,
            desktop_file=desktop_file,
        )
        assert opts == Options(host="rig", port=9090, api_key="syk_env")
        assert not embedded

    def test_password_replaces_env_key(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should log in with the given username and password, not
        SYNNAX_CLIENT_API_KEY.
        """
        opts, _ = load_options(
            username="u",
            password="p",
            env=ENV,
            clusters=clusters,
            desktop_file=desktop_file,
        )
        assert (opts.username, opts.password, opts.api_key) == ("u", "p", "")

    @pytest.mark.parametrize(
        ("args", "env", "expected"),
        [
            ({}, {}, SAVED),
            ({"port": 2}, {}, SAVED.model_copy(update={"port": 2})),
            ({}, {"SYNNAX_CLIENT_PORT": "3"}, SAVED.model_copy(update={"port": 3})),
            (
                {"insecure": True},
                {},
                SAVED.model_copy(update={"insecure": True, "ca_cert": None}),
            ),
            (
                {},
                {"SYNNAX_CLIENT_INSECURE": "true"},
                SAVED.model_copy(update={"insecure": True, "ca_cert": None}),
            ),
            (
                {},
                {
                    "SYNNAX_CLIENT_INSECURE": "false",
                    "SYNNAX_CLIENT_CA_CERT": "/env.crt",
                },
                SAVED.model_copy(update={"ca_cert": "/env.crt"}),
            ),
            (
                {},
                {"SYNNAX_CLIENT_CA_CERT": "/env.crt"},
                SAVED.model_copy(update={"ca_cert": "/env.crt"}),
            ),
            (
                {"ca_cert": "/arg.crt"},
                {},
                SAVED.model_copy(update={"ca_cert": "/arg.crt"}),
            ),
            (
                {"api_key": "syk_arg"},
                {},
                SAVED.model_copy(update={"api_key": "syk_arg"}),
            ),
            (
                {},
                {"SYNNAX_CLIENT_API_KEY": "syk_env"},
                SAVED.model_copy(update={"api_key": "syk_env"}),
            ),
            (
                {"username": "u", "password": "p"},
                {"SYNNAX_CLIENT_API_KEY": "syk_env"},
                SAVED.model_copy(
                    update={"api_key": "", "username": "u", "password": "p"}
                ),
            ),
        ],
        ids=[
            "saved",
            "port-arg",
            "port-env",
            "insecure-arg",
            "insecure-env",
            "tls-env",
            "ca-cert-env",
            "ca-cert-arg",
            "key-arg",
            "key-env",
            "password-arg",
        ],
    )
    def test_overrides_saved_core(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        env: dict[str, str],
        expected: Options,
    ) -> None:
        """Should let arguments and variables override the fields of the saved Core."""
        clusters.set(Cluster(options=SAVED))
        opts, _ = load_options(
            **args, env=env, clusters=clusters, desktop_file=desktop_file
        )
        assert opts == expected

    @pytest.mark.parametrize("source", ["key", "desktop"])
    @pytest.mark.parametrize(
        ("stored", "insecure"),
        [
            ({}, True),
            ({"secure": True}, False),
            ({"secure": False}, True),
            ({"insecure": False}, False),
            ({"insecure": True}, True),
            ({"insecure": True, "secure": False}, True),
            ({"insecure": False, "secure": True}, False),
            ({"insecure": True, "secure": True}, True),
            ({"insecure": False, "secure": False}, False),
        ],
        ids=[
            "neither",
            "secure",
            "not-secure",
            "not-insecure",
            "insecure",
            "both-cleartext",
            "both-tls",
            "disagree-insecure-wins",
            "disagree-insecure-false-wins",
        ],
    )
    def test_stored_tls_field(
        self,
        clusters: Clusters,
        desktop_file: Path,
        source: str,
        stored: dict[str, bool],
        insecure: bool,
    ) -> None:
        """Should read insecure, or the secure field of Synnax 0.62, from a saved Core.
        insecure wins when both are saved, and a Core saved with neither field connects
        without TLS.
        """
        address = {"host": "h", "port": 1, **stored}
        if source == "desktop":
            desktop_file.write_text(
                json.dumps({**address, "api_key_helper": str(HELPER)}),
                encoding="utf-8",
            )
        else:
            clusters.internal.set("clusters.default", {"options": address})
            clusters.keyring.set_password("synnax.api_key", "default@h:1", "syk_k")
        opts, _ = load_options(
            clusters=clusters,
            desktop_file=desktop_file,
            run_desktop_helper=FakeHelper(),
        )
        assert opts.insecure == insecure

    @pytest.mark.parametrize(
        ("args", "expected"),
        [
            ({"insecure": False}, (False, None)),
            ({"insecure": True}, (True, None)),
            ({"insecure": False, "ca_cert": "/arg.crt"}, (False, "/arg.crt")),
            ({"ca_cert": "/arg.crt"}, (False, "/arg.crt")),
            ({}, (False, "/env.crt")),
        ],
        ids=["system-roots", "no-tls", "arg-cert", "arg-cert-alone", "env"],
    )
    def test_tls_from_one_source(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        expected: tuple[bool, str | None],
    ) -> None:
        """Should take insecure and ca_cert together from the first source that sets
        one of them.
        """
        opts, _ = load_options(
            host="h",
            api_key="syk_k",
            **args,
            env={
                "SYNNAX_CLIENT_INSECURE": "false",
                "SYNNAX_CLIENT_CA_CERT": "/env.crt",
            },
            clusters=clusters,
            desktop_file=desktop_file,
        )
        assert (opts.insecure, opts.ca_cert) == expected

    def test_legacy_password_login(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should tell the user to log in again, and not fall back to Synnax Desktop,
        when the saved login is a password that a CLI before 0.61 saved.
        """
        options = {"host": "h", "port": 1, "username": "u"}
        clusters.internal.set("clusters.default", {"options": options})
        clusters.keyring.set_password("synnax", "default", "p")
        write_desktop_file(desktop_file, port=2)
        with pytest.raises(ValidationError, match=re.escape("`sy login`")):
            load_options(
                clusters=clusters,
                desktop_file=desktop_file,
                run_desktop_helper=FakeHelper(),
            )

    def test_env_key_over_a_legacy_password_login(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should connect to the saved address with SYNNAX_CLIENT_API_KEY."""
        options = {"host": "h", "port": 1, "username": "u"}
        clusters.internal.set("clusters.default", {"options": options})
        opts, _ = load_options(
            env={"SYNNAX_CLIENT_API_KEY": "syk_env"},
            clusters=clusters,
            desktop_file=desktop_file,
        )
        assert (opts.host, opts.username, opts.api_key) == ("h", "", "syk_env")

    def test_desktop_without_tls_ignores_the_old_ca_cert(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should ignore SYNNAX_CA_CERT, with no warning, when the Synnax Desktop file
        turns TLS off.
        """
        write_desktop_file(desktop_file, port=1)
        with warnings.catch_warnings(record=True) as record:
            warnings.simplefilter("always")
            opts, _ = load_options(
                env={"SYNNAX_CA_CERT": "/old.crt"},
                clusters=clusters,
                desktop_file=desktop_file,
                run_desktop_helper=FakeHelper(),
            )
        assert (opts.insecure, opts.ca_cert) == (True, None)
        assert not record

    def test_new_ca_cert_turns_tls_on_over_desktop(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should turn TLS on with SYNNAX_CLIENT_CA_CERT, with no error or warning, when
        the Synnax Desktop file turns TLS off.
        """
        write_desktop_file(desktop_file, port=1)
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            opts, _ = load_options(
                env={"SYNNAX_CLIENT_CA_CERT": "/new.crt"},
                clusters=clusters,
                desktop_file=desktop_file,
                run_desktop_helper=FakeHelper(),
            )
        assert (opts.insecure, opts.ca_cert) == (False, "/new.crt")

    @pytest.mark.parametrize("name", ["SYNNAX_CLIENT_PORT", "SYNNAX_PORT"])
    def test_port_argument_skips_the_port_variable(
        self, clusters: Clusters, desktop_file: Path, name: str
    ) -> None:
        """Should not read a port variable, even one that is not valid, when the
        argument gives the port.
        """
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            opts, _ = load_options(
                host="h",
                port=5,
                api_key="k",
                env={name: "abc"},
                clusters=clusters,
                desktop_file=desktop_file,
            )
        assert opts.port == 5

    @pytest.mark.parametrize("name", ["SYNNAX_CLIENT_INSECURE", "SYNNAX_SECURE"])
    @pytest.mark.parametrize(
        "tls", [{"insecure": True}, {"ca_cert": "/a"}], ids=["insecure", "ca-cert"]
    )
    def test_tls_arguments_skip_the_tls_variables(
        self, clusters: Clusters, desktop_file: Path, name: str, tls: dict[str, Any]
    ) -> None:
        """Should not read a TLS variable, even one that is not valid, when the
        arguments set TLS.
        """
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            opts, _ = load_options(
                host="h",
                api_key="k",
                **tls,
                env={name: "maybe"},
                clusters=clusters,
                desktop_file=desktop_file,
            )
        assert (opts.insecure, opts.ca_cert) == (
            tls.get("insecure", False),
            tls.get("ca_cert"),
        )

    @pytest.mark.parametrize("name", ["SYNNAX_CLIENT_CA_CERT", "SYNNAX_CA_CERT"])
    def test_arguments_skip_the_env_tls_check(
        self, clusters: Clusters, desktop_file: Path, name: str
    ) -> None:
        """Should not check the TLS variables when the arguments set TLS."""
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            opts, _ = load_options(
                host="h",
                api_key="k",
                insecure=False,
                ca_cert="/a",
                env={"SYNNAX_SECURE": "false", name: "/b"},
                clusters=clusters,
                desktop_file=desktop_file,
            )
        assert (opts.insecure, opts.ca_cert) == (False, "/a")

    @pytest.mark.parametrize("insecure", [True, False])
    def test_warns_for_a_secure_argument_with_insecure(
        self, clusters: Clusters, desktop_file: Path, insecure: bool
    ) -> None:
        """Should warn when an argument gives secure, even with an insecure that
        agrees.
        """
        with pytest.warns(DeprecationWarning, match="stop working") as record:
            opts, _ = load_options(
                host="h",
                api_key="k",
                insecure=insecure,
                secure=not insecure,
                clusters=clusters,
                desktop_file=desktop_file,
            )
        assert opts.insecure == insecure
        assert len(record) == 1

    @pytest.mark.parametrize(
        ("args", "saved_insecure", "expected", "warning"),
        [
            ({}, True, (True, None), None),
            ({}, False, (False, "/old.crt"), "SYNNAX_CA_CERT is deprecated"),
        ],
        ids=["insecure-saved", "tls"],
    )
    def test_deprecated_ca_cert_without_tls(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        saved_insecure: bool,
        expected: tuple[bool, str | None],
        warning: str | None,
    ) -> None:
        """Should ignore SYNNAX_CA_CERT, with no warning, when any source turns TLS
        off, and use it with a warning otherwise.
        """
        clusters.set(
            Cluster(
                options=SAVED.model_copy(
                    update={"insecure": saved_insecure, "ca_cert": None}
                )
            )
        )
        with warnings.catch_warnings(record=True) as record:
            warnings.simplefilter("always")
            opts, _ = load_options(
                **args,
                env={"SYNNAX_CA_CERT": "/old.crt"},
                clusters=clusters,
                desktop_file=desktop_file,
            )
        assert (opts.insecure, opts.ca_cert) == expected
        messages = [str(w.message) for w in record]
        assert len(messages) == (0 if warning is None else 1)
        assert all(warning is not None and warning in m for m in messages)

    @pytest.mark.parametrize(
        ("args", "name", "value", "field", "expected"),
        [
            ({"api_key": "syk_arg"}, "SYNNAX_HOST", "env.lab", "host", "env.lab"),
            ({"host": "h", "api_key": "syk_arg"}, "SYNNAX_PORT", "2", "port", 2),
            ({"host": "h"}, "SYNNAX_API_KEY", "syk_env", "api_key", "syk_env"),
        ],
        ids=["host", "port", "api-key"],
    )
    def test_warns_for_used_alias(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        name: str,
        value: str,
        field: str,
        expected: object,
    ) -> None:
        """Should use a deprecated variable set alone, with one DeprecationWarning."""
        with pytest.warns(DeprecationWarning, match=f"{name} is deprecated") as record:
            opts, _ = load_options(
                **args, env={name: value}, clusters=clusters, desktop_file=desktop_file
            )
        assert getattr(opts, field) == expected
        assert len(record) == 1

    @pytest.mark.parametrize(
        ("args", "env", "expected"),
        [
            (
                {"host": "arg.lab", "api_key": "syk_arg"},
                {"SYNNAX_HOST": "env.lab"},
                {"host": "arg.lab"},
            ),
            ({"port": 1}, {"SYNNAX_PORT": "2"}, {"port": 1}),
            ({"api_key": "syk_arg"}, {"SYNNAX_API_KEY": "k"}, {"api_key": "syk_arg"}),
            (
                {"username": "u", "password": "p"},
                {"SYNNAX_API_KEY": "k"},
                {"api_key": "", "username": "u"},
            ),
            (
                {"insecure": True},
                {"SYNNAX_CA_CERT": "/old.crt"},
                {"insecure": True, "ca_cert": None},
            ),
            (
                {"ca_cert": "/arg.crt"},
                {"SYNNAX_CA_CERT": "/old.crt"},
                {"insecure": False, "ca_cert": "/arg.crt"},
            ),
            ({"insecure": False}, {"SYNNAX_SECURE": "false"}, {"insecure": False}),
        ],
        ids=[
            "host",
            "port",
            "api-key",
            "credentials",
            "ca-insecure",
            "ca-cert",
            "secure",
        ],
    )
    def test_no_warning_for_overridden_alias(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        env: dict[str, str],
        expected: dict[str, Any],
    ) -> None:
        """Should not warn for a deprecated variable whose value an argument
        replaces.
        """
        clusters.set(Cluster(options=SAVED))
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            opts, _ = load_options(
                **args, env=env, clusters=clusters, desktop_file=desktop_file
            )
        assert {k: getattr(opts, k) for k in expected} == expected

    @pytest.mark.parametrize(
        ("args", "message"),
        [
            (
                {"insecure": True},
                "^ca_cert requires TLS; leave insecure out or set it to False$",
            ),
            (
                {"secure": False},
                "^ca_cert requires TLS; leave secure out or set it to True$",
            ),
        ],
        ids=["insecure", "secure"],
    )
    def test_ca_cert_argument_without_tls(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        message: str,
    ) -> None:
        """Should raise ValidationError, naming the argument to change, when a ca_cert
        argument comes with an argument that turns TLS off.
        """
        with pytest.raises(ValidationError, match=message):
            load_options(
                host="core.lab",
                api_key="syk_arg",
                ca_cert="/ca.crt",
                **args,
                clusters=clusters,
                desktop_file=desktop_file,
            )

    @pytest.mark.parametrize(
        ("args", "env", "insecure"),
        [
            ({"secure": False}, {}, True),
            ({"secure": True}, {}, False),
            ({}, {"SYNNAX_SECURE": "false"}, True),
            ({}, {"SYNNAX_SECURE": "true"}, False),
        ],
        ids=["arg-cleartext", "arg-tls", "env-cleartext", "env-tls"],
    )
    def test_deprecated_secure(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        env: dict[str, str],
        insecure: bool,
    ) -> None:
        """Should read secure and SYNNAX_SECURE as the inverse of insecure, and warn."""
        with pytest.warns(DeprecationWarning, match="stop working in Synnax 0.64"):
            opts, _ = load_options(
                host="h",
                api_key="syk_k",
                **args,
                env=env,
                clusters=clusters,
                desktop_file=desktop_file,
            )
        assert opts.insecure == insecure

    def test_warning_names_the_caller(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should attribute the DeprecationWarning to the line that gives secure."""
        args: dict[str, Any] = {
            "host": "h",
            "api_key": "syk_k",
            "clusters": clusters,
            "desktop_file": desktop_file,
        }
        line = sys._getframe().f_lineno + 2
        with pytest.warns(DeprecationWarning, match="stop working") as record:
            load_options(secure=False, **args)
        assert (record[0].filename, record[0].lineno) == (__file__, line)

    @pytest.mark.parametrize(
        ("args", "env", "insecure"),
        [
            ({}, {"SYNNAX_CLIENT_INSECURE": "true", "SYNNAX_SECURE": "false"}, True),
            ({}, {"SYNNAX_CLIENT_INSECURE": "false", "SYNNAX_SECURE": "true"}, False),
        ],
        ids=["env-cleartext", "env-tls"],
    )
    def test_agreeing_insecure_and_secure(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        env: dict[str, str],
        insecure: bool,
    ) -> None:
        """Should take SYNNAX_CLIENT_INSECURE and the deprecated SYNNAX_SECURE when
        they agree, with no warning.
        """
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            opts, _ = load_options(
                host="h",
                api_key="syk_k",
                **args,
                env=env,
                clusters=clusters,
                desktop_file=desktop_file,
            )
        assert opts.insecure == insecure

    @pytest.mark.parametrize("insecure", [True, False])
    def test_disagreeing_insecure_and_secure(
        self, clusters: Clusters, desktop_file: Path, insecure: bool
    ) -> None:
        """Should reject the insecure and deprecated secure arguments when they
        disagree.
        """
        with (
            pytest.warns(DeprecationWarning, match="stop working"),
            pytest.raises(ValidationError, match="disagree"),
        ):
            load_options(
                host="h",
                api_key="syk_k",
                insecure=insecure,
                secure=insecure,
                clusters=clusters,
                desktop_file=desktop_file,
            )

    @pytest.mark.parametrize("insecure", [True, False])
    def test_insecure_variable_wins_over_secure(
        self, clusters: Clusters, desktop_file: Path, insecure: bool
    ) -> None:
        """Should take SYNNAX_CLIENT_INSECURE over a disagreeing SYNNAX_SECURE, with no
        warning, since the old name can hold a value meant for the Core.
        """
        env = {
            "SYNNAX_CLIENT_INSECURE": str(insecure),
            "SYNNAX_SECURE": str(insecure),
        }
        with warnings.catch_warnings():
            warnings.simplefilter("error")
            opts, _ = load_options(
                host="h",
                api_key="syk_k",
                env=env,
                clusters=clusters,
                desktop_file=desktop_file,
            )
        assert opts.insecure == insecure

    def test_insecure_variable_ignores_invalid_secure(self) -> None:
        """Should not read SYNNAX_SECURE when SYNNAX_CLIENT_INSECURE is set."""
        env = {"SYNNAX_CLIENT_INSECURE": "true", "SYNNAX_SECURE": "maybe"}
        assert load_env_options(env) == {"insecure": True}

    @pytest.mark.parametrize(
        ("args", "env"),
        [
            ({"host": "h"}, {}),
            ({}, {"SYNNAX_CLIENT_HOST": "h"}),
            ({"host": "h", "password": "p"}, {}),
        ],
        ids=["host-arg", "host-env", "password-only"],
    )
    def test_no_credentials(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        env: dict[str, str],
    ) -> None:
        """Should explain how to log in when no source gives credentials."""
        with pytest.raises(ValidationError, match=NO_CREDENTIALS_MSG):
            load_options(**args, env=env, clusters=clusters, desktop_file=desktop_file)

    def test_given_options(self, clusters: Clusters, desktop_file: Path) -> None:
        """Should use the given options, which Synnax Desktop did not save."""
        write_desktop_file(desktop_file, port=4321)
        opts, embedded = load_options(
            host="h",
            port=1,
            api_key="syk_k",
            clusters=clusters,
            desktop_file=desktop_file,
        )
        assert (opts.host, opts.port, embedded) == ("h", 1, False)

    def test_given_desktop_options(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should know the options that Synnax Desktop saved when a caller gives them,
        as the CLI does.
        """
        write_desktop_file(desktop_file, port=4321)
        _, embedded = load_options(
            host="127.0.0.1",
            port=4321,
            api_key="syk_k_s",
            clusters=clusters,
            desktop_file=desktop_file,
        )
        assert embedded

    def test_given_desktop_address_without_a_keychain(
        self, clusters: Clusters, desktop_file: Path, tmp_path: Path
    ) -> None:
        """Should know the Synnax Desktop address from the file alone, with no keychain
        and a key that differs from the saved one.
        """
        write_desktop_file(desktop_file, port=4321)
        _, embedded = load_options(
            host="127.0.0.1",
            port=4321,
            api_key="syk_other_s",
            clusters=Clusters(File(config_dir=tmp_path / "empty"), NoKeychain()),
            desktop_file=desktop_file,
        )
        assert embedded

    @pytest.mark.parametrize(
        "break_file",
        # A directory at the path cannot be read as a file, on any platform or user.
        [
            lambda path: path.write_text("not json"),
            lambda path: path.write_bytes(b"\xff"),
            Path.mkdir,
        ],
        ids=["malformed", "not_utf8", "unreadable"],
    )
    def test_given_options_with_a_broken_desktop_file(
        self,
        clusters: Clusters,
        desktop_file: Path,
        break_file: Callable[[Path], object],
    ) -> None:
        """Should connect with the given options when the Desktop file is malformed or
        cannot be read.
        """
        break_file(desktop_file)
        opts, embedded = load_options(
            host="h",
            port=1,
            api_key="syk_k_s",
            clusters=clusters,
            desktop_file=desktop_file,
        )
        assert (opts.host, embedded) == ("h", False)

    def test_saved_login_before_desktop(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should use the login that `sy login` saved before the Desktop file."""
        clusters.set(Cluster(options=Options(host="h", port=1, api_key="syk_saved")))
        write_desktop_file(desktop_file, port=4321)
        opts, embedded = load_options(clusters=clusters, desktop_file=desktop_file)
        assert (opts.api_key, embedded) == ("syk_saved", False)

    def test_saved_login_at_the_desktop_address(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should not take a saved login at the Synnax Desktop address for Synnax
        Desktop.
        """
        clusters.set(
            Cluster(options=Options(host="127.0.0.1", port=4321, api_key="syk_saved"))
        )
        write_desktop_file(desktop_file, port=4321)
        opts, embedded = load_options(clusters=clusters, desktop_file=desktop_file)
        assert (opts.api_key, opts.insecure, embedded) == ("syk_saved", False, False)

    def test_desktop_without_a_saved_login(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should use the Desktop file when `sy login` saved nothing."""
        write_desktop_file(desktop_file, port=4321)
        opts, embedded = load_options(
            clusters=clusters,
            desktop_file=desktop_file,
            run_desktop_helper=FakeHelper(),
        )
        assert (opts.port, opts.api_key, embedded) == (4321, "syk_k_s", True)

    def test_env_host_before_saved_login(
        self, clusters: Clusters, desktop_file: Path
    ) -> None:
        """Should not use a login or Synnax Desktop when SYNNAX_CLIENT_HOST is set."""
        clusters.set(Cluster(options=SAVED))
        write_desktop_file(desktop_file, port=4321)
        opts, embedded = load_options(
            env=ENV,
            clusters=clusters,
            desktop_file=desktop_file,
        )
        assert opts == Options(host="core.lab", port=9090, api_key="syk_env")
        assert not embedded

    def test_saved_login_without_a_keychain(
        self, tmp_path: Path, desktop_file: Path
    ) -> None:
        """Should fail, and not connect to Synnax Desktop, when the keychain that holds
        a saved login is not available.
        """
        config = File(config_dir=tmp_path)
        Clusters(config, MemoryKeyring()).set(
            Cluster(options=Options(host="h", port=1, api_key="syk_saved"))
        )
        write_desktop_file(desktop_file, port=4321)
        with pytest.raises(ConfigurationError, match=KEYCHAIN_UNAVAILABLE_MSG):
            load_options(
                clusters=Clusters(config, NoKeychain()), desktop_file=desktop_file
            )

    def test_desktop_without_a_keychain(
        self, tmp_path: Path, desktop_file: Path
    ) -> None:
        """Should get the key of Synnax Desktop from its helper when Python has no OS
        keychain.
        """
        write_desktop_file(desktop_file, port=4321)
        opts, _ = load_options(
            clusters=Clusters(File(config_dir=tmp_path), NoKeychain()),
            desktop_file=desktop_file,
            run_desktop_helper=FakeHelper(),
        )
        assert opts.api_key == "syk_k_s"

    @pytest.mark.parametrize(
        ("args", "env"),
        [
            ({}, {}),
            ({"port": 1, "api_key": "syk_k", "insecure": False}, {}),
            ({}, {"SYNNAX_CLIENT_PORT": "1", "SYNNAX_CLIENT_API_KEY": "syk_k"}),
        ],
        ids=["nothing", "args-without-host", "env-without-host"],
    )
    def test_no_host(
        self,
        clusters: Clusters,
        desktop_file: Path,
        args: dict[str, Any],
        env: dict[str, str],
    ) -> None:
        """Should explain how to connect, without naming Synnax Desktop, when no source
        gives a host and Synnax Desktop saved no file.
        """
        with pytest.raises(ValidationError) as e:
            load_options(**args, env=env, clusters=clusters, desktop_file=desktop_file)
        assert str(e.value) == (
            "No host was given and no Core is saved. Give a host, set "
            "SYNNAX_CLIENT_HOST, or log in with `sy login`."
        )


@pytest.mark.skipif(sys.platform == "win32", reason="POSIX home directories")
class TestHome:
    def test_read_only_home(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should ask for a host, and write nothing, when the home is read-only."""
        if sys.platform != "win32" and os.geteuid() == 0:
            pytest.skip("root writes to a read-only directory")
        for k, v in home_env(tmp_path).items():
            monkeypatch.setenv(k, v)
        tmp_path.chmod(0o500)
        try:
            with pytest.raises(ValidationError, match="SYNNAX_CLIENT_HOST"):
                load_options()
            assert list(tmp_path.iterdir()) == []
        finally:
            tmp_path.chmod(0o700)

    def test_unknown_home(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should ask for SYNNAX_CLIENT_HOST, and write nothing, when the home is
        unknown.
        """
        monkeypatch.delenv("HOME", raising=False)
        monkeypatch.delenv("XDG_CONFIG_HOME", raising=False)
        monkeypatch.setattr("pwd.getpwuid", _no_passwd_entry)
        monkeypatch.chdir(tmp_path)
        with pytest.raises(ConfigurationError) as e:
            load_options()
        assert str(e.value) == NO_HOME_MSG
        assert list(tmp_path.iterdir()) == []

    def test_unknown_home_with_a_host(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should connect to a given host when the home is unknown."""
        monkeypatch.delenv("HOME", raising=False)
        monkeypatch.delenv("XDG_CONFIG_HOME", raising=False)
        monkeypatch.setattr("pwd.getpwuid", _no_passwd_entry)
        monkeypatch.chdir(tmp_path)
        opts, embedded = load_options(host="core.lab", api_key="syk_k")
        assert opts == Options(host="core.lab", port=9090, api_key="syk_k")
        assert not embedded


def _no_passwd_entry(uid: int) -> None:
    raise KeyError(uid)


class TestDesktopConnection:
    def test_not_running(self, tmp_path: Path) -> None:
        """Should say that Synnax Desktop is not running when its Core is gone."""
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = int(s.getsockname()[1])
        write_desktop_file(
            tmp_path / ".synnax" / "desktop.json",
            port=port,
            helper=write_helper(tmp_path),
        )
        # A fresh interpreter reads the home directory of the test.
        env = {
            **{k: v for k, v in os.environ.items() if not k.startswith("SYNNAX_")},
            **home_env(tmp_path),
        }
        script = "import synnax as sy\nsy.Synnax(max_retries=0)\n"
        result = subprocess.run(
            [sys.executable, "-c", script],
            env=env,
            capture_output=True,
            text=True,
            timeout=30,
        )
        assert result.returncode != 0
        assert DESKTOP_NOT_RUNNING_MSG in result.stderr

    def test_reset(self, tmp_path: Path) -> None:
        """Should not say that Synnax Desktop is not running when its Core accepts
        the connection and then resets it.
        """
        listener = socket.create_server(("127.0.0.1", 0))

        def reset() -> None:
            conn, _ = listener.accept()
            with conn:
                conn.recv(1 << 16)
                conn.setsockopt(
                    socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0)
                )

        thread = threading.Thread(target=reset, daemon=True)
        thread.start()
        write_desktop_file(
            tmp_path / ".synnax" / "desktop.json",
            port=int(listener.getsockname()[1]),
            helper=write_helper(tmp_path),
        )
        env = {
            **{k: v for k, v in os.environ.items() if not k.startswith("SYNNAX_")},
            **home_env(tmp_path),
        }
        with listener:
            result = subprocess.run(
                [sys.executable, "-c", "import synnax as sy; sy.Synnax(max_retries=0)"],
                env=env,
                capture_output=True,
                text=True,
                timeout=30,
            )
            thread.join(5)
        assert result.returncode != 0
        assert "Unreachable" in result.stderr
        assert DESKTOP_NOT_RUNNING_MSG not in result.stderr


class TestEnvConnection:
    def test_synnax_reads_the_environment(self, tmp_path: Path) -> None:
        """Should connect to the Core that the SYNNAX_* variables name."""
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = int(s.getsockname()[1])
        env = {
            **{k: v for k, v in os.environ.items() if not k.startswith("SYNNAX_")},
            **home_env(tmp_path),
            "SYNNAX_CLIENT_HOST": "127.0.0.1",
            "SYNNAX_CLIENT_PORT": str(port),
            "SYNNAX_CLIENT_API_KEY": "syk_env",
        }
        result = subprocess.run(
            [sys.executable, "-c", "import synnax as sy; sy.Synnax(max_retries=0)"],
            env=env,
            capture_output=True,
            text=True,
            timeout=30,
        )
        assert result.returncode != 0
        assert f"127.0.0.1:{port}" in result.stderr

    def test_synnax_rejects_a_ca_cert_without_tls(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should raise ValidationError, before it connects, when SYNNAX_CLIENT_CA_CERT
        is set and the variables turn TLS off.
        """
        for name in [n for n in os.environ if n.startswith("SYNNAX_")]:
            monkeypatch.delenv(name)
        monkeypatch.setenv("SYNNAX_CLIENT_HOST", "127.0.0.1")
        monkeypatch.setenv("SYNNAX_CLIENT_API_KEY", "syk_env")
        monkeypatch.setenv("SYNNAX_CLIENT_INSECURE", "true")
        monkeypatch.setenv("SYNNAX_CLIENT_CA_CERT", "/ca.crt")
        with pytest.raises(ValidationError, match="SYNNAX_CLIENT_CA_CERT requires TLS"):
            sy.Synnax()
