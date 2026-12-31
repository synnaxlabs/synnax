#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import copy
import gc
import json
import multiprocessing
import pickle
import ssl
import threading
import uuid
import weakref
from collections.abc import Iterator
from concurrent.futures import ProcessPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, override

import pytest
import trustme

import synnax as sy
from alamos import Instrumentation
from synnax.auth.password import SetUsernamePayload, set_username
from synnax.synnax import _Lazy

_START_METHODS = [
    m for m in ("spawn", "forkserver") if m in multiprocessing.get_all_start_methods()
]
_TIMEOUT = 60
_PASSWORD = "hunter2-secret"
_REFUSALS = (TypeError, AttributeError, pickle.PicklingError)


def _check(login_info: tuple[str, int, str, str]) -> str:
    host, port, username, password = login_info
    client = sy.Synnax(
        host=host, port=port, username=username, password=password, insecure=True
    )
    return _check_client(client)


def _check_client(client: sy.Synnax) -> str:
    try:
        return client.connectivity.check().status
    finally:
        client.close()


class TestMultiprocessing:
    """The client in worker processes."""

    @pytest.mark.parametrize("method", _START_METHODS)
    def test_worker_creates_client(
        self, method: str, login_info: tuple[str, int, str, str]
    ) -> None:
        """Should connect from a client that each worker creates."""
        ctx = multiprocessing.get_context(method)
        with ctx.Pool(2) as pool:
            statuses = pool.map(_check, [login_info, login_info], chunksize=1)
        assert statuses == ["connected", "connected"]

    @pytest.mark.parametrize("method", _START_METHODS)
    def test_client_argument(self, method: str, client: sy.Synnax) -> None:
        """Should connect from a client that the parent sends to each worker, and leave
        the client of the parent connected."""
        ctx = multiprocessing.get_context(method)
        with ctx.Pool(2) as pool:
            got = pool.map_async(_check_client, [client, client], chunksize=1)
            assert got.get(_TIMEOUT) == ["connected", "connected"]
        assert client.connectivity.check().status == "connected"

    def test_retrieved_records(
        self, client: sy.Synnax, rack: sy.Rack, virtual_channel: sy.Channel
    ) -> None:
        """Should refuse to pickle a record from a retrieve, and say to pass its key."""
        rng = client.ranges.create(
            name="pickled",
            time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
        )
        task = client.tasks.create(
            name=f"pickled {uuid.uuid4()}", type="pagerduty_alert", rack=rack.key
        )
        for record in (
            client.channels.retrieve(virtual_channel.key),
            client.ranges.retrieve(key=rng.key),
            client.tasks.retrieve(task.key),
        ):
            with pytest.raises(TypeError, match="Pass its key or name"):
                pickle.dumps(record)

    def test_open_streams(self, client: sy.Synnax, stored_channel: sy.Channel) -> None:
        """Should refuse to pickle a writer, streamer, iterator, or controller."""
        keys = [stored_channel.key]
        with (
            client.open_writer(sy.Timestamp.now(), keys) as writer,
            client.open_streamer(keys) as streamer,
            client.open_iterator(sy.TimeRange.MAX, keys) as iterator,
            client.control.acquire("pickled", read=keys, write=None) as controller,
        ):
            for stream in (writer, streamer, iterator, controller):
                with pytest.raises(_REFUSALS):
                    pickle.dumps(stream)


class _FakeCore(ThreadingHTTPServer):
    """Answers the logins and checks of a client, and records the logins."""

    daemon_threads = True

    def __init__(self) -> None:
        super().__init__(("127.0.0.1", 0), _FakeCoreHandler)
        self.proofs: list[dict[str, Any]] = []
        self.logouts = 0
        self.reject = False
        self.answer_logins = threading.Event()
        self.answer_logins.set()

    def options(self) -> dict[str, Any]:
        return {"host": "127.0.0.1", "port": self.server_address[1], "max_retries": 0}

    def connect(self, **kwargs: Any) -> sy.Synnax:
        options = {"username": "ada", "password": _PASSWORD, "insecure": True}
        return sy.Synnax(**{**self.options(), **options, **kwargs})


