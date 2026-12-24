#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import time
from asyncio import Future
from collections.abc import Callable
from threading import Event, RLock
from typing import Any, Protocol, TypeAlias, overload, override

import numpy as np

from synnax import channel as channel_, framer
from synnax.exceptions import UnexpectedError, ValidationError
from synnax.telem import CrudeSample, CrudeTimeSpan, TimeSpan
from synnax.timing import sleep
from x.control import CrudeAuthority
from x.params import deprecate_positional
from x.thread import AsyncThread

Condition: TypeAlias = (
    "Callable[[Controller], bool | np.bool_ | np.number | int | float]"
)


class _Processor(Protocol):
    event: Event

    def start(self, state: Controller) -> None: ...

    def process(self, state: Controller) -> Any: ...


class _WaitUntil(_Processor):
    event: Event
    callback: Condition
    exc: Exception | None
    reverse: bool

    def __init__(self, callback: Condition, *, reverse: bool = False):
        self.event = Event()
        self.callback = callback
        self.exc = None
        self.reverse = reverse

    @override
    def start(self, state: Controller) -> None:
        self.process(state)
        # A channel with no value yet leaves the decision to the first frame.
        if isinstance(self.exc, KeyError):
            self.exc = None
            self.event.clear()

    @override
    def process(self, state: Controller) -> Any:
        try:
            res = self.callback(state)
            if self.reverse:
                res = not res
            if res:
                self.event.set()
        except Exception as e:
            self.exc = e
            self.event.set()
        return None


class _RemainsTrueFor(_Processor):
    event: Event
    callback: Condition
    exc: Exception | None
    target: float
    actual: float = 0
    count: int = 0

    def __init__(
        self,
        callback: Condition,
        percentage: float,
    ):
        self.event = Event()
        self.callback = callback
        self.exc = None
        self.target = percentage

    @override
    def start(self, state: Controller) -> None:
        # Only samples inside the window count.
        pass

    @override
    def process(self, state: Controller) -> Any:
        try:
            v = bool(self.callback(state))
            if not v and self.target >= 1:
                self.event.set()
            else:
                self.actual = (self.actual * self.count + v) / (self.count + 1)
                self.count += 1
        except Exception as e:
            self.exc = e
            self.event.set()
        return None


