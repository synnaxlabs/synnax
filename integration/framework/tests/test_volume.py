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
from collections.abc import Iterator
from pathlib import Path

import pytest

from framework.volume import Volume, remove_stale


def _sudo() -> bool:
    """Returns true if sudo runs with no password."""
    sudo = shutil.which("sudo")
    if sudo is None:
        return False
    return subprocess.run([sudo, "-n", "true"], check=False).returncode == 0


pytestmark = pytest.mark.skipif(
    not Volume.supported or (sys.platform == "linux" and not _sudo()),
    reason="needs macOS, or Linux with sudo and no password",
)

SIZE = 32 << 20


@pytest.fixture
def volume() -> Iterator[Volume]:
    volume = Volume(SIZE)
    yield volume
    volume.close()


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
