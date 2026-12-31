#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import contextlib
import copy
import json
import os
import pathlib
import shutil
import sys
import tempfile
import time
from collections.abc import Sequence
from typing import Any

from synnax.exceptions import ConfigurationError


def read_latest(paths: Sequence[pathlib.Path]) -> tuple[pathlib.Path, bytes] | None:
    """Reads the file that was modified last of the paths that can be read. On a tie,
    the earlier path wins.

    :returns: The path and its bytes, or None when no file exists.
    :raises ConfigurationError: If a file exists but none can be read. The message
        names each path that failed and why.
    """
    # Synnax 0.62 writes only the legacy file, so the newer copy is the current one.
    # Read only the first path when 0.62 support ends.
    read: list[tuple[int, pathlib.Path, bytes]] = []
    failed: list[tuple[pathlib.Path, OSError]] = []
    for path in paths:
        try:
            read.append((path.stat().st_mtime_ns, path, path.read_bytes()))
        except FileNotFoundError:
            continue
        except OSError as e:
            failed.append((path, e))
    if read:
        _, path, data = max(read, key=lambda r: r[0])
        return path, data
    if not failed:
        return None
    raise ConfigurationError(
        " ".join(f"Cannot read {p}: {e.strerror}." for p, e in failed)
    ) from failed[-1][1]


class File:
    """The global synnax py configuration file. Loads the file in config_dir, or else
    the one in legacy_dir, where Synnax 0.62 kept it. Writes only the file in
    config_dir, which then hides the legacy file. Never writes or deletes the legacy
    file.
    """

    config_file: pathlib.Path
    legacy_file: pathlib.Path | None
    config: dict[str, Any]
    # The file that holds config.
    _source: pathlib.Path

    def __init__(
        self,
        *,
        config_dir: pathlib.Path,
        legacy_dir: pathlib.Path | None = None,
        filename: str = "config.json",
    ):
        self.config_file = config_dir / filename
        self.legacy_file = None if legacy_dir is None else legacy_dir / filename
        self.config = {}
        self._source = self.config_file
        self.load()

    def load(self) -> None:
        """Loads the config file from disk. A missing file loads as an empty config.

        :raises ConfigurationError: If the file cannot be read, or if it does not hold
            a JSON object.
        """
        for path in (self.config_file, self.legacy_file):
            if path is None:
                continue
            try:
                data = path.read_bytes()
            except FileNotFoundError:
                continue
            except OSError as e:
                raise ConfigurationError(f"Cannot read {path}: {e.strerror}.") from e
            try:
                self.config = json.loads(data.decode("utf-8"))
            except (json.JSONDecodeError, UnicodeDecodeError) as e:
                raise ConfigurationError(
                    f"{path} is not valid JSON: {e}. Delete it, then log in again "
                    "with `sy login`."
                ) from e
            self._source = path
            if not isinstance(self.config, dict):
                raise self.invalid("a JSON object")
            return
        self.config = {}

    def invalid(self, expected: str) -> ConfigurationError:
        """Returns the error for a file that does not hold what is expected."""
        return ConfigurationError(
            f"{self._source} does not hold {expected}. Delete it, then log in again "
            "with `sy login`."
        )

    def save(self) -> None:
        """Saves the config file to disk."""
        self._write(self.config)

    def _write(self, config: dict[str, Any]) -> None:
        temps: list[str] = []
        try:
            temp, path = _stage(self.config_file, config, temps)
            _replace(temp, path)
            self._source = self.config_file
        finally:
            for temp in temps:
                with contextlib.suppress(OSError):
                    pathlib.Path(temp).unlink(missing_ok=True)

    def get(self, key: str) -> Any:
        """Gets a value from the config file."""
        return _get_nested(self.config, key)

    def set(self, key: str, value: Any) -> None:
        """Sets a value in the config file. A failed write leaves the config as it
        was.
        """
        config = copy.deepcopy(self.config)
        _set_nested(config, key, value)
        self._write(config)
        self.config = config

    def delete(self, key: str) -> None:
        """Deletes a value from the config file."""
        del self.config[key]
        self.save()


def _stage(
    file: pathlib.Path, config: dict[str, Any], temps: list[str]
) -> tuple[str, pathlib.Path]:
    """Writes config to a temporary file beside file, adds it to temps, and returns
    it with the path it replaces.
    """
    # Resolving first writes through a symlink instead of replacing it.
    path = file.resolve()
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(
        "w",
        encoding="utf-8",
        dir=path.parent,
        prefix=f".{path.name}.",
        delete=False,
    ) as f:
        temps.append(f.name)
        json.dump(config, f)
        f.flush()
        os.fsync(f.fileno())
    if path.exists():
        shutil.copymode(path, f.name)
    return f.name, path


# Windows refuses to replace a file that another process, such as a virus scanner,
# holds open for a moment. On other platforms, a PermissionError is final.
_REPLACE_RETRY_DELAYS: tuple[float, ...] = (
    (0.01, 0.05, 0.1, 0.5) if sys.platform == "win32" else ()
)


def _replace(src: str, dst: pathlib.Path) -> None:
    for delay in _REPLACE_RETRY_DELAYS:
        try:
            os.replace(src, dst)
            return
        except PermissionError:
            time.sleep(delay)
    os.replace(src, dst)


def _set_nested(d: dict[str, Any], key: str, value: Any) -> None:
    keys = key.split(".")
    for key in keys[:-1]:
        d = d.setdefault(key, {})
    d[keys[-1]] = value


def _get_nested(d: dict[str, Any], key: str) -> Any:
    keys = key.split(".")
    for key in keys[:-1]:
        d = d.get(key, {})
    return d.get(keys[-1])
