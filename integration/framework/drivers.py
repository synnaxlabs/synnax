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
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Mapping
from pathlib import Path

from framework.models import SynnaxConnection

_STOP_TIMEOUT = 15.0


class Process:
    """A standalone Driver that runs apart from the Core it connects to, so it
    outlives a restart of that Core."""

    def __init__(
        self,
        *,
        binary: Path,
        connection: SynnaxConnection,
        log_path: Path,
        stop_timeout: float = _STOP_TIMEOUT,
        outage: Mapping[str, str | int | float] | None = None,
    ) -> None:
        """Starts a Driver that runs its default integrations except NI.

        :param stop_timeout: Seconds stop waits for the Driver before it kills it.
        :param outage: The outage section of the Driver config, such as
            {"outbox_size": "1MiB"}. Defaults to the settings of the Driver.
        """
        self._stop_timeout = stop_timeout
        self._state = Path(tempfile.mkdtemp(prefix="synnax-driver-"))
        vault_dir = self._state / "secrets"
        vault_dir.mkdir()
        config: dict[str, object] = {"secrets_dir": str(vault_dir)}
        if outage is not None:
            config["outage"] = dict(outage)
        config_path = self._state / "config.json"
        config_path.write_text(json.dumps(config))
        log_path.parent.mkdir(parents=True, exist_ok=True)
        self._log_path = log_path
        self._log = open(log_path, "wb")
        args = [str(binary), "start", "--standalone", "--disable-sig-stop"]
        args += ["--host", connection.server_address]
        args += ["--port", str(connection.port)]
        args += ["--username", connection.username]
        args += ["--password", connection.password]
        args += [f"--insecure={str(not connection.secure).lower()}"]
        if connection.ca_cert is not None:
            args += ["--ca-cert", connection.ca_cert]
        args += ["--state-file", str(self._state / "state.json")]
        args += ["--config", str(config_path)]
        # The Driver fails on an integration that it does not run, and it runs NI
        # off macOS only.
        if sys.platform != "darwin":
            args += ["--disable-integrations", "ni"]
        self._args = args
        self._launch()

    def _launch(self) -> None:
        self._log_start = os.fstat(self._log.fileno()).st_size
        # Unbuffered, so a write to a Driver that exited fails at once.
        self._popen = subprocess.Popen(
            self._args,
            stdin=subprocess.PIPE,
            stdout=self._log,
            stderr=subprocess.STDOUT,
            bufsize=0,
        )

    def log(self) -> bytes:
        """Returns the output of the Driver since its last start or restart."""
        with open(self._log_path, "rb") as f:
            f.seek(self._log_start)
            return f.read()

    def spool(self) -> bytes:
        """Returns the outage data on disk that the Core does not have yet, as the
        bytes of each segment, oldest first."""
        data = b""
        segments = (self._state / "data" / "spool").glob("*.seg")
        for path in sorted(segments, key=lambda path: int(path.stem)):
            try:
                data += path.read_bytes()
            except FileNotFoundError:
                # The Driver removes a segment once the Core has all of it.
                pass
        return data

    def restart(self, binary: Path | None = None) -> bool:
        """Stops the Driver as stop does, then starts it again on the same state
        directory, which holds its spool, outbox, and rack key.

        :param binary: Runs another Driver binary on the same state, as an update
            does. Defaults to the binary that ran last.
        :returns: False if the Driver did not exit in time, so this killed it.
        """
        exited = self._halt() is not None
        if binary is not None:
            self._args[0] = str(binary)
        self._launch()
        return exited

    def stop(self) -> int | None:
        """Asks the Driver to stop its tasks and exit, then kills a Driver that does
        not exit in time. Removes the state directory.

        :returns: The exit code of the Driver that ran last, also when it exited before
            this call. A clean stop gives 0. None if the Driver did not exit in time,
            so this killed it.
        """
        code = self._halt()
        self._log.close()
        shutil.rmtree(self._state, ignore_errors=True)
        return code

    def _halt(self) -> int | None:
        """Returns the exit code of the Driver, or None if it killed the Driver."""
        # A restart that failed to launch leaves the halted process behind.
        if self._popen.returncode is not None:
            return self._popen.returncode
        stdin = self._popen.stdin
        assert stdin is not None
        try:
            stdin.write(b"STOP\n")
        except OSError:
            # The Driver already exited. Windows raises EINVAL, not a broken pipe.
            pass
        stdin.close()
        try:
            return self._popen.wait(timeout=self._stop_timeout)
        except subprocess.TimeoutExpired:
            self._popen.kill()
            self._popen.wait()
            return None
