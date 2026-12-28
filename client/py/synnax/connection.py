#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import dataclasses
import logging
import threading
from collections.abc import Callable, Mapping
from contextvars import ContextVar
from typing import Literal

from pydantic import BaseModel

from freighter import Context, Next, UnaryClient
from synnax import license as license_
from x.telem import CrudeTimeSpan, TimeSpan, Timestamp
from x.telem.clock_skew import ClockSkewCalculator

_logger = logging.getLogger(__name__)

Status = Literal["disconnected", "connecting", "connected", "failed"]


@dataclasses.dataclass
class State:
    status: Status = "disconnected"
    error: Exception | None = None
    message: str = "Disconnected"
    cluster_key: str = ""
    client_version: str = ""
    client_server_compatible: bool = False
    node_version: str = ""
    core_name: str | None = None
    """The name that an administrator gave the Core, or None when nobody has named
    it."""
    clock_skew: TimeSpan = dataclasses.field(default_factory=lambda: TimeSpan(0))
    clock_skew_exceeded: bool = False
    license: license_.State | None = None


# The header that carries the idempotency key of a create.
_IDEMPOTENCY_KEY = "idempotency-key"


class Route(BaseModel):
    """A route that a client can safely send again after a transport error."""

    path: str
    """The path of the route below the API base, such as /label/create."""
    keyed: bool = False
    """Whether only a request that carries an idempotency key is safe to send
    again."""


class _CheckRequest(BaseModel):
    replayable_hash: str = ""


class _CheckResponse(BaseModel):
    cluster_key: str = ""
    node_version: str = ""
    node_time: Timestamp = Timestamp(0)
    # The Core leaves the name out when nobody has given it one.
    name: str | None = None
    license: license_.State = "ok"
    # The Core leaves the routes out when the request held their hash. A Core before
    # replayable routes leaves out both fields.
    replayable_routes: list[Route] | None = None
    replayable_hash: str | None = None


