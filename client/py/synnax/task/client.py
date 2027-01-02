#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import warnings
from collections.abc import Generator, Iterable, Mapping, Sequence
from contextlib import contextmanager
from typing import (
    Any,
    ClassVar,
    Literal,
    Protocol as BaseProtocol,
    TypedDict,
    TypeIs,
    TypeVar,
    get_args,
    overload,
    override,
)
from uuid import UUID, uuid4

from pydantic import BaseModel, JsonValue, ValidationError
from pydantic_core import to_jsonable_python

from alamos import NOOP, Instrumentation
from freighter import Empty, UnaryClient
from synnax import (
    channel,
    framer,
    project as project_,
    rack as rack_,
    status as status_,
)
from synnax.exceptions import AccessDenied, NotFoundError
from synnax.resource import ID
from synnax.status import VARIANT_ERROR, VARIANT_LOADING
from synnax.task import actions_gen
from synnax.task.source import SourceChange, SourceChanges, to_request
from synnax.task.types_gen import (
    Command,
    Cursor,
    Key,
    Order,
    Payload,
    ReadConfig,
    RetrieveRequest,
    RetrieveResponse,
    Status,
    Tare,
    Where,
    WhereInput,
    resource_id,
)
from synnax.telem import CrudeRate, CrudeTimeSpan, Rate, TimeSpan
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter, timer as timer_
from x.exceptions import Error
from x.lists import normalize
from x.params import deprecate_positional


class _CreateRequest(BaseModel):
    tasks: list[Payload]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    tasks: list[Payload]


class _ProvisionRequest(BaseModel):
    """Deploys the config of a new task, or of the stored task with key."""

    task: Payload | None = None
    key: Key | None = None
    actions: list[actions_gen.Action] = []
    correct_units: bool = False
    take_from: list[Key] = []


class _ProvisionResponse(BaseModel):
    task: Payload
    stop: list[Key] = []
    deploy: list[Key] = []


_RETRIEVE_ENDPOINT = "/task/retrieve"

_TASK_STATE_CHANNEL = "sy_status_set"
_TASK_CMD_CHANNEL = "sy_task_cmd"
# Each loading status of a command restarts the wait for its next status. A wait past
# this limit lost its command, for example to a Driver restart.
_FINAL_STATUS_TIMEOUT = 2 * TimeSpan.MINUTE
# The Driver answers a tare within 140 seconds: two minutes for the channels to get
# values, then 20 seconds for the Core to store the tare.
_TARE_TIMEOUT = 150 * TimeSpan.SECOND


class _Keyed(BaseProtocol):
    key: str


def assign_keys(records: Iterable[_Keyed]) -> None:
    """Assigns a fresh UUID key to every record whose key is empty.

    :param records: Task config records (e.g. channels, endpoints) with a string
        key field.
    """
    for record in records:
        if not record.key:
            record.key = str(uuid4())


class Task:
    key: Key
    handle: str
    rack: rack_.Key | None
    project: project_.Key | None
    name: str
    type: str
    config: Mapping[str, object]
    config_hash: str
    tares: Sequence[Tare]
    status: Status | None
    _stored_handle: str
    _cached_frame_client: framer.Client | None
    _status_client: status_.Client | None

    def __init__(
        self,
        *,
        key: Key | None = None,
        handle: str = "",
        rack: rack_.Key | None = None,
        project: project_.Key | None = None,
        name: str = "",
        type: str = "",
        config: Mapping[str, object] | None = None,
        config_hash: str = "",
        tares: Sequence[Tare] = (),
        status: Status | None = None,
        internal: bool = False,
        _stored_handle: str = "",
        _frame_client: framer.Client | None = None,
        _status_client: status_.Client | None = None,
    ):
        self.key = uuid4() if key is None else key
        self.handle = handle
        self.rack = rack
        self.project = project
        self.name = name
        self.type = type
        self.config = config if config is not None else {}
        self.config_hash = config_hash
        self.tares = tares
        self.internal = internal
        self.status = status
        self._stored_handle = _stored_handle
        self._cached_frame_client = _frame_client
        self._status_client = _status_client

    @property
    def _frame_client(self) -> framer.Client:
        if self._cached_frame_client is None:
            raise RuntimeError(
                "Cannot execute commands on a task that has not been created or "
                "retrieved from the cluster."
            )
        return self._cached_frame_client

    def to_payload(self) -> Payload:
        return Payload(
            key=self.key,
            handle=self.handle,
            rack=self.rack,
            project=self.project,
            name=self.name,
            type=self.type,
            config=to_jsonable_python(self.config),
            internal=self.internal,
        )

    def set_internal(self, task: Task) -> None:
        self.key = task.key
        self.handle = task.handle
        self.rack = task.rack
        self.project = task.project
        self.name = task.name
        self.type = task.type
        self.config = task.config
        self.config_hash = task.config_hash
        self.tares = task.tares
        self._stored_handle = task._stored_handle
        self._cached_frame_client = task._cached_frame_client
        self._status_client = task._status_client

    @property
    def resource_id(self) -> ID:
        return resource_id(self.key)

    @deprecate_positional("args")
    def execute_command(
        self, type_: str, *, args: Mapping[str, object] | None = None
    ) -> str:
        """Executes a command on the task and returns the unique key assigned to the
        command.

        :param type_: The type of command to execute.
        :param args: The arguments to pass to the command.
        :returns: The unique key assigned to the command.
        """
        cmd = self._command(type_, args)
        _write_commands(self._frame_client, [cmd])
        return cmd.key

    @deprecate_positional("args", "timeout")
    def execute_command_sync(
        self,
        type_: str,
        *,
        args: Mapping[str, object] | None = None,
        timeout: CrudeTimeSpan = 5,
        timer: timer_.Start = timer_.start,
    ) -> Status:
        """Executes a command on the task and waits for the final status that the
        Driver sends for it. A loading status acknowledges the command, and the wait
        goes on until a status that is not loading.

        :param type_: The type of command to execute.
        :param args: The arguments to pass to the command.
        :param timeout: How long to wait for the Driver to acknowledge the command.
        Once it does, each loading status restarts the wait for the next status, which
        lasts two minutes or the timeout, whichever is longer.
        :param timer: Starts each wait for a status. Defaults to a timer on the system
        clock.
        :raises TimeoutError: If the Driver does not acknowledge the command or send
        its final status in time.
        :raises RuntimeError: If the rack of the task reports that its Driver is down
        while the command waits, or if that Driver is starting. While it starts, nothing
        is sent.
        """
        rack_ids = [rack_.resource_id(self.rack)] if self.rack is not None else []
        [status] = _execute_commands_sync(
            self._frame_client,
            [self._command(type_, args)],
            status_client=self._status_client,
            rack_ids=rack_ids,
            timeout=timeout,
            timer=timer,
        )
        return status

    def _command(self, type_: str, args: Mapping[str, object] | None) -> Command:
        return NewCommand(
            task=self.key, type=type_, args=args, config_hash=self.config_hash
        )._keyed()


