#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
Base classes for driver task lifecycle tests.

TaskCase: Shared base with setup, cleanup, and generic assertions.
ReadTaskCase: Read-specific lifecycle (sample counting, data saving, rate changes).
WriteTaskCase: Write-specific lifecycle (command sending).
"""

import sys
from abc import abstractmethod
from collections.abc import Callable
from contextlib import AbstractContextManager, ExitStack
from dataclasses import dataclass
from typing import Protocol, TypeAlias, override

from pydantic import ValidationError

import synnax as sy
from framework.test_case import TestCase
from framework.utils import hold
from freighter import UnaryClient
from freighter.websocket import ConnectionClosedError
from x.telem import to_float

_STATUS_CHANNEL = "sy_status_set"
# Allowed relative error between a task's measured and configured sample rate. Wide
# because the runners host the Core, the Driver, the Console, Playwright, and the
# Python sims, and NI software (Windows) all at once, and a 1 s window leaves little
# time to reach steady state.
RATE_TOLERANCE = 0.20


class DriverTask[ConfigT: sy.task.StartConfig](Protocol):
    """A typed hardware task, such as ``sy.modbus.ReadTask``."""

    _internal: sy.Task

    @property
    def key(self) -> sy.task.Key: ...

    @property
    def config(self) -> ConfigT: ...

    @property
    def name(self) -> str: ...

    def start(self, *, timeout: float | sy.TimeSpan = 5) -> None: ...

    def stop(self, *, timeout: float | sy.TimeSpan = 5) -> None: ...

    def run(
        self, *, timeout: float | sy.TimeSpan = 5
    ) -> AbstractContextManager[None]: ...

    def to_payload(self) -> sy.task.Payload: ...

    def set_internal(self, task: sy.Task) -> None: ...

    def write_bindings(self, client: UnaryClient) -> None: ...


Task: TypeAlias = DriverTask[sy.task.StartConfig]
"""The bound of the task that a TaskCase tests."""
ReadTask: TypeAlias = DriverTask[sy.task.PersistConfig]
"""The bound of the task that a ReadTaskCase tests."""

# ── Channel creation helpers ─────────────────────────────────────


def create_index(client: sy.Synnax, name: str) -> sy.Channel:
    """Create a timestamp index channel."""
    return client.channels.create(
        name=name,
        data_type=sy.DataType.TIMESTAMP,
        is_index=True,
        retrieve_if_name_exists=True,
    )


def create_channel(
    client: sy.Synnax,
    *,
    name: str,
    data_type: sy.DataType,
    index: int,
) -> int:
    """Create a data channel and return its key."""
    return int(
        client.channels.create(
            name=name,
            data_type=data_type,
            index=index,
            retrieve_if_name_exists=True,
        ).key
    )


def create_states(client: sy.Synnax, name: str, words: list[str]) -> sy.icd.States:
    """Create an enumeration named name whose entry i has the key words[i] and the
    value i, and return states that link it with each of words."""
    created = client.enumerations.create(
        name=name,
        entries=[
            sy.enumeration.Entry(key=w, value=i, name=w) for i, w in enumerate(words)
        ],
    )
    return sy.icd.States(
        enumeration=created.key,
        words=[sy.icd.Word(text=w, entry=w) for w in words],
    )


def create_json_read(
    client: sy.Synnax,
    name: str,
    bindings: list[tuple[sy.icd.JSONField, int]],
    index: sy.icd.JSONField | None = None,
) -> tuple[sy.icd.Key, sy.icd.ReadMessage]:
    """Create an ICD named name with one JSON message that holds the fields of
    bindings. Return its key and a read message that writes each field to its channels.

    :param bindings: Each field of the message, with the channel it writes to. A field
        can write to several channels.
    :param index: The field of bindings whose channel indexes the others. None stamps
        each sample with the time it arrives.
    """
    fields = list({f.key: f for f, _ in bindings}.values())
    message = sy.icd.Message(name=name, payload=sy.icd.JSONPayload(fields=fields))
    ic = client.icds.create(name=name, messages=[message])
    return ic.key, sy.icd.ReadMessage(
        message=message.key,
        index=None if index is None else index.key,
        bindings=[sy.icd.ReadBinding(field=f.key, channel=ch) for f, ch in bindings],
    )


def create_json_write(
    client: sy.Synnax,
    name: str,
    bindings: list[tuple[sy.icd.JSONField, int]],
    fields: list[sy.icd.JSONField] | None = None,
) -> tuple[sy.icd.Key, sy.icd.WriteMessage]:
    """Create an ICD named name with one JSON message that holds the fields of
    bindings and fields. Return its key and a write message that fills each field of
    bindings from its channel.

    :param fields: The other fields of the message. Each sends its default.
    """
    message = sy.icd.Message(
        name=name,
        payload=sy.icd.JSONPayload(fields=[f for f, _ in bindings] + (fields or [])),
    )
    ic = client.icds.create(name=name, messages=[message])
    return ic.key, sy.icd.WriteMessage(
        message=message.key,
        bindings=[
            sy.icd.ChannelWriteBinding(field=f.key, channel=ch) for f, ch in bindings
        ],
    )


def create_sensor_bindings(
    client: sy.Synnax, prefix: str, states: str
) -> list[tuple[sy.icd.JSONField, int]]:
    """Create the temperature, count, and running channels of a JSON sensor payload
    on the index {prefix}_sensors_time. Return the /temperature, /count, and /state
    fields bound to them, with /state read through the states named states."""
    idx = create_index(client, f"{prefix}_sensors_time").key
    f64, i64, u8 = sy.DataType.FLOAT64, sy.DataType.INT64, sy.DataType.UINT8
    name = f"{prefix}_sensors"
    return [
        (
            sy.icd.FloatJSONField(name="temperature", pointer="/temperature"),
            create_channel(
                client, name=f"{name}_temperature", data_type=f64, index=idx
            ),
        ),
        (
            sy.icd.IntegerJSONField(name="count", pointer="/count"),
            create_channel(client, name=f"{name}_count", data_type=i64, index=idx),
        ),
        (
            sy.icd.UnsignedJSONField(
                name="state",
                pointer="/state",
                states=create_states(client, states, ["idle", "running"]),
            ),
            create_channel(client, name=f"{name}_running", data_type=u8, index=idx),
        ),
    ]


@dataclass
class ScalarAndTimed:
    """The bindings of two JSON payloads: a bare float32 stamped on arrival, and a
    float64 at /value that carries its own timestamp at /timestamp."""

    scalar: list[tuple[sy.icd.JSONField, int]]
    stamp: sy.icd.JSONField
    timed: list[tuple[sy.icd.JSONField, int]]


def create_scalar_and_timed(client: sy.Synnax, prefix: str) -> ScalarAndTimed:
    """Create the channels of ScalarAndTimed, named {prefix}_scalar_* and
    {prefix}_timed_*."""
    scalar = create_channel(
        client,
        name=f"{prefix}_scalar_value",
        data_type=sy.DataType.FLOAT32,
        index=create_index(client, f"{prefix}_scalar_time").key,
    )
    timed_idx = create_index(client, f"{prefix}_timed_time").key
    timed = create_channel(
        client,
        name=f"{prefix}_timed_value",
        data_type=sy.DataType.FLOAT64,
        index=timed_idx,
    )
    stamp = sy.icd.TimestampJSONField(
        name="timestamp", pointer="/timestamp", time_format="unix_ns"
    )
    return ScalarAndTimed(
        scalar=[(sy.icd.FloatJSONField(name="value", pointer=""), scalar)],
        stamp=stamp,
        timed=[
            (stamp, timed_idx),
            (sy.icd.FloatJSONField(name="value", pointer="/value"), timed),
        ],
    )


# ── Helpers (module-level for use by any test case) ──────────────


def send_and_verify_commands(
    client: sy.Synnax,
    *,
    cmd_keys: list[int],
    writer_name: str,
    task_name: str = "",
    task_key: sy.task.Key | None = None,
    max_attempts: int = 3,
    timeout_per_round: sy.TimeSpan = 10 * sy.TimeSpan.SECOND,
    command_values: list[list[float]] | None = None,
    state_keys: list[int] | None = None,
    state_values: list[list[float]] | None = None,
) -> None:
    """Open a streamer/writer pair, send two rounds of commands, and verify.

    Retries the entire operation up to ``max_attempts`` times to handle relay
    latency and transient errors under heavy server load.

    Automatically detects whether command channels are indexed (non-virtual)
    and includes timestamp writes for their index channels.

    :param command_values: Two lists of values to send in each round, one value per
        command key. If None, defaults to [42+i, ...] and [100+i, ...].
    :param task_key: If set, also streams ``sy_status_set`` and fails if the driver
        emits any warning or error status for this task.
    :param state_keys: The state channels of the commands, in the same order. If set,
        each round also waits until every state reports its command. Each round must
        change every value, because a Driver sends its last state again and again.
    :param state_values: The states that each round of ``command_values`` sets, when
        they differ from the commands. If None, each state reports its command.
    """
    if command_values is None:
        command_values = [
            [42.0 + i for i in range(len(cmd_keys))],
            [100.0 + i for i in range(len(cmd_keys))],
        ]
    if state_values is None:
        state_values = command_values

    channels = client.channels.retrieve(cmd_keys)
    index_keys = list({ch.index for ch in channels if ch.index != 0})
    all_writer_keys = cmd_keys + index_keys

    prefix = f"{task_name}: " if task_name else ""
    last_err: Exception | None = None
    for attempt in range(max_attempts):
        verified = False
        task_errors: list[str] = []
        try:
            with ExitStack() as stack:
                streamer = stack.enter_context(client.open_streamer(cmd_keys))
                statuses = None
                if task_key is not None:
                    statuses = stack.enter_context(
                        client.open_streamer([_STATUS_CHANNEL])
                    )
                writer = client.open_writer(
                    start=sy.Timestamp.now(),
                    channels=all_writer_keys,
                    name=writer_name,
                    enable_auto_commit=True,
                )
                try:
                    for values, states in zip(
                        command_values, state_values, strict=True
                    ):
                        expected = {
                            key: float(v)
                            for key, v in zip(cmd_keys, values, strict=True)
                        }
                        sent = sy.Timestamp.now()
                        frame: dict[int, float | sy.Timestamp] = {
                            **expected,
                            **dict.fromkeys(index_keys, sent),
                        }
                        writer.write(frame)
                        assert_streamed_values(
                            client,
                            streamer,
                            expected=expected,
                            timeout=timeout_per_round,
                            task_name=task_name,
                        )
                        if state_keys:
                            _assert_states(
                                client,
                                states=state_keys,
                                expected=states,
                                since=sent,
                                timeout=timeout_per_round,
                                task_name=task_name,
                            )
                    verified = True
                except Exception as e:
                    last_err = e
                finally:
                    try:
                        writer.close()
                    except (sy.Error, ConnectionClosedError):
                        pass
                if verified and statuses is not None and task_key is not None:
                    task_errors = _buffered_task_errors(statuses, task_key)
        except Exception as e:
            if not verified:
                last_err = e
        if verified:
            if task_errors:
                raise AssertionError(f"{prefix}Driver reported {task_errors[0]}")
            return
        if attempt < max_attempts - 1:
            print(
                ">>> Retrying command send and verify... "
                f"({attempt + 1}/{max_attempts})"
            )
            hold(2, reason="retry backoff")
    raise AssertionError(
        f"{prefix}Failed to send and verify commands after "
        f"{max_attempts} attempts: {last_err}"
    )


def _assert_states(
    client: sy.Synnax,
    *,
    states: list[int],
    expected: list[float],
    since: sy.Timestamp,
    timeout: sy.TimeSpan,
    task_name: str,
) -> None:
    """Wait until each state channel reports its expected value in a sample stamped
    after since. A Driver sets a state only after the device takes the command.

    :raises AssertionError: If a state channel does not report its value within
        timeout.
    """
    last: dict[int, float] = {}

    def written() -> bool | None:
        frame = client.read(sy.TimeRange(since, sy.Timestamp.MAX), states)
        last.update({k: to_float(frame[k][-1]) for k in states if len(frame[k]) > 0})
        done = all(last.get(k) == v for k, v in zip(states, expected, strict=True))
        return True if done else None

    if sy.poll(written, timeout=timeout, interval=0.1) is None:
        prefix = f"{task_name}: " if task_name else ""
        read = [last.get(k) for k in states]
        raise AssertionError(f"{prefix}Expected the states {expected}, but read {read}")


def cleanup_task(client: sy.Synnax, task: sy.task.Protocol) -> None:
    """Delete the task if it was assigned a key during save."""
    if task.key is not None:
        try:
            client.tasks.delete(task.key)
        except sy.NotFoundError:
            pass


def run_and_expect_rejection(
    client: sy.Synnax,
    task: DriverTask[sy.task.StartConfig] | sy.Task,
    *,
    timeout: sy.TimeSpan = 10 * sy.TimeSpan.SECOND,
) -> str | None:
    """Start a saved task and return the Driver's rejection text, if any.

    Deploy failures acknowledge the start command with an error status; runtime failures
    surface after a successful ack, so statuses are watched for the full timeout window.
    The text is the status message and its description. Returns None when no rejection
    arrives. The task is stopped before returning. Accepts both sugared tasks and plain
    ``sy.task.Task``.
    """
    internal = task if isinstance(task, sy.Task) else task._internal
    with client.open_streamer(["sy_status_set"]) as streamer:
        internal.execute_command("start")
        try:
            timer = sy.Timer()
            while timer.elapsed() < timeout:
                frame = streamer.read(timeout=timeout)
                if frame is None:
                    break
                if "sy_status_set" not in frame:
                    continue
                for raw in frame["sy_status_set"]:
                    try:
                        status = sy.task.Status.model_validate(raw)
                    except ValidationError:
                        continue
                    if status.owner != sy.task.resource_id(task.key):
                        continue
                    if status.variant in ("warning", "error"):
                        return status_text(status)
        finally:
            internal.execute_command("stop")
    return None


def assert_duplicate_channel_rejected(
    case: TestCase,
    task_a: DriverTask[sy.task.StartConfig],
    task_b: DriverTask[sy.task.StartConfig],
    channel: int,
    *,
    reason: str | None = None,
) -> None:
    """Start task A, wait until it writes to channel, then fail the case unless the
    Driver rejects starting task B, which writes to the same channel while task A runs.
    Both tasks are cleaned up.

    :param reason: Text that the rejection must contain. By default, the text that
        names task A as the holder of the channel.
    """
    case.client.tasks.configure(task_a)
    case.log("  Task A configured")

    message: str | None = None
    try:
        with case.client.open_streamer([channel]) as streamer, task_a.run():
            case.log("  Task A running")
            # A started task takes the channel only when its writer opens. Wait for a
            # sample, or Task B can take the channel first.
            if streamer.read(timeout=5) is None:
                case.fail("Task A should write to the shared channel")
            case.log("  Task A writing")
            case.client.tasks.configure(task_b)
            case.log("  Task B configured (attempting run)")
            message = run_and_expect_rejection(case.client, task_b)
    finally:
        cleanup_task(case.client, task_a)
        cleanup_task(case.client, task_b)

    if reason is None:
        reason = f"currently held by [{task_a.name}]"
    if message is None or reason not in message:
        case.fail(f"Task B should fail with {reason!r}, got {message!r}")
    case.log(f"  Correctly rejected on run: {message}")


def assert_configure_rejected(
    client: sy.Synnax, task: sy.task.Protocol, label: str
) -> str:
    """Save a task and assert the client rejects it before it reaches the
    driver. Configure resolves the task's device to update its properties, so a
    dangling device reference fails here. Returns the rejection message."""
    try:
        client.tasks.configure(task)
    except sy.NotFoundError as e:
        return str(e)
    cleanup_task(client, task)
    raise AssertionError(f"Configure did not reject {label}")


def assert_create_refused(client: sy.Synnax, task: sy.task.Protocol, label: str) -> str:
    """Save a task and assert the Core refuses it with a validation error. Returns the
    refusal message."""
    try:
        client.tasks.configure(task)
    except sy.ValidationError as e:
        return str(e)
    cleanup_task(client, task)
    raise AssertionError(f"Core did not refuse {label}")


def assert_configure_not_found(
    case: TestCase, task: sy.task.Protocol, label: str
) -> str:
    """Save a task and fail the case unless the Core refuses it because a record that
    it names does not exist. Returns the refusal message."""
    try:
        case.client.tasks.configure(task)
    except sy.NotFoundError as e:
        message = str(e)
    else:
        cleanup_task(case.client, task)
        case.fail(f"Configure did not refuse {label}")
    case.log(f"  Correctly refused ({label}): {message}")
    return message


def assert_deploy_fails(
    case: TestCase, task: DriverTask[sy.task.StartConfig], label: str
) -> None:
    """Save a task and assert the Driver rejects it on start."""
    message = assert_start_rejected(case.client, task, label)
    case.log(f"  Correctly rejected ({label}): {message}")


def assert_start_rejected(
    client: sy.Synnax,
    task: DriverTask[sy.task.StartConfig],
    label: str,
    *,
    timeout: sy.TimeSpan = 10 * sy.TimeSpan.SECOND,
) -> str:
    """Save a task, start it, and assert the Driver rejects it with an error or warning
    status. Returns the rejection text. The task is deleted before returning."""
    client.tasks.configure(task)
    try:
        message = run_and_expect_rejection(client, task, timeout=timeout)
        if message is None:
            raise AssertionError(
                f"Driver did not reject {label} — task started successfully"
            )
        return message
    finally:
        cleanup_task(client, task)


def _buffered_task_errors(statuses: sy.Streamer, task_key: sy.task.Key) -> list[str]:
    """Return the warning and error statuses for ``task_key`` that a status streamer
    has received so far, without waiting for more."""
    errors: list[str] = []
    while (frame := statuses.read(timeout=0)) is not None:
        if _STATUS_CHANNEL not in frame:
            continue
        for raw in frame[_STATUS_CHANNEL]:
            try:
                status = sy.task.Status.model_validate(raw)
            except ValidationError:
                continue
            if status.owner != sy.task.resource_id(task_key):
                continue
            if status.variant in ("warning", "error"):
                errors.append(f"{status.variant}: {status_text(status)}")
    return errors


def status_text(status: sy.task.Status) -> str:
    """Join the message and description of a status."""
    return ": ".join(part for part in (status.message, status.description) if part)


class StatusWatch:
    """Records the statuses that a set of tasks writes, from when the watch opens. Use
    it as a context manager, which closes its streamer."""

    def __init__(self, client: sy.Synnax, keys: list[sy.task.Key]) -> None:
        self._owners = [sy.task.resource_id(k) for k in keys]
        self._streamer = client.open_streamer([_STATUS_CHANNEL])
        self._returned: set[int] = set()
        self.seen: list[sy.task.Status] = []
        """Every status of the tasks that the watch read, in order."""

    def __enter__(self) -> "StatusWatch":
        return self

    def __exit__(self, *_: object) -> None:
        self._streamer.close()

    def _read(self, timeout: sy.TimeSpan) -> None:
        frame = self._streamer.read(timeout=timeout)
        if frame is None or _STATUS_CHANNEL not in frame:
            return
        for raw in frame[_STATUS_CHANNEL]:
            try:
                status = sy.task.Status.model_validate(raw)
            except ValidationError:
                continue
            if status.owner in self._owners:
                self.seen.append(status)

    def wait(
        self,
        matches: Callable[[sy.task.Status], bool],
        *,
        timeout: sy.TimeSpan,
        expected: str,
    ) -> sy.task.Status:
        """Returns the first status that matches and that no earlier wait returned.

        :param expected: Names the status in the error.
        :raises TimeoutError: If no status matches within timeout.
        """
        timer = sy.Timer()
        while True:
            for i, status in enumerate(self.seen):
                if i not in self._returned and matches(status):
                    self._returned.add(i)
                    return status
            remaining = timeout - timer.elapsed()
            if remaining <= sy.TimeSpan.ZERO:
                raise TimeoutError(
                    f"Expected {expected} within {timeout}, but saw {self.texts()}"
                )
            self._read(remaining)

    def wait_started(self, *, timeout: sy.TimeSpan) -> None:
        """Waits for the next "Started task" status and checks that it is a plain
        success of a running task.

        :raises AssertionError: If the status differs.
        :raises TimeoutError: If no such status arrives within timeout.
        """
        started = self.wait(
            lambda s: s.message == "Started task",
            timeout=timeout,
            expected='"Started task"',
        )
        expect_status(
            started,
            variant="success",
            message="Started task",
            description="",
            running=True,
        )

    def answer(self, key: str, *, timeout: sy.TimeSpan) -> sy.task.Status:
        """Returns the final status that answers the command key."""
        return self.wait(
            lambda s: command_of(s) == key and s.variant != "loading",
            timeout=timeout,
            expected=f"an answer to command {key}",
        )

    def collect(self, duration: sy.TimeSpan) -> list[sy.task.Status]:
        """Returns the statuses that arrive in the next duration."""
        start = len(self.seen)
        timer = sy.Timer()
        while (remaining := duration - timer.elapsed()) > sy.TimeSpan.ZERO:
            self._read(remaining)
        return self.seen[start:]

    def texts(self) -> list[str]:
        """Returns the variant and text of each status the watch read."""
        return [f"{s.variant}: {status_text(s)}" for s in self.seen]


def command_of(status: sy.task.Status) -> str:
    """Returns the key of the command that a status answers, or an empty string."""
    return status.details.cmd if status.details is not None else ""


def is_running(status: sy.task.Status) -> bool:
    """Returns true if a status reports its task as running."""
    return status.details is not None and status.details.running


def expect_status(
    status: sy.task.Status,
    *,
    variant: str,
    message: str,
    description: str,
    running: bool,
) -> None:
    """Checks the variant, text, and running state of a status.

    :raises AssertionError: If one of them differs.
    """
    want = (variant, message, description, running)
    got = (status.variant, status.message, status.description, is_running(status))
    if got != want:
        raise AssertionError(f"Expected the status {want}, but got {got}")


def assert_streamed_values(
    client: sy.Synnax,
    streamer: sy.Streamer,
    *,
    expected: dict[int, float],
    timeout: sy.TimeSpan = 30 * sy.TimeSpan.SECOND,
    task_name: str = "",
) -> None:
    """Read from streamer until all expected channel values are received."""
    prefix = f"{task_name}: " if task_name else ""
    received: dict[int, float] = {}
    timer = sy.Timer()

    while len(received) < len(expected):
        if timer.elapsed() > timeout:
            missing = set(expected.keys()) - set(received.keys())
            raise AssertionError(
                f"{prefix}Timeout waiting for command values. Missing keys: {missing}"
            )
        frame = streamer.read(timeout=timeout)
        if frame is None:
            continue
        for key in expected:
            if key in frame and len(frame[key]) > 0:
                received[key] = to_float(frame[key][-1])

    for key, exp_val in expected.items():
        if received[key] != exp_val:
            ch = client.channels.retrieve(key)
            raise AssertionError(
                f"{prefix}Channel '{ch.name}': expected {exp_val}, got {received[key]}"
            )


def assert_sample_counts_in_range(
    client: sy.Synnax,
    *,
    channel_keys: list[int],
    time_range: sy.TimeRange,
    expected_samples: int,
    strict: bool = True,
    task_name: str = "",
) -> list[int]:
    """Assert sample counts for channels fall within expected range.

    Returns the list of per-channel sample counts.
    """
    prefix = f"{task_name}: " if task_name else ""
    min_samples = int(expected_samples * 0.50) if strict else 1
    max_samples = int(expected_samples * 1.5) if strict else sys.maxsize

    sample_counts = []
    for key in channel_keys:
        ch = client.channels.retrieve(key)
        num_samples = len(ch.read(time_range))
        sample_counts.append(num_samples)

        if num_samples < min_samples or num_samples > max_samples:
            if strict:
                raise AssertionError(
                    f"{prefix}Channel '{ch.name}' has {num_samples} samples, "
                    f"expected {expected_samples} ±50% "
                    f"({min_samples}-{max_samples})"
                )
            raise AssertionError(
                f"{prefix}Channel '{ch.name}' has {num_samples} samples, "
                f"expected at least {min_samples} sample(s)"
            )

    if len(set(sample_counts)) > 1:
        raise AssertionError(
            f"{prefix}Channels have different sample counts: {sample_counts}"
        )
    return sample_counts


def collect_samples(
    client: sy.Synnax,
    channel_keys: list[int],
    *,
    duration: sy.TimeSpan,
    frame_size: int,
) -> sy.Timestamp:
    """Wait until a running task streams two consecutive frames of ``frame_size``
    samples, then hold for ``duration``.

    Returns the hold's start. Count after the task stops: Cesium commits per
    channel, so a live read can catch one channel a frame ahead of another.
    """
    timer = sy.Timer()
    full_frames = 0
    with client.open_streamer(channel_keys) as streamer:
        while full_frames < 2:
            frame = streamer.read(timeout=15)
            if frame is None:
                raise AssertionError("Task did not start — no data received")
            batch = min((len(frame[k]) for k in channel_keys if k in frame), default=0)
            full_frames = full_frames + 1 if batch >= frame_size else 0
            if timer.elapsed() > 15 * sy.TimeSpan.SECOND:
                raise AssertionError(
                    f"Task never streamed two consecutive frames of {frame_size} "
                    f"samples, last frame had {batch}"
                )
    start = sy.Timestamp.now()
    hold(duration.seconds, reason="fixed sample window")
    return start


def assert_sample_rate(
    client: sy.Synnax,
    *,
    channel_keys: list[int],
    start: sy.Timestamp,
    sample_rate: float,
    strict: bool = True,
    task_name: str = "",
    log: Callable[[str], None] = print,
) -> None:
    """Assert each channel's samples since ``start`` run at ``sample_rate``, measured
    from the samples' own timestamps up to the last one recorded. Every channel must
    hold the same number of samples. Non-strict only requires samples to exist.
    Logs the measured rate and its error for each channel."""
    prefix = f"{task_name}: " if task_name else ""
    time_range = sy.TimeRange(start, sy.Timestamp.now())
    counts: list[int] = []
    timestamps: dict[int, sy.MultiSeries[sy.Timestamp]] = {}
    for key in channel_keys:
        ch = client.channels.retrieve(key)
        count = len(ch.read(time_range))
        counts.append(count)
        if count < (2 if strict else 1):
            raise AssertionError(
                f"{prefix}Channel '{ch.name}' has {count} samples since steady state"
            )
        if not strict:
            continue
        if ch.index not in timestamps:
            index = client.channels.retrieve(ch.index)
            timestamps[ch.index] = index.read(time_range).as_(sy.Timestamp)
        times = timestamps[ch.index]
        span = times[-1] - times[0]
        measured = (count - 1) / span.seconds
        error = (measured - sample_rate) / sample_rate
        log(
            f"{prefix}Channel '{ch.name}': {measured:.1f} Hz measured, "
            f"{sample_rate:g} Hz expected ({error:+.1%})"
        )
        if abs(error) > RATE_TOLERANCE:
            raise AssertionError(
                f"{prefix}Channel '{ch.name}' rate is off by {error:+.1%}, "
                f"tolerance is ±{RATE_TOLERANCE:.0%}"
            )
    if len(set(counts)) > 1:
        raise AssertionError(f"{prefix}Channels have different sample counts: {counts}")


def delete_channels(client: sy.Synnax, keys: list[int]) -> None:
    """Delete channels by key, then the indexes they depend on. Missing keys are
    skipped."""
    channels: list[sy.Channel] = []
    for key in set(keys):
        try:
            channels.append(client.channels.retrieve(key))
        except sy.NotFoundError:
            pass
    data_keys = [ch.key for ch in channels if not ch.is_index]
    index_keys = {ch.index for ch in channels if not ch.is_index and ch.index != 0}
    index_keys.update(ch.key for ch in channels if ch.is_index)
    if data_keys:
        client.channels.delete(data_keys)
    if index_keys:
        client.channels.delete(list(index_keys))


class TaskCase[TaskT: Task](TestCase):
    """Base class for driver task lifecycle tests.

    Provides setup/cleanup, channel key extraction, and generic assertions.
    Subclasses set task_name and implement create_task.
    """

    task_name: str
    device_name: str
    tsk: TaskT | None = None
    SAMPLE_RATE: sy.Rate = 50 * sy.Rate.HZ
    STREAM_RATE: sy.Rate = 10 * sy.Rate.HZ
    TASK_DURATION: sy.TimeSpan = 1 * sy.TimeSpan.SECOND
    COMMAND_TIMEOUT: sy.TimeSpan = 5 * sy.TimeSpan.SECOND
    """How long a start or stop waits for the Driver to acknowledge it."""

    @abstractmethod
    def create_task(self) -> TaskT:
        """Create the task that the test runs."""

    def setup(self) -> None:
        """Create and configure task."""
        self.tsk = self.create_task()

        # Configure task in Synnax
        try:
            self.client.tasks.configure(self.tsk)
            self.log(f"Task '{self.task_name}' configured")
        except Exception as e:
            self.fail(f"Task configuration failed: {e}")

    def teardown(self) -> None:
        """Delete the task and its channels, then delegate to parent."""
        if self.tsk is not None:
            try:
                self.client.tasks.delete(self.tsk.key)
                self.log(f"Task '{self.task_name}' deleted")
            except sy.NotFoundError:
                self.log(f"Task '{self.task_name}' already deleted")
            with self._try_to("delete task channels"):
                self.release_channels()
                delete_channels(self.client, self._keys_to_delete(self.tsk))
        super().teardown()

    def release_channels(self) -> None:
        """Remove what keeps the task channels from deletion once the task is gone."""

    @abstractmethod
    def _channel_keys(self, task: TaskT) -> list[int]:
        """Extract channel keys from task config."""

    def _keys_to_delete(self, task: TaskT) -> list[int]:
        """Return the channels that teardown deletes with the task."""
        return self._channel_keys(task)

    def test_task_exists(self) -> None:
        """Verify the task exists and has the expected channels."""
        assert self.tsk is not None
        self.log("Testing: Verify task exists")
        self.assert_task_exists(task_key=self.tsk.key)

        channel_keys = self._channel_keys(self.tsk)
        channels = self.client.channels.retrieve(channel_keys)
        expected_names = [ch.name for ch in channels]
        self.assert_channel_names(task=self.tsk, expected_names=expected_names)

    def assert_channel_names(
        self, *, task: TaskT, expected_names: list[str]
    ) -> list[str]:
        """Assert that the task's channels match the expected channel names."""
        actual_names = []
        for key in self._channel_keys(task):
            ch = self.client.channels.retrieve(key)
            actual_names.append(ch.name)

        expected_sorted = sorted(expected_names)
        actual_sorted = sorted(actual_names)

        if actual_sorted != expected_sorted:
            raise AssertionError(
                f"Channel names mismatch. Expected: {expected_sorted}, "
                f"Actual: {actual_sorted}"
            )
        return actual_names

    def assert_task_exists(self, *, task_key: sy.task.Key) -> sy.Task:
        """Assert that a task exists in Synnax."""
        try:
            return self.client.tasks.retrieve(task_key)
        except sy.NotFoundError as e:
            raise AssertionError(f"Task {task_key} does not exist") from e

    def assert_task_deleted(self, *, task_key: sy.task.Key) -> None:
        """Assert that a task has been deleted from Synnax."""
        try:
            self.client.tasks.retrieve(task_key)
        except sy.NotFoundError:
            return
        raise AssertionError(f"Task {task_key} still exists after deletion")


