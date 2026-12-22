#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import queue
import threading
import time
from collections.abc import Callable, Iterator

import numpy as np
import pytest

import freighter
import synnax as sy
from synnax.auth import PasswordProof
from synnax.control import ScheduledCommand
from synnax.control.controller import Controller, _RemainsTrueFor
from tests.channel import RetrieveCounter, create_indexed
from tests.user import create_user_client
from x.strings import random_name
from x.testutil import assert_eventually

# Seconds to wait for a cross-thread handshake. Generous, so a slow Core cannot fail the
# test, but bounded, so a broken run fails instead of hanging CI.
HANDSHAKE_TIMEOUT = 5
# A wait timeout long enough that only a stopped receiver can wake the wait in time.
BLOCKED_WAIT = 30 * sy.TimeSpan.SECOND
# Seconds a wait gets when no frame is coming, so only the first check can end it.
QUIET_WAIT = 0.25


def create_valve_set(
    client: sy.Synnax,
) -> tuple[sy.Channel, sy.Channel, sy.Channel, sy.Channel]:
    press_end_cmd_time = client.channels.create(
        name="press_en_cmd_time",
        data_type=sy.DataType.TIMESTAMP,
        is_index=True,
        retrieve_if_name_exists=True,
    )
    press_en_cmd = client.channels.create(
        name="press_en_cmd",
        data_type=sy.DataType.UINT8,
        index=press_end_cmd_time.key,
        retrieve_if_name_exists=True,
    )
    daq_time = client.channels.create(
        name="daq_time",
        data_type=sy.DataType.TIMESTAMP,
        is_index=True,
        retrieve_if_name_exists=True,
    )
    press_en = client.channels.create(
        name="press_en",
        data_type=sy.DataType.UINT8,
        index=daq_time.key,
        retrieve_if_name_exists=True,
    )
    return press_end_cmd_time, press_en_cmd, press_en, daq_time


def acquire_sequence(
    client: sy.Synnax, cmd: sy.Channel, state: sy.Channel
) -> Controller:
    """Acquires a controller that writes the valve command and reads its state."""
    return client.control.acquire(
        name="Basic Valve Toggle", read=[state.key], write=[cmd.key]
    )


def acquire_daq(client: sy.Synnax, cmd: sy.Channel, state: sy.Channel) -> Controller:
    """Acquires a controller that reads the valve command and writes its state, as a
    simulated DAQ does."""
    return client.control.acquire(
        name="Basic Valve Toggle", read=[cmd.key], write=[state.key]
    )


def cycle_valve(auto: Controller, cmd: sy.Channel, state: sy.Channel) -> bool:
    """Opens and then closes the valve.

    :returns: Whether the state acknowledged both commands within two seconds.
    """
    auto[cmd.key] = True
    opened = auto.wait_until(lambda c: c[state.key], timeout=2 * sy.TimeSpan.SECOND)
    auto[cmd.key] = False
    closed = auto.wait_until(lambda c: not c[state.key], timeout=2 * sy.TimeSpan.SECOND)
    return opened and closed


def acknowledge_valve_cycle(
    auto: Controller,
    cmd: sy.Channel,
    state: sy.Channel,
    ready: threading.Event,
) -> bool:
    """Acknowledges one open-then-close command cycle as a simulated DAQ would.

    Signals ready, then drives state high once the open command arrives and low once
    it clears.

    :param auto: A controller reading cmd and writing state.
    :param cmd: The command channel the sequence under test writes.
    :param state: The state channel this DAQ answers with.
    :param ready: Set once the DAQ is listening, so sequences can start commanding.
    :returns: False if either command failed to arrive within HANDSHAKE_TIMEOUT. The
        caller must stop, because answering a command the Core never delivered would
        acknowledge a command that was never seen.
    """
    ready.set()
    if not auto.wait_until(lambda c: c[cmd.key], timeout=HANDSHAKE_TIMEOUT):
        return False
    auto[state.key] = True
    if not auto.wait_until(lambda c: not c[cmd.key], timeout=HANDSHAKE_TIMEOUT):
        return False
    auto[state.key] = False
    return True


def run_sequence_and_daq(
    sequence: Callable[[threading.Event], None],
    daq: Callable[[threading.Event], None],
) -> None:
    """Runs a sequence and a simulated DAQ in threads until both finish. Both get an
    event that the DAQ sets once it is ready. When either thread raises, it raises that
    error at once, since the other thread can wait for the failed one forever."""
    ev = threading.Event()
    errors: queue.Queue[BaseException] = queue.Queue()

    def run(target: Callable[[threading.Event], None]) -> threading.Thread:
        def report() -> None:
            try:
                target(ev)
            except BaseException as e:
                errors.put(e)

        thread = threading.Thread(target=report, daemon=True)
        thread.start()
        return thread

    threads = [run(daq), run(sequence)]
    while any(t.is_alive() for t in threads):
        try:
            raise errors.get(timeout=0.05)
        except queue.Empty:
            continue
    if not errors.empty():
        raise errors.get()


def assert_echoed(auto: Controller, ch: int | str, value: float) -> None:
    """Asserts that a command the controller wrote to ch comes back in its state.

    wait_until cannot do this: it runs only on frames that arrive after it starts, and
    the echo can arrive first.

    :param auto: A controller reading and writing ch.
    :param ch: The channel the command went to.
    :param value: The commanded value.
    """

    def check() -> None:
        assert auto.get(ch) == value

    assert_eventually(check, timeout=HANDSHAKE_TIMEOUT)