class NewCommand(BaseModel):
    """A command to send to a task.

    Attributes:
        task: The key of the task.
        type: The type of command, such as start or stop.
        args: The arguments of the command.
        config_hash: The config hash that the sender wants running. Left unset, the
            client fills it from the stored task. The Driver reuses its live instance
            when the hash matches and redeploys when it differs.
        pinned: Whether the Driver refuses a start when config_hash is not the hash
            of the stored config.
    """

    task: Key
    type: str
    args: Mapping[str, Any] | None = None
    config_hash: str | None = None
    pinned: bool = False

    def _keyed(self) -> Command:
        return Command(
            task=self.task,
            type=self.type,
            key=str(uuid4()),
            config_hash=self.config_hash or "",
            args=to_jsonable_python(self.args) if self.args is not None else {},
            pinned=self.pinned,
        )


def _fill_config_hashes(
    commands: Sequence[NewCommand], stored: Sequence[Task] | None
) -> list[NewCommand]:
    """Fills each unset config hash from the stored task, so the Driver can reuse its
    live instance instead of redeploying."""
    hashes = {t.key: t.config_hash for t in stored or []}
    return [
        c
        if c.config_hash is not None
        else c.model_copy(update={"config_hash": hashes.get(c.task, "")})
        for c in commands
    ]


def _write_commands(client: framer.Client, commands: Sequence[Command]) -> None:
    w = client.open_writer(channels=_TASK_CMD_CHANNEL)
    w.write(_TASK_CMD_CHANNEL, [c.model_dump(mode="json") for c in commands])
    w.close()


def _execute_commands_sync(
    client: framer.Client,
    commands: Sequence[Command],
    *,
    status_client: status_.Client | None,
    rack_ids: Sequence[ID],
    timeout: CrudeTimeSpan,
    timer: timer_.Start,
) -> list[Status]:
    """Sends the commands and waits for the final status of each one, in the order of
    the commands. Once the Driver acknowledges every command, each loading status
    restarts the wait for the final statuses. Sends nothing when the Driver of one of
    the racks is starting.
    """
    if not commands:
        return []
    span = TimeSpan.from_seconds(timeout)
    final_span = max(span, _FINAL_STATUS_TIMEOUT)
    keys = [c.key for c in commands]
    acknowledged: set[str] = set()
    replies: dict[str, Status] = {}
    with client.open_streamer([_TASK_STATE_CHANNEL]) as s:
        if status_client is not None:
            _raise_if_rack_starting(status_client, rack_ids)
        _write_commands(client, commands)
        wait = timer(span)
        while len(replies) < len(keys):
            # The channel carries every status in the cluster, so the wait is a
            # deadline: a frame answering some other command must not renew it.
            remaining = wait.remaining()
            frame = s.read(timeout=remaining) if remaining > TimeSpan.ZERO else None
            if frame is None:
                step = "finish" if len(acknowledged) == len(keys) else "acknowledge"
                types = ", ".join(dict.fromkeys(c.type for c in commands))
                noun = "command" if len(commands) == 1 else "commands"
                raise TimeoutError(
                    f"timed out waiting for the Driver to {step} {types} {noun}"
                )
            if _TASK_STATE_CHANNEL not in frame:
                warnings.warn("task - unexpected missing state in frame", stacklevel=3)
                continue
            # A frame can carry several statuses, and only some of them answer these
            # commands.
            for sample in frame[_TASK_STATE_CHANNEL]:
                _raise_if_rack_down(sample, rack_ids)
                try:
                    status = Status.model_validate(sample)
                except ValidationError:
                    # The channel carries every status in the cluster, and a status
                    # that no task owns can carry other details.
                    continue
                if status.details is None or status.details.cmd not in keys:
                    continue
                cmd = status.details.cmd
                first = cmd not in acknowledged
                acknowledged.add(cmd)
                loading = status.variant == VARIANT_LOADING
                if not loading:
                    replies[cmd] = status
                # A loading status shows the Driver still works on its command, so
                # once every command is acknowledged, it starts the wait again.
                if len(acknowledged) == len(keys) and (first or loading):
                    wait = timer(final_span)
    return [replies[k] for k in keys]