class ReadTaskCase[ReadTaskT: ReadTask](TaskCase[ReadTaskT]):
    """Base for read task lifecycle tests.

    Adds sample counting, data saving toggle, rate reconfiguration,
    and streamer-based channel deletion survival testing.
    """

    # Whether the task samples on events, such as arriving messages, instead of at a
    # configured rate. Such a task skips the rate change, and each of its channels must
    # sample at SAMPLE_RATE, the rate of its source.
    EVENT_DRIVEN: bool = False

    def run(self) -> None:
        """Execute the standard read task lifecycle test."""
        if self.tsk is None:
            self.fail("Task not configured. Subclass must set self.tsk in setup()")

        self.test_task_exists()
        self.test_start_and_stop()
        self.test_disable_data_saving()
        self.test_enable_data_saving()
        if not self.EVENT_DRIVEN:
            self.test_reconfigure_rate()
        self.test_survives_channel_deletion()

    def test_start_and_stop(self) -> None:
        """Start the task, collect samples, and stop it."""
        assert self.tsk is not None
        self.log("Testing: Start and stop")
        self.assert_sample_count(task=self.tsk, duration=self.TASK_DURATION)

    def test_disable_data_saving(self) -> None:
        """Disable data saving and verify no samples are persisted."""
        assert self.tsk is not None
        self.log("Testing: Disable data saving")
        self.tsk.config.data_saving_disabled = True
        self.client.tasks.configure(self.tsk)
        self.assert_no_samples_persisted(task=self.tsk, duration=self.TASK_DURATION)

    def test_enable_data_saving(self) -> None:
        """Re-enable data saving and verify samples are persisted again."""
        assert self.tsk is not None
        self.log("Testing: Enable data saving")
        self.tsk.config.data_saving_disabled = False
        self.client.tasks.configure(self.tsk)
        self.assert_sample_count(task=self.tsk, duration=self.TASK_DURATION)

    def test_reconfigure_rate(self) -> None:
        """Halve the sample rate and verify the next start deploys the new config."""
        assert self.tsk is not None
        self.log("Testing: Reconfigure task rate")
        config = self.tsk.config
        assert isinstance(config, sy.task.ReadConfig)
        config.sample_rate = sy.Rate(int(self.SAMPLE_RATE / 2))
        self.client.tasks.configure(self.tsk)
        self.assert_sample_count(task=self.tsk, duration=self.TASK_DURATION)

    def test_survives_channel_deletion(self) -> None:
        """Attempt to delete a channel while the task is running."""
        assert self.tsk is not None
        self.log("Testing: Delete channel while running")

        channel_keys = self._channel_keys(self.tsk)
        ch = self.client.channels.retrieve(channel_keys[0])

        with self.tsk.run(timeout=self.COMMAND_TIMEOUT):
            with self.client.open_streamer(channel_keys) as streamer:
                frame = streamer.read(timeout=30)
                if frame is None:
                    raise AssertionError(
                        "Task is not streaming data — cannot test channel deletion"
                    )
            try:
                self.client.channels.delete(ch.key)
            except sy.Error:
                pass
            else:
                raise AssertionError(
                    f"Channel '{ch.name}' deletion should have been rejected while "
                    "task is running"
                )

    def assert_sample_count(
        self,
        *,
        task: ReadTaskT,
        duration: sy.TimeSpan = 1 * sy.TimeSpan.SECOND,
        strict: bool = True,
    ) -> None:
        """Assert that the task samples at its configured rate, or at SAMPLE_RATE when
        it is event-driven."""
        channel_keys = self._channel_keys(task)
        if self.EVENT_DRIVEN:
            sample_rate, frame_size = self.SAMPLE_RATE, 1
            # Sources publish on their own, so channels can differ in sample count.
            checks = [[key] for key in channel_keys]
        else:
            config = task.config
            assert isinstance(config, sy.task.ReadConfig)
            sample_rate = config.sample_rate
            frame_size = int(config.sample_rate / config.stream_rate)
            checks = [channel_keys]
        with task.run(timeout=self.COMMAND_TIMEOUT):
            start = collect_samples(
                self.client, channel_keys, duration=duration, frame_size=frame_size
            )
        for keys in checks:
            assert_sample_rate(
                self.client,
                channel_keys=keys,
                start=start,
                sample_rate=float(sample_rate),
                strict=strict,
                log=self.log,
            )

    def assert_no_samples_persisted(
        self,
        *,
        task: ReadTaskT,
        duration: sy.TimeSpan = 1 * sy.TimeSpan.SECOND,
    ) -> None:
        """Assert that no samples are persisted while the task is running."""
        channel_keys = self._channel_keys(task)

        with task.run(timeout=self.COMMAND_TIMEOUT):
            with self.client.open_streamer(channel_keys) as streamer:
                frame = streamer.read(timeout=30)
                if frame is None:
                    raise AssertionError(
                        "Task is not streaming data with data_saving disabled"
                    )
            start_time = sy.Timestamp.now()
            hold(duration.seconds * 1.25, reason="fixed sample window")

        end_time = sy.Timestamp.now()
        time_range = sy.TimeRange(start_time, end_time)

        for key in channel_keys:
            ch = self.client.channels.retrieve(key)
            num_samples = len(ch.read(time_range))
            if num_samples > 0:
                raise AssertionError(
                    f"Channel '{ch.name}' has {num_samples} persisted samples "
                    f"with data_saving disabled, expected 0"
                )


