#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
import time
from collections import Counter
from collections.abc import Callable, Iterator
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from dataclasses import dataclass, field
from threading import Event
from uuid import uuid4

import numpy as np
from websockets.exceptions import ConnectionClosedError

import freighter
import synnax as sy
from framework import cores
from framework.proxy import SeverableProxy
from framework.test_case import TestCase
from framework.utils import hold
from synnax import impact, link, tls
from synnax.link import copy
from x import net

VALVE = "valve_cmd"
PRESSURE = "pressure"
DOUBLED = "pressure_doubled"
# The time between two clicks of the operator.
CLICK = 0.01
# A connection hands over nothing that left the other Core more than 1 s ago, and a
# command crosses two of them.
OLDEST_COMMAND = 2.0
# What the clients, the proxies, and the Core with the valve add on a busy host.
OVERHEAD = 0.5
CONNECT_TIMEOUT = 30 * sy.TimeSpan.SECOND
HANG = 12 * sy.TimeSpan.SECOND
# Ends soon after a connection must have ended, so a cut that comes late shows.
SHORT_HANG = 3 * sy.TimeSpan.SECOND
# The client has no type for the error of a link that is down.
LINK_DOWN = re.compile(r"Core [AB]: the link is down, so the call was not sent")


def _is_link_error(e: Exception) -> bool:
    """Returns whether e tells the person that a link ended or is down."""
    if isinstance(e, sy.UnexpectedError):
        return LINK_DOWN.fullmatch(str(e)) is not None
    return isinstance(e, (ConnectionClosedError, freighter.Interrupted))


@dataclass
class _Turn:
    """The clicks that a person made in one writer."""

    clicks: list[float] = field(default_factory=list)
    # When and how the person was told that the writer failed.
    told: float | None = None
    error: str = ""


class _Operator:
    """A person who clicks a valve again and again, and opens a new writer after each
    one that fails. Each command holds the time of its click."""

    def __init__(self, client: sy.Synnax) -> None:
        self._client = client
        self._stopped = Event()
        self.turns: list[_Turn] = []

    def work(self) -> None:
        while not self._stopped.is_set():
            turn = _Turn()
            self.turns.append(turn)
            try:
                with self._client.open_writer(sy.Timestamp.now(), VALVE) as writer:
                    while not self._stopped.wait(CLICK):
                        turn.clicks.append(time.monotonic())
                        writer.write({VALVE: turn.clicks[-1]})
            except Exception as e:
                if not _is_link_error(e):
                    raise
                turn.told, turn.error = time.monotonic(), f"{type(e).__name__}: {e}"
                self._stopped.wait(0.1)

    def errors(self) -> set[str]:
        """Returns each error that the person was told."""
        return {turn.error for turn in self.turns if turn.told is not None}

    def stop(self) -> None:
        self._stopped.set()


class _Valve:
    """A streamer at the Core that owns the valve. It notes when each command arrives
    and how old it is."""

    def __init__(self, client: sy.Synnax) -> None:
        self._client = client
        self._stopped = Event()
        self.opened = Event()
        # When each command arrived, and the time of its click.
        self.arrivals: list[tuple[float, float]] = []

    def work(self) -> None:
        with self._client.open_streamer(VALVE) as streamer:
            self.opened.set()
            while not self._stopped.is_set():
                frame = streamer.read(timeout=0.5)
                if frame is None:
                    continue
                now = time.monotonic()
                for clicked in frame[VALVE].to_numpy():
                    self.arrivals.append((now, float(clicked)))

    def stop(self) -> None:
        self._stopped.set()

    def ages(self, since: float = 0) -> np.ndarray:
        """Returns the age of each command that arrived after since."""
        return np.array([at - clicked for at, clicked in self.arrivals if at >= since])