class Controller:
    _writer_opt: framer.Writer | None = None
    _receiver_opt: _Receiver | None = None
    _retriever: channel_.Retriever
    _channels: dict[channel_.Key | str, channel_.Payload]

    def __init__(
        self,
        *,
        name: str,
        write: channel_.Params | None,
        read: channel_.Params | None,
        frame_client: framer.Client,
        retriever: channel_.Retriever,
        write_authorities: CrudeAuthority | list[CrudeAuthority],
    ) -> None:
        self._retriever = retriever
        self._channels = {}
        # Looked up before the writer opens, so that a failed lookup leaves no control.
        found = (
            retriever.look_up_found(read)
            if read is not None and len(channel_.lookups(read)) > 0
            else None
        )
        write_lookups = [] if write is None else channel_.lookups(write)
        if len(write_lookups) > 0:
            write_channels = self._retriever.look_up(write_lookups)
            self._index(dict(zip(write_lookups, write_channels, strict=True)))
            distinct = list({ch.key: ch for ch in write_channels}.values())
            groups = [[ch.key] for ch in distinct if not (ch.virtual or ch.is_index)]
            # The Core refuses a kind of time on a writer with no stored data channel.
            stored = len(groups) > 0
            self._writer_opt = frame_client.open_writer(
                name=name,
                channels=[ch.key for ch in distinct],
                authorities=write_authorities,
                time_groups=groups if stored else None,
                arrival_timed=stored,
            )
        if found is not None:
            self._receiver_opt = _Receiver(frame_client, found, self)
            self._index(found)
            self._receiver.start()
            self._receiver.startup_ack.wait()
            if self._receiver.error is not None:
                self.release()
                raise self._receiver.error

    def _index(self, found: dict[channel_.Lookup, channel_.Payload]) -> None:
        for lookup, ch in found.items():
            self._channels[ch.key] = ch
            self._channels[lookup] = ch

    def _command_key(self, ch: channel_.Key | str) -> channel_.Key:
        """Returns the key of the channel that ch names.

        :raises ValidationError: If the channel is an index channel.
        """
        pld = self._resolve(ch)
        if pld.is_index:
            raise ValidationError(
                f"cannot set {pld.name}, because it is an index channel. The Core "
                "stamps each command when it arrives."
            )
        return pld.key

    def _resolve(self, ch: channel_.Key | str | channel_.Payload) -> channel_.Payload:
        """Resolves a channel by the key or path that acquired it, or by any other key
        or path from the Core, which it then keeps.
        """
        if isinstance(ch, channel_.Payload):
            return ch
        pld = self._channels.get(ch)
        if pld is None:
            pld = self._retriever.look_up(ch)[0]
            self._channels[ch] = pld
        return pld

    @property
    def _writer(self) -> framer.Writer:
        if self._writer_opt is None:
            raise ValidationError("""
            tried to command a channel but no channels were passed into the write
            argument when calling acquire()!
            """)
        return self._writer_opt

    @property
    def _receiver(self) -> _Receiver:
        if self._receiver_opt is None:
            raise ValidationError("""
            tried to read from a channel but no channels were passed into the read
            argument when calling acquire()!
            """)
        return self._receiver_opt

    @overload
    def set(self, channel: channel_.Key | str, value: CrudeSample) -> None: ...

    @overload
    def set(self, channel: dict[channel_.Key, CrudeSample]) -> None: ...

    @overload
    def set(self, channel: dict[str, CrudeSample]) -> None: ...

    def set(
        self,
        channel: (
            channel_.Key
            | str
            | dict[channel_.Key, CrudeSample]
            | dict[str, CrudeSample]
        ),
        value: CrudeSample | None = None,
    ) -> None:
        """Sets the provided channel(s) to the provided value(s).

        :param channel: A single channel key or name, or a dictionary of channel keys
        and names to their corresponding values to set.
        :param value: The value to set the channel to. This parameter should not be
        provided if channel is a dictionary.
        :raises ValidationError: If a channel is an index channel, because the Core
        stamps each command when it arrives.

        Examples:
        >>> controller.set("my_channel", 42)
        >>> controller.set({
        ...     "channel_1": 42,
        ...     "channel_2": 3.14,
        ... })
        """
        if isinstance(channel, dict):
            self._writer.write({self._command_key(k): v for k, v in channel.items()})
            return
        key = self._command_key(channel)
        assert value is not None
        self._writer.write({key: value})

    @overload
    def set_authority(
        self,
        value: CrudeAuthority,
    ) -> None: ...

    @overload
    def set_authority(
        self,
        value: dict[channel_.Key, CrudeAuthority],
    ) -> None: ...

    @overload
    def set_authority(
        self,
        value: dict[str, CrudeAuthority],
    ) -> None: ...

    @overload
    def set_authority(
        self,
        value: dict[channel_.Payload, CrudeAuthority],
    ) -> None: ...

    @overload
    def set_authority(
        self,
        value: channel_.Key | str,
        *,
        authority: CrudeAuthority,
    ) -> None: ...

    @deprecate_positional("authority")
    def set_authority(
        self,
        value: (
            dict[channel_.Key, CrudeAuthority]
            | dict[str, CrudeAuthority]
            | dict[channel_.Payload, CrudeAuthority]
            | channel_.Key
            | str
            | CrudeAuthority
        ),
        *,
        authority: CrudeAuthority | None = None,
    ) -> None:
        if isinstance(value, dict):
            resolved: dict[channel_.Key | str | channel_.Payload, CrudeAuthority] = {}
            for k, a in value.items():
                ch = self._resolve(k)
                resolved[ch.key] = a
                resolved[ch.index] = a
            self._writer.set_authority(resolved)
        elif authority is not None:
            ch = self._resolve(value)
            self._writer.set_authority({ch.key: authority, ch.index: authority})
        elif isinstance(value, str):
            raise TypeError("authority must be provided when setting by channel name")
        else:
            self._writer.set_authority(value)

    @deprecate_positional("timeout")
    def wait_until(
        self,
        cond: Condition,
        *,
        timeout: CrudeTimeSpan | None = None,
    ) -> bool:
        """Blocks the controller, calling the provided callback once on the current
        state and then on every new sample received by the controller. Once the callback
        returns True, the method will return. If a timeout is provided, the method will
        return False if the timeout is reached before the callback returns True.

        A value from before the call can satisfy the callback, and the method then
        returns at once. To wait for a new value after a command, first wait for the
        state to leave the old value.

        CAVEAT: Do not call wait_until from within a callback that is being processed by
        the controller. This will cause a deadlock.

        :param cond: A callable that takes the controller as an argument and returns
        a boolean. The controller will execute this callback once on the current state,
        and then on every new sample received to the channels it is reading from. A
        KeyError from the first check means that a channel has no value yet, so the
        controller waits for the next sample. The controller will block until the
        callback returns True.
        :param timeout: An optional timeout in seconds. If the timeout is reached before
        the callback returns True, the method will return False.
        :returns: True if the callback returned True before the timeout,
        False otherwise.

        Examples:
        >>> controller.wait_until(lambda c: c["my_channel"] > 42)
        >>> controller.wait_until(
        ...     lambda c: c["channel_1"] > 42 and c["channel_2"] < 3.14
        ... )
        """
        return self._internal_wait_until(cond, timeout)

    @deprecate_positional("timeout")
    def wait_while(
        self,
        cond: Condition,
        *,
        timeout: CrudeTimeSpan | None = None,
    ) -> bool:
        """Blocks the controller, calling the provided callback once on the current
        state and then on every new sample received. The controller will continue to
        block until the callback returns False, so a callback that is already False
        returns at once. If a timeout is provided, the method will return False if the
        timeout is reached before the callback returns False. See wait_until for how the
        callback is checked.
        """
        return self._internal_wait_until(cond, timeout, reverse=True)

    def _internal_wait_until(
        self,
        cond: Condition,
        timeout: CrudeTimeSpan | None = None,
        reverse: bool = False,
    ) -> bool:
        if not callable(cond):
            raise ValueError("First argument to wait_until must be a callable.")
        processor = _WaitUntil(cond, reverse=reverse)
        self._receiver.add_processor(processor)
        try:
            timeout_seconds = (
                None if timeout is None else TimeSpan.from_seconds(timeout).seconds
            )
            ok = processor.event.wait(timeout=timeout_seconds)
        finally:
            self._receiver.remove_processor(processor)
        self._receiver.raise_error()
        if processor.exc:
            raise processor.exc
        return ok

    @deprecate_positional("precise")
    def sleep(self, dur: CrudeTimeSpan, *, precise: bool = False) -> None:
        """Sleeps the controller for the provided duration.

        :param dur: The duration to sleep for. This can be a float or int representing
        the number of seconds to sleep, or a synnax TimeSpan object.
        :param precise: If True, the controller will use a more precise sleep method
        that is more accurate for short durations, but consumes more CPU resources.
        If you're looking for millisecond level precision, set this value to True.
        Otherwise, we recommend leaving it as False.
        """
        sleep(dur, precise=precise)

    @deprecate_positional("timeout")
    def wait_until_defined(
        self,
        channels: channel_.Params,
        *,
        timeout: CrudeTimeSpan | None = None,
    ) -> bool:
        """Blocks until the controller has received at least one value from all the
        provided channels. A value that the controller received before the call counts,
        so the method can return at once. This is useful for ensuring that the
        controller has reached a valid state before proceeding.

        :param channels: A single channel key or name, or a list of channel keys or
        names to wait for.
        :param timeout: An optional timeout in seconds. If the timeout is reached before
        the channels are defined, the method will return False.

        Examples:
        >>> controller.wait_until_defined("my_channel")
        >>> controller.wait_until_defined(["channel_1", "channel_2"])
        """
        res = [self._resolve(ch) for ch in channel_.lookups(channels)]
        return self.wait_until(
            lambda c: all(v.key in c.state for v in res), timeout=timeout
        )

    @deprecate_positional("duration", "percentage")
    def remains_true_for(
        self,
        cond: Condition,
        *,
        duration: CrudeTimeSpan,
        percentage: float = 1,
    ) -> bool:
        """Blocks the controller and repeatedly checks that the provided callback
        returns True for the entire duration. Also accepts a decimal target percentage,
        which can be used to check that the callback returns True for a certain
        percentage of the duration. Only samples received after the call count: the
        current state does not.

        :param cond: A callable that takes the controller as an argument and returns
        a boolean. The controller will execute this callback on every new sample
        received to the channels it is reading from.
        :param duration: The duration to check that the callback returns True. A bare
        number is in seconds.
        :param percentage: The target percentage of the duration that the callback
        should return True. If this value is 1 or greater, the controller will
        immediately unblock if the callback returns False. If this value is less than 1,
        the controller will return the result after the entire duration has elapsed.
        """
        if not callable(cond):
            raise ValueError("First argument to remains_true_for must be a callable.")
        processor = _RemainsTrueFor(cond, percentage)
        self._receiver.add_processor(processor)
        try:
            deadline = time.perf_counter() + TimeSpan.from_seconds(duration).seconds
            # The event sets when the target percentage is at least 1 and the callback
            # returned False. Event.wait can return early on the coarse Windows clock,
            # so wait again until the deadline passes.
            ok = True
            while (remaining := deadline - time.perf_counter()) > 0:
                if processor.event.wait(timeout=remaining):
                    ok = False
                    break
        finally:
            self._receiver.remove_processor(processor)
        self._receiver.raise_error()
        if ok:
            if processor.count == 0:
                return False
            ok = processor.actual >= processor.target
        if processor.exc:
            raise processor.exc
        return ok

    def release(self) -> None:
        """Release control and shuts down the controller. No further control operations
        can be performed after calling this method.
        """
        if self._writer_opt is not None:
            self._writer_opt.close()
        if self._receiver_opt is not None:
            self._receiver.stop()

    def __setitem__(self, ch: channel_.Key | str, value: int | float) -> None:
        self.set(ch, value)

    @property
    def state(self) -> dict[channel_.Key, np.number | int | float]:
        """
        :returns: A copy of the current state of all channels passed to read in the
        acquire method. This is a dictionary of channel keys to their most recent
        values. It does not contain entries for channels that have no data yet.
        """
        with self._receiver.lock:
            return dict(self._receiver.state)

    @override
    def __setattr__(self, key: str, value: CrudeSample) -> None:
        """Commands the channel named key, except a private or class attribute."""
        if key.startswith("_") or hasattr(type(self), key):
            super().__setattr__(key, value)
        else:
            self.set(key, value)

    @overload
    def get(self, ch: channel_.Key | str) -> np.number | int | float | None: ...

    @overload
    def get(
        self, ch: channel_.Key | str, default: int | float
    ) -> np.number | int | float: ...

    def get(
        self, ch: channel_.Key | str, default: int | float | None = None
    ) -> np.number | int | float | None:
        """Gets the most recent value for the provided channel, and returns the default
        value if no value has been received yet.

        :param ch: The channel key or name to get the value for.
        :param default: The default value to return if no value has been received for
        the channel yet.

        Examples:
        >>> controller.get("my_channel")
        >>> controller.get("my_channel", 42)
        """
        ch_pld = self._resolve(ch)
        return self._receiver.state.get(ch_pld.key, default)

    def schedule(
        self,
        *commands: ScheduledCommand,
    ) -> tuple[Callable[[], None], bool]:
        def start() -> None:
            for cmd in commands:
                self.sleep(cmd.delay, precise=True)
                self.set(cmd.channel, cmd.value)

        return start, True

    def __getitem__(self, item: channel_.Key | str) -> np.number | int | float:
        ch = self._resolve(item)
        try:
            return self._receiver.state[ch.key]
        except KeyError:
            raise KeyError(f"""
            Channel {ch} not found in controller state. This is for one of two reasons:

            1. The channel was not included in the read argument passed to
            client.control.acquire.

            2. No data has been received for the channel yet. If you'd like to block
            until a value exists for the channel in state, use the wait_until_defined
            method.
            """) from None

    def __getattr__(self, item: str) -> np.number | int | float:
        if item.startswith("_"):
            raise AttributeError(item)
        return self[item]

    def __enter__(self) -> Controller:
        return self

    def __exit__(self, *_: object) -> None:
        self.release()