class ConnectionEditCase[ReadTaskT: ReadTask](ReadTaskCase[ReadTaskT]):
    """Base for read cases that also verify that a start applies an edit to the
    connection of the device."""

    @abstractmethod
    def set_connection(self, *, simulated: bool) -> None:
        """Edit the connection of the device so that it reaches the simulator, or, when
        simulated is False, so that it reaches nothing."""

    @override
    def run(self) -> None:
        self.test_start_applies_connection_edit()
        super().run()

    def test_start_applies_connection_edit(self) -> None:
        """Deploy the task on a connection that reaches nothing, edit the connection to
        reach the simulator, and verify that the next start reads from it."""
        assert self.tsk is not None
        self.log("Testing: Start applies an edit to the connection")
        task = self.tsk._internal
        self.set_connection(simulated=False)
        try:
            with self.client.open_streamer(self._channel_keys(self.tsk)) as streamer:
                task.execute_command_sync("start", timeout=self.COMMAND_TIMEOUT)
                frame = streamer.read(timeout=1)
            task.execute_command_sync("stop", timeout=self.COMMAND_TIMEOUT)
        finally:
            self.set_connection(simulated=True)
        assert frame is None, "the task read from a connection that reaches nothing"
        self.assert_sample_count(task=self.tsk, duration=self.TASK_DURATION)