class _LinkedCores(TestCase):
    """Three Cores in a line. A person at Core C uses Core A through Core B. Each link
    crosses a proxy, so the test can cut one or slow it down."""

    # Whether each Core opens the link to the next one toward Core A. If not, the next
    # one opens it, as a Core behind a firewall does.
    near_dials: bool
    # Whether each Core has its embedded Driver.
    has_drivers = False

    def setup(self) -> None:
        self._cores: list[cores.Process] = []
        self._proxies: list[SeverableProxy] = []
        self._clients: list[sy.Synnax] = []
        # Each Core that a link leads to, and the user of that link there.
        self._guests: list[tuple[sy.Synnax, sy.User]] = []
        # The API key of each of these users.
        self._tokens: list[str] = []
        if self.options.core_binary is None:
            self.skip("needs --core-binary")
        for name in ("a", "b", "c"):
            core = cores.start_isolated(
                binary=self.options.core_binary,
                login=self.synnax_connection,
                log_path=self.results_dir / f"core-{name}.log",
                driver_disabled=not self.has_drivers,
            )
            self._cores.append(core)
            client = core.core.connection.create_client()
            self._clients.append(client)
            client.core.rename(f"Core {name.upper()}")
        self.a, self.b, self.c = self._clients
        self.a.channels.create(name=VALVE, data_type="float64", virtual=True)
        self.far = self._link(self.b, self.a, "Core A")
        self.near = self._link(self.c, self.b, "Core B")

    def _link(self, near: sy.Synnax, far: sy.Synnax, name: str) -> SeverableProxy:
        """Links near to far, waits until they are connected, and returns the proxy
        between them."""
        dialed = far if self.near_dials else near
        proxy = SeverableProxy(
            target_port=self._cores[self._clients.index(dialed)].core.connection.port
        )
        self._proxies.append(proxy)
        guest = far.users.create(name="linked", role=self._owner(far))
        self._guests.append((far, guest))
        secret, token = self._key(far, guest, near)
        self._tokens.append(token)
        address = net.Address(host="127.0.0.1", port=proxy.port)
        plaintext = tls.PlaintextTransport()
        if self.near_dials:
            route: link.Route = link.DialRoute(address=address, transport=plaintext)
        else:
            host = near.users.create(name=name, role=self._owner(near))
            route = link.AnswerRoute(user=host.key)
            far.links.create(
                link.Link(
                    name="Toward the person",
                    route=link.DialRoute(
                        address=address, transport=plaintext, user=guest.key
                    ),
                    secret=self._key(near, host, far)[0],
                )
            )
        near.links.create(link.Link(name=name, route=route, secret=secret))
        self._wait_connected(near, name)
        return proxy

    @staticmethod
    def _owner(client: sy.Synnax) -> sy.access.role.Key:
        return client.access.roles.retrieve(name="Owner").key

    @staticmethod
    def _key(
        owner: sy.Synnax, user: sy.User, holder: sy.Synnax
    ) -> tuple[sy.secret.Key, str]:
        """Makes an API key of user at owner, and stores it at holder. Returns the key
        of the secret and the API key."""
        token, _ = owner.auth.api_keys.create(
            "link", subject=sy.user.resource_id(user.key)
        )
        return holder.secrets.create(name=f"key {uuid4()}", value=token).key, token

    def _wait_connected(self, client: sy.Synnax, name: str) -> None:
        def connected() -> bool | None:
            status = client.links.retrieve(name=name, include_status=True).status
            return (status is not None and status.message == "Connected") or None

        if not sy.poll(connected, timeout=CONNECT_TIMEOUT, interval=0.05):
            self.fail(f"The link to {name} did not connect")

    @contextmanager
    def _open(self) -> Iterator[sy.Synnax]:
        """Logs a person in to Core C and opens Core A for them."""
        with (
            self._cores[2].core.connection.create_client() as c,
            c.links.open("Core B") as b,
            b.links.open("Core A") as a,
        ):
            yield a

    @contextmanager
    def _operate(self, client: sy.Synnax) -> Iterator[tuple[_Operator, _Valve]]:
        """Clicks the valve through client while the block lasts."""
        operator, valve = _Operator(client), _Valve(self.a)
        with ThreadPoolExecutor(max_workers=2) as pool:
            work = [pool.submit(valve.work)]
            try:
                if not valve.opened.wait(CONNECT_TIMEOUT.seconds):
                    self.fail("The valve did not open its streamer")
                work.append(pool.submit(operator.work))
                self._wait_command(valve, 0)
                yield operator, valve
            finally:
                operator.stop()
                hold(OLDEST_COMMAND, reason="lets a late command still arrive")
                valve.stop()
                for w in work:
                    w.result()

    def _wait_command(self, valve: _Valve, since: float) -> None:
        if not sy.poll(
            lambda: len(valve.ages(since)) > 0 or None,
            timeout=CONNECT_TIMEOUT,
            interval=0.05,
        ):
            self.fail("No command reached the valve")

    def _check(self, what: str, operator: _Operator, valve: _Valve) -> None:
        """Fails if a command was too old when it arrived or arrived twice, or if the
        person was not told in time of one that did not arrive."""
        ages = valve.ages()
        clicks = sum(len(turn.clicks) for turn in operator.turns)
        self.log(
            f"{what}: {len(ages)} of {clicks} commands arrived, median "
            f"{np.median(ages) * 1000:.1f} ms, p99 {np.quantile(ages, 0.99) * 1000:.0f}"
            f" ms, oldest {ages.max() * 1000:.0f} ms. The person was told: "
            f"{sorted(operator.errors())}"
        )
        self.metrics[f"{what}_oldest_ms"] = float(ages.max() * 1000)
        if ages.max() > OLDEST_COMMAND + OVERHEAD:
            self.fail(f"{what}: a command arrived {ages.max():.2f} s after its click")
        arrived = Counter(clicked for _, clicked in valve.arrivals)
        if twice := sum(n > 1 for n in arrived.values()):
            self.fail(f"{what}: {twice} commands arrived twice")
        for turn in operator.turns:
            lost = [click for click in turn.clicks if click not in arrived]
            if len(lost) == 0:
                continue
            if turn.told is None:
                self.fail(f"{what}: {len(lost)} commands were lost with no error")
            if lost != turn.clicks[-len(lost) :]:
                self.fail(f"{what}: a command was lost and a later one arrived")
            waited = turn.told - lost[0]
            self.log(
                f"{what}: {len(lost)} commands were lost, and the person was told "
                f"{waited:.2f} s after the first of them"
            )
            if waited > OLDEST_COMMAND + OVERHEAD:
                self.fail(f"{what}: the person was told {waited:.2f} s after a click")

    def teardown(self) -> None:
        try:
            for client in reversed(self._clients):
                with self._try_to("close a client"):
                    client.close()
            for proxy in self._proxies:
                with self._try_to("close a proxy"):
                    proxy.close()
            with self._try_to("stop the Cores"):
                cores.stop(self._cores)
        finally:
            super().teardown()


