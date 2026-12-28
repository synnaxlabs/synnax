#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import gc
import subprocess
import sys
import threading
import time
import weakref
from typing import override

import pytest
from pydantic import BaseModel

import synnax as sy
from freighter import Context
from freighter.exceptions import Unreachable
from freighter.mock import MockUnaryClient
from synnax.connection import (
    Checker,
    Replayable,
    State,
    _CheckResponse,
    _versions_compatible,
)
from synnax.license import State as LicenseState
from tests.user import log_in
from x.telem import TimeSpan, Timestamp


def _make_response(
    node_time: Timestamp | None = None,
    node_version: str = "0.54.0",
    license: LicenseState = "ok",
    name: str | None = None,
) -> _CheckResponse:
    return _CheckResponse(
        cluster_key="test-cluster",
        node_version=node_version,
        node_time=node_time or Timestamp.now(),
        license=license,
        name=name,
    )


def _checker(
    *responses: _CheckResponse,
    errors: list[Exception | None] | None = None,
    clock_skew_threshold: TimeSpan = TimeSpan.SECOND,
) -> Checker:
    """Starts a checker on a mock Core that gives the responses in order."""
    return Checker(
        client=MockUnaryClient(responses=list(responses), response_errors=errors),
        poll_freq=TimeSpan.SECOND * 30,
        client_version="0.54.0",
        clock_skew_threshold=clock_skew_threshold,
    )