class _FakeCoreHandler(BaseHTTPRequestHandler):
    def do_POST(self) -> None:
        core = self.server
        assert isinstance(core, _FakeCore)
        req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        code = 200
        res: dict[str, Any] = {}
        subject = {"type": "user", "key": str(uuid.uuid4())}
        session = {
            "key": str(uuid.uuid4()),
            "subject": subject,
            "credential": str(uuid.uuid4()),
            "last_active": 0,
        }
        if "/auth/session/create" in self.path:
            core.proofs.append(req["proof"])
            core.answer_logins.wait(_TIMEOUT)
            res = {"token": "token", "session": session}
            if core.reject:
                code, res = 400, {"type": "sy.auth", "data": "wrong password"}
        elif "/auth/password/set" in self.path:
            res = {"token": "token", "session": session}
        elif "/auth/api-key/rotate" in self.path:
            key = {
                "subject": subject,
                "name": "k",
                "created": 0,
                "rotated": 0,
                "expires": 1,
            }
            res = {"token": "syk_rotated", "key": key}
        elif "/auth/session/delete" in self.path:
            core.logouts += 1
        elif "/connectivity/check" in self.path:
            res = {"node_version": "0.0.0", "node_time": int(sy.Timestamp.now())}
        body = json.dumps(res).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    @override
    def log_message(self, format: str, *args: Any) -> None:
        pass


@pytest.fixture
def core() -> Iterator[_FakeCore]:
    server = _FakeCore()
    thread = threading.Thread(target=server.serve_forever, args=(0.01,))
    thread.start()
    yield server
    server.shutdown()
    server.server_close()
    thread.join()


def _send(client: sy.Synnax) -> sy.Synnax:
    """Returns the client that another process gets."""
    received = pickle.loads(pickle.dumps(client))
    assert isinstance(received, sy.Synnax)
    return received


