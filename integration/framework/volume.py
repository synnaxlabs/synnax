#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A small disk volume that a test can fill and free, on macOS and Linux."""

import errno
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

import psutil

_PREFIX = "synnax-volume-"
_OWNER = "owner"
_MOUNT = "mount"
_FILLER = "filler"
_COMMAND_TIMEOUT = 60.0


def _run(*args: str) -> None:
    """:raises RuntimeError: If the command fails."""
    result = subprocess.run(
        args, capture_output=True, text=True, timeout=_COMMAND_TIMEOUT, check=False
    )
    if result.returncode != 0:
        raise RuntimeError(f"{' '.join(args)} failed: {result.stderr.strip()}")


class Volume:
    """A volume of its own size, apart from the disk of the host. Linux mounts it with
    sudo, which must not ask for a password. Windows has no support."""

    @staticmethod
    def available(platform: str = sys.platform) -> bool:
        """Returns true if the host can mount a volume.

        :param platform: The platform of the host, as in sys.platform.
        :raises RuntimeError: If a Linux CI runner has no sudo without a password, so
            that a broken runner does not skip its tests.
        """
        if platform != "linux":
            return platform == "darwin"
        sudo = shutil.which("sudo")
        if sudo is not None:
            result = subprocess.run(
                [sudo, "-n", "true"], capture_output=True, check=False
            )
            if result.returncode == 0:
                return True
        if os.environ.get("CI"):
            raise RuntimeError(
                "This CI runner cannot mount a volume: it needs sudo with no password"
            )
        return False

    def __init__(self, size: int) -> None:
        """Mounts a new volume, after it removes each one that a killed run left.

        :param size: The size of the volume in bytes, which its file system shares.
        :raises RuntimeError: If the host cannot mount the volume.
        """
        remove_stale()
        self._root = Path(tempfile.mkdtemp(prefix=_PREFIX))
        try:
            (self._root / _OWNER).write_text(str(os.getpid()), encoding="utf-8")
            mount = self._root / _MOUNT
            mount.mkdir()
            for command in mount_commands(mount, size):
                _run(*command)
            # macOS keeps files of its own in the root of a volume.
            self.path = mount / "data"
            self.path.mkdir()
        except BaseException:
            _remove(self._root)
            raise

    def fill(self) -> None:
        """Takes all the free space of the volume, until free."""
        size = 1 << 20
        with open(self._root / _MOUNT / _FILLER, "ab", buffering=0) as f:
            while size > 0:
                try:
                    f.write(bytes(size))
                except OSError as e:
                    if e.errno != errno.ENOSPC:
                        raise
                    size //= 2

    def free(self) -> None:
        """Gives back the space that fill took."""
        (self._root / _MOUNT / _FILLER).unlink()

    def close(self) -> None:
        """Unmounts the volume and removes its data.

        :raises RuntimeError: If the unmount fails.
        """
        _remove(self._root)


def mount_commands(
    path: Path, size: int, platform: str = sys.platform
) -> list[list[str]]:
    """Returns the commands that mount a new volume of size bytes at path.

    :raises RuntimeError: If the platform has no support.
    """
    if platform == "darwin":
        image = str(path.parent / "image.sparseimage")
        create = ["hdiutil", "create", "-size", f"{size // 512}b", "-type", "SPARSE"]
        create += ["-fs", "APFS", "-volname", _PREFIX + "test", image]
        attach = ["hdiutil", "attach", image, "-mountpoint", str(path), "-nobrowse"]
        return [create, attach]
    if platform == "linux":
        mount = ["sudo", "-n", "mount", "-t", "tmpfs", "-o", f"size={size}"]
        return [[*mount, "tmpfs", str(path)]]
    raise RuntimeError(f"Volume does not support {platform}")


def unmount_command(path: Path, platform: str = sys.platform) -> list[str]:
    """Returns the command that unmounts the volume at path, also while a Core that a
    killed run left holds a file of it."""
    if platform == "darwin":
        return ["hdiutil", "detach", str(path), "-force"]
    return ["sudo", "-n", "umount", "--lazy", str(path)]


def _remove(root: Path) -> None:
    """Another run can remove the same stale root at the same time, so a volume that is
    already unmounted or gone is done."""
    mount = root / _MOUNT
    if os.path.ismount(mount):
        try:
            _run(*unmount_command(mount))
        except RuntimeError:
            if os.path.ismount(mount):
                raise
    try:
        shutil.rmtree(root)
    except FileNotFoundError:
        pass


def remove_stale() -> None:
    """Unmounts and removes each volume whose process is gone.

    :raises RuntimeError: If an unmount fails.
    """
    for owner in Path(tempfile.gettempdir()).glob(f"{_PREFIX}*/{_OWNER}"):
        try:
            pid = int(owner.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            # Another run writes or removes this volume now.
            continue
        if not psutil.pid_exists(pid):
            _remove(owner.parent)