class Replayable:
    """Holds the routes that the last answered check listed, and reports whether a
    request is safe to send again after the Core may have received it. Before the first
    answer, and against a Core that lists no routes, it allows no request."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._hash = ""
        self._keyed: dict[str, bool] = {}

    @property
    def hash(self) -> str:
        """The hash of the routes held, which the next check sends."""
        with self._lock:
            return self._hash

    def update(self, route_hash: str | None, routes: list[Route] | None) -> None:
        """Takes the routes and hash that a check answered with. The Core leaves out
        routes when the check held their hash. A Core that sends no hash, or that sends
        another hash with no routes, leaves no routes held."""
        with self._lock:
            if routes is not None and route_hash is not None:
                self._hash = route_hash
                self._keyed = {r.path: r.keyed for r in routes}
            elif route_hash is None or route_hash != self._hash:
                self._hash, self._keyed = "", {}

    def allows(self, target: str, params: Mapping[str, str] | None = None) -> bool:
        """Reports whether a request to target is safe to send again. A keyed route
        also needs an idempotency key in params."""
        with self._lock:
            keyed = self._keyed.get(target)
        if keyed is None:
            return False
        return not keyed or any(k.lower() == _IDEMPOTENCY_KEY for k in params or {})


def _parse_version(v: str) -> tuple[int, int] | None:
    try:
        major, minor = v.split(".")[:2]
        return int(major), int(minor)
    except (IndexError, ValueError):
        return None


_DEV = (0, 0)


def _versions_compatible(v1: str, v2: str) -> bool:
    """A 0.0 major.minor marks a development build, which pairs with anything. A
    version that does not parse pairs with nothing."""
    first, second = _parse_version(v1), _parse_version(v2)
    if first is None or second is None:
        return False
    return _DEV in (first, second) or first == second


def _client_is_newer(client_version: str, node_version: str) -> bool:
    return (_parse_version(client_version) or (0, 0)) > (
        _parse_version(node_version) or (0, 0)
    )


_TROUBLESHOOTING_URL = "https://docs.synnaxlabs.com/reference/client/troubleshooting"


def _create_embedded_version_warning(node_version: str, client_version: str) -> str:
    pin = ".".join(node_version.split(".")[:2])
    install = f'pip install "synnax~={pin}.0"'
    fix = (
        f"Update Synnax Desktop, or run {install}"
        if _client_is_newer(client_version, node_version)
        else f"Run {install}"
    )
    return (
        f"Synnax Desktop runs Core version {node_version}, which does not match "
        f"client version {client_version}. {fix}."
    )


def _create_version_warning(
    node_version: str | None,
    client_version: str,
    *,
    client_is_newer: bool,
) -> str:
    to_upgrade = "Core" if client_is_newer else "client"
    nv = f"{node_version} " if node_version is not None else ""
    age = "old" if client_is_newer else "new"
    return (
        f"The Synnax Core version {nv}is too {age} for client version "
        f"{client_version}. This may cause compatibility issues. We recommend "
        f"updating the {to_upgrade}. For more information, see "
        f"{_TROUBLESHOOTING_URL}#old-{to_upgrade.lower()}-version"
    )


class Checker:
    DEFAULT = State()

    def __init__(
        self,
        *,
        client: UnaryClient,
        poll_freq: CrudeTimeSpan = TimeSpan.SECOND * 30,
        client_version: str = "",
        name: str | None = None,
        clock_skew_threshold: CrudeTimeSpan = TimeSpan.SECOND,
        embedded: bool = False,
        replayable: Replayable | None = None,
        now: Callable[[], Timestamp] = Timestamp.now,
    ) -> None:
        """Checks the connection to the Core now, then on every poll.

        :param client: Sends each check once, because a wait between retries would
            count as clock skew. Its middleware must be in place, so that a login does
            not count either.
        :param embedded: Whether the Core is the one that Synnax Desktop runs, which
            changes the advice of a version warning.
        :param replayable: Receives the routes of each answered check. None keeps
            them in a Replayable of the checker's own.
        :param now: The clock of this host.
        """
        self.replayable = replayable if replayable is not None else Replayable()
        self._client = client
        self._embedded = embedded
        self._poll_freq = TimeSpan(poll_freq)
        self._client_version = client_version
        self._name = name
        self._clock_skew_threshold = TimeSpan(abs(TimeSpan(clock_skew_threshold)))
        self._state = State(client_version=client_version)
        self._lock = threading.Lock()
        self._on_change_handlers: list[Callable[[State], None]] = []
        self._stop_event = threading.Event()
        self._version_warned = False
        self._now = now
        # Scoped to the caller's thread, so checks that run at once keep their own.
        self._skew_calc: ContextVar[ClockSkewCalculator | None] = ContextVar(
            "skew_calc", default=None
        )
        client.use(self._start_skew)
        self.check()
        self._thread = threading.Thread(target=self._run, daemon=True)
        self._thread.start()

    def stop(self) -> None:
        self._stop_event.set()
        # A GC-triggered finalizer can run stop() on the polling thread itself, and
        # a thread cannot join itself.
        if threading.current_thread() is not self._thread:
            self._thread.join()

    def _start_skew(self, ctx: Context, next_: Next) -> Context:
        if (skew_calc := self._skew_calc.get()) is not None:
            skew_calc.start()
        return next_(ctx)

    def check(self) -> State:
        with self._lock:
            prev_status = self._state.status
            prev_skew_exceeded = self._state.clock_skew_exceeded
            prev_license = self._state.license
            prev_core_name = self._state.core_name

        skew_calc = ClockSkewCalculator(now=self._now)
        reset = self._skew_calc.set(skew_calc)
        try:
            res = self._client.send(
                "/connectivity/check",
                _CheckRequest(replayable_hash=self.replayable.hash),
                _CheckResponse,
            )
        except Exception as e:
            with self._lock:
                self._state.status = "failed"
                self._state.error = e
                self._state.message = str(e)
                state = dataclasses.replace(self._state)
        else:
            skew_calc.end(res.node_time)
            self.replayable.update(res.replayable_hash, res.replayable_routes)
            with self._lock:
                # The skew is off by up to half the round trip. A check too slow to tell
                # whether the skew is excessive keeps the last skew, unless the two
                # differ by more than the round trip.
                threshold = int(self._clock_skew_threshold)
                skew = int(skew_calc.skew)
                round_trip = int(skew_calc.round_trip)
                error = round_trip // 2
                exceeded = abs(skew) > threshold + error
                in_sync = abs(skew) + error <= threshold
                if (
                    exceeded
                    or in_sync
                    or abs(skew - int(self._state.clock_skew)) > round_trip
                ):
                    self._state.clock_skew = skew_calc.skew
                    self._state.clock_skew_exceeded = exceeded
                if exceeded:
                    direction = "ahead of" if skew > 0 else "behind"
                    _logger.warning(
                        "Measured excessive clock skew between this host and "
                        "the Synnax Core. This host is %s the Synnax Core "
                        "by approximately %s.",
                        direction,
                        abs(skew_calc.skew),
                    )
                node_version = res.node_version
                if not node_version:
                    self._state.client_server_compatible = False
                    if not self._version_warned:
                        _logger.warning(
                            _create_version_warning(
                                None, self._client_version, client_is_newer=True
                            )
                        )
                        self._version_warned = True
                elif not _versions_compatible(self._client_version, node_version):
                    self._state.client_server_compatible = False
                    if not self._version_warned:
                        _logger.warning(
                            _create_embedded_version_warning(
                                node_version, self._client_version
                            )
                            if self._embedded
                            else _create_version_warning(
                                node_version,
                                self._client_version,
                                client_is_newer=_client_is_newer(
                                    self._client_version, node_version
                                ),
                            )
                        )
                        self._version_warned = True
                else:
                    self._state.client_server_compatible = True
                self._state.status = "connected"
                self._state.error = None
                self._state.message = f"Connected to {self._name or 'cluster'}"
                self._state.cluster_key = res.cluster_key
                self._state.node_version = res.node_version
                self._state.core_name = res.name
                self._state.license = res.license
                state = dataclasses.replace(self._state)
        finally:
            self._skew_calc.reset(reset)

        changed = (
            prev_status != state.status
            or prev_skew_exceeded != state.clock_skew_exceeded
            or prev_license != state.license
            or prev_core_name != state.core_name
        )
        if changed and self._on_change_handlers:
            for handler in self._on_change_handlers:
                handler(state)
        return state

    @property
    def state(self) -> State:
        with self._lock:
            return dataclasses.replace(self._state)

    def on_change(self, callback: Callable[[State], None]) -> None:
        self._on_change_handlers.append(callback)

    def _run(self) -> None:
        poll_seconds = self._poll_freq.seconds
        while not self._stop_event.wait(timeout=poll_seconds):
            self.check()