class _InSyncClient(MockUnaryClient):
    """Answers each check with the midpoint of its own call, as a Core with a clock in
    sync with the host would. The second call blocks until the third call ends."""

    def __init__(self) -> None:
        super().__init__()
        self._lock = threading.Lock()
        self._calls = 0
        self.second_entered = threading.Event()
        self._third_done = threading.Event()

    @override
    def send[RQ: BaseModel, RS: BaseModel](
        self,
        target: str,
        req: RQ,
        res_t: type[RS],
        *,
        params: dict[str, str] | None = None,
    ) -> RS:
        with self._lock:
            self._calls += 1
            call = self._calls
        midpoint = Timestamp(0)

        def finalizer(ctx: Context) -> Context:
            nonlocal midpoint
            start = int(Timestamp.now())
            if call == 2:
                self.second_entered.set()
                self._third_done.wait()
            midpoint = Timestamp(start + (int(Timestamp.now()) - start) // 2)
            return ctx

        self._mw.exec(
            Context(protocol="mock", target=target, role="client"), finalizer=finalizer
        )
        if call == 3:
            self._third_done.set()
        res = _make_response(node_time=midpoint)
        assert isinstance(res, res_t)
        return res


class _StalledClient(MockUnaryClient):
    """Answers each check after delay with the time at its start, as a Core does when
    the network stalls the response. The clock of the host is ahead of the Core by
    skew."""

    def __init__(
        self, *, delay: TimeSpan = TimeSpan.ZERO, skew: TimeSpan = TimeSpan.ZERO
    ) -> None:
        super().__init__()
        self.delay = delay
        self.skew = skew

    @override
    def send[RQ: BaseModel, RS: BaseModel](
        self,
        target: str,
        req: RQ,
        res_t: type[RS],
        *,
        params: dict[str, str] | None = None,
    ) -> RS:
        node_time = Timestamp(0)

        def finalizer(ctx: Context) -> Context:
            nonlocal node_time
            node_time = Timestamp.now() - self.skew
            time.sleep(self.delay.seconds)
            return ctx

        self._mw.exec(
            Context(protocol="mock", target=target, role="client"), finalizer=finalizer
        )
        res = _make_response(node_time=node_time)
        assert isinstance(res, res_t)
        return res


# Puts the skew of a check in doubt by 100 ms, twice _SKEW_THRESHOLD.
_STALL = TimeSpan.MILLISECOND * 200
_SKEW_THRESHOLD = TimeSpan.MILLISECOND * 50


def _skew_checker(
    client: _StalledClient, threshold: TimeSpan = _SKEW_THRESHOLD
) -> Checker:
    """Starts a checker that runs no check on its own after the first."""
    return Checker(
        client=client,
        poll_freq=TimeSpan.HOUR,
        client_version="0.54.0",
        clock_skew_threshold=threshold,
    )


class TestVersionsCompatible:
    def test_equal_minor(self) -> None:
        """Should accept an equal major.minor and reject a different one."""
        assert _versions_compatible("0.59.2", "0.59.0")
        assert not _versions_compatible("0.59.2", "0.60.0")

    def test_malformed_version(self) -> None:
        """Should reject a version that does not parse rather than treat it as dev."""
        assert not _versions_compatible("", "0.59.0")
        assert not _versions_compatible("0.59.0", "nightly")
        assert not _versions_compatible("", "")

    def test_dev_build(self) -> None:
        """Should accept a 0.0 build on either side."""
        assert _versions_compatible("0.0.0-dev", "0.59.0")
        assert _versions_compatible("0.59.0", "0.0.0-abc1234")


class TestChecker:
    def test_connected_on_valid_response(self) -> None:
        """Should report connected status on a valid connectivity response."""
        checker = _checker(_make_response(), _make_response())
        assert checker.state.status == "connected"
        assert checker.state.cluster_key == "test-cluster"
        checker.stop()

    def test_failed_on_error(self) -> None:
        """Should report failed status when the server is unreachable."""
        checker = _checker(
            _CheckResponse(), errors=[Unreachable(target="localhost:9090")]
        )
        assert checker.state.status == "failed"
        assert isinstance(checker.state.error, Unreachable)
        checker.stop()

    def test_recovery_clears_error(self) -> None:
        """Should clear the error of a failed check when a later check connects."""
        checker = _checker(
            _make_response(),
            _make_response(),
            errors=[Unreachable(target="localhost:9090"), None],
        )
        assert checker.state.status == "failed"
        state = checker.check()
        assert state.status == "connected"
        assert state.error is None
        assert checker.state.error is None
        checker.stop()

    def test_clock_skew_exceeded(self) -> None:
        """Should detect clock skew when server time is far from local time."""
        far_future = Timestamp.now() + TimeSpan.HOUR
        checker = _checker(_make_response(node_time=far_future), _make_response())
        assert checker.state.clock_skew_exceeded is True
        checker.stop()

    def test_concurrent_checks_measure_their_own_skew(self) -> None:
        """Should measure the skew of each check from its own start when two checks
        run at once. The threshold is above the delay, so each check stores its own
        skew."""
        client = _InSyncClient()
        checker = Checker(
            client=client,
            poll_freq=TimeSpan.SECOND * 30,
            client_version="0.54.0",
        )
        slow: list[State] = []
        thread = threading.Thread(target=lambda: slow.append(checker.check()))
        thread.start()
        client.second_entered.wait()
        time.sleep(0.3)
        fast = checker.check()
        thread.join()
        assert abs(fast.clock_skew) < TimeSpan.MILLISECOND * 50
        assert abs(slow[0].clock_skew) < TimeSpan.MILLISECOND * 50
        checker.stop()

    def test_ignores_the_skew_of_a_stalled_check(
        self, caplog: pytest.LogCaptureFixture
    ) -> None:
        """Should keep the last skew when a stalled check cannot tell skew from
        delay."""
        client = _StalledClient()
        checker = _skew_checker(client)
        client.delay = _STALL
        state = checker.check()
        checker.stop()
        assert state.status == "connected"
        assert state.clock_skew_exceeded is False
        assert abs(state.clock_skew) < _SKEW_THRESHOLD
        assert caplog.messages == []

    def test_ignores_the_skew_of_a_stalled_first_check(self) -> None:
        """Should report no skew when the first check stalls."""
        checker = _skew_checker(_StalledClient(delay=_STALL))
        checker.stop()
        assert checker.state.clock_skew_exceeded is False
        assert checker.state.clock_skew == TimeSpan(0)

    def test_measures_a_large_skew_on_a_slow_link(
        self, caplog: pytest.LogCaptureFixture
    ) -> None:
        """Should report a skew that the delay of a slow check cannot explain, and
        clear it when a later slow check shows that the clocks agree."""
        client = _StalledClient(delay=_STALL, skew=TimeSpan.HOUR)
        checker = _skew_checker(client)
        assert checker.state.clock_skew_exceeded is True
        assert checker.state.clock_skew >= TimeSpan.HOUR
        assert len(caplog.messages) == 1
        assert "This host is ahead of the Synnax Core" in caplog.messages[0]
        client.skew = TimeSpan(0)
        assert checker.check().clock_skew_exceeded is False
        checker.stop()

    def test_keeps_an_excessive_skew_after_a_stalled_check(self) -> None:
        """Should keep an excessive skew when the delay of a stalled check hides
        it."""
        client = _StalledClient(skew=TimeSpan.MILLISECOND * -200)
        checker = _skew_checker(client)
        last = checker.state
        assert last.clock_skew_exceeded is True
        client.delay = _STALL
        state = checker.check()
        checker.stop()
        assert state.clock_skew_exceeded is True
        assert state.clock_skew == last.clock_skew

    def test_measures_skew_with_a_zero_threshold(self) -> None:
        """Should report only a skew beyond the delay when the threshold is zero."""
        client = _StalledClient(delay=TimeSpan.MILLISECOND * 20)
        checker = _skew_checker(client, TimeSpan(0))
        assert checker.state.clock_skew_exceeded is False
        client.skew = TimeSpan.HOUR
        assert checker.check().clock_skew_exceeded is True
        client.skew = TimeSpan(0)
        assert checker.check().clock_skew_exceeded is False
        checker.stop()

    def test_clock_skew_within_threshold(self) -> None:
        """Should not flag skew when server time is close to local time."""
        checker = _checker(_make_response(), _make_response())
        assert checker.state.clock_skew_exceeded is False
        checker.stop()

    def test_on_change_fires_on_status_transition(self) -> None:
        """Should fire onChange when status transitions."""
        checker = _checker(
            *[_make_response()] * 3,
            errors=[Unreachable(target="localhost:9090"), None, None],
        )
        assert checker.state.status == "failed"
        changes: list[State] = []
        checker.on_change(lambda s: changes.append(s))
        checker.check()
        assert len(changes) == 1
        assert changes[0].status == "connected"
        checker.stop()

    def test_stop_halts_background_thread(self) -> None:
        """Should stop the background polling thread."""
        checker = _checker(*[_make_response()] * 10)
        checker.stop()
        time.sleep(0.1)
        assert not checker._thread.is_alive()

    def test_name_from_check(self) -> None:
        """Should hold the name of the Core, and none when the Core sends none."""
        checker = _checker(_make_response(), _make_response(name="Core A"))
        names = [checker.state.core_name]
        checker.check()
        names.append(checker.state.core_name)
        assert names == [None, "Core A"]
        checker.stop()

    def test_on_change_fires_on_a_new_name(self) -> None:
        """Should fire onChange when only the name of the Core changes."""
        checker = _checker(_make_response(name="Core A"), _make_response(name="Core B"))
        changes: list[State] = []
        checker.on_change(lambda s: changes.append(s))
        checker.check()
        assert [c.core_name for c in changes] == ["Core B"]
        checker.stop()

    def test_license_state_from_check(self) -> None:
        """Should carry the license state the Core reports."""
        checker = _checker(_make_response(license="missing"), _make_response())
        assert checker.state.license == "missing"
        checker.stop()

    def test_on_change_fires_on_license_transition(self) -> None:
        """Should fire onChange when only the license state changes."""
        checker = _checker(_make_response(license="missing"), _make_response())
        assert checker.state.status == "connected"
        changes: list[State] = []
        checker.on_change(lambda s: changes.append(s))
        checker.check()
        assert len(changes) == 1
        assert changes[0].status == "connected"
        assert changes[0].license == "ok"
        checker.stop()

    def test_version_incompatible(self) -> None:
        """Should report incompatible versions when major.minor differs."""
        checker = _checker(_make_response(node_version="99.0.0"), _make_response())
        assert checker.state.client_server_compatible is False
        checker.stop()

    def test_embedded_version_warning_pins_the_core_minor(
        self, caplog: pytest.LogCaptureFixture
    ) -> None:
        """Should tell a user of an older client which client matches Synnax
        Desktop.
        """
        mock = MockUnaryClient(responses=[_make_response(node_version="0.61.2")])
        checker = Checker(client=mock, client_version="0.60.0", embedded=True)
        checker.stop()
        assert caplog.messages == [
            "Synnax Desktop runs Core version 0.61.2, which does not match client "
            'version 0.60.0. Run pip install "synnax~=0.61.0".'
        ]

    def test_embedded_version_warning_offers_a_desktop_update(
        self, caplog: pytest.LogCaptureFixture
    ) -> None:
        """Should offer a Synnax Desktop update to a user of a newer client."""
        mock = MockUnaryClient(responses=[_make_response(node_version="0.59.0")])
        checker = Checker(client=mock, client_version="0.60.0", embedded=True)
        checker.stop()
        assert caplog.messages == [
            "Synnax Desktop runs Core version 0.59.0, which does not match client "
            "version 0.60.0. Update Synnax Desktop, or run pip install "
            '"synnax~=0.59.0".'
        ]

    def test_version_compatible(self) -> None:
        """Should report compatible versions when major.minor matches."""
        checker = _checker(_make_response(node_version="0.54.1"), _make_response())
        assert checker.state.client_server_compatible is True
        checker.stop()


class TestClientShutdown:
    def test_exit_without_close(self, login_info: tuple[str, int, str, str]) -> None:
        """Should exit cleanly at interpreter shutdown without an explicit close."""
        host, port, username, password = login_info
        script = (
            "import synnax as sy\n"
            f"sy.Synnax(host={host!r}, port={port}, username={username!r}, "
            f"password={password!r}, insecure=True)\n"
        )
        proc = subprocess.run(
            [sys.executable, "-c", script], capture_output=True, timeout=15
        )
        assert proc.returncode == 0, proc.stderr.decode()

    def test_gc_stops_polling_thread(
        self, login_info: tuple[str, int, str, str]
    ) -> None:
        """Should stop the polling thread when an unclosed client is collected."""
        _, _, username, password = login_info
        client = log_in(username, password)
        thread = client.connectivity._thread
        # Sub-clients refer back to the client, so building one must not pin it.
        assert client.channels is not None
        ref = weakref.ref(client)
        del client
        gc.collect()
        assert ref() is None
        thread.join(timeout=5)
        assert not thread.is_alive()

    def test_close_idempotent(self, login_info: tuple[str, int, str, str]) -> None:
        """Should tolerate repeated close calls."""
        _, _, username, password = login_info
        client = log_in(username, password)
        client.close()
        client.close()
        assert not client.connectivity._thread.is_alive()


_KEY = {"Idempotency-Key": '"8e03978e-40d5-43e8-bc93-6e0a2d1b6d4b"'}


class TestReplayable:
    """The routes that a client can safely send again after a transport error."""

    def test_allows_none_before_a_check(self) -> None:
        """Should allow no request before the first answered check."""
        assert not Replayable().allows("/label/retrieve")

    def test_allows_none_from_an_old_core(self) -> None:
        """Should allow no request when the Core leaves out the routes."""
        checker = Checker(client=MockUnaryClient(responses=[_make_response()]))
        assert not checker.replayable.allows("/label/retrieve")
        assert not checker.replayable.allows("/label/create", _KEY)
        checker.stop()

    def test_parses_the_routes(self) -> None:
        """Should read the routes of a check response."""
        res = _CheckResponse.model_validate(
            {
                "cluster_key": "test-cluster",
                "replayable_routes": [
                    {"path": "/label/create", "keyed": True},
                    {"path": "/label/retrieve", "keyed": False},
                ],
                "replayable_hash": "0123456789abcdef",
            }
        )
        checker = Checker(client=MockUnaryClient(responses=[res]))
        assert checker.replayable.allows("/label/retrieve")
        assert not checker.replayable.allows("/label/create")
        assert checker.replayable.allows("/label/create", _KEY)
        assert checker.replayable.allows(
            "/label/create", {"idempotency-key": _KEY["Idempotency-Key"]}
        )
        checker.stop()

    @staticmethod
    def _answer(
        route_hash: str | None, *paths: str, listed: bool = True
    ) -> _CheckResponse:
        routes = [{"path": p, "keyed": False} for p in paths] if listed else None
        return _CheckResponse.model_validate(
            {
                "cluster_key": "test-cluster",
                "replayable_routes": routes,
                "replayable_hash": route_hash,
            }
        )

    def test_keeps_the_routes_on_a_hit(self) -> None:
        """Should send the hash it holds and keep its routes when the Core leaves
        them out."""
        base = MockUnaryClient(
            responses=[
                self._answer("a" * 16, "/label/retrieve"),
                self._answer("a" * 16, listed=False),
            ]
        )
        checker = Checker(client=base)
        checker.check()
        hashes = [r.model_dump()["replayable_hash"] for r in base.requests]
        assert hashes == ["", "a" * 16]
        assert checker.replayable.allows("/label/retrieve")
        checker.stop()

    def test_takes_the_routes_on_a_miss(self) -> None:
        """Should take the routes of a Core whose hash differs."""
        base = MockUnaryClient(
            responses=[
                self._answer("a" * 16, "/label/retrieve"),
                self._answer("b" * 16, "/label/delete"),
            ]
        )
        checker = Checker(client=base)
        checker.check()
        assert checker.replayable.allows("/label/delete")
        assert not checker.replayable.allows("/label/retrieve")
        checker.stop()

    def test_drops_the_routes_without_a_hash(self) -> None:
        """Should drop its routes when a Core sends no hash."""
        base = MockUnaryClient(
            responses=[
                self._answer("a" * 16, "/label/retrieve"),
                self._answer(None, listed=False),
            ]
        )
        checker = Checker(client=base)
        checker.check()
        assert not checker.replayable.allows("/label/retrieve")
        checker.stop()

    def test_old_client_parses_a_new_response(self) -> None:
        """Should parse a new check response with the schema from before the
        routes."""

        class OldCheckResponse(BaseModel):
            cluster_key: str = ""
            node_version: str = ""
            node_time: Timestamp = Timestamp(0)
            license: LicenseState = "ok"

        res = OldCheckResponse.model_validate(
            {
                "cluster_key": "test-cluster",
                "license": "ok",
                "replayable_routes": [{"path": "/label/create", "keyed": True}],
                "replayable_hash": "0123456789abcdef",
            }
        )
        assert res.cluster_key == "test-cluster"

    def test_follows_the_core(self, client: sy.Synnax) -> None:
        """Should allow the reads and keyed creates that the Core lists."""
        replayable = client.connectivity.replayable
        client.connectivity.check()
        assert replayable.allows("/label/retrieve")
        assert replayable.allows("/channel/retrieve")
        assert not replayable.allows("/label/create")
        assert replayable.allows("/label/create", _KEY)
        assert not replayable.allows("/label/delete", _KEY)
        assert not replayable.allows("/connectivity/check")