@pytest.mark.control
class TestController:
    def test_valve_toggle(self, client: sy.Synnax) -> None:
        """A happy path test that asserts basic functionality on the controller"""
        _, press_en_cmd, press_en, _ = create_valve_set(client)

        assertions = {}

        def sequence(ev: threading.Event) -> None:
            # Wait for the simulated DAQ to boot up
            ev.wait()
            with acquire_sequence(client, press_en_cmd, press_en) as auto:
                assertions["acked"] = cycle_valve(auto, press_en_cmd, press_en)

        def daq(ev: threading.Event) -> None:
            with acquire_daq(client, press_en_cmd, press_en) as auto:
                acknowledge_valve_cycle(auto, press_en_cmd, press_en, ev)

        run_sequence_and_daq(sequence, daq)

        assert assertions["acked"]

    def test_remains_true_for_false(self, client: sy.Synnax) -> None:
        """Should return False when the condition stops holding during the window."""
        _, press_en_cmd, press_en, _ = create_valve_set(client)

        assertions = {}
        acked = threading.Event()
        stop = threading.Event()

        def sequence(ev: threading.Event) -> None:
            ev.wait()
            try:
                with acquire_sequence(client, press_en_cmd, press_en) as auto:
                    assertions["acked"] = cycle_valve(auto, press_en_cmd, press_en)
                    acked.set()
                    assertions["remained_true"] = auto.remains_true_for(
                        lambda c: not c[press_en.key],
                        duration=100 * sy.TimeSpan.MILLISECOND,
                    )
            finally:
                stop.set()

        def daq(ev: threading.Event) -> None:
            with acquire_daq(client, press_en_cmd, press_en) as auto:
                if not acknowledge_valve_cycle(auto, press_en_cmd, press_en, ev):
                    return
                # Keep publishing closed-valve samples until the sequence has observed
                # the acknowledgment, so the second wait_until always fires, then keep
                # publishing open-valve samples until the sequence finishes, so the
                # observation window is guaranteed to see the condition fail no matter
                # when it starts.
                while not acked.is_set() and not stop.is_set():
                    auto[press_en.key] = False
                    auto.sleep(5 * sy.TimeSpan.MILLISECOND)
                while not stop.is_set():
                    auto[press_en.key] = True
                    auto.sleep(5 * sy.TimeSpan.MILLISECOND)

        run_sequence_and_daq(sequence, daq)

        assert assertions["acked"]
        assert not assertions["remained_true"]

    def test_remains_true_for_true(self, client: sy.Synnax) -> None:
        """Should return True when the condition holds for the entire window."""
        _, press_en_cmd, press_en, _ = create_valve_set(client)

        assertions = {}
        stop = threading.Event()

        def sequence(ev: threading.Event) -> None:
            ev.wait()
            try:
                with acquire_sequence(client, press_en_cmd, press_en) as auto:
                    assertions["acked"] = cycle_valve(auto, press_en_cmd, press_en)
                    assertions["remained_true"] = auto.remains_true_for(
                        lambda c: not c[press_en.key],
                        duration=100 * sy.TimeSpan.MILLISECOND,
                    )
            finally:
                stop.set()

        def daq(ev: threading.Event) -> None:
            with acquire_daq(client, press_en_cmd, press_en) as auto:
                if not acknowledge_valve_cycle(auto, press_en_cmd, press_en, ev):
                    return
                # Keep publishing closed-valve samples until the sequence finishes, so
                # the observation window always contains samples no matter when it
                # starts.
                while not stop.is_set():
                    auto[press_en.key] = False
                    auto.sleep(5 * sy.TimeSpan.MILLISECOND)

        run_sequence_and_daq(sequence, daq)

        assert assertions["acked"]
        assert assertions["remained_true"]

    def test_remains_true_for_target_percent(self, client: sy.Synnax) -> None:
        """Should return True when the condition holds for more than the target
        percentage of the window."""
        _, press_en_cmd, press_en, _ = create_valve_set(client)

        assertions: dict[str, bool | int] = {}
        acked = threading.Event()
        stop = threading.Event()

        def sequence(ev: threading.Event) -> None:
            ev.wait()
            try:
                with acquire_sequence(client, press_en_cmd, press_en) as auto:
                    assertions["acked"] = cycle_valve(auto, press_en_cmd, press_en)
                    acked.set()
                    c = 0

                    def is_closed(auto: Controller) -> bool:
                        nonlocal c
                        c += 1
                        return not auto[press_en.key]

                    assertions["remained_true"] = auto.remains_true_for(
                        is_closed,
                        duration=100 * sy.TimeSpan.MILLISECOND,
                        percentage=0.5,
                    )
                    assertions["remained_true_count"] = c
            finally:
                stop.set()

        def daq(ev: threading.Event) -> None:
            with acquire_daq(client, press_en_cmd, press_en) as auto:
                if not acknowledge_valve_cycle(auto, press_en_cmd, press_en, ev):
                    return
                # Keep publishing closed-valve samples until the sequence has observed
                # the acknowledgment, so the second wait_until always fires. Then keep
                # the valve closed for three out of every four samples (75% closed,
                # comfortably above the 50% target) until the sequence finishes.
                # Starting the pattern with its closed run right as the observation
                # window opens means even a heavily-truncated window sees a
                # closed-dominated prefix of the pattern.
                while not acked.is_set() and not stop.is_set():
                    auto[press_en.key] = False
                    auto.sleep(5 * sy.TimeSpan.MILLISECOND)
                i = 0
                while not stop.is_set():
                    auto[press_en.key] = i % 4 == 3
                    i += 1
                    auto.sleep(5 * sy.TimeSpan.MILLISECOND)

        run_sequence_and_daq(sequence, daq)

        assert assertions["acked"]
        assert assertions["remained_true"]
        assert assertions["remained_true_count"] > 0

    def test_remains_true_for_bare_number_is_seconds(self, client: sy.Synnax) -> None:
        """Should read a bare number duration as seconds."""
        _, _, press_en, _ = create_valve_set(client)
        with client.control.acquire(
            name="Bare duration", read=[press_en.key], write=None
        ) as auto:
            start = time.perf_counter()
            auto.remains_true_for(lambda _: True, duration=0.2)
            assert time.perf_counter() - start >= 0.2

    def test_wait_while(self, client: sy.Synnax) -> None:
        """Test that the controller can wait for a condition to be true for a certain
        amount of time
        """
        _, press_en_cmd, press_en, _ = create_valve_set(client)

        assertions: dict[str, bool | int] = {}

        def sequence(ev: threading.Event) -> None:
            ev.wait()
            with acquire_sequence(client, press_en_cmd, press_en) as auto:
                assertions["acked"] = cycle_valve(auto, press_en_cmd, press_en)
                c = 0

                def is_closed(auto: Controller) -> bool:
                    nonlocal c
                    c += 1
                    observing.set()
                    return not auto[press_en.key]

                remained_true = auto.wait_while(is_closed, timeout=HANDSHAKE_TIMEOUT)
                assertions["remained_true"] = remained_true
                assertions["remained_true_count"] = c

        def daq(ev: threading.Event) -> None:
            with acquire_daq(client, press_en_cmd, press_en) as auto:
                if not acknowledge_valve_cycle(auto, press_en_cmd, press_en, ev):
                    return
                # Publish closed samples until the sequence's callback answers one, so
                # the opening sample can never arrive before wait_while registers.
                timer = sy.Timer()
                while not observing.is_set():
                    if timer.elapsed() > HANDSHAKE_TIMEOUT * sy.TimeSpan.SECOND:
                        return
                    auto[press_en.key] = False
                    auto.sleep(5 * sy.TimeSpan.MILLISECOND)
                auto[press_en.key] = True

        observing = threading.Event()
        run_sequence_and_daq(sequence, daq)

        assert assertions["acked"]
        assert assertions["remained_true"]
        assert assertions["remained_true_count"] > 0

    def test_controller_channel_not_found(self, client: sy.Synnax) -> None:
        """Test that the controller raises a KeyError when a channel is not found"""
        _, press_en_cmd, press_en, _ = create_valve_set(client)
        with pytest.raises(KeyError, match=r"Channel .* not found in controller state"):
            with acquire_daq(client, press_en_cmd, press_en) as auto:
                v = auto[press_en.key]
                assert v is None

    def test_state_is_a_copy(self, client: sy.Synnax) -> None:
        """Should return a copy of the state that a condition can also read."""
        ch = client.channels.create(
            name="control_state_is_a_copy",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        with client.control.acquire(
            name="State Is A Copy", read=[ch.key], write=[ch.key]
        ) as auto:
            auto[ch.key] = 42
            assert_echoed(auto, ch.key, 42)
            snapshot = auto.state
            snapshot[ch.key] = 7
            assert auto.get(ch.key) == 42
            assert auto.wait_until(
                lambda c: c.state.get(ch.key) == 42, timeout=HANDSHAKE_TIMEOUT
            )

    def test_set_by_attribute(self, client: sy.Synnax) -> None:
        """Should command the channel named by an assigned attribute."""
        ch = client.channels.create(
            name="control_set_by_attribute",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        with client.control.acquire(
            name="Set By Attribute", read=[ch.key], write=[ch.key]
        ) as auto:
            auto.control_set_by_attribute = 42
            assert_echoed(auto, ch.key, 42)
            assert "control_set_by_attribute" not in vars(auto)

    def test_acquire_raises_when_streamer_fails_to_open(
        self, client: sy.Synnax, fresh_client: sy.Synnax
    ) -> None:
        """Should raise the streamer's open error instead of hanging."""
        ch = client.channels.create(
            name="control_streamer_open_fails",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
        )
        subject = fresh_client

        async def delete_before_open(
            ctx: freighter.Context, next: freighter.AsyncNext
        ) -> freighter.Context:
            # The transports put the URL in protocol, so check both fields.
            if "/frame/stream" in ctx.target + ctx.protocol:
                client.channels.delete(ch.key)
            return await next(ctx)

        subject._transport.use_async(delete_before_open)
        with pytest.raises(freighter.StreamClosed):
            subject.control.acquire(name="Open Fails", read=[ch.key], write=None)

    @pytest.mark.parametrize(
        "wait",
        [
            lambda auto: auto.wait_until(lambda _: False, timeout=BLOCKED_WAIT),
            lambda auto: auto.remains_true_for(lambda _: True, duration=BLOCKED_WAIT),
        ],
        ids=["wait_until", "remains_true_for"],
    )
    def test_wait_raises_when_receiver_stops(
        self, client: sy.Synnax, wait: Callable[[Controller], bool]
    ) -> None:
        """Should wake a blocked wait with an error once the receiver stops."""
        ch = client.channels.create(
            name="control_receiver_stops",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        with client.control.acquire(
            name="Receiver Stops", read=[ch.key], write=[ch.key]
        ) as auto:
            receiver = auto._receiver
            errors: list[Exception] = []

            def run() -> None:
                try:
                    wait(auto)
                except Exception as e:
                    errors.append(e)

            waiter = threading.Thread(target=run, daemon=True)
            waiter.start()
            deadline = time.monotonic() + HANDSHAKE_TIMEOUT
            while not receiver.processors:
                if errors:
                    raise errors[0]
                assert time.monotonic() < deadline, "waiter never registered"
                time.sleep(0.01)
            asyncio.run_coroutine_threadsafe(
                receiver.streamer.close_loop(), receiver.loop
            ).result(HANDSHAKE_TIMEOUT)
            waiter.join(HANDSHAKE_TIMEOUT)
            assert not waiter.is_alive(), "blocked wait was not woken"
            assert len(errors) == 1
            assert isinstance(errors[0], sy.UnexpectedError)

    def test_controller_set_authority_mechanisms(self, client: sy.Synnax) -> None:
        _, press_en_cmd, press_en, _ = create_valve_set(client)

        with client.control.acquire(
            name="Basic Valve Toggle",
            read=[press_en.key],
            write=[press_en_cmd.key],
            write_authorities=[100],
        ) as auto:
            auto[press_en_cmd.key] = True
            auto.set_authority(
                {
                    press_en_cmd.key: 50,
                    press_en.key: 50,
                }
            )
            auto.set_authority(50)
            auto.set_authority(100)
            auto.set_authority(press_en_cmd.key, authority=50)

    def test_controller_authority_transfer(self, client: sy.Synnax) -> None:
        """Test that the controller can transfer authority to another controller"""
        _, press_en_cmd, press_en, _ = create_valve_set(client)

        assertions = {}
        daq_ready = threading.Event()
        seq_two_acquired = threading.Event()
        seq_one_blocked = threading.Event()
        seq_two_lowered = threading.Event()
        seq_one_done = threading.Event()

        def sequence_one() -> None:
            daq_ready.wait(HANDSHAKE_TIMEOUT)
            with client.control.acquire(
                name="Basic Valve Toggle",
                read=[press_en.key],
                write=[press_en_cmd.key],
                write_authorities=[100],
            ) as auto:
                seq_two_acquired.wait(HANDSHAKE_TIMEOUT)
                auto[press_en_cmd.key] = True
                assertions["seq_one_first_ack"] = auto.wait_until(
                    lambda c: c[press_en.key],
                    timeout=250 * sy.TimeSpan.MILLISECOND,
                )
                seq_one_blocked.set()
                seq_two_lowered.wait(HANDSHAKE_TIMEOUT)
                auto[press_en_cmd.key] = True
                assertions["seq_one_second_ack"] = auto.wait_until(
                    lambda c: c[press_en.key],
                    timeout=5 * sy.TimeSpan.SECOND,
                )
                seq_one_done.set()
                auto[press_en_cmd.key] = False

        def sequence_two() -> None:
            daq_ready.wait(HANDSHAKE_TIMEOUT)
            with client.control.acquire(
                name="Basic Valve Toggle",
                read=[press_en.key],
                write=[press_en_cmd.key],
                write_authorities=[255],
            ) as auto:
                seq_two_acquired.set()
                seq_one_blocked.wait(HANDSHAKE_TIMEOUT)
                # set_authority blocks until the Core acknowledges it, so sequence one
                # commands only after the lower authority is in effect. Sequence two
                # holds its writer open until sequence one is done, so the commands go
                # through because of the authority change alone.
                auto.set_authority({press_en_cmd.key: 50})
                seq_two_lowered.set()
                seq_one_done.wait(HANDSHAKE_TIMEOUT)

        def daq() -> None:
            with acquire_daq(client, press_en_cmd, press_en) as auto:
                acknowledge_valve_cycle(auto, press_en_cmd, press_en, daq_ready)

        t1 = threading.Thread(target=sequence_one)
        t2 = threading.Thread(target=sequence_two)
        t3 = threading.Thread(target=daq)

        t3.start()
        t1.start()
        t2.start()
        t1.join()
        t2.join()
        t3.join()

        assert assertions["seq_one_first_ack"] is False
        assert assertions["seq_one_second_ack"] is True


class ObservedLock:
    """Wraps a lock and reports when a thread reaches it.

    :param lock: The lock to wrap.
    :param thread: The thread to watch.
    :param reached: Set just before thread tries to take the lock.
    """

    def __init__(
        self,
        lock: threading.RLock,
        thread: threading.Thread,
        reached: threading.Event,
    ) -> None:
        self.lock = lock
        self.thread = thread
        self.reached = reached

    def __enter__(self) -> None:
        if threading.current_thread() is self.thread:
            self.reached.set()
        self.lock.acquire()

    def __exit__(self, *_: object) -> None:
        self.lock.release()


@pytest.fixture
def channel(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
    )


@pytest.fixture
def held(client: sy.Synnax, channel: sy.Channel) -> Iterator[Controller]:
    """A controller that holds 1 for channel, with no frames left to arrive."""
    with client.control.acquire(
        name="Held State", read=[channel.key], write=[channel.key]
    ) as ctrl:
        ctrl[channel.key] = 1

        def check() -> None:
            assert ctrl.get(channel.key) == 1

        assert_eventually(check, timeout=HANDSHAKE_TIMEOUT)
        yield ctrl


@pytest.mark.control
class TestWaitOnCurrentState:
    """Tests that a wait checks the state the controller holds when the wait starts."""

    def test_wait_until_passes_on_held_value(
        self, held: Controller, channel: sy.Channel
    ) -> None:
        """Should return True on a value that arrived before the call."""
        assert held.wait_until(lambda c: c[channel.key] == 1, timeout=QUIET_WAIT)

    def test_wait_until_times_out_on_unmet_held_value(
        self, held: Controller, channel: sy.Channel
    ) -> None:
        """Should keep waiting when the held value does not satisfy the condition."""
        assert not held.wait_until(lambda c: c[channel.key] == 2, timeout=QUIET_WAIT)

    def test_wait_while_returns_at_once_on_false_condition(
        self, held: Controller, channel: sy.Channel
    ) -> None:
        """Should return True when the condition is false before the call."""
        assert held.wait_while(lambda c: c[channel.key] == 2, timeout=QUIET_WAIT)

    def test_wait_while_times_out_on_true_condition(
        self, held: Controller, channel: sy.Channel
    ) -> None:
        """Should keep waiting while the held value keeps the condition true."""
        assert not held.wait_while(lambda c: c[channel.key] == 1, timeout=QUIET_WAIT)

    def test_wait_until_defined_passes_on_held_value(
        self, held: Controller, channel: sy.Channel
    ) -> None:
        """Should return True for a channel that got its value before the call."""
        assert held.wait_until_defined(channel.key, timeout=QUIET_WAIT)

    @pytest.mark.parametrize("timeout", [0, 0.0, sy.TimeSpan(0)])
    @pytest.mark.timeout(HANDSHAKE_TIMEOUT)
    def test_wait_until_zero_timeout_returns_at_once(
        self, held: Controller, channel: sy.Channel, timeout: sy.CrudeTimeSpan
    ) -> None:
        """Should check the held value once and return, not wait with no limit."""
        assert not held.wait_until(lambda c: c[channel.key] == 2, timeout=timeout)
        assert held.wait_until(lambda c: c[channel.key] == 1, timeout=timeout)

    @pytest.mark.timeout(HANDSHAKE_TIMEOUT)
    def test_wait_while_zero_timeout_returns_at_once(
        self, held: Controller, channel: sy.Channel
    ) -> None:
        """Should check the held value once and return, not wait with no limit."""
        assert not held.wait_while(lambda c: c[channel.key] == 1, timeout=0)

    @pytest.mark.parametrize(
        "wait",
        [Controller.wait_until, Controller.wait_while],
        ids=["wait_until", "wait_while"],
    )
    def test_wait_raises_condition_error(
        self, held: Controller, wait: Callable[..., bool]
    ) -> None:
        """Should raise an error from the check at the start of the wait."""

        def cond(_: Controller) -> bool:
            raise ValueError("bad condition")

        with pytest.raises(ValueError, match="bad condition"):
            wait(held, cond, timeout=QUIET_WAIT)

    def test_wait_until_waits_for_first_value(
        self, client: sy.Synnax, channel: sy.Channel
    ) -> None:
        """Should wait for a frame when the channel has no value yet."""
        with client.control.acquire(
            name="First Value", read=[channel.key], write=[channel.key]
        ) as ctrl:
            threading.Timer(QUIET_WAIT, lambda: ctrl.set(channel.key, 1)).start()
            assert ctrl.wait_until(
                lambda c: c[channel.key] == 1, timeout=HANDSHAKE_TIMEOUT
            )

    def test_wait_until_raises_undefined_channel_on_frame(
        self, client: sy.Synnax, channel: sy.Channel
    ) -> None:
        """Should raise a KeyError from a frame, as only the first check defers it."""
        undefined = client.channels.create(
            name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
        )
        with client.control.acquire(
            name="Undefined", read=[channel.key, undefined.key], write=[channel.key]
        ) as ctrl:
            threading.Timer(QUIET_WAIT, lambda: ctrl.set(channel.key, 1)).start()
            with pytest.raises(KeyError, match="not found in controller state"):
                ctrl.wait_until(
                    lambda c: c[undefined.key] == 1, timeout=HANDSHAKE_TIMEOUT
                )

    def test_frame_during_check_is_kept(
        self,
        held: Controller,
        channel: sy.Channel,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should hold a frame back until the check ends, then run the condition on it
        on one thread at a time.
        """
        receiver = held._receiver
        frame = sy.Frame({channel.key: sy.Series([2.0], data_type=sy.DataType.FLOAT64)})
        applier = threading.Thread(target=receiver._apply, args=(frame,), daemon=True)
        reached = threading.Event()
        monkeypatch.setattr(
            receiver, "lock", ObservedLock(receiver.lock, applier, reached)
        )
        results: list[bool] = []
        running = False
        overlapped = False

        def cond(c: Controller) -> bool:
            nonlocal running, overlapped
            overlapped = overlapped or running
            running = True
            if not results:
                applier.start()
                assert reached.wait(HANDSHAKE_TIMEOUT)
            results.append(bool(c[channel.key] == 2))
            running = False
            return results[-1]

        assert held.wait_until(cond, timeout=HANDSHAKE_TIMEOUT)
        applier.join(HANDSHAKE_TIMEOUT)
        assert results == [False, True]
        assert not overlapped

    def test_remains_true_for_ignores_held_value(
        self, held: Controller, channel: sy.Channel
    ) -> None:
        """Should count only frames that arrive after the call starts."""
        calls = 0

        def cond(c: Controller) -> bool:
            nonlocal calls
            calls += 1
            return bool(c[channel.key] == 1)

        assert not held.remains_true_for(cond, duration=QUIET_WAIT)
        assert calls == 0


@pytest.mark.control
class TestControllerChannelResolution:
    """Tests that a controller resolves its channels once, when it acquires them."""

    def test_access_by_name_sends_no_retrieves(
        self, counted_client: tuple[sy.Synnax, RetrieveCounter]
    ) -> None:
        """Should read, command, and set authority by name without retrieving"""
        client, counter = counted_client
        read = client.channels.create(
            name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
        )
        cmd = client.channels.create(
            name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
        )
        with client.control.acquire(
            name="resolution", read=[read.name], write=[cmd.name]
        ) as ctrl:
            counter.count = 0
            for i in range(100):
                ctrl.get(read.name)
                ctrl.set(cmd.name, i)
                ctrl.set({cmd.name: i})
                ctrl.set_authority(cmd.name, authority=200)
            assert counter.count == 0

    def test_access_by_digits(self, client: sy.Synnax) -> None:
        """Should read a string of digits as a name, and an int as a key."""
        cmd = client.channels.create(
            name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
        )
        text = str(cmd.key)
        with client.control.acquire(
            name="resolution", read=[cmd.key], write=[cmd.key]
        ) as ctrl:
            with pytest.raises(sy.NotFoundError, match=text):
                ctrl.set_authority({text: 200})
            with pytest.raises(sy.NotFoundError, match=text):
                ctrl.set({text: 7.0})
            ctrl.set_authority({cmd.key: 200})
            ctrl.set({cmd.key: 7.0})
            assert_echoed(ctrl, cmd.key, 7.0)

    def test_unacquired_channel_by_name(self, client: sy.Synnax) -> None:
        """Should retrieve a channel that was not acquired from the Core"""
        read = client.channels.create(
            name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
        )
        other = client.channels.create(
            name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
        )
        with client.control.acquire(
            name="resolution", read=[read.name], write=None
        ) as ctrl:
            assert ctrl.get(other.name, 42) == 42
            with pytest.raises(sy.NotFoundError):
                ctrl.get(f"test_{random_name()}")

    def test_special_attribute(
        self, counted_client: tuple[sy.Synnax, RetrieveCounter]
    ) -> None:
        """Should raise AttributeError for a special attribute without a retrieve"""
        client, counter = counted_client
        read = client.channels.create(
            name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
        )
        with client.control.acquire(
            name="resolution", read=[read.name], write=None
        ) as ctrl:
            counter.count = 0
            assert not hasattr(ctrl, "__array__")
            assert counter.count == 0


@pytest.mark.control
class TestControllerWrite:
    """Tests of what a controller takes control of and writes."""

    def test_authority_per_channel(self, client: sy.Synnax) -> None:
        """Should give each write channel its authority from the list, and the index
        channel the highest one of its data channels."""
        idx, a = create_indexed(client, sy.DataType.FLOAT64)
        b = client.channels.create(
            name=f"test_{random_name()}", data_type=sy.DataType.FLOAT64, index=idx.key
        )
        virtual = client.channels.create(
            name=f"test_{random_name()}", virtual=True, data_type=sy.DataType.FLOAT64
        )
        with client.control.acquire(
            name="authorities",
            read=None,
            write=[a.key, virtual.name, b.key],
            write_authorities=[10, 20, 30],
        ):
            held = {
                ch.key: client.control.retrieve(key=ch.key)
                for ch in (a, virtual, b, idx)
            }
        assert {k: s.authority for k, s in held.items() if s is not None} == {
            a.key: 10,
            virtual.key: 20,
            b.key: 30,
            idx.key: 30,
        }

    def test_authority_of_listed_index(self, client: sy.Synnax) -> None:
        """Should keep the order of the list when it holds an index channel."""
        idx, data = create_indexed(client, sy.DataType.FLOAT64)
        with client.control.acquire(
            name="authorities",
            read=None,
            write=[data.key, idx.key],
            write_authorities=[10, 20],
        ):
            held = [client.control.retrieve(key=ch.key) for ch in (data, idx)]
        assert [s.authority for s in held if s is not None] == [10, 20]

    def test_set_authority_on_shared_index(self, client: sy.Synnax) -> None:
        """Should move the index channel with one of its data channels, so that another
        controller can take that channel."""
        idx, a = create_indexed(client, sy.DataType.FLOAT64)
        b = client.channels.create(
            name=f"test_{random_name()}", data_type=sy.DataType.FLOAT64, index=idx.key
        )
        with client.control.acquire(
            name="handoff", read=None, write=[a.key, b.key]
        ) as ctrl:
            ctrl.set_authority(a.key, authority=50)
            held = [client.control.retrieve(key=ch.key) for ch in (a, b, idx)]
        assert [s.authority for s in held if s is not None] == [50, 255, 50]

    def test_handoff_on_shared_index(self, client: sy.Synnax) -> None:
        """Should let a second controller write a channel that the first one handed
        off, when the channel shares its index with a channel the first one keeps."""
        idx, a = create_indexed(client, sy.DataType.FLOAT64)
        b = client.channels.create(
            name=f"test_{random_name()}", data_type=sy.DataType.FLOAT64, index=idx.key
        )
        with client.control.acquire(
            name="first", read=None, write=[a.key, b.key]
        ) as first:
            first.set_authority(a.key, authority=50)
            with client.control.acquire(
                name="second", read=None, write=[a.key], write_authorities=100
            ) as second:
                second.set(a.key, 7)

        def check() -> None:
            assert list(a.read(sy.TimeRange.MAX)) == [7]

        assert_eventually(check)

    def test_two_commands_on_one_index(self, client: sy.Synnax) -> None:
        """Should write two command channels that share an index channel together,
        and refuse a write of one alone."""
        idx, a = create_indexed(client, sy.DataType.FLOAT64)
        b = client.channels.create(
            name=f"test_{random_name()}", data_type=sy.DataType.FLOAT64, index=idx.key
        )
        with pytest.raises(sy.ValidationError, match="holds both or neither"):
            with client.control.acquire(
                name="shared", read=None, write=[a.key, b.key]
            ) as ctrl:
                ctrl.set({a.key: 1, b.key: 2})
                ctrl.set(a.key, 3)
                ctrl.set(a.key, 4)
        stored = client.read(sy.TimeRange.MAX, [a.key, b.key])
        assert list(stored[a.key]) == [1]
        assert list(stored[b.key]) == [2]

    def test_repeated_channel(self, client: sy.Synnax) -> None:
        """Should take a channel once when the list names it by name and by key."""
        _, data = create_indexed(client, sy.DataType.FLOAT64)
        with client.control.acquire(
            name="repeat", read=[data.key], write=[data.name, data.key]
        ) as ctrl:
            ctrl.set(data.name, 5)
            assert_echoed(ctrl, data.key, 5)

    def test_stamps(self, client: sy.Synnax) -> None:
        """Should store each command with a time that rises."""
        idx, data = create_indexed(client, sy.DataType.FLOAT64)
        before = sy.Timestamp.now()
        with client.control.acquire(name="stamps", read=None, write=[data.key]) as ctrl:
            ctrl.set(data.key, 1)
            ctrl.set({data.key: 2})
        stored = client.read(sy.TimeRange.MAX, [idx.key, data.key])
        assert list(stored[data.key]) == [1, 2]
        first, second = stored[idx.key].to_numpy().astype("int64")
        assert before - 10 * sy.TimeSpan.SECOND < first < second

    def test_set_index_channel(self, client: sy.Synnax) -> None:
        """Should refuse a command to an index channel, and keep control."""
        idx, data = create_indexed(client, sy.DataType.FLOAT64)
        with client.control.acquire(
            name="index", read=[data.key], write=[data.key, idx.key]
        ) as ctrl:
            with pytest.raises(sy.ValidationError, match="index channel"):
                ctrl.set(idx.name, 1)
            with pytest.raises(sy.ValidationError, match="index channel"):
                ctrl.set({data.key: 1, idx.key: 1})
            ctrl.set(data.key, 7)
            assert_echoed(ctrl, data.key, 7)


@pytest.mark.control
@pytest.mark.access
class TestControllerAcquireFailure:
    """Tests that a failed acquire releases what it opened."""

    def test_failed_read_lookup_releases_control(self, client: sy.Synnax) -> None:
        """Should release the write channels when a read channel cannot be looked up"""
        cmd, hidden = (
            client.channels.create(
                name=f"test_{random_name()}",
                virtual=True,
                data_type=sy.DataType.FLOAT64,
            )
            for _ in range(2)
        )
        role = client.access.roles.create(sy.Role(name=f"control_{random_name()}"))
        client.access.policies.create(
            sy.Policy(
                name="control",
                objects=[
                    cmd.resource_id,
                    sy.resource.ID(type="framer", key=str(cmd.key)),
                ],
                actions=["retrieve", "create"],
                role=role.key,
            )
        )
        _, user_client = create_user_client(client, role.key)
        with pytest.raises(sy.AccessDenied):
            user_client.control.acquire(
                name="failed_acquire", read=[hidden.name], write=[cmd.key]
            )
        assert client.control.retrieve(key=cmd.key) is None

    def test_no_create_access_on_index(self, client: sy.Synnax) -> None:
        """Should refuse control of a stored channel to a subject that cannot create
        samples in its index channel."""
        _, data = create_indexed(client, sy.DataType.FLOAT64)
        role = client.access.roles.create(sy.Role(name=f"control_{random_name()}"))
        client.access.policies.create(
            sy.Policy(
                name="control",
                objects=[
                    data.resource_id,
                    sy.resource.ID(type="framer", key=str(data.key)),
                ],
                actions=["retrieve", "create"],
                role=role.key,
            )
        )
        _, user_client = create_user_client(client, role.key)
        with pytest.raises(sy.AccessDenied):
            user_client.control.acquire(name="no_index", read=None, write=[data.key])
        assert client.control.retrieve(key=data.key) is None


@pytest.mark.control
class TestRemainsTrueForProcessor:
    """Unit tests for the _RemainsTrueFor percentage logic, independent of streaming
    timing."""

    # The callbacks under test never touch the controller, so an uninitialized one
    # stands in for it.
    _state = Controller.__new__(Controller)

    def _run(self, results: list[bool], percentage: float) -> _RemainsTrueFor:
        it = iter(results)
        processor = _RemainsTrueFor(lambda _: next(it), percentage)
        for _ in results:
            processor.process(self._state)
        return processor

    def test_all_true_meets_full_target(self) -> None:
        """Should never set the exit event and track a 100% true rate."""
        processor = self._run([True, True, True], percentage=1)
        assert not processor.event.is_set()
        assert processor.count == 3
        assert processor.actual == 1

    def test_partial_true_meets_lower_target(self) -> None:
        """Should track the running percentage of true results."""
        processor = self._run([True, False, True, True], percentage=0.5)
        assert not processor.event.is_set()
        assert processor.count == 4
        assert processor.actual == pytest.approx(0.75)

    def test_partial_true_below_target(self) -> None:
        """Should report an actual percentage below the target."""
        processor = self._run([False, False, True, False], percentage=0.5)
        assert not processor.event.is_set()
        assert processor.count == 4
        assert processor.actual == pytest.approx(0.25)

    def test_exits_immediately_on_false_when_target_is_full(self) -> None:
        """Should set the exit event as soon as the condition fails when the target
        percentage is 1."""
        processor = self._run([True, False], percentage=1)
        assert processor.event.is_set()
        assert processor.count == 1

    def test_exits_immediately_on_numpy_false(self) -> None:
        """Should treat a NumPy false result as a failed condition."""
        processor = _RemainsTrueFor(lambda _: np.int64(3) > 5, percentage=1)
        processor.process(self._state)
        assert processor.event.is_set()
        assert processor.count == 0

    def test_counts_numeric_results_as_booleans(self) -> None:
        """Should count a truthy numeric result as one true result, not as its
        value."""
        it = iter([2, 0, 2, 0])
        processor = _RemainsTrueFor(lambda _: next(it), percentage=0.75)
        for _ in range(4):
            processor.process(self._state)
        assert processor.count == 4
        assert processor.actual == pytest.approx(0.5)

    def test_captures_callback_exception(self) -> None:
        """Should capture an exception raised by the callback and exit."""

        def boom(_: Controller) -> bool:
            raise ValueError("boom")

        processor = _RemainsTrueFor(boom, percentage=1)
        processor.process(self._state)
        assert isinstance(processor.exc, ValueError)
        assert processor.event.is_set()


class TestScheduledCommand:
    def test_bare_number_delay_is_seconds(self) -> None:
        """Should read a bare number delay as seconds."""
        assert (
            ScheduledCommand(channel="ch", value=1, delay=2).delay
            == 2 * sy.TimeSpan.SECOND
        )

    def test_time_span_delay_passes_through(self) -> None:
        """Should keep a TimeSpan delay unchanged."""
        delay = 5 * sy.TimeSpan.MILLISECOND
        assert ScheduledCommand(channel="ch", value=1, delay=delay).delay == delay


@pytest.mark.control
class TestRetrieve:
    def test_retrieve_held_channel(self, client: sy.Synnax) -> None:
        """Should return the state of a channel a writer holds."""
        ch = client.channels.create(
            name="control_retrieve_held",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        with client.open_writer(
            start=sy.Timestamp.now(), channels=[ch.key], name="philadelphia"
        ):
            state = client.control.retrieve(key=ch.key)
            assert state is not None
            assert state.resource == ch.key
            assert state.subject.name == "philadelphia"

    def test_retrieve_default_subject_name(self, client: sy.Synnax) -> None:
        """Should name a writer opened without a name after the user and username."""
        ch = client.channels.create(
            name="control_retrieve_default_name",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        with client.open_writer(start=sy.Timestamp.now(), channels=[ch.key]):
            state = client.control.retrieve(key=ch.key)
            assert state is not None
            assert client.auth.user is not None
            assert isinstance(client.auth.proof, PasswordProof)
            assert (
                state.subject.name
                == f"{client.auth.user.name} ({client.auth.proof.username})"
            )

    def test_retrieve_uncontrolled_channel(self, client: sy.Synnax) -> None:
        """Should return None for a channel no subject controls."""
        ch = client.channels.create(
            name="control_retrieve_unheld",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        assert client.control.retrieve(key=ch.key) is None

    def test_retrieve_by_name(self, client: sy.Synnax) -> None:
        """Should resolve a channel name before reading its state."""
        ch = client.channels.create(
            name="control_retrieve_by_name",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        with client.open_writer(
            start=sy.Timestamp.now(), channels=[ch.key], name="denver"
        ):
            state = client.control.retrieve(name=ch.name)
            assert state is not None
            assert state.subject.name == "denver"

    def test_retrieve_all(self, client: sy.Synnax) -> None:
        """Should return every controlled channel when no params are given."""
        ch = client.channels.create(
            name="control_retrieve_all",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        with client.open_writer(
            start=sy.Timestamp.now(), channels=[ch.key], name="austin"
        ):
            states = client.control.retrieve()
            assert any(s.resource == ch.key for s in states)

    def test_retrieve_several(self, client: sy.Synnax) -> None:
        """Should return the state of each held channel and omit the rest."""
        held = client.channels.create(
            name="control_retrieve_several_held",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        free = client.channels.create(
            name="control_retrieve_several_free",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            retrieve_if_name_exists=True,
        )
        with client.open_writer(
            start=sy.Timestamp.now(), channels=[held.key], name="boulder"
        ):
            states = client.control.retrieve(keys=[held.key, free.key])
            assert [s.resource for s in states] == [held.key]
            states = client.control.retrieve(names=[held.name, free.name])
            assert [s.resource for s in states] == [held.key]

    @pytest.mark.parametrize("params", [{"keys": []}, {"names": []}])
    def test_retrieve_empty_params(
        self, client: sy.Synnax, params: dict[str, list[str]]
    ) -> None:
        """Should return no states when an empty set of channels is requested."""
        assert client.control.retrieve(**params) == []

    def test_retrieve_unknown_names(self, client: sy.Synnax) -> None:
        """Should return no states when no requested name resolves to a channel."""
        assert client.control.retrieve(names=["control_retrieve_does_not_exist"]) == []
