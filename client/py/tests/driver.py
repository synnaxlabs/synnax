#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading
from collections.abc import Callable

from pydantic import JsonValue

import synnax as sy


class Driver:
    """Runs a fake Driver on a thread and returns once the Driver is ready. The target
    takes the ready event as its first argument. join raises the error that ended the
    thread, so an assertion in the Driver fails the test."""

    def __init__(self, target: Callable[..., None], *args: object) -> None:
        self._error: BaseException | None = None
        ready = threading.Event()
        self._thread = threading.Thread(target=self._run, args=(target, ready, *args))
        self._thread.start()
        ready.wait()

    def _run(
        self, target: Callable[..., None], ready: threading.Event, *args: object
    ) -> None:
        try:
            target(ready, *args)
        except BaseException as e:
            self._error = e
        finally:
            ready.set()

    def join(self) -> None:
        self._thread.join()
        if self._error is not None:
            raise self._error


def read_command(client: sy.Synnax, ready: threading.Event) -> sy.task.Command:
    """Sets ready once it streams task commands, then returns the next command."""
    with client.open_streamer("sy_task_cmd") as s:
        ready.set()
        f = s.read(timeout=5)
    assert f is not None
    return sy.task.Command.model_validate(f["sy_task_cmd"][0])


def read_commands(
    client: sy.Synnax, ready: threading.Event, count: int
) -> list[sy.task.Command]:
    """Sets ready once it streams task commands, then returns the next count
    commands."""
    cmds: list[sy.task.Command] = []
    with client.open_streamer("sy_task_cmd") as s:
        ready.set()
        while len(cmds) < count:
            f = s.read(timeout=5)
            assert f is not None
            cmds.extend(sy.task.Command.model_validate(c) for c in f["sy_task_cmd"])
    return cmds


def set_reply(
    client: sy.Synnax,
    cmd: sy.task.Command,
    variant: sy.status.Variant,
    message: str = "Starting task",
    description: str = "",
    data: dict[str, JsonValue] | None = None,
) -> None:
    """Writes the status a Driver sends in reply to the command."""
    client.statuses.set(
        sy.task.Status(
            variant=variant,
            message=message,
            description=description,
            details=sy.task.StatusDetails(running=False, cmd=cmd.key, data=data),
            owner=sy.task.resource_id(cmd.task),
        )
    )


def answer_scan(
    client: sy.Synnax,
    scan: sy.Task,
    command: str,
    variant: sy.status.Variant,
    message: str,
    description: str = "",
    data: dict[str, JsonValue] | None = None,
) -> Driver:
    """Runs a Driver that checks that the next command goes to the scan task with the
    command type, then answers it with a status."""

    def answer(ready: threading.Event) -> None:
        cmd = read_command(client, ready)
        assert cmd.task == scan.key
        assert cmd.type == command
        set_reply(client, cmd, variant, message, description, data)

    return Driver(answer)
