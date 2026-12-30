#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import errno
import os
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Iterator
from pathlib import Path

import pytest

from framework.volume import (
    Volume,
    mount_commands,
    remove_stale,
    unmount_command,
)

mounts = pytest.mark.skipif(
    not Volume.available(), reason="needs macOS, or Linux with sudo and no password"
)

posix = pytest.mark.skipif(
    sys.platform == "win32", reason="the fake sudo is a POSIX script"
)

SIZE = 32 << 20


def fake_tool(
    folder: Path, monkeypatch: pytest.MonkeyPatch, name: str, script: str
) -> None:
    """Puts a shell script named name before the tools of the host."""
    folder.mkdir(exist_ok=True)
    tool = folder / name
    tool.write_text(f"#!/bin/sh\n{script}\n", encoding="utf-8")
    tool.chmod(0o755)
    monkeypatch.setenv("PATH", str(folder), prepend=os.pathsep)


def roots() -> set[Path]:
    return set(Path(tempfile.gettempdir()).glob("synnax-volume-*"))


@pytest.fixture
def volume() -> Iterator[Volume]:
    volume = Volume(SIZE)
    yield volume
    volume.close()


@mounts
class TestVolume:
    def test_fill_and_free(self, volume: Volume) -> None:
        """Should refuse a write while the volume is full, and take it once free."""
        path = volume.path / "sample"
        path.write_bytes(b"before")
        volume.fill()
        with pytest.raises(OSError) as raised:
            (volume.path / "more").write_bytes(bytes(1 << 16))
        assert raised.value.errno == errno.ENOSPC
        assert path.read_bytes() == b"before"
        volume.free()
        (volume.path / "more").write_bytes(bytes(1 << 20))

    def test_empty(self, volume: Volume) -> None:
        """Should start as an empty folder on a file system of its own."""
        assert list(volume.path.iterdir()) == []
        assert volume.path.stat().st_dev != Path.home().stat().st_dev

    def test_close(self) -> None:
        """Should unmount the volume and remove its folder, also while it is full."""
        volume = Volume(SIZE)
        root = volume.path.parent.parent
        volume.fill()
        volume.close()
        assert not root.exists()

    def test_remove_stale(self, volume: Volume) -> None:
        """Should remove only the volume of a process that is gone."""
        stale = Volume(SIZE)
        root = stale.path.parent.parent
        gone = subprocess.Popen([sys.executable, "-c", ""])
        gone.wait()
        (root / "owner").write_text(str(gone.pid), encoding="utf-8")
        remove_stale()
        assert not root.exists()
        assert os.path.ismount(volume.path.parent)

    def test_remove_stale_unowned(self) -> None:
        """Should leave the root of a run that has not written its owner yet."""
        root = Path(tempfile.mkdtemp(prefix="synnax-volume-"))
        try:
            (root / "owner").touch()
            remove_stale()
            assert root.exists()
        finally:
            shutil.rmtree(root)

    def test_unmounted_by_other(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should succeed when another run unmounts and removes the volume first, so
        the unmount fails."""
        volume = Volume(SIZE)
        root = volume.path.parent.parent
        tool = unmount_command(root)[0]
        real = shutil.which(tool)
        with monkeypatch.context() as m:
            script = f'"{real}" "$@" && rm -rf "{root}"; exit 1'
            fake_tool(tmp_path / "bin", m, tool, script)
            volume.close()
        assert not root.exists()

    def test_close_twice(self) -> None:
        """Should succeed when the root is already gone."""
        volume = Volume(SIZE)
        volume.close()
        volume.close()

    def test_unmount_fails(
        self, volume: Volume, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should raise and keep the data when the volume stays mounted."""
        sample = volume.path / "sample"
        sample.touch()
        tool = unmount_command(volume.path)[0]
        with monkeypatch.context() as m:
            fake_tool(tmp_path / "bin", m, tool, "echo busy >&2; exit 1")
            with pytest.raises(RuntimeError, match="busy"):
                volume.close()
        assert sample.exists()

    def test_mount_fails(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should raise and leave no root when the mount fails."""
        before = roots()
        tool = mount_commands(tmp_path, SIZE)[0][0]
        fake_tool(tmp_path / "bin", monkeypatch, tool, "echo refused >&2; exit 1")
        with pytest.raises(RuntimeError, match="refused"):
            Volume(SIZE)
        assert roots() <= before


class TestAvailable:
    @pytest.mark.parametrize(
        ("platform", "available"), [("darwin", True), ("win32", False)]
    )
    def test_platform(self, platform: str, available: bool) -> None:
        """Should need no sudo off Linux."""
        assert Volume.available(platform) is available

    @posix
    def test_sudo(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should be available on Linux when sudo asks for no password."""
        fake_tool(tmp_path / "bin", monkeypatch, "sudo", "exit 0")
        assert Volume.available("linux")

    @posix
    @pytest.mark.parametrize("installed", [True, False])
    def test_no_sudo(
        self, installed: bool, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should not be available on a Linux host whose sudo asks for a password or is
        missing, and raise on a CI runner."""
        if installed:
            fake_tool(tmp_path / "bin", monkeypatch, "sudo", "exit 1")
        else:
            monkeypatch.setenv("PATH", str(tmp_path))
        monkeypatch.delenv("CI", raising=False)
        assert not Volume.available("linux")
        monkeypatch.setenv("CI", "true")
        with pytest.raises(RuntimeError, match="needs sudo with no password"):
            Volume.available("linux")


class TestCommands:
    def test_darwin(self, tmp_path: Path) -> None:
        """Should attach the image that it creates, and detach it by force."""
        mount = tmp_path / "mount"
        create, attach = mount_commands(mount, SIZE, "darwin")
        assert create[create.index("-size") + 1] == f"{SIZE // 512}b"
        assert create[-1] in attach
        assert attach[attach.index("-mountpoint") + 1] == str(mount)
        detach = unmount_command(mount, "darwin")
        assert detach == ["hdiutil", "detach", str(mount), "-force"]

    def test_linux(self, tmp_path: Path) -> None:
        """Should mount a tmpfs of the size, with a sudo that asks for nothing."""
        mount = tmp_path / "mount"
        (command,) = mount_commands(mount, SIZE, "linux")
        assert command[:3] == ["sudo", "-n", "mount"]
        assert f"size={SIZE}" in command
        assert command[-1] == str(mount)
        assert unmount_command(mount, "linux")[:3] == ["sudo", "-n", "umount"]

    def test_unsupported(self, tmp_path: Path) -> None:
        """Should refuse a platform that it cannot mount on."""
        with pytest.raises(RuntimeError, match="does not support win32"):
            mount_commands(tmp_path, SIZE, "win32")