class WriteTaskCase[TaskT: Task](TaskCase[TaskT]):
    """Base for write task lifecycle tests.

    Adds command sending and task reconfiguration testing.

    Subclasses can override ``command_values`` to provide two rounds of
    values appropriate for the channel type (e.g. [0, 1] for digital), and
    ``state_values`` when the states differ from the commands.
    """

    command_values: list[list[float]] | None = None
    state_values: list[list[float]] | None = None

    def _keys_to_delete(self, task: TaskT) -> list[int]:
        return [*self._channel_keys(task), *self._state_keys(task)]

    def run(self) -> None:
        """Execute the standard write task lifecycle test."""
        if self.tsk is None:
            self.fail("Task not configured. Subclass must set self.tsk in setup()")

        self.test_task_exists()
        self.test_send_commands()
        self.test_reconfigure_name()

    def assert_written(self) -> None:
        """Check that the device holds the last round of commands. Runs before the task
        stops, because a stopping task drops the commands it has not written."""

    def _state_keys(self, task: TaskT) -> list[int]:
        """Return the state channels of the commands, in the order of the command
        channels. Empty when the task reports no states."""
        return []

    def test_send_commands(self) -> None:
        """Start the write task, send commands, and verify they arrive on the stream."""
        assert self.tsk is not None
        self.log("Testing: Send commands")
        with self.tsk.run(timeout=self.COMMAND_TIMEOUT):
            send_and_verify_commands(
                self.client,
                cmd_keys=self._channel_keys(self.tsk),
                writer_name=f"{self.task_name}_test_writer",
                task_name=self.tsk.name,
                task_key=self.tsk.key,
                command_values=self.command_values,
                state_keys=self._state_keys(self.tsk),
                state_values=self.state_values,
            )
            self.assert_written()

    def test_reconfigure_name(self) -> None:
        """Rename the task, verify it persists, then send commands again."""
        assert self.tsk is not None
        self.log("Testing: Reconfigure task name")

        original_name = self.tsk.name
        new_name = f"{original_name} (Renamed)"
        self.tsk._internal.name = new_name
        self.client.tasks.configure(self.tsk)

        retrieved = self.client.tasks.retrieve(self.tsk.key)
        if retrieved.name != new_name:
            raise AssertionError(
                f"Task name mismatch after rename. "
                f"Expected: {new_name}, Actual: {retrieved.name}"
            )

        with self.tsk.run(timeout=self.COMMAND_TIMEOUT):
            send_and_verify_commands(
                self.client,
                cmd_keys=self._channel_keys(self.tsk),
                writer_name=f"{new_name}_test_writer",
                task_name=self.tsk.name,
                task_key=self.tsk.key,
                command_values=self.command_values,
                state_keys=self._state_keys(self.tsk),
                state_values=self.state_values,
            )
            self.assert_written()