class _Faults(_LinkedCores):
    """No command arrives late after a fault, and the person can go on after it."""

    def run(self) -> None:
        with self._open() as client:
            self._break("hang_near", client, self.near.stall, self.near.resume)
            self._break("hang_far", client, self.far.stall, self.far.resume)
            self._break(
                "short_hang", client, self.near.stall, self.near.resume, SHORT_HANG
            )
            self._check_streamers(client)
            self._check_logins()
            self._check_log_out(client)
        with self._open() as client:
            middle = self._cores[1]
            self._break("kill_middle", client, middle.kill, middle.start)
        self._check_ends()
        self._check_delete()

    def _break(
        self,
        what: str,
        client: sy.Synnax,
        begin: Callable[[], None],
        end: Callable[[], None],
        length: sy.TimeSpan = HANG,
    ) -> None:
        with self._operate(client) as (operator, valve):
            begin()
            try:
                hold(length, reason="the length of the fault")
            finally:
                end()
            self._wait_command(valve, time.monotonic())
        self._check(what, operator, valve)
        if len(operator.errors()) == 0:
            self.fail(f"{what}: the person was not told that the link ended")

    def _check_ends(self) -> None:
        """Fails unless Core B tells a Core A that was killed from one that was shut
        down, and shows no warning while Core A restarts."""
        core = self._cores[0]
        version = self._shown_version()
        core.kill()
        self._wait_status("Not connected")
        core.start()
        self._wait_status("Connected")
        core.stop()
        self._wait_status("Shut down")
        status = self._link_status()
        if status.variant != "disabled" or self._shown_version() != version:
            self.fail(f"The status of Core A, which ran {version}, is {status}")
        with ThreadPoolExecutor(max_workers=1) as pool:
            started = pool.submit(core.start)
            self._wait_status("Connected", passing="Shut down")
            started.result()

    def _link_status(self) -> link.Status:
        """Returns the status that Core B shows for its link to Core A."""
        status = self.b.links.retrieve(name="Core A", include_status=True).status
        assert status is not None
        return status

    def _shown_version(self) -> str | None:
        """Returns the version that Core B shows for Core A."""
        details = self._link_status().details
        assert details is not None
        return details.version

    def _wait_status(self, message: str, passing: str | None = None) -> None:
        """Waits until Core B shows message for its link to Core A. With passing, it
        fails when another message than passing comes before."""

        def shown() -> bool | None:
            now = self._link_status().message
            if passing is not None and now not in (message, passing):
                self.fail(f"Core B shows {now!r} for Core A, not {passing!r}")
            return now == message or None

        if not sy.poll(shown, timeout=CONNECT_TIMEOUT, interval=0.05):
            self.fail(f"Core B did not show {message!r} for Core A")

    def _check_streamers(self, client: sy.Synnax) -> None:
        """Cuts a link while the person watches a stored and a calculated channel of
        Core A. Fails unless both streamers end with an error, and go on once the person
        opens them again."""
        self.a.channels.create(name=PRESSURE, data_type="float64")
        self.a.calculations.create(name=DOUBLED, expression=f"return {PRESSURE} * 2")
        names = (PRESSURE, DOUBLED)
        # Not in a with statement: the close of a streamer that was cut raises.
        watched = {name: client.open_streamer(name) for name in names}
        self._check_samples(watched)
        self._break("cut_far", client, self.far.sever, self.far.restore)
        for name, streamer in watched.items():
            try:
                frame = streamer.read(timeout=OLDEST_COMMAND)
            except Exception as e:
                if not _is_link_error(e):
                    raise
                self.log(f"The streamer of {name} ended: {type(e).__name__}: {e}")
            else:
                self.fail(f"The streamer of {name} gave {frame} after the cut")
        self._check_samples({name: client.open_streamer(name) for name in names})

    def _check_samples(self, streamers: dict[str, sy.Streamer]) -> None:
        """Writes a sample at Core A. Fails unless each streamer reads its value."""
        now = sy.Timestamp.now()
        with self.a.open_writer(now, PRESSURE) as writer:
            writer.write({"time": now, PRESSURE: 2.0})
            for name, want in ((PRESSURE, 2.0), (DOUBLED, 4.0)):
                frame = streamers[name].read(timeout=CONNECT_TIMEOUT)
                if frame is None or list(frame[name]) != [want]:
                    self.fail(f"The streamer of {name} gave {frame} in place of {want}")

    @staticmethod
    def _logins(core: sy.Synnax, guest: sy.User) -> int:
        """Counts the sessions of people who came to core through a link."""
        sessions = core.auth.sessions.retrieve([sy.user.resource_id(guest.key)])
        return sum(
            s.scope is not None and ", through " in s.scope.name for s in sessions
        )

    def _check_logins(self) -> None:
        """Fails unless the person has one session on each Core of the way."""
        counts: list[int] = []

        def right() -> bool | None:
            counts[:] = [self._logins(*guest) for guest in self._guests]
            return counts == [1, 1] or None

        if not sy.poll(right, timeout=CONNECT_TIMEOUT, interval=0.1):
            self.fail(f"The person has {counts} sessions in place of 1 on each")

    def _check_log_out(self, client: sy.Synnax) -> None:
        """Ends the session of the person at Core C. Fails unless that takes from them
        the valve that they control at Core A."""
        # Not in a with statement: the close of a writer that was cut raises.
        writer = client.open_writer(sy.Timestamp.now(), VALVE)
        if self._is_valve_free():
            self.fail("The person does not control the valve")
        own = self.c.auth.session
        assert own is not None
        sessions = self.c.auth.sessions.retrieve([own.subject])
        self.c.auth.sessions.delete(*[s.key for s in sessions if s.key != own.key])
        if not sy.poll(
            lambda: self._is_valve_free() or None,
            timeout=CONNECT_TIMEOUT,
            interval=0.05,
        ):
            self.fail("The person controls the valve after their logout")
        try:
            writer.close()
        except ConnectionClosedError:
            return
        self.fail("The writer of the person went on after their logout")

    def _check_delete(self) -> None:
        """Deletes at Core A what lets Core B in: its user, and the link and its secret
        when Core A opens the link. Fails unless that ends the streamer of the person
        and Core B can log in no more."""
        core, guest = self._guests[0]
        records = [sy.user.resource_id(guest.key)]
        if not self.near_dials:
            opened = core.links.retrieve(name="Toward the person")
            records += [
                link.resource_id(opened.key),
                sy.secret.resource_id(opened.secret),
            ]
        with self._open() as client:
            # Not in a with statement: the close of a streamer that was cut raises.
            streamer = client.open_streamer(VALVE)
            with self.a.open_writer(sy.Timestamp.now(), VALVE) as writer:
                writer.write({VALVE: 1.0})
                if streamer.read(timeout=CONNECT_TIMEOUT) is None:
                    self.fail("The streamer of the person gave no command")
            change = impact.DeleteChange(records=records)
            core.impact.apply(change, token=core.impact.plan(change).token)
            try:
                frame = streamer.read(timeout=CONNECT_TIMEOUT)
            except Exception as e:
                if not (_is_link_error(e) or isinstance(e, sy.AuthError)):
                    raise
                self.log(f"The streamer ended: {type(e).__name__}: {e}")
            else:
                self.fail(f"The streamer gave {frame} after the delete")
        at = self._cores[0].core.connection
        try:
            sy.Synnax(
                host=at.server_address,
                port=at.port,
                api_key=self._tokens[0],
                insecure=True,
            ).close()
        except sy.AuthError as e:
            self.log(f"The login with the old API key failed: {e}")
        else:
            self.fail("Core B can still log in to Core A")

    def _is_valve_free(self) -> bool:
        """Returns True when no person controls the valve at Core A."""
        try:
            # Writers of the same authority would share the virtual channel.
            with self.a.open_writer(
                sy.Timestamp.now(),
                VALVE,
                authorities=sy.Authority.ABSOLUTE - 1,
                err_on_unauthorized=True,
            ):
                return True
        except sy.UnauthorizedError:
            return False


