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
from pathlib import Path

# The file that marks an environment as complete.
COMPLETE = "complete"
# The newest environments that stay. Another service can still run in the last one, or
# build the same one.
KEPT = 3


def environment(directory: Path) -> Path:
    """The environment for the project files in directory, built first when no complete
    one exists.

    :raises subprocess.CalledProcessError: when uv cannot build it.
    """
    project = b"".join(
        (directory / name).read_bytes() for name in ("pyproject.toml", "uv.lock")
    )
    prefix = hashlib.sha256(project).hexdigest()[:16] + "-"
    envs = directory / "envs"
    envs.mkdir(exist_ok=True)
    for marker in envs.glob(f"{prefix}*/{COMPLETE}"):
        return marker.parent
    env = Path(tempfile.mkdtemp(prefix=prefix, dir=envs))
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
    (env / COMPLETE).touch()
    newest = sorted(envs.iterdir(), key=lambda e: e.stat().st_mtime, reverse=True)
    for old in newest[KEPT:]:
        shutil.rmtree(old, ignore_errors=True)
    return env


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