def _is_integration(value: str) -> TypeIs[rack_.Integration]:
    return value in get_args(rack_.Integration)


def _edits(task: Protocol, pld: Payload) -> list[actions_gen.Action]:
    """Returns the actions that save task, as pld, over the stored task with its key."""

    def put(field: str, value: JsonValue) -> actions_gen.Action:
        if value is None:
            return actions_gen.remove(actions_gen.RemovePayload(path=[], key=field))
        return actions_gen.set(actions_gen.SetPayload(path=[field], value=value))

    actions = [put("name", pld.name), put("rack", pld.rack)]
    # Another user can change the handle, so only a change by the script goes.
    held = task._internal if isinstance(task, JSONConfigMixin) else task
    if isinstance(held, Task) and held.handle != held._stored_handle:
        actions.append(put("handle", held.handle))
    # The config goes last, since it moves the task to the rack of its devices.
    return [*actions, put("config", pld.config)]


def _config_devices(config: Mapping[str, Any]) -> list[str]:
    """Returns the keys of the devices that a config or its channels name."""
    channels = config.get("channels")
    named = [config.get("device")]
    if isinstance(channels, list):
        named.extend(ch.get("device") for ch in channels if isinstance(ch, dict))
    return list(dict.fromkeys(d for d in named if isinstance(d, str) and d))


def _raise_if_rack_starting(client: status_.Client, rack_ids: Sequence[ID]) -> None:
    """Raises the status of one of the racks as an error when its Driver is starting. A
    Driver that starts loses the commands sent to it.
    """
    if not rack_ids:
        return
    # The Core leaves out a status that the caller cannot read, and denies nothing.
    for status in client.retrieve(owners=[*rack_ids]):
        if status.variant == VARIANT_LOADING:
            raise _status_error(status.message, status.description)


def _raise_if_rack_down(sample: object, rack_ids: Sequence[ID]) -> None:
    """Raises a status of one of the racks as an error when it reports that the Driver
    of the rack is down. A down Driver never replies, so the status ends the wait.
    """
    if not rack_ids:
        return
    try:
        rack_status = rack_.Status.model_validate(sample)
    except ValidationError:
        return
    if rack_status.owner not in rack_ids or (
        rack_status.details is not None and rack_status.details.running
    ):
        return
    raise _status_error(rack_status.message, rack_status.description)


def _raise_if_failed(status: Status) -> None:
    """Raises the final status of a command as an error when the Driver failed it."""
    if status.variant == VARIANT_ERROR:
        raise _status_error(status.message, status.description)


def _status_error(message: str, description: str) -> RuntimeError:
    return RuntimeError(f"{message}: {description}" if description else message)


class Protocol(BaseProtocol):
    @property
    def key(self) -> Key: ...

    def to_payload(self) -> Payload: ...

    def set_internal(self, task: Task) -> None: ...


P = TypeVar("P", bound=Protocol)


class StarterStopperMixin:
    _internal: Task

    @deprecate_positional("timeout")
    def start(self, *, timeout: CrudeTimeSpan = 5) -> None:
        """Starts the task and blocks until the Driver sends the final status of the
        start.

        :param timeout: How long to wait for the Driver to acknowledge the start. Once
            it does, each loading status restarts the wait for the next status, which
            lasts two minutes or the timeout, whichever is longer.
        :raises TimeoutError: If the Driver does not acknowledge the start or send its
            final status in time.
        :raises RuntimeError: If the Driver fails to start the task, if the Driver goes
            down during the wait, or if the Driver itself is starting.
        """
        _raise_if_failed(self._internal.execute_command_sync("start", timeout=timeout))

    @deprecate_positional("timeout")
    def stop(self, *, timeout: CrudeTimeSpan = 5) -> None:
        """Stops the task and blocks until the Driver sends the final status of the
        stop.

        :param timeout: How long to wait for the Driver to acknowledge the stop. Once
            it does, each loading status restarts the wait for the next status, which
            lasts two minutes or the timeout, whichever is longer.
        :raises TimeoutError: If the Driver does not acknowledge the stop or send its
            final status in time.
        :raises RuntimeError: If the Driver of the task goes down during the wait, or is
            starting. An error status does not raise, because the stop status carries
            the last error of the task.
        """
        self._internal.execute_command_sync("stop", timeout=timeout)

    @deprecate_positional("timeout")
    @contextmanager
    def run(self, *, timeout: CrudeTimeSpan = 5) -> Generator[None]:
        """Context manager that starts the task before entering the block and stops the
        task after exiting the block. This is useful for ensuring that the task is
        properly stopped even if an exception occurs during execution.
        """
        self.start(timeout=timeout)
        try:
            yield
        finally:
            self.stop(timeout=timeout)