class LinkedCoresDial(_Faults):
    """Each Core dials the next one toward the valve."""

    near_dials = True


class LinkedCoresAnswer(_Faults):
    """Each Core answers the next one toward the valve, which is behind a firewall."""

    near_dials = False


class LinkedCoresUpload(_LinkedCores):
    """Measures the age of a command while a large upload fills the same slow links."""

    near_dials = True

    LINE_SPEED = 10_000_000 / 8
    ROUND_TRIP = 20 * sy.TimeSpan.MILLISECOND
    LENGTH = 20 * sy.TimeSpan.SECOND

    def run(self) -> None:
        for proxy in (self.near, self.far):
            proxy.limit(self.LINE_SPEED)
            proxy.delay(self.ROUND_TRIP)
        self.a.channels.create(name="upload", data_type="float64")
        with self._open() as client, self._open() as uploader:
            with self._operate(client) as (operator, valve):
                hold(self.LENGTH, reason="measures the commands with no upload")
            self._check_whole("quiet", operator, valve)
            stopped = Event()
            with ThreadPoolExecutor(max_workers=1) as pool:
                upload = pool.submit(self._upload, uploader, stopped)
                try:
                    with self._operate(client) as (operator, valve):
                        hold(self.LENGTH, reason="measures the commands in an upload")
                finally:
                    stopped.set()
                used = upload.result() / self.LINE_SPEED
            self.log(f"The upload used {used:.0%} of the line")
            self._check_whole("upload", operator, valve)
            self.metrics["upload_line_use"] = used
            # With frames of 32 KiB, the line stands still about half of the time.
            if used < 0.7:
                self.fail(f"The upload used only {used:.0%} of the line")

    def _check_whole(self, what: str, operator: _Operator, valve: _Valve) -> None:
        """Fails if a command was late or if the link ended."""
        self._check(what, operator, valve)
        if errors := operator.errors():
            self.fail(f"{what}: the link ended: {errors}")

    def _upload(self, client: sy.Synnax, stopped: Event) -> float:
        """Writes samples as fast as the links take them, and returns how many bytes
        they took each second."""
        size = 50_000
        start, sent = sy.Timestamp.now(), 0
        with client.open_writer(start, ["upload"]) as writer:
            began = time.monotonic()
            while not stopped.is_set():
                samples = np.arange(sent, sent + size)
                writer.write(
                    {
                        "time": int(start) + samples * int(sy.TimeSpan.MICROSECOND),
                        "upload": samples.astype(np.float64),
                    }
                )
                writer.commit()
                sent += size
            return sent * 16 / (time.monotonic() - began)


