#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Runs a script of a runner in an environment that is complete.

A stop of the machine or of a service can kill uv while it installs packages, and uv
cannot repair every environment that this leaves. So each version of pyproject.toml and
uv.lock gets a new folder in envs, which counts only once uv has finished it.

    uv run --no-project --isolated launch.py <script> [arguments]

It uses the standard library only, and any Python from 3.12 can run it.
"""

import hashlib
import os
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path

if sys.platform == "win32":
    import msvcrt
else:
    import fcntl

# The file that marks an environment as complete.
COMPLETE = "complete"
# The complete environments that stay, those used last. Another service can still run in
# the one before the newest.
KEPT = 3


@contextmanager
def locked(path: Path) -> Iterator[None]:
    """Holds the lock on path, which the system releases when this process dies."""
    with path.open("a") as f:
        if sys.platform == "win32":
            while True:
                try:
                    msvcrt.locking(f.fileno(), msvcrt.LK_LOCK, 1)
                    break
                except OSError:
                    # LK_LOCK waits for 10 seconds only.
                    continue
        else:
            fcntl.flock(f, fcntl.LOCK_EX)
        yield


def find(envs: Path, prefix: str) -> Path | None:
    """A complete environment whose name starts with prefix, now the last one used."""
    for marker in envs.glob(f"{prefix}*/{COMPLETE}"):
        try:
            # Not touch, which would mark an environment that a cleanup removes now.
            os.utime(marker)
        except FileNotFoundError:
            continue
        return marker.parent
    return None


def environment(directory: Path) -> Path:
    """The environment for the project files in directory, built first when no complete
    one exists. A stop at any point leaves a state that the next call repairs.

    :raises subprocess.CalledProcessError: when uv cannot build it.
    """
    project = b"".join(
        (directory / name).read_bytes() for name in ("pyproject.toml", "uv.lock")
    )
    prefix = hashlib.sha256(project).hexdigest()[:16] + "-"
    envs = directory / "envs"
    envs.mkdir(exist_ok=True)
    if env := find(envs, prefix):
        return env
    with locked(directory / "envs.lock"):
        # Another service can have built it during the wait.
        if env := find(envs, prefix):
            return env
        # Under the lock, nothing builds an environment that is not complete.
        for partial in envs.iterdir():
            if not (partial / COMPLETE).exists():
                shutil.rmtree(partial, ignore_errors=True)
        env = Path(tempfile.mkdtemp(prefix=prefix, dir=envs))
        try:
            build(directory, env)
        except BaseException:
            shutil.rmtree(env, ignore_errors=True)
            raise
        used = sorted(envs.glob(f"*/{COMPLETE}"), key=lambda m: m.stat().st_mtime)
        for marker in used[:-KEPT]:
            # First, so a stop during the removal leaves no complete environment.
            marker.unlink()
            shutil.rmtree(marker.parent, ignore_errors=True)
        return env


def build(directory: Path, env: Path) -> None:
    """Installs the packages of the project in directory into env and marks it."""
    uv = directory / ("uv.exe" if sys.platform == "win32" else "uv")
    subprocess.run(
        [str(uv), "sync", "--project", str(directory), "--frozen", "--no-dev"],
        env={
            **{k: v for k, v in os.environ.items() if k != "VIRTUAL_ENV"},
            "UV_CACHE_DIR": str(directory / "uv-cache"),
            "UV_PROJECT_ENVIRONMENT": str(env),
        },
        check=True,
    )
    if sys.platform != "win32":
        # A power loss must not keep the marker and lose the packages.
        os.sync()
    (env / COMPLETE).touch()


def main() -> None:
    env = environment(Path(__file__).resolve().parent)
    if sys.platform == "win32":
        command = [str(env / "Scripts" / "python.exe"), *sys.argv[1:]]
        sys.exit(subprocess.run(command, check=False).returncode)
    python = str(env / "bin" / "python")
    # The script takes the place of this process, so it gets the signals of systemd.
    os.execv(python, [python, *sys.argv[1:]])


if __name__ == "__main__":
    main()