class TareMixin:
    """Tares the channels of a read task."""

    _internal: Task

    def tare(
        self,
        channels: Sequence[channel.Key] = (),
        *,
        timeout: CrudeTimeSpan = _TARE_TIMEOUT,
    ) -> None:
        """Makes the present values of channels read as zero, and blocks until the Core
        stores the tare. The task must be running. The tare stays until you clear it,
        tare again, or deploy a change to how the task gets the values.

        :param channels: The keys of the channels to tare. Defaults to every float
            channel of the task, so name an integer channel to tare it.
        :param timeout: How long to wait for the answer of the Driver, which waits up
            to two minutes for each channel to get a value.
        :raises TimeoutError: If the Driver does not answer in time.
        :raises RuntimeError: If the Driver refuses the tare, or if it goes down during
            the wait.
        """
        self._tare("tare", channels, timeout)

    def clear_tare(
        self,
        channels: Sequence[channel.Key] = (),
        *,
        timeout: CrudeTimeSpan = _TARE_TIMEOUT,
    ) -> None:
        """Removes the tares of channels, and blocks until the Core removes them. The
        task does not have to run.

        :param channels: The keys of the channels to clear. Defaults to every channel
            of the task.
        :param timeout: How long to wait for the answer of the Driver.
        :raises TimeoutError: If the Driver does not answer in time.
        :raises RuntimeError: If the Driver refuses the clear, or if it goes down during
            the wait.
        """
        self._tare("clear_tare", channels, timeout)

    def _tare(
        self, type_: str, channels: Sequence[channel.Key], timeout: CrudeTimeSpan
    ) -> None:
        _raise_if_failed(
            self._internal.execute_command_sync(
                type_, args={"keys": list(channels)}, timeout=timeout
            )
        )


class GivenRates(TypedDict, total=False):
    """The rates of a read task that the caller set."""

    sample_rate: Rate
    stream_rate: Rate


def given_rates(
    sample_rate: CrudeRate | None, stream_rate: CrudeRate | None
) -> GivenRates:
    """Returns the rates that are not None, so that the config of a read task fits the
    default of the other one to them.
    """
    rates = GivenRates()
    if sample_rate is not None:
        rates["sample_rate"] = Rate(sample_rate)
    if stream_rate is not None:
        rates["stream_rate"] = Rate(stream_rate)
    return rates


class JSONConfigMixin[C: BaseModel](Protocol):
    TYPE: ClassVar[str]
    _internal: Task
    config: C

    def _wrap(self, internal: Task | None, name: str, config_t: type[C]) -> bool:
        """Wraps internal and parses its config when given, else starts a new task with
        the name. Returns whether it wrapped internal, which leaves no config to build.
        """
        if internal is None:
            self._internal = Task(name=name, type=self.TYPE)
            return False
        self._internal = internal
        self.config = config_t.model_validate(internal.config)
        return True

    def _validate_save(self) -> None:
        """Checks the rules of the config that a stored task can break, so a load does
        not check them.
        """
        if isinstance(self.config, ReadConfig):
            self.config.validate_save()

    @property
    def name(self) -> str:
        return self._internal.name

    @override
    @property
    def key(self) -> Key:
        """Implements the Protocol interface."""
        return self._internal.key

    @override
    def to_payload(self) -> Payload:
        """Implements the Protocol interface.

        :raises ValidationError: If the config breaks a rule that a save checks.
        """
        self._validate_save()
        pld = self._internal.to_payload()
        pld.config = to_jsonable_python(self.config, by_alias=True, exclude_none=True)
        return pld

    @override
    def set_internal(self, task: Task) -> None:
        """Implements the Protocol interface."""
        self._internal = task
        config = type(self.config).model_validate(task.config)
        # A script may hold the config, so only a change by the Core replaces it.
        if config != self.config:
            self.config = config


