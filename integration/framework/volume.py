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

    supported = sys.platform in ("darwin", "linux")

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
            _mount(mount, size)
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


def _mount(path: Path, size: int) -> None:
    if sys.platform == "darwin":
        image = path.parent / "image.sparseimage"
        sectors = f"{size // 512}b"
        create = ["hdiutil", "create", "-size", sectors, "-type", "SPARSE"]
        _run(*create, "-fs", "APFS", "-volname", _PREFIX + "test", str(image))
        _run("hdiutil", "attach", str(image), "-mountpoint", str(path), "-nobrowse")
    elif sys.platform == "linux":
        options = f"size={size},mode=0700,uid={os.getuid()},gid={os.getgid()}"
        _run("sudo", "-n", "mount", "-t", "tmpfs", "-o", options, "tmpfs", str(path))
    else:
        raise RuntimeError(f"Volume does not support {sys.platform}")


def _remove(root: Path) -> None:
    mount = root / _MOUNT
    if os.path.ismount(mount):
        if sys.platform == "darwin":
            _run("hdiutil", "detach", str(mount), "-force")
        else:
            # A Core that a killed run left can still hold a file of the volume.
            _run("sudo", "-n", "umount", "--lazy", str(mount))
    shutil.rmtree(root)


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