class LinkedCoresCopy(_LinkedCores):
    """Copies a channel of Core B to Core A. Core B has a Driver, so it has two racks,
    and a client puts the task of the copy on the one of the Driver."""

    near_dials = True
    has_drivers = True

    def run(self) -> None:
        self.b.channels.create(name=PRESSURE, data_type="float64")
        self._write(0)
        driver = self.b.racks.retrieve(name="Node 1 Embedded Driver")
        task = self.b.tasks.create(
            name="Copy to Core A",
            type="link_copy",
            rack=driver.key,
            config=copy.Config(
                link=self.b.links.retrieve(name="Core A").key,
                sources=[copy.Source()],
            ),
        )
        if task.rack == driver.key:
            self.fail("The task of a link stayed on the rack of the Driver")
        started = task.execute_command_sync("start")
        if started.variant == "error":
            self.fail(f"The copy did not start: {started.description}")
        self._check_copied(1)
        self._write(1)
        self._check_copied(2)

    def _write(self, value: float) -> None:
        now = sy.Timestamp.now()
        with self.b.open_writer(now, PRESSURE) as writer:
            writer.write({"time": now, PRESSURE: value})

    def _check_copied(self, count: int) -> None:
        """Fails unless Core A gets the first count values, each once."""
        values: list[float] = []

        def arrived() -> bool | None:
            try:
                copied = self.a.read(sy.TimeRange.MAX, f"Core B.{PRESSURE}")
            except sy.NotFoundError:
                return None
            values[:] = copied.to_numpy().tolist()
            return len(values) >= count or None

        sy.poll(arrived, timeout=CONNECT_TIMEOUT, interval=0.1)
        if values != list(range(count)):
            self.fail(f"Core A holds {values} in place of the first {count} values")