class Client:
    _client: UnaryClient
    _frame_client: framer.Client
    _racks: rack_.Client
    _channels: channel.Retriever
    _statuses: status_.Client
    instrumentation: Instrumentation = NOOP

    def __init__(
        self,
        *,
        client: UnaryClient,
        frame_client: framer.Client,
        rack_client: rack_.Client,
        channel_retriever: channel.Retriever,
        status_client: status_.Client,
        instrumentation: Instrumentation = NOOP,
    ) -> None:
        self._client = client
        self._frame_client = frame_client
        self._racks = rack_client
        self._channels = channel_retriever
        self._statuses = status_client
        self.instrumentation = instrumentation

    @overload
    def create(
        self,
        *,
        key: Key | None = None,
        name: str,
        type: str = "",
        config: Mapping[str, object] | BaseModel | None = None,
        rack: rack_.Key | None = None,
        project: project_.Key | None = None,
        rename_if_taken: bool = ...,
    ) -> Task: ...

    @overload
    def create(self, tasks: Task, *, rename_if_taken: bool = ...) -> Task: ...

    @overload
    def create(
        self, tasks: list[Task], *, rename_if_taken: bool = ...
    ) -> list[Task]: ...

    def create(
        self,
        tasks: Task | list[Task] | None = None,
        *,
        key: Key | None = None,
        name: str = "",
        type: str = "",
        config: Mapping[str, object] | BaseModel | None = None,
        rack: rack_.Key | None = None,
        project: project_.Key | None = None,
        rename_if_taken: bool = False,
    ) -> Task | list[Task]:
        """Creates one task, or each of a list of tasks.

        :param tasks: The task or the tasks to create. Without it, the other parameters
            describe one task.
        :param key: The key of the task. Defaults to a new key.
        :param name: The name of the task.
        :param type: The type of the task, such as "labjack_read".
        :param config: The configuration of the task.
        :param rack: The rack of the task. Defaults to the embedded rack that runs its
            integration: the start of its type, before the first underscore.
        :param project: The project that holds the task. Without it, the task is global.
        :param rename_if_taken: Whether a task whose name is taken gets the first
            free number, such as "Read pressures (1)". Without it, a taken name fails
            the create.
        :returns: The created task, or a list of them for a list.
        :raises NotFoundError: If a task needs an embedded rack and none runs its
            integration.
        :raises ValidationError: If a task name is taken in its project, or in Global.
        """
        is_single = True
        json_config: dict[str, JsonValue] = (
            to_jsonable_python(config, by_alias=True, exclude_none=True)
            if config is not None
            else {}
        )
        if tasks is None:
            if key is None:
                key = uuid4()
            payloads = [
                Payload(
                    key=key,
                    rack=rack,
                    project=project,
                    name=name,
                    type=type,
                    config=json_config,
                )
            ]
        elif isinstance(tasks, Task):
            payloads = [tasks.to_payload()]
        else:
            is_single = False
            payloads = [t.to_payload() for t in tasks]
        for pld in payloads:
            self.maybe_assign_def_rack(pld, rack=rack)
        req = _CreateRequest(tasks=payloads, rename_if_taken=rename_if_taken)
        created = self._exec_create(req)
        sugared = self.sugar(created)
        return sugared[0] if is_single else sugared

    def _exec_create(self, req: _CreateRequest) -> list[Payload]:
        res = self._client.send("/task/create", req, _CreateResponse)
        return res.tasks

    @deprecate_positional("rack")
    def maybe_assign_def_rack(
        self, pld: Payload, *, rack: rack_.Key | None = None
    ) -> Payload:
        if pld.rack is not None:
            return pld
        if rack is None:
            prefix = pld.type.split("_", 1)[0]
            if not _is_integration(prefix):
                raise NotFoundError(f"No embedded rack runs the {prefix} integration")
            rack = self._racks.retrieve_embedded(prefix).key
        pld.rack = rack
        return pld

    def configure(
        self,
        task: P,
        *,
        correct_units: bool = False,
        take_from: Sequence[Key | Protocol] = (),
    ) -> P:
        """Saves the task's configuration to the cluster. The config is deployed
        to the Driver on the next start command. A task that names devices, in its
        config or its channels, goes on their rack, whatever rack it holds. A task
        that names no device goes on its rack, or, when it has none, on the
        embedded rack that runs its integration: the start of its type, before the
        first underscore. Configure creates a task that does not exist yet, and sets
        the name, rack, and config of a task that does, and its handle when the script
        changed it. The Core makes a channel for each enabled entry of the config that
        has none, in the same step: when one part fails, the Core keeps none of it.

        :param task: The task to save.
        :param correct_units: Whether the task states the right name of the unit that a
            channel has already. The stored samples then have the new unit too, and no
            number changes. By default, only new samples get the new unit.
        :param take_from: The tasks, or their keys, that give up each channel that they
            write and that this task writes too. The channel keeps its name and its
            data. A running one of them restarts, or stops when it has no channels left.
            By default, no task gives up a channel, and both write it.
        :returns: The saved task with its key and rack populated.
        :raises NotFoundError: If the task needs an embedded rack and none runs its
            integration, or if a task in take_from does not exist.
        :raises ValidationError: If the config names a device that does not exist, if
            the devices are on different racks, if another task in the same project has
            the name, or if the task exists and the config has a field that its type
            does not declare. Also if a task in take_from uses a channel together with
            one that this task does not use.
        :raises RuntimeError: If a task in take_from gave up its channels but did not
            restart or stop. The Core keeps the change.
        """
        pld = task.to_payload()
        stored = self.retrieve(keys=[pld.key])
        if not _config_devices(pld.config):
            pld = self.maybe_assign_def_rack(pld)
        if stored:
            req = _ProvisionRequest(key=pld.key, actions=_edits(task, pld))
        else:
            req = _ProvisionRequest(task=pld)
        req.correct_units = correct_units
        req.take_from = [t if isinstance(t, UUID) else t.key for t in take_from]
        res = self._client.send("/task/provision", req, _ProvisionResponse)
        task.set_internal(self.sugar([res.task])[0])
        self._release(res)
        return task

    def _release(self, res: _ProvisionResponse) -> None:
        """Stops and restarts the tasks that gave up channels, each on its own, so that
        one that fails keeps no other one on its old config."""
        failures: list[tuple[str, Exception]] = []
        for key in res.stop + res.deploy:
            try:
                self._deploy(
                    stop=[k for k in res.stop if k == key],
                    deploy=[k for k in res.deploy if k == key],
                )
            except (Error, RuntimeError, TimeoutError) as e:
                action = "stop" if key in res.stop else "restart"
                name = self.retrieve(key).name
                failures.append((f"Failed to {action} {name}: {e}", e))
        if failures:
            message = "\n".join(text for text, _ in failures)
            raise RuntimeError(message) from failures[0][1]

    @overload
    def change_source(
        self,
        channel: channel.Key | str | channel.Payload,
        address: int | str,
        *,
        device: UUID | str | None = None,
        from_address: str | None = None,
        from_device: UUID | str | None = None,
        task: Key | None = None,
        project: project_.Lookup | None = None,
        swap: bool = False,
        dry_run: bool = False,
        deploy: bool = False,
    ) -> SourceChanges: ...

    @overload
    def change_source(
        self,
        channel: Sequence[SourceChange],
        *,
        project: project_.Lookup | None = None,
        swap: bool = False,
        dry_run: bool = False,
        deploy: bool = False,
    ) -> SourceChanges: ...

    def change_source(
        self,
        channel: channel.Key | str | channel.Payload | Sequence[SourceChange],
        address: int | str | None = None,
        *,
        device: UUID | str | None = None,
        from_address: str | None = None,
        from_device: UUID | str | None = None,
        task: Key | None = None,
        project: project_.Lookup | None = None,
        swap: bool = False,
        dry_run: bool = False,
        deploy: bool = False,
    ) -> SourceChanges:
        """Changes where a channel gets its values, or where an output sends them: to
        another place on the same device, or on another device of the same type. The
        channel keeps its name, its data, and every plot and schematic that shows it.
        The Core makes all the changes or none.

        On another device, the channel joins the task that uses the device. When no task
        does, it gets a new task with the same settings, or its task changes its device
        if all the channels of the task go there.

        :param channel: The channel, by its path, key, or payload. For several channels
            at once, a list of changes. They can take the places of each other.
        :param address: The place on the device to go to: a port such as "AIN9" on a
            LabJack or "ai9" on an NI device, an entry of an EtherCAT device, a
            register, a tag, or a node ID. For a port with a number, the number alone is
            enough.
        :param device: The name or the key of the device to go to. Defaults to the
            device that the channel is on now.
        :param from_address: The address that the channel leaves. Only a channel that
            tasks use at several addresses needs it.
        :param from_device: The name or the key of the device that the channel leaves.
            Only a channel that tasks use on several devices needs it.
        :param task: The key of the task that takes the channel, when several tasks use
            the device.
        :param project: The project to read each path in: its key, its name, or the
            project. Without it, a path that several projects hold fails with a
            MultipleFoundError.
        :param swap: Whether a channel that is at the address goes to the one that this
            channel leaves. Without it, an address in use is an error.
        :param dry_run: Whether to return what would change, and change nothing.
        :param deploy: Whether to deploy and restart the running tasks that changed, so
            that the change takes effect. Without it, they use the old source until
            their next start.
        :returns: The entries that moved, and the tasks that the Core made or emptied.
        :raises NotFoundError: If no channel has the key or the path.
        :raises MultipleFoundError: If several projects hold a channel at a path, and no
            project is given.
        :raises ValidationError: If an address is in use or does not fit the channel, or
            if no device has the name. Also if the Core refuses to deploy a task: the
            sources then stay changed, and no task stops.
        :raises RuntimeError: If the Driver fails to start a task. The sources stay
            changed.
        """
        if isinstance(channel, Sequence) and not isinstance(channel, str):
            changes = list(channel)
        elif address is None:
            raise TypeError("change_source needs the new address of the channel")
        else:
            changes = [
                SourceChange(
                    channel=channel,
                    address=address,
                    device=device,
                    from_address=from_address,
                    from_device=from_device,
                    task=task,
                )
            ]
        res = self._client.send(
            "/task/change-source",
            to_request(
                self._channels.in_project(project),
                changes,
                swap=swap,
                dry_run=dry_run,
            ),
            SourceChanges,
        )
        if deploy and not dry_run:
            self._deploy(stop=res.stop, deploy=res.deploy)
        return res

    def _deploy(self, *, stop: Sequence[Key], deploy: Sequence[Key]) -> None:
        """Deploys the tasks to start, then stops and starts the tasks. Each step goes
        one task at a time, because two deploys can want one name for a new channel, and
        a task lets go of a channel before the next one takes it.
        """
        for key in deploy:
            req = _ProvisionRequest(key=key)
            self._client.send("/task/provision", req, _ProvisionResponse)
        commands = [NewCommand(task=k, type="stop") for k in stop]
        commands += [NewCommand(task=k, type="start") for k in deploy]
        for command in commands:
            _raise_if_failed(self.execute_commands_sync([command])[0])

    def execute_commands(self, commands: Sequence[NewCommand]) -> list[str]:
        """Sends commands to tasks and does not wait for the Driver to answer.

        :param commands: The commands to send.
        :returns: The unique key of each command, in the order of the commands.
        """
        if not commands:
            return []
        unset = any(c.config_hash is None for c in commands)
        stored = self._retrieve_commanded(commands) if unset else None
        keyed = [c._keyed() for c in _fill_config_hashes(commands, stored)]
        _write_commands(self._frame_client, keyed)
        return [c.key for c in keyed]

    def execute_commands_sync(
        self,
        commands: Sequence[NewCommand],
        *,
        timeout: CrudeTimeSpan = 5,
        timer: timer_.Start = timer_.start,
    ) -> list[Status]:
        """Sends commands to tasks and waits for the final status of each one. A task
        that fails its command answers with an error status, which this returns and
        does not raise.

        :param commands: The commands to send.
        :param timeout: How long to wait for the Driver to acknowledge every command.
            Once it does, each loading status restarts the wait for the final
            statuses, which lasts two minutes or the timeout, whichever is longer.
        :param timer: Starts each wait for a status. Defaults to a timer on the system
            clock.
        :returns: The final status of each command, in the order of the commands.
        :raises NotFoundError: If a command names a task that does not exist and the
            caller can retrieve every commanded task. Nothing is sent. A caller that
            cannot gets a TimeoutError instead, as the Core denies its retrieve.
        :raises TimeoutError: If the Driver does not acknowledge every command or send
            every final status in time.
        :raises RuntimeError: If the rack of one of the tasks reports that its Driver
            is down while the commands wait, or if one of those Drivers is starting.
            While it starts, nothing is sent.
        """
        if not commands:
            return []
        stored = self._retrieve_commanded(commands)
        rack_ids: list[ID] = []
        if stored is not None:
            found = {t.key for t in stored}
            missing = list(
                dict.fromkeys(c.task for c in commands if c.task not in found)
            )
            if missing:
                raise NotFoundError(
                    f"no tasks with keys {', '.join(str(k) for k in missing)}"
                )
            racks = dict.fromkeys(t.rack for t in stored if t.rack is not None)
            rack_ids = [rack_.resource_id(r) for r in racks]
        return _execute_commands_sync(
            self._frame_client,
            [c._keyed() for c in _fill_config_hashes(commands, stored)],
            status_client=self._statuses,
            rack_ids=rack_ids,
            timeout=timeout,
            timer=timer,
        )

    def _retrieve_commanded(self, commands: Sequence[NewCommand]) -> list[Task] | None:
        """Returns the commanded tasks, or None when the caller cannot retrieve one of
        them. A command needs no read access to its task, so a denied caller sends its
        commands with no stored config hash and no watch on the racks."""
        try:
            return self.retrieve(keys=list(dict.fromkeys(c.task for c in commands)))
        except AccessDenied:
            return None

    def delete(self, keys: Key | Sequence[Key]) -> None:
        req = DeleteRequest[Key](keys=[keys] if isinstance(keys, UUID) else list(keys))
        self._client.send("/task/delete", req, Empty)

    def rename(self, key: Key, name: str) -> None:
        """Renames a task.

        :param key: The key of the task to rename.
        :param name: The new name for the task.
        :raises NotFoundError: If no task has the given key.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a task, in order, in one transaction.

        :param key: The key of the task.
        :param actions: The actions to apply, such as ``task.set``.
        :raises NotFoundError: If no task has the key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/task/dispatch", req, Empty)

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Task: ...

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        type: filter.StringInput = ...,
        rack: filter.SetInput[rack_.Key] = ...,
        on_rack: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        internal: filter.BoolInput = ...,
        arcs: UUID | list[UUID] = ...,
        icds: UUID | list[UUID] = ...,
        devices: ID | list[ID] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Task: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: str,
        type: filter.StringInput = ...,
        rack: filter.SetInput[rack_.Key] = ...,
        on_rack: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        internal: filter.BoolInput = ...,
        arcs: UUID | list[UUID] = ...,
        icds: UUID | list[UUID] = ...,
        devices: ID | list[ID] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Task: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        name: filter.StringInput = ...,
        type: filter.StringInput = ...,
        rack: filter.SetInput[rack_.Key] = ...,
        on_rack: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        internal: filter.BoolInput = ...,
        arcs: UUID | list[UUID] = ...,
        icds: UUID | list[UUID] = ...,
        devices: ID | list[ID] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: bool = ...,
    ) -> Task: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        name: filter.StringInput = ...,
        type: filter.StringInput = ...,
        rack: filter.SetInput[rack_.Key] = ...,
        on_rack: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        internal: filter.BoolInput = ...,
        arcs: UUID | list[UUID] = ...,
        icds: UUID | list[UUID] = ...,
        devices: ID | list[ID] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        names: list[str] | None = ...,
        types: list[str] | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
    ) -> Task: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        name: list[str] | filter.StringDict | filter.String = ...,
        type: filter.StringInput = ...,
        rack: filter.SetInput[rack_.Key] = ...,
        on_rack: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        internal: filter.BoolInput = ...,
        arcs: UUID | list[UUID] = ...,
        icds: UUID | list[UUID] = ...,
        devices: ID | list[ID] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        names: list[str] | None = ...,
        types: list[str] | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
    ) -> list[Task]: ...

    def retrieve(
        self,
        key: filter.SetInput[Key] | None = None,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        names: list[str] | None = None,
        types: list[str] | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> list[Task] | Task:
        """Retrieves tasks from the Core. With no arguments, retrieves every task.

        Each filter field takes a value, a list of values, or an operator, and a task
        must match every field. A plain ``key``, by position or by keyword, or a plain
        ``handle`` or ``name`` returns one task.

        :param key: Keeps tasks with this key.
        :param handle: Keeps tasks with this handle.
        :param name: Keeps tasks with this name.
        :param type: Keeps tasks of this type.
        :param rack: Keeps tasks on this rack.
        :param on_rack: Keeps only tasks on a rack when true, or only drafts on no rack
            when false.
        :param projects: Keeps the tasks in any of these projects.
        :param internal: Keeps only internal tasks when true, or only user tasks when
            false.
        :param arcs: Keeps the tasks that run any of these Arcs.
        :param icds: Keeps the tasks whose config uses any of these ICDs.
        :param devices: Keeps the tasks whose config uses any of these devices.
        :param and_: Keeps tasks that match every filter in the list.
        :param or_: Keeps tasks that match any filter in the list.
        :param not_: Keeps tasks that do not match the filter.
        :param where: A filter tree that the tasks must also match.
        :param keys: Keeps tasks with one of these keys.
        :param names: Keeps tasks with one of these names.
        :param types: Keeps tasks of one of these types.
        :param search_term: A fuzzy search term matched against task names.
        :param limit: The maximum number of tasks to retrieve.
        :param order: The order of the tasks. Defaults to no set order.
        :param after: Retrieves the tasks past this position in the order: the key of
            the last task of the page before, and its value of the order field.
        :param include_status: Whether to populate each task's status. Tasks come
            back with a null status when false.
        :param one: Returns one task for any filter.
        :returns: One task for a plain ``key``, ``handle``, or ``name`` or when ``one``
            is set, otherwise a list of tasks. The list leaves out keys that do not
            exist.
        :raises NotFoundError: If one task is wanted and none matches.
        :raises MultipleFoundError: If one task is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one task is wanted
            beside a limit or a cursor.
        """
        if key is not None:
            fields["key"] = key
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(
            key=None if keys is None else filter.Set[Key](in_=keys),
            name=None if names is None else filter.String(in_=names),
            type=None if types is None else filter.String(in_=types),
        )
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
            include_status=include_status,
        )
        res = self._client.send(_RETRIEVE_ENDPOINT, req, RetrieveResponse)
        tasks = self.sugar(res.tasks)
        return sole("task", req, tasks) if single else tasks

    def sugar(self, tasks: list[Payload]) -> list[Task]:
        return [
            Task(
                key=t.key,
                handle=t.handle,
                rack=t.rack,
                project=t.project,
                name=t.name,
                type=t.type,
                config=t.config,
                config_hash=t.config_hash,
                tares=t.tares,
                internal=t.internal,
                status=t.status,
                _stored_handle=t.handle,
                _frame_client=self._frame_client,
                _status_client=self._statuses,
            )
            for t in tasks
        ]

    def list(self, rack: rack_.Key | None = None) -> list[Task]:
        """Lists all tasks on a rack. If no rack is specified, lists all tasks on the
        racks embedded in the Core. Excludes internal system tasks (scanner tasks and
        rack state).

        :param rack: The rack key to list tasks from. If None, uses the embedded racks.
        :returns: A list of all user-created tasks on the specified rack.
        """
        if rack is None:
            embedded = self._racks.retrieve(embedded=True)
            return self.retrieve(rack=[r.key for r in embedded], internal=False)
        return self.retrieve(rack=rack, internal=False)