class _Receiver(AsyncThread):
    state: dict[channel_.Key, np.number | int | float]
    channels: list[channel_.Payload]
    client: framer.Client
    streamer: framer.AsyncStreamer
    processors: set[_Processor]
    lock: RLock
    controller: Controller
    startup_ack: Event
    shutdown_future: Future[None]
    error: Exception | None
    exited: bool

    def __init__(
        self,
        client: framer.Client,
        found: dict[channel_.Lookup, channel_.Payload],
        controller: Controller,
    ) -> None:
        super().__init__()
        self.channels = list({ch.key: ch for ch in found.values()}.values())
        self.client = client
        self.state = {}
        self.controller = controller
        # Reentrant because processor callbacks read Controller.state under it.
        self.lock = RLock()
        self.startup_ack = Event()
        self.processors = set()
        self.error = None
        self.exited = False

    def add_processor(self, processor: _Processor) -> None:
        with self.lock:
            self.raise_error()
            processor.start(self.controller)
            self.processors.add(processor)

    def remove_processor(self, processor: _Processor) -> None:
        with self.lock:
            self.processors.remove(processor)

    def raise_error(self) -> None:
        """Raises the error that stopped the receiver, if any."""
        if self.error is not None:
            raise self.error

    def _apply(self, frame: framer.Frame) -> None:
        with self.lock:
            for i, key in enumerate(frame.channels):
                if isinstance(key, int) and len(frame.series[i]) > 0:
                    v = frame.series[i][-1]
                    if isinstance(v, (np.number, int, float)):
                        self.state[key] = v
            for p in self.processors:
                p.process(self.controller)

    async def _listen_for_close(self) -> None:
        await self.shutdown_future
        await self.streamer.close_loop()

    @override
    async def run_async(self) -> None:
        self.shutdown_future = self.loop.create_future()
        error: Exception | None = None
        try:
            await self._stream()
        except Exception as e:
            error = e
        with self.lock:
            self.exited = True
            self.error = error
            if error is not None:
                for p in self.processors:
                    p.event.set()
        self.startup_ack.set()

    async def _stream(self) -> None:
        self.streamer = await self.client.open_async_streamer(self.channels)
        close_listener = self.loop.create_task(self._listen_for_close())
        self.startup_ack.set()
        async for frame in self.streamer:
            self._apply(frame)
        if not self.shutdown_future.done():
            raise UnexpectedError("streamer closed before the controller released")
        await close_listener

    def stop(self) -> None:
        with self.lock:
            if not self.exited:
                self.loop.call_soon_threadsafe(self.shutdown_future.set_result, None)
        self.join()


class ScheduledCommand:
    """A command that the controller runs after a delay. A bare number delay is in
    seconds.
    """

    channel: channel_.Key | str
    value: CrudeSample
    delay: TimeSpan

    def __init__(
        self,
        *,
        channel: channel_.Key | str,
        value: CrudeSample,
        delay: CrudeTimeSpan,
    ):
        self.channel = channel
        self.value = value
        self.delay = TimeSpan.from_seconds(delay)