class TestPickle:
    """The pickled client, against a fake Core."""

    def test_connects_on_first_use(self, core: _FakeCore) -> None:
        """Should log in when the received client is first used, not before."""
        received = _send(_send(core.connect()))
        copy.copy(received)
        assert len(core.proofs) == 1
        assert received.connectivity.state.status == "connected"
        assert type(received) is sy.Synnax
        assert core.proofs[1] == core.proofs[0]
        received.close()
        assert core.logouts == 1

    def test_one_login_across_threads(self, core: _FakeCore) -> None:
        """Should log in once when threads race for the first use."""
        received = _send(core.connect())
        barrier = threading.Barrier(8)
        got: list[object] = []

        def use() -> None:
            barrier.wait()
            got.append(received.channels)

        threads = [threading.Thread(target=use) for _ in range(8)]
        for t in threads:
            t.start()
        for t in threads:
            t.join()
        assert len(got) == 8
        assert all(c is got[0] for c in got)
        assert len(core.proofs) == 2

    def test_hidden_until_login(self, core: _FakeCore) -> None:
        """Should make other threads wait for the first login, not show them a client
        that is not logged in."""
        received = _send(core.connect())
        core.answer_logins.clear()
        first = threading.Thread(target=lambda: received.connectivity)
        first.start()
        while len(core.proofs) < 2:
            first.join(0.001)
        got: list[bool] = []
        second = threading.Thread(
            target=lambda: got.append(received.auth.authenticated)
        )
        second.start()
        second.join(0.2)
        core.answer_logins.set()
        first.join()
        second.join()
        assert got == [True]
        assert len(core.proofs) == 2

    def test_changed_username(self, core: _FakeCore) -> None:
        """Should log in with the username that the client changed to."""
        client = core.connect()
        assert client.auth.session is not None
        client.auth.passwords.dispatch(
            client.auth.session.credential,
            set_username(SetUsernamePayload(username="grace")),
        )
        assert _send(client).auth.authenticated
        assert [p["username"] for p in core.proofs] == ["ada", "grace"]

    def test_changed_password(self, core: _FakeCore) -> None:
        """Should log in with the password that the client set for itself."""
        client = core.connect()
        client.auth.passwords.set("the-new-password", current_password=_PASSWORD)
        assert _send(client).auth.authenticated
        uses_new = core.proofs[1]["password"] == "the-new-password"
        assert uses_new

    def test_rotated_api_key(self, core: _FakeCore) -> None:
        """Should log in with the new token of a rotated API key."""
        client = core.connect(username=None, password=None, api_key="syk_first")
        client.auth.rotate_api_key()
        assert _send(client).auth.authenticated
        assert [p["key"] for p in core.proofs] == ["syk_first", "syk_rotated"]

    def test_sub_clients(self, core: _FakeCore) -> None:
        """Should refuse to pickle any sub-client."""
        client = core.connect()
        names = [n for n, v in vars(sy.Synnax).items() if isinstance(v, _Lazy)]
        assert "tasks" in names
        for name in [*names, "auth", "connectivity"]:
            with pytest.raises(_REFUSALS):
                pickle.dumps(getattr(client, name))
        with pytest.raises(_REFUSALS):
            pickle.dumps(client.auth.oidc)

    def test_tasks(self, core: _FakeCore) -> None:
        """Should refuse to pickle a task that holds connections, and a typed task
        around it. A task that a script built holds none."""
        payload = sy.task.Payload(key=uuid.uuid4(), name="t", type="t", config={})
        task = core.connect().tasks.sugar([payload])[0]
        typed = sy.http.ReadTask(name="t")
        assert pickle.loads(pickle.dumps(typed)).name == "t"
        typed.set_internal(task)
        for t in (task, typed):
            with pytest.raises(TypeError, match="Pass its key or name"):
                pickle.dumps(t)

    def test_close_before_use(self, core: _FakeCore) -> None:
        """Should not log in to close a client that was never used."""
        _send(core.connect()).close()
        assert len(core.proofs) == 1

    def test_failed_first_use(self, core: _FakeCore) -> None:
        """Should connect again on the next use after a login fails."""
        received = _send(core.connect())
        core.reject = True
        for _ in range(2):
            with pytest.raises(sy.AuthError, match="wrong password"):
                _ = received.auth
        core.reject = False
        assert received.auth.authenticated

    def test_collected(self, core: _FakeCore) -> None:
        """Should stop the polling thread when a task drops its client unclosed."""
        received = _send(core.connect())
        thread = received.connectivity._thread
        assert received.channels is not None
        ref = weakref.ref(received)
        del received
        gc.collect()
        assert ref() is None
        thread.join(timeout=5)
        assert not thread.is_alive()

    def test_resolved_options(
        self, core: _FakeCore, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should keep the options that came from the environment of the parent."""
        options = core.options()
        monkeypatch.setenv("SYNNAX_CLIENT_HOST", options["host"])
        monkeypatch.setenv("SYNNAX_CLIENT_PORT", str(options["port"]))
        monkeypatch.setenv("SYNNAX_CLIENT_API_KEY", "syk_parent")
        monkeypatch.setenv("SYNNAX_CLIENT_INSECURE", "true")
        client = sy.Synnax()
        monkeypatch.setenv("SYNNAX_CLIENT_HOST", "worker.invalid")
        monkeypatch.setenv("SYNNAX_CLIENT_PORT", "1")
        monkeypatch.setenv("SYNNAX_CLIENT_API_KEY", "syk_worker")
        monkeypatch.setenv("SYNNAX_CLIENT_INSECURE", "false")
        assert _send(client).auth.authenticated
        assert core.proofs[1] == core.proofs[0]

    def test_relative_ca_cert(
        self, core: _FakeCore, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should find a relative ca_cert from another working directory."""
        ca = trustme.CA()
        ca.cert_pem.write_to_path(str(tmp_path / "ca.crt"))
        ctx = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH)
        ctx.minimum_version = ssl.TLSVersion.TLSv1_2
        ca.issue_cert("127.0.0.1").configure_cert(ctx)
        core.socket = ctx.wrap_socket(core.socket, server_side=True)
        monkeypatch.chdir(tmp_path)
        client = core.connect(insecure=None, ca_cert="ca.crt")
        monkeypatch.chdir(tmp_path.parent)
        assert _send(client).auth.authenticated

    def test_instrumentation(self, core: _FakeCore) -> None:
        """Should name the argument that cannot go to another process."""
        client = core.connect(instrumentation=Instrumentation(key="parent"))
        with pytest.raises(TypeError, match="instrumentation argument") as e:
            pickle.dumps(client)
        assert _PASSWORD not in repr(e.value)

    def test_subclass(self, core: _FakeCore) -> None:
        """Should refuse a subclass, whose own state would be lost."""

        class Custom(sy.Synnax):
            pass

        options = {**core.options(), "username": "ada", "password": _PASSWORD}
        with pytest.raises(TypeError, match="cannot pickle Custom"):
            pickle.dumps(Custom(**options, insecure=True))

    def test_hides_password(self, core: _FakeCore) -> None:
        """Should not print the password of a client or of a received client."""
        client = core.connect()
        assert _PASSWORD not in f"{client!r} {_send(client)!r}"

    @pytest.mark.parametrize("reject", [True, False])
    def test_worker_cannot_connect(self, core: _FakeCore, reject: bool) -> None:
        """Should raise the error of the worker in the parent, not hang a Pool or break
        an executor."""
        client = core.connect()
        error: type[Exception] = sy.AuthError
        if reject:
            core.reject = True
        else:
            error = sy.Unreachable
            core.shutdown()
            core.server_close()
        ctx = multiprocessing.get_context("spawn")
        # Not apply_async: its result wakes get() before the result thread writes to
        # the pool's notifier, and on Windows that write can overlap the write of
        # Pool.__exit__. map_async writes first.
        with ctx.Pool(1) as pool, pytest.raises(error):
            pool.map_async(_check_client, [client]).get(_TIMEOUT)
        with (
            ProcessPoolExecutor(1, mp_context=ctx) as executor,
            pytest.raises(error),
        ):
            executor.submit(_check_client, client).result(_TIMEOUT)
