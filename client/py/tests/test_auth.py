#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import base64
import ipaddress
import json
import pathlib
import threading
import time
from collections.abc import Callable
from concurrent.futures import ThreadPoolExecutor
from typing import Any
from uuid import uuid4

import pytest
from pydantic import ValidationError

import freighter
import synnax as sy
from freighter import Context, Empty, Next
from freighter.mock import MockUnaryClient
from synnax.auth import oidc
from synnax.auth.apikey.client import _MethodsResponse
from synnax.auth.client import (
    _APIKeyRotateResponse,
    _SessionCreateRequest,
    _SessionCreateResponse,
)
from synnax.auth.oidc.client import (
    _LinkResponse,
    _RetrieveResponse as _LinksResponse,
)
from synnax.auth.oidc.invite.client import (
    _CreateResponse as _CreateInviteResponse,
    _RetrieveResponse as _InvitesResponse,
)
from synnax.auth.password import SetUsernamePayload
from synnax.auth.password.client import _SetResponse
from synnax.exceptions import create_registry
from synnax.util import DeleteRequest
from tests.loop import LoopResponse
from tests.proxy import Proxy
from tests.user import create_user, log_in
from x.codec import JSONCodec


def _sends(ctx: Context, endpoint: str) -> bool:
    """Reports whether ctx is a request to the endpoint. The HTTP transport ends each
    target with a slash.
    """
    return ctx.target.rstrip("/").endswith(endpoint)


@pytest.mark.auth
class TestClusterAuth:
    def test_invalid_credentials(self, login_info: tuple[str, int, str, str]) -> None:
        """
        Should raise an AuthError
        """
        host, port, username, _ = login_info
        with pytest.raises(sy.AuthError):
            sy.Synnax(
                host=host,
                port=port,
                username=username,
                password="wrong",
                insecure=True,
            )

    def test_no_password_provided(self, login_info: tuple[str, int, str, str]) -> None:
        """
        Should raise a ValidationError
        """
        host, port, username, _ = login_info
        with pytest.raises(ValidationError):
            sy.Synnax(
                host=host,
                port=port,
                username=username,
                insecure=True,
            )


@pytest.mark.auth
class TestAuthRetry:
    @pytest.fixture
    def auth_setup(self) -> MockUnaryClient:
        """Fixture that provides the mock clients and auth setup for retry tests."""
        # Setup mock login client with two successful login responses
        user_key = uuid4()
        res = _SessionCreateResponse(
            token="abc",
            session=sy.auth.Session(
                key=uuid4(),
                subject=sy.resource.ID(key=str(user_key), type="user"),
                credential=uuid4(),
                last_active=sy.Timestamp(0),
            ),
            user=sy.User(key=user_key, name="Synnax Labs", role=uuid4()),
        )
        mock_login_client = MockUnaryClient(
            responses=[res, res], response_errors=[None, None]
        )

        auth = sy.auth.Client(
            transport=mock_login_client,
            proof=sy.auth.PasswordProof(username="synnax", password="seldon"),
        )

        mock_client = MockUnaryClient(responses=[Empty(), Empty()])
        mock_client.use(auth.middleware())

        return mock_client

    @pytest.mark.parametrize(
        ("type_", "exc"),
        [
            ("sy.auth", sy.AuthError),
            ("sy.auth.invalid-credentials", sy.exceptions._InvalidCredentials),
            ("sy.auth.invalid_token", sy.InvalidToken),
            ("sy.auth.invalid_token.session_revoked", sy.SessionRevoked),
            ("sy.auth.invalid_token.password_changed", sy.PasswordChanged),
            ("sy.auth.expired_token", sy.ExpiredToken),
            ("sy.auth.access_denied", sy.AccessDenied),
            ("sy.auth.session_ended", sy.SessionEnded),
            ("sy.auth.user_disabled", sy.UserDisabled),
            ("sy.auth.busy", sy.Busy),
            ("sy.auth.repeated-username", sy.AuthError),
        ],
    )
    def test_decode(self, type_: str, exc: type[sy.AuthError]) -> None:
        """Should decode each auth error type the Core sends."""
        err = create_registry().decode(
            freighter.ExceptionPayload(type=type_, data="refused")
        )
        assert type(err) is exc
        assert str(err) == "refused"

    @pytest.mark.parametrize(
        "type_",
        ["sy.auth.invalid_token", "sy.auth.expired_token", "sy.auth.session_ended"],
    )
    def test_retry_on_decoded_token_error(
        self, auth_setup: MockUnaryClient, type_: str
    ) -> None:
        """Should re-authenticate and retry after a token error from the Core."""
        mock_client = auth_setup
        mock_client.response_errors = [
            create_registry().decode(
                freighter.ExceptionPayload(type=type_, data="refused")
            ),
            None,
        ]
        assert mock_client.send("", Empty(), Empty) == Empty()

    def test_stale_failure_keeps_newer_session(self) -> None:
        """Should keep a session logged in while a request on an older one fails."""
        session = sy.auth.Session(
            key=uuid4(),
            subject=sy.resource.ID(key=str(uuid4()), type="user"),
            credential=uuid4(),
            last_active=sy.Timestamp(0),
        )
        login = MockUnaryClient(
            responses=[
                _SessionCreateResponse(token=t, session=session) for t in ("abc", "def")
            ]
        )
        auth = sy.auth.Client(
            transport=login,
            proof=sy.auth.PasswordProof(username="synnax", password="seldon"),
        )
        mock_client = MockUnaryClient(responses=[Empty()])
        failed = False

        def relogin_then_end(ctx: Context, _next: Next) -> Context:
            nonlocal failed
            if failed:
                return _next(ctx)
            failed = True
            auth.authenticate()
            raise sy.SessionEnded("ended")

        mock_client.use(auth.middleware())
        mock_client.use(relogin_then_end)
        assert mock_client.send("", Empty(), Empty) == Empty()
        assert auth.token == "def"
        assert len(login.requests) == 2

    def test_busy_core_keeps_proof(self) -> None:
        """Should raise Busy without trying other passwords, and send the same proof
        on the next login.
        """
        session = sy.auth.Session(
            key=uuid4(),
            subject=sy.resource.ID(key=str(uuid4()), type="user"),
            credential=uuid4(),
            last_active=sy.Timestamp(0),
        )
        login = MockUnaryClient(
            responses=[_SessionCreateResponse(token="abc", session=session)],
            response_errors=[sy.Busy("too many password checks"), None],
        )
        proof = sy.auth.PasswordProof(username="synnax", password="seldon")
        auth = sy.auth.Client(transport=login, proof=proof)
        auth._on_unanswered("other", None)
        with pytest.raises(sy.Busy):
            auth.authenticate()
        assert not auth.authenticated
        auth.authenticate()
        assert auth.token == "abc"
        logins = [r for r in login.requests if isinstance(r, _SessionCreateRequest)]
        assert [r.proof for r in logins] == [proof, proof]

    def test_tries_each_unanswered_password(self) -> None:
        """Should log in with the first password that the Core accepts after it lost the
        answers to several changes, and start with that one on the next login.
        """
        auth, login = _unanswered_auth(sy.AuthError("no"), sy.AuthError("no"), None)
        auth.authenticate()
        auth.authenticate()
        assert _passwords(login) == ["first", "second", "third", "third"]

    def test_every_unanswered_password_refused(self) -> None:
        """Should raise the refusal of the stored password when the Core refuses the
        others too, and try them all again on the next login.
        """
        no = sy.AuthError("no")
        auth, login = _unanswered_auth(sy.AuthError("stored"), no, no, no, no, None)
        with pytest.raises(sy.AuthError, match="stored"):
            auth.authenticate()
        assert not auth.authenticated
        auth.authenticate()
        assert _passwords(login) == ["first", "second", "third"] * 2

    def test_busy_while_trying_unanswered_passwords(self) -> None:
        """Should raise Busy without trying the passwords after it, and keep them all
        for the next login.
        """
        no = sy.AuthError("no")
        auth, login = _unanswered_auth(no, sy.Busy("busy"), no, no, None)
        with pytest.raises(sy.Busy):
            auth.authenticate()
        auth.authenticate()
        assert _passwords(login) == ["first", "second", "first", "second", "third"]


def _unanswered_auth(
    *errors: Exception | None,
) -> tuple[sy.auth.Client, MockUnaryClient]:
    """Returns an auth client with the password "first" that lost the answers to
    changes to "second" and "third", and the transport its logins go through. Login i
    fails with errors[i], and the logins past the errors succeed.
    """
    auth, login = _rejecting_auth(10)
    login.response_errors = [*errors, *[None] * (10 - len(errors))]
    auth.proof = sy.auth.PasswordProof(username="synnax", password="first")
    for password in ("second", "third"):
        auth._on_unanswered(password, None)
    return auth, login


def _passwords(login: MockUnaryClient) -> list[str]:
    """Returns the password of each login that went through the transport."""
    return [
        r.proof.password
        for r in login.requests
        if isinstance(r, _SessionCreateRequest)
        and isinstance(r.proof, sy.auth.PasswordProof)
    ]


def _rejecting_auth(count: int) -> tuple[sy.auth.Client, MockUnaryClient]:
    """Returns an auth client that can log in count times, and the transport its
    logins go through.
    """
    session = sy.auth.Session(
        key=uuid4(),
        subject=sy.resource.ID(key=str(uuid4()), type="user"),
        credential=uuid4(),
        last_active=sy.Timestamp(0),
    )
    login = MockUnaryClient(
        responses=[_SessionCreateResponse(token="abc", session=session)] * count
    )
    auth = sy.auth.Client(
        transport=login,
        proof=sy.auth.PasswordProof(username="synnax", password="seldon"),
    )
    return auth, login


@pytest.mark.auth
@pytest.mark.parametrize(
    ("name", "sent"),
    [("", f"Python client {sy.__version__}"), ("Test bench", "Test bench")],
)
def test_login_names_the_client(name: str, sent: str) -> None:
    """Should send the name of the client, or the default without one."""
    _, login = _rejecting_auth(1)
    sy.auth.Client(
        transport=login,
        proof=sy.auth.PasswordProof(username="synnax", password="seldon"),
        name=name,
    ).authenticate()
    (request,) = login.requests
    assert isinstance(request, _SessionCreateRequest)
    assert request.client == sent


@pytest.mark.auth
class TestAuthRetryLimit:
    def test_sync_gives_up_when_every_session_is_rejected(self) -> None:
        """Should raise the token error after a bounded number of logins when the
        Core rejects every fresh session.
        """
        auth, login = _rejecting_auth(10)
        mock_client = MockUnaryClient(responses=[Empty()])

        def reject(_ctx: Context, _next: Next) -> Context:
            raise sy.InvalidToken("rejected")

        mock_client.use(auth.middleware())
        mock_client.use(reject)
        with pytest.raises(sy.InvalidToken):
            mock_client.send("/channel/retrieve", Empty(), Empty)
        assert len(login.requests) == 4

    @pytest.mark.asyncio
    async def test_async_gives_up_when_every_session_is_rejected(self) -> None:
        """Should raise the token error after a bounded number of logins when the
        Core rejects every fresh session on an async request.
        """
        auth, login = _rejecting_auth(10)

        async def reject(_ctx: Context) -> Context:
            raise sy.ExpiredToken("rejected")

        ctx = Context(protocol="mock", target="/frame/stream", role="client")
        with pytest.raises(sy.ExpiredToken):
            await auth.async_middleware()(ctx, reject)
        assert len(login.requests) == 4


def _failing_first(
    auth: sy.auth.Client, *errors: Exception
) -> tuple[MockUnaryClient, list[str]]:
    """Returns a transport whose first requests fail with errors, and the token of each
    request.
    """
    pending = list(errors)
    tokens: list[str] = []

    def fail(ctx: Context, _next: Next) -> Context:
        tokens.append(ctx.params["Authorization"])
        if pending:
            raise pending.pop(0)
        return _next(ctx)

    client = MockUnaryClient(responses=[Empty()])
    client.use(auth.middleware())
    client.use(fail)
    return client, tokens


@pytest.mark.auth
class TestAuthRevocation:
    """Tests for a session that a person ended."""

    REVOKED = (sy.SessionRevoked("ended"), sy.PasswordChanged("changed"))

    @pytest.mark.parametrize("err", REVOKED)
    def test_password_does_not_log_in_again(self, err: sy.AuthError) -> None:
        """Should fail each request until the caller logs in, with a password."""
        auth, login = _rejecting_auth(2)
        client, tokens = _failing_first(auth, err)
        for _ in range(2):
            with pytest.raises(type(err)):
                client.send("/channel/retrieve", Empty(), Empty)
        assert len(login.requests) == 1
        assert len(tokens) == 1
        auth.authenticate()
        assert client.send("/channel/retrieve", Empty(), Empty) == Empty()

    @pytest.mark.asyncio
    async def test_password_does_not_log_in_again_async(self) -> None:
        """Should fail each async request until the caller logs in."""
        auth, login = _rejecting_auth(2)

        async def reject(_ctx: Context) -> Context:
            raise sy.SessionRevoked("ended")

        for _ in range(2):
            ctx = Context(protocol="mock", target="/frame/stream", role="client")
            with pytest.raises(sy.SessionRevoked):
                await auth.async_middleware()(ctx, reject)
        assert len(login.requests) == 1

    @pytest.mark.parametrize("err", [*REVOKED, sy.SessionEnded("ended")])
    def test_api_key_logs_in_again(self, err: sy.AuthError) -> None:
        """Should log in again with an API key, which works until it is deleted."""
        auth, login = _rejecting_auth(2)
        auth.proof = sy.auth.APIKeyProof(key="syk_key")
        client, _ = _failing_first(auth, err)
        assert client.send("/channel/retrieve", Empty(), Empty) == Empty()
        assert len(login.requests) == 2

    def test_lost_password_change_logs_in_again(self) -> None:
        """Should try a password whose change got no answer after the Core ended the
        session for a password change.
        """
        auth, login = _rejecting_auth(2)
        login.response_errors = [None, sy.AuthError("wrong password"), None]
        auth._on_unanswered("other", None)
        client, _ = _failing_first(auth, sy.PasswordChanged("changed"))
        assert client.send("/channel/retrieve", Empty(), Empty) == Empty()
        assert len(login.requests) == 3

    @pytest.mark.parametrize(
        ("err", "logins"),
        [(sy.PasswordChanged("changed"), 3), (sy.SessionRevoked("ended"), 1)],
    )
    def test_lost_password_change_tries_once(
        self, err: sy.AuthError, logins: int
    ) -> None:
        """Should raise why the session ended, and not log in on each request, when no
        password works or a person ended the session.
        """
        auth, login = _rejecting_auth(5)
        login.response_errors = [None, *[sy.AuthError("wrong password")] * 4]
        auth._on_unanswered("other", None)
        client, _ = _failing_first(auth, err)
        for _ in range(2):
            with pytest.raises(type(err)):
                client.send("/channel/retrieve", Empty(), Empty)
        assert len(login.requests) == logins

    def test_ended_stream_asks_why(self) -> None:
        """Should ask with the same token why a stream ended."""
        auth, login = _rejecting_auth(2)
        client, tokens = _failing_first(
            auth, sy.SessionEnded("ended"), sy.SessionRevoked("ended")
        )
        with pytest.raises(sy.SessionRevoked):
            client.send("/channel/retrieve", Empty(), Empty)
        assert tokens == ["Bearer abc", "Bearer abc"]
        assert len(login.requests) == 1


def _slow_login(
    count: int, wait: Callable[[], None]
) -> tuple[sy.auth.Client, MockUnaryClient]:
    session = sy.auth.Session(
        key=uuid4(),
        subject=sy.resource.ID(key=str(uuid4()), type="user"),
        credential=uuid4(),
        last_active=sy.Timestamp(0),
    )
    login = MockUnaryClient(
        responses=[_SessionCreateResponse(token="abc", session=session)] * count
    )

    def slow(ctx: Context, _next: Next) -> Context:
        wait()
        return _next(ctx)

    login.use(slow)
    auth = sy.auth.Client(
        transport=login,
        proof=sy.auth.PasswordProof(username="synnax", password="seldon"),
    )
    return auth, login


class _LoginLock:
    """Calls on_held only when a caller finds the login lock held."""

    def __init__(self, lock: threading.RLock, on_held: Callable[[], None]) -> None:
        self._lock = lock
        self._on_held = on_held

    def locked(self) -> bool:
        """Reports whether another thread holds the lock."""
        if not self._lock.acquire(blocking=False):
            return True
        self._lock.release()
        return False

    def __enter__(self) -> None:
        if not self._lock.acquire(blocking=False):
            self._on_held()
            self._lock.acquire()

    def __exit__(self, *_: object) -> None:
        self._lock.release()


@pytest.mark.auth
class TestAuthRenewal:
    @pytest.mark.asyncio
    async def test_async_login_keeps_loop_running(self) -> None:
        """Should keep the event loop running while the async middleware logs in."""
        response = LoopResponse()
        auth, _ = _slow_login(1, response.request_and_wait)

        async def finish(ctx: Context) -> Context:
            return ctx

        ctx = Context(protocol="mock", target="/frame/stream", role="client")
        await auth.async_middleware()(ctx, finish)
        assert response.received
        assert ctx.params["Authorization"] == "Bearer abc"

    @pytest.mark.asyncio
    async def test_async_failure_during_login_keeps_loop_running(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should keep the event loop running when an async request fails while
        another thread logs in.
        """
        loop = asyncio.get_running_loop()
        started = asyncio.Event()
        response = LoopResponse()

        def hold_login() -> None:
            loop.call_soon_threadsafe(started.set)
            response.wait()

        auth, login = _slow_login(1, hold_login)
        lock = _LoginLock(auth._login_lock, response.request)
        monkeypatch.setattr(auth, "_login_lock", lock)
        auth.token = "old"
        auth.authenticated = True
        thread = threading.Thread(target=auth._log_in)

        async def expire_once(ctx: Context) -> Context:
            if thread.is_alive() or login.requests:
                return ctx
            auth.authenticated = False
            thread.start()
            await asyncio.wait_for(started.wait(), timeout=5)
            assert lock.locked()
            raise sy.ExpiredToken("expired")

        ctx = Context(protocol="mock", target="/frame/stream", role="client")
        await auth.async_middleware()(ctx, expire_once)
        thread.join()
        assert response.received
        assert len(login.requests) == 1
        assert ctx.params["Authorization"] == "Bearer abc"

    def test_concurrent_renewals_open_one_session(self) -> None:
        """Should log in once when several threads renew the token together."""
        auth, login = _slow_login(8, lambda: time.sleep(0.5))
        client = MockUnaryClient(responses=[Empty()] * 8)
        client.use(auth.middleware())
        threads = [
            threading.Thread(target=client.send, args=("", Empty(), Empty))
            for _ in range(8)
        ]
        for t in threads:
            t.start()
        for t in threads:
            t.join()
        assert len(login.requests) == 1

    def test_log_out_during_login(self, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should wait for a login in another thread, then end the session it opens."""
        started, waiting = threading.Event(), threading.Event()

        def hold_login() -> None:
            started.set()
            waiting.wait(5)

        auth, login = _slow_login(1, hold_login)
        login.responses.append(Empty())
        lock = _LoginLock(auth._login_lock, waiting.set)
        monkeypatch.setattr(auth, "_login_lock", lock)
        thread = threading.Thread(target=auth._log_in)
        thread.start()
        assert started.wait(5)
        auth.log_out()
        thread.join()
        assert not auth.authenticated
        assert len(login.requests) == 2

    def test_log_out_during_password_change(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should wait for a password change in another thread, then end the session
        that replaces the old one.
        """
        started, waiting = threading.Event(), threading.Event()

        def hold_change() -> None:
            # The login before the change runs at once.
            if auth.authenticated:
                started.set()
                waiting.wait(5)

        auth, transport = _slow_login(1, hold_change)
        auth._log_in()
        assert auth.session is not None
        replacement = auth.session.model_copy(update={"key": uuid4()})
        transport.responses.extend(
            [_SetResponse(token="def", session=replacement), Empty()]
        )
        lock = _LoginLock(auth._login_lock, waiting.set)
        monkeypatch.setattr(auth, "_login_lock", lock)
        thread = threading.Thread(target=auth.passwords.set, args=("the-new-password",))
        thread.start()
        assert started.wait(5)
        auth.log_out()
        thread.join()
        assert not auth.authenticated
        ended = transport.requests[-1]
        assert isinstance(ended, DeleteRequest)
        assert ended.keys == [replacement.key]


@pytest.mark.auth
class TestMethods:
    def test_retrieve_methods(self, fresh_client: sy.Synnax) -> None:
        """Should list the login methods the Core accepts."""
        assert sorted(fresh_client.auth.retrieve_methods()) == ["api_key", "password"]

    def test_retrieve_methods_logged_out(self, fresh_client: sy.Synnax) -> None:
        """Should list the methods after logout without logging in again."""
        fresh_client.auth.log_out()
        assert sorted(fresh_client.auth.retrieve_methods()) == ["api_key", "password"]
        assert not fresh_client.auth.authenticated

    def test_deprecated_logout(self, fresh_client: sy.Synnax) -> None:
        """Should log out and warn through the deprecated logout alias."""
        with pytest.warns(DeprecationWarning, match="Use log_out"):
            fresh_client.auth.logout()
        assert not fresh_client.auth.authenticated


@pytest.mark.auth
class TestSessions:
    def test_session_lifecycle(self, fresh_client: sy.Synnax) -> None:
        """Should open a session on login, renew it, list it, and end it on logout."""
        session = fresh_client.auth.session
        assert session is not None
        assert fresh_client.auth.subject is not None
        assert fresh_client.auth.subject.type == "user"
        assert fresh_client.auth.renew().key == session.key
        keys = [s.key for s in fresh_client.auth.sessions.retrieve()]
        assert session.key in keys
        fresh_client.auth.log_out()
        assert not fresh_client.auth.authenticated
        # The next request logs in again with a fresh session.
        keys = [s.key for s in fresh_client.auth.sessions.retrieve()]
        assert session.key not in keys
        assert fresh_client.auth.session is not None
        assert fresh_client.auth.session.key in keys

    def test_session_origin(self, fresh_client: sy.Synnax) -> None:
        """Should say when, from where, and with which client the session opened."""
        origin = fresh_client.auth.renew().origin
        assert origin is not None
        assert origin.client == f"Python client {sy.__version__}"
        # The address depends on the network between the client and the Core.
        assert str(ipaddress.ip_address(origin.address)) == origin.address
        assert origin.created > sy.Timestamp.now() - sy.TimeSpan.MINUTE

    def test_session_client_name(self, login_info: tuple[str, int, str, str]) -> None:
        """Should name the session as the caller asks."""
        host, port, username, password = login_info
        client = sy.Synnax(
            host=host,
            port=port,
            username=username,
            password=password,
            insecure=True,
            client_name="Test bench",
        )
        origin = client.auth.renew().origin
        assert origin is not None
        assert origin.client == "Test bench"
        client.close()

    def test_logout_after_session_ended(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should not open a new session when logging out of a session the Core
        already ended.
        """
        user_name = str(uuid4())
        create_user(fresh_client, user_name, "synnax-password", empty_role.key)
        ending = log_in(user_name, "synnax-password")
        other = log_in(user_name, "synnax-password")
        assert ending.auth.session is not None
        assert other.auth.session is not None
        other.auth.sessions.delete(ending.auth.session.key)
        ending.auth.log_out()
        assert not ending.auth.authenticated
        keys = [s.key for s in other.auth.sessions.retrieve()]
        assert keys == [other.auth.session.key]
        ending.close()
        other.close()

    def test_close_leaves_no_session(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should end the client's only session on close, so none stays open behind
        the connectivity thread.
        """
        user_name = str(uuid4())
        create_user(fresh_client, user_name, "synnax-password", empty_role.key)
        closing = log_in(user_name, "synnax-password")
        other = log_in(user_name, "synnax-password")
        assert other.auth.session is not None
        assert len(other.auth.sessions.retrieve()) == 2
        closing.close()
        assert not closing.connectivity._thread.is_alive()
        keys = [s.key for s in other.auth.sessions.retrieve()]
        assert keys == [other.auth.session.key]
        other.close()

    def test_close_stops_connectivity_when_unreachable(
        self, proxied_client: sy.Synnax, proxy: Proxy
    ) -> None:
        """Should close without error and stop the connectivity thread when logout
        cannot reach the Core.
        """
        proxy.close()
        proxied_client.close()
        assert not proxied_client.connectivity._thread.is_alive()

    def test_close_when_logout_times_out(
        self, proxied_client: sy.Synnax, proxy: Proxy
    ) -> None:
        """Should close without error when logout gets no response in time."""
        assert proxy.blackhole() > 0
        proxied_client.close()


@pytest.mark.auth
class TestAPIKeys:
    def test_key_and_password(self, login_info: tuple[str, int, str, str]) -> None:
        """Should reject an API key given with a username and password."""
        host, port, username, password = login_info
        with pytest.raises(
            sy.ValidationError,
            match="give either an API key or a username and password, not both",
        ):
            sy.Synnax(
                host=host,
                port=port,
                username=username,
                password=password,
                api_key="syk_key",
                insecure=True,
            )

    def test_lifecycle(
        self,
        login_info: tuple[str, int, str, str],
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should create a key, log in with it, list it, and delete it."""
        host, port, _, _ = login_info
        new_username = str(uuid4())
        create_user(fresh_client, new_username, "synnax-password", empty_role.key)
        owner = log_in(new_username, "synnax-password")
        token, key = owner.auth.api_keys.create("script")
        assert token.startswith("syk_")
        assert key.name == "script"
        assert key.subject == owner.auth.subject
        assert key.created_by == owner.auth.subject
        assert key.rotated == key.created
        assert key.last_used is None
        keyed = sy.Synnax(host=host, port=port, api_key=token, insecure=True)
        assert keyed.auth.subject == owner.auth.subject
        assert keyed.auth.session is not None
        assert keyed.auth.session.credential == key.key
        [used] = owner.auth.api_keys.retrieve()
        assert used.key == key.key
        assert used.last_used is not None
        assert used.last_used >= key.created
        owner.auth.api_keys.delete(key.key)
        assert owner.auth.api_keys.retrieve() == []
        keyed.close()
        owner.close()

    def test_deleted_key(
        self, login_info: tuple[str, int, str, str], fresh_client: sy.Synnax
    ) -> None:
        """Should fail the next request of a client whose key was deleted."""
        host, port, _, _ = login_info
        token, key = fresh_client.auth.api_keys.create("deleted")
        keyed = sy.Synnax(host=host, port=port, api_key=token, insecure=True)
        fresh_client.auth.api_keys.delete(key.key)
        with pytest.raises(sy.AuthError):
            keyed.auth.sessions.retrieve()
        keyed.close()

    def test_key_expiry(self, fresh_client: sy.Synnax) -> None:
        """Should store a key's expiry and refuse an expiry in the past."""
        _, never = fresh_client.auth.api_keys.create("never")
        assert never.expires == sy.Timestamp.MAX
        at = sy.Timestamp.now() + sy.TimeSpan.DAY
        _, fixed = fresh_client.auth.api_keys.create("at", expiry=at)
        assert fixed.expires == at
        _, day = fresh_client.auth.api_keys.create("day", expiry=sy.TimeSpan.DAY)
        assert day.expires == day.created + sy.TimeSpan.DAY
        with pytest.raises(
            sy.ValidationError, match=r"expiry\.value: must be in the future"
        ):
            fresh_client.auth.api_keys.create(
                "past",
                expiry=sy.auth.apikey.AtExpiry(
                    value=sy.Timestamp.now() - sy.TimeSpan.DAY
                ),
            )
        fresh_client.auth.api_keys.delete(never.key, fixed.key, day.key)

    def test_retrieve_max_lifetime_none(self, fresh_client: sy.Synnax) -> None:
        """Should return None when the Core sets no lifetime limit."""
        assert fresh_client.auth.api_keys.retrieve_max_lifetime() is None

    def test_retrieve_max_lifetime(self) -> None:
        """Should return the lifetime limit that the Core sets."""
        res = _MethodsResponse(api_key_max_lifetime=sy.TimeSpan.DAY)
        keys = sy.auth.apikey.Client(MockUnaryClient(responses=[res]))
        assert keys.retrieve_max_lifetime() == sy.TimeSpan.DAY

    def test_rotate(self, login_info: tuple[str, int, str, str]) -> None:
        """Should give the key a new secret, and keep the session and the lifetime."""
        host, port, username, password = login_info
        admin = log_in(username, password)
        lifetime = sy.TimeSpan.DAY * 30
        token, key = admin.auth.api_keys.create(
            "rotated", expiry=sy.auth.apikey.LifetimeExpiry(value=lifetime)
        )
        keyed = sy.Synnax(host=host, port=port, api_key=token, insecure=True)
        keyed.auth.sessions.retrieve()
        assert keyed.auth.session is not None
        session = keyed.auth.session.key
        new_token, new_key = keyed.auth.rotate_api_key()
        assert new_key.key == key.key
        assert new_token != token
        assert keyed.auth.proof == sy.auth.APIKeyProof(key=new_token)
        new_token, new_key = keyed.auth.rotate_api_key()
        assert new_key.name == "rotated"
        assert new_key.subject == key.subject
        assert new_key.created == key.created
        assert new_key.expires == new_key.rotated + lifetime
        keyed.auth.sessions.retrieve()
        assert keyed.auth.session is not None
        assert keyed.auth.session.key == session
        sy.Synnax(host=host, port=port, api_key=new_token, insecure=True).close()
        admin.auth.api_keys.delete(new_key.key)
        keyed.close()
        admin.close()

    def test_rotate_twice(self, login_info: tuple[str, int, str, str]) -> None:
        """Should keep the token that the second rotation was sent with, and refuse the
        first token.
        """
        host, port, username, password = login_info
        admin = log_in(username, password)
        first, _ = admin.auth.api_keys.create("rotated twice")
        keyed = sy.Synnax(host=host, port=port, api_key=first, insecure=True)
        second, _ = keyed.auth.rotate_api_key()
        third, key = keyed.auth.rotate_api_key()
        with pytest.raises(sy.AuthError):
            sy.Synnax(host=host, port=port, api_key=first, insecure=True)
        sy.Synnax(host=host, port=port, api_key=second, insecure=True).close()
        sy.Synnax(host=host, port=port, api_key=third, insecure=True).close()
        admin.auth.api_keys.delete(key.key)
        keyed.close()
        admin.close()

    def test_rotate_password_session(
        self, login_info: tuple[str, int, str, str]
    ) -> None:
        """Should refuse to rotate when the client logged in with a password."""
        _, _, username, password = login_info
        admin = log_in(username, password)
        with pytest.raises(
            sy.ValidationError, match="the session did not log in with an API key"
        ):
            admin.auth.rotate_api_key()
        admin.close()

    def test_rotated_key_after_lost_password_change(self) -> None:
        """Should log in with only the rotated key after the answer to a password
        change is lost.
        """
        subject = sy.resource.ID(key=str(uuid4()), type="user")
        key = sy.auth.apikey.APIKey(
            subject=subject,
            name="rotated",
            created=sy.Timestamp(0),
            rotated=sy.Timestamp(0),
            expires=sy.Timestamp.MAX,
        )
        transport = MockUnaryClient(
            responses=[_APIKeyRotateResponse(token="second", key=key), Empty()],
            response_errors=[
                None,
                sy.Unreachable(message="answer lost"),
                sy.AuthError("refused"),
            ],
        )
        auth = sy.auth.Client(
            transport=transport, proof=sy.auth.APIKeyProof(key="first")
        )
        auth.rotate_api_key()
        with pytest.raises(sy.Unreachable, match="answer lost"):
            auth.passwords.set("the-new-password", current_password="the-old-password")
        with pytest.raises(sy.AuthError, match="refused"):
            auth.authenticate()
        logins = [r for r in transport.requests if isinstance(r, _SessionCreateRequest)]
        assert [r.proof for r in logins] == [sy.auth.APIKeyProof(key="second")]

    def test_wrong_key(self, login_info: tuple[str, int, str, str]) -> None:
        """Should reject a key the Core never issued."""
        host, port, _, _ = login_info
        with pytest.raises(sy.AuthError):
            sy.Synnax(
                host=host, port=port, api_key=f"syk_{uuid4()}secret", insecure=True
            )


@pytest.mark.auth
class TestAPIKeyID:
    def test_returns_the_record_key(self) -> None:
        """Should return the key of the record that the token names."""
        key = uuid4()
        body = base64.urlsafe_b64encode(key.bytes + bytes(32)).decode().rstrip("=")
        assert sy.auth.api_key_id(f"syk_{body}") == key

    @pytest.mark.parametrize("length", [47, 49])
    def test_refuses_another_length(self, length: int) -> None:
        """Should refuse a token one byte shorter or longer than an API key."""
        body = base64.urlsafe_b64encode(bytes(length)).decode().rstrip("=")
        with pytest.raises(sy.InvalidToken, match="malformed API key"):
            sy.auth.api_key_id(f"syk_{body}")

    @pytest.mark.parametrize(
        ("token", "message"),
        [
            pytest.param("sys_token", "not an API key", id="another prefix"),
            pytest.param("syk_a", "malformed API key", id="not base64"),
        ],
    )
    def test_refuses(self, token: str, message: str) -> None:
        """Should refuse a token that is not an API key."""
        with pytest.raises(sy.InvalidToken, match=message):
            sy.auth.api_key_id(token)


@pytest.mark.auth
class TestPasswords:
    def test_create_existing(self, fresh_client: sy.Synnax) -> None:
        """Should refuse a first password for a user that already has one."""
        with pytest.raises(sy.AuthError):
            fresh_client.auth.passwords.create(str(uuid4()), "synnax-password")

    def test_create_for_new_user(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should let an owner give a new user its first password, and let a client
        log in with it.
        """
        user = fresh_client.users.create(name="First Password", role=empty_role.key)
        new_username = str(uuid4())
        fresh_client.auth.passwords.create(
            new_username, "the-first-password", subject=sy.user.resource_id(user.key)
        )
        client = log_in(new_username, "the-first-password")
        assert client.auth.subject == sy.user.resource_id(user.key)
        client.close()

    def test_create_repeated_username(
        self,
        login_info: tuple[str, int, str, str],
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should refuse a username another user holds."""
        _, _, username, _ = login_info
        user = fresh_client.users.create(name="Repeated Username", role=empty_role.key)
        with pytest.raises(sy.AuthError):
            fresh_client.auth.passwords.create(
                username, "synnax-password", subject=sy.user.resource_id(user.key)
            )

    def test_set_for_another_user(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should let an owner set another user's password, and keep its own session."""
        new_username = str(uuid4())
        user = create_user(
            fresh_client, new_username, "the-old-password", empty_role.key
        )
        before = fresh_client.auth.session
        assert before is not None
        fresh_client.auth.passwords.set(
            "the-new-password", subject=sy.user.resource_id(user.key)
        )
        assert fresh_client.auth.renew().key == before.key
        log_in(new_username, "the-new-password").close()
        with pytest.raises(sy.AuthError):
            log_in(new_username, "the-old-password")

    def test_reset_credentials(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should replace the password, delete the API key, and end the session of
        another user.
        """
        username = str(uuid4())
        user = create_user(fresh_client, username, "the-old-password", empty_role.key)
        subject = sy.user.resource_id(user.key)
        fresh_client.auth.api_keys.create("script", subject=subject)
        client = log_in(username, "the-old-password")
        fresh_client.auth.reset_credentials(user.key, "the-new-password")
        assert fresh_client.auth.api_keys.retrieve([subject]) == []
        assert fresh_client.auth.sessions.retrieve([subject]) == []
        with pytest.raises(sy.AuthError):
            client.auth.renew()
        with pytest.raises(sy.AuthError):
            log_in(username, "the-old-password")
        log_in(username, "the-new-password").close()

    def test_set_own(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should switch to a new session when setting its own password, and log in
        again with the new password.
        """
        new_username = str(uuid4())
        create_user(fresh_client, new_username, "the-old-password", empty_role.key)
        client = log_in(new_username, "the-old-password")
        old = client.auth.session
        assert old is not None
        client.auth.passwords.set(
            "the-new-password", current_password="the-old-password"
        )
        replacement = client.auth.session
        assert replacement is not None
        assert replacement.key != old.key
        assert [s.key for s in client.auth.sessions.retrieve()] == [replacement.key]
        client.auth.log_out()
        reopened = client.auth.sessions.retrieve()
        assert replacement.key not in [s.key for s in reopened]
        client.close()

    def test_set_own_with_rotated_key(
        self,
        login_info: tuple[str, int, str, str],
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should keep the session and the rotated key of a client that logged in with
        an API key.
        """
        host, port, _, _ = login_info
        new_username = str(uuid4())
        user = create_user(
            fresh_client, new_username, "the-old-password", empty_role.key
        )
        token, _ = fresh_client.auth.api_keys.create(
            "rotated", subject=sy.user.resource_id(user.key)
        )
        client = sy.Synnax(host=host, port=port, api_key=token, insecure=True)
        client.auth.rotate_api_key()
        proof, before = client.auth.proof, client.auth.session
        assert before is not None
        client.auth.passwords.set(
            "the-new-password", current_password="the-old-password"
        )
        assert client.auth.renew().key == before.key
        client.auth.log_out()
        assert client.auth.sessions.retrieve() != []
        assert client.auth.proof == proof
        log_in(new_username, "the-new-password").close()
        client.close()

    @pytest.mark.parametrize(
        ("current", "error"),
        [(None, sy.ValidationError), ("wrong", sy.AuthError)],
    )
    def test_set_own_without_proof(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
        current: str | None,
        error: type[Exception],
    ) -> None:
        """Should refuse a wrong or missing current password, and keep the session."""
        new_username = str(uuid4())
        create_user(fresh_client, new_username, "the-old-password", empty_role.key)
        client = log_in(new_username, "the-old-password")
        before = client.auth.session
        assert before is not None
        with pytest.raises(error):
            client.auth.passwords.set("the-new-password", current_password=current)
        assert client.auth.renew().key == before.key
        client.close()

    def test_set_denied(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should refuse a caller that may not update the user."""
        new_username = str(uuid4())
        create_user(fresh_client, new_username, "the-old-password", empty_role.key)
        client = log_in(new_username, "the-old-password")
        owner = fresh_client.auth.subject
        assert owner is not None
        with pytest.raises(sy.AccessDenied):
            client.auth.passwords.set("the-new-password", subject=owner)
        client.close()

    def test_set_without_password(
        self, fresh_client: sy.Synnax, empty_role: sy.Role
    ) -> None:
        """Should refuse to set the password of a user that has none."""
        user = fresh_client.users.create(name="No Password", role=empty_role.key)
        with pytest.raises(sy.NotFoundError):
            fresh_client.auth.passwords.set(
                "the-new-password", subject=sy.user.resource_id(user.key)
            )

    @pytest.mark.parametrize(
        ("password", "limit"),
        [
            ("", "at least 15 characters"),
            ("fourteen chars", "at least 15 characters"),
            ("a" * 257, "at most 256 characters"),
        ],
    )
    def test_outside_limits(
        self, fresh_client: sy.Synnax, password: str, limit: str
    ) -> None:
        """Should refuse a password outside the limits and never show it."""
        passwords = fresh_client.auth.passwords
        with pytest.raises(ValidationError, match=limit) as set_error:
            passwords.set(password, current_password="p")
        with pytest.raises(ValidationError, match=limit) as create_error:
            passwords.create(str(uuid4()), password)
        for e in (set_error, create_error):
            assert password == "" or password not in str(e.value)
        # a refused password must not become the one that the client logs in with
        fresh_client.auth.sessions.retrieve()

    def test_common(self, fresh_client: sy.Synnax, empty_role: sy.Role) -> None:
        """Should refuse a common password and name its field."""
        new_username = str(uuid4())
        user = create_user(
            fresh_client, new_username, "the-old-password", empty_role.key
        )
        with pytest.raises(sy.ValidationError, match="password: is too common"):
            fresh_client.auth.passwords.set(
                "ManchesterUnited", subject=sy.user.resource_id(user.key)
            )
        log_in(new_username, "the-old-password").close()

    def test_set_own_while_another_request_runs(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should let a request that started in the old session, and that the password
        change ended, go on in the new session.
        """
        new_username = str(uuid4())
        create_user(fresh_client, new_username, "the-old-password", empty_role.key)
        client = log_in(new_username, "the-old-password")
        started, changed, rejected = (threading.Event() for _ in range(3))

        def gate(ctx: Context, _next: Next) -> Context:
            if _sends(ctx, "/auth/password/set"):
                ctx = _next(ctx)
                changed.set()
                # The client holds the answer until the Core rejects the other request.
                assert rejected.wait(5)
                return ctx
            if _sends(ctx, "/auth/session/retrieve") and not started.is_set():
                started.set()
                assert changed.wait(5)
                try:
                    return _next(ctx)
                except sy.AuthError:
                    rejected.set()
                    raise
            return _next(ctx)

        client._transport.use(gate)
        with ThreadPoolExecutor(max_workers=1) as pool:
            retrieve = pool.submit(client.auth.sessions.retrieve)
            assert started.wait(5)
            client.auth.passwords.set(
                "the-new-password", current_password="the-old-password"
            )
            sessions = retrieve.result()
        assert client.auth.session is not None
        assert [s.key for s in sessions] == [client.auth.session.key]
        client.close()

    def test_set_own_answer_lost(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should raise the transport error, then log in with the new password when the
        Core set it.
        """
        new_username = str(uuid4())
        create_user(fresh_client, new_username, "the-old-password", empty_role.key)
        client = log_in(new_username, "the-old-password")

        def lose_answer(ctx: Context, _next: Next) -> Context:
            res = _next(ctx)
            if _sends(ctx, "/auth/password/set"):
                raise sy.Unreachable(message="answer lost")
            return res

        client._transport.use(lose_answer)
        with pytest.raises(sy.Unreachable, match="answer lost"):
            client.auth.passwords.set(
                "the-new-password", current_password="the-old-password"
            )
        assert client.auth.sessions.retrieve() != []
        client.auth.log_out()
        assert client.auth.sessions.retrieve() != []
        client.close()

    def test_set_own_request_lost(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should raise the transport error, keep logging in with the old password when
        the Core did not set the new one, and change over if the Core sets it later.
        """
        new_username = str(uuid4())
        user = create_user(
            fresh_client, new_username, "the-old-password", empty_role.key
        )
        client = log_in(new_username, "the-old-password")
        before = client.auth.session
        assert before is not None

        def lose_request(ctx: Context, _next: Next) -> Context:
            if _sends(ctx, "/auth/password/set"):
                raise sy.Unreachable(message="request lost")
            return _next(ctx)

        client._transport.use(lose_request)
        with pytest.raises(sy.Unreachable, match="request lost"):
            client.auth.passwords.set(
                "the-new-password", current_password="the-old-password"
            )
        assert client.auth.renew().key == before.key
        client.auth.log_out()
        assert client.auth.sessions.retrieve() != []
        fresh_client.auth.passwords.set(
            "the-new-password", subject=sy.user.resource_id(user.key)
        )
        assert client.auth.sessions.retrieve() != []
        client.close()

    def test_retrieve_own(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should retrieve the caller's own password by default."""
        new_username = str(uuid4())
        user = create_user(
            fresh_client, new_username, "synnax-password", empty_role.key
        )
        client = log_in(new_username, "synnax-password")
        [p] = client.auth.passwords.retrieve()
        assert (p.subject, p.username) == (sy.user.resource_id(user.key), new_username)
        client.close()

    def test_retrieve_by_username(
        self, fresh_client: sy.Synnax, empty_role: sy.Role
    ) -> None:
        """Should retrieve a password by its username and ignore unknown ones."""
        new_username = str(uuid4())
        user = create_user(
            fresh_client, new_username, "synnax-password", empty_role.key
        )
        res = fresh_client.auth.passwords.retrieve(
            usernames=[new_username, str(uuid4())]
        )
        assert [(p.subject, p.username) for p in res] == [
            (sy.user.resource_id(user.key), new_username)
        ]

    def test_retrieve_by_subject(
        self, fresh_client: sy.Synnax, empty_role: sy.Role
    ) -> None:
        """Should retrieve a password by its subject."""
        new_username = str(uuid4())
        user = create_user(
            fresh_client, new_username, "synnax-password", empty_role.key
        )
        res = fresh_client.auth.passwords.retrieve(
            subjects=[sy.user.resource_id(user.key)]
        )
        assert [(p.subject, p.username) for p in res] == [
            (sy.user.resource_id(user.key), new_username)
        ]


_USERNAMES = json.loads(
    (
        pathlib.Path(__file__).parents[3] / "core/testdata/username/names.json"
    ).read_text()
)
"""The names that the Go and TypeScript specs share."""


class TestUsername:
    @pytest.mark.parametrize("username", _USERNAMES["accepted"])
    def test_accepted(self, username: str) -> None:
        """Should accept a name that the Core accepts."""
        SetUsernamePayload(username=username)

    @pytest.mark.parametrize("username", _USERNAMES["refused"])
    def test_refused(self, username: str) -> None:
        """Should refuse a space, a control character, or an invisible character."""
        with pytest.raises(ValidationError):
            SetUsernamePayload(username=username)

    def test_valid(self) -> None:
        """Should accept 64 characters with one outside the BMP."""
        SetUsernamePayload(username="\U00020000" + "a" * 63)

    @pytest.mark.parametrize(
        "username",
        ["a" * 65, ""],
    )
    def test_invalid(self, username: str) -> None:
        """Should refuse a username that breaks the rule."""
        with pytest.raises(ValidationError):
            SetUsernamePayload(username=username)


_PROVIDER = "https://accounts.example.com"
_CREDENTIALS = sy.auth.OIDCCredentials(
    provider="idp",
    code="code",
    verifier="verifier",
    redirect_uri="http://127.0.0.1:4242/callback",
)


def _sent(transport: MockUnaryClient) -> Any:
    """Returns the one request sent through the transport, as it goes on the wire."""
    [req] = transport.requests
    return json.loads(JSONCodec().encode(req))


@pytest.mark.auth
class TestOIDC:
    def test_retrieve_none(self, fresh_client: sy.Synnax, empty_role: sy.Role) -> None:
        """Should list no links for a user without one."""
        user = create_user(
            fresh_client, str(uuid4()), "synnax-password", empty_role.key
        )
        assert fresh_client.auth.oidc.retrieve() == []
        subjects = [sy.user.resource_id(user.key)]
        assert fresh_client.auth.oidc.retrieve(subjects) == []

    def test_link(self) -> None:
        """Should send the credentials and return the new link."""
        link = oidc.Link(
            user=uuid4(), issuer=_PROVIDER, account="1234", label="hari@example.com"
        )
        transport = MockUnaryClient(responses=[_LinkResponse(link=link)])
        assert oidc.Client(transport).link(_CREDENTIALS) == link
        assert _sent(transport) == {
            "credentials": {
                "provider": "idp",
                "code": "code",
                "verifier": "verifier",
                "redirect_uri": "http://127.0.0.1:4242/callback",
            }
        }

    def test_link_refused(self, fresh_client: sy.Synnax) -> None:
        """Should refuse a link while the Core accepts no provider."""
        with pytest.raises(sy.ValidationError, match="method oidc is not accepted"):
            fresh_client.auth.oidc.link(_CREDENTIALS)

    def test_retrieve(self) -> None:
        """Should return the links the Core lists."""
        link = oidc.Link(
            user=uuid4(), issuer=_PROVIDER, account="1234", label="hari@example.com"
        )
        transport = MockUnaryClient(responses=[_LinksResponse(links=[link])])
        subject = sy.user.resource_id(link.user)
        assert oidc.Client(transport).retrieve([subject]) == [link]
        assert _sent(transport) == {
            "subjects": [{"type": "user", "key": str(link.user)}]
        }

    def test_unlink(self) -> None:
        """Should send the keys of the links to remove."""
        transport = MockUnaryClient(responses=[Empty()])
        keys = [uuid4(), uuid4()]
        oidc.Client(transport).unlink(*keys)
        assert _sent(transport) == {"keys": [str(k) for k in keys]}

    def test_unlink_unknown(self, fresh_client: sy.Synnax) -> None:
        """Should ignore unknown keys."""
        fresh_client.auth.oidc.unlink(uuid4())


@pytest.mark.auth
class TestInvites:
    def test_create(self) -> None:
        """Should return the token and the invite."""
        invite = oidc.invite.Invite(user=uuid4(), expiry=sy.Timestamp.now())
        transport = MockUnaryClient(
            responses=[_CreateInviteResponse(token="syi_test", invite=invite)]
        )
        res = oidc.Client(transport).invites.create(invite.user)
        assert res == ("syi_test", invite)
        assert _sent(transport) == {"user": str(invite.user)}

    def test_lifecycle(self, fresh_client: sy.Synnax, empty_role: sy.Role) -> None:
        """Should invite a user with no password, list the invite, and revoke it."""
        invites = fresh_client.auth.oidc.invites
        user = fresh_client.users.create(name="Invited", role=empty_role.key)
        subjects = [sy.user.resource_id(user.key)]
        token, invite = invites.create(user.key)
        # A failed comparison would print the token.
        has_prefix = token.startswith("syi_")
        assert has_prefix
        assert invite.user == user.key
        assert invites.retrieve(subjects) == [invite]
        invites.delete(invite.key)
        assert invites.retrieve(subjects) == []

    def test_create_refused(self, fresh_client: sy.Synnax, empty_role: sy.Role) -> None:
        """Should refuse an invite that no login the Core accepts could redeem."""
        user = create_user(
            fresh_client, str(uuid4()), "synnax-password", empty_role.key
        )
        with pytest.raises(
            sy.ValidationError,
            match="already has a password, and the Core accepts no other login",
        ):
            fresh_client.auth.oidc.invites.create(user.key)

    def test_retrieve_denied(
        self,
        fresh_client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should refuse to list the links and invites of another user."""
        new_username = str(uuid4())
        create_user(fresh_client, new_username, "synnax-password", empty_role.key)
        client = log_in(new_username, "synnax-password")
        owner = fresh_client.auth.subject
        assert owner is not None
        with pytest.raises(sy.AccessDenied):
            client.auth.oidc.invites.retrieve([owner])
        with pytest.raises(sy.AccessDenied):
            client.auth.oidc.retrieve([owner])
        client.close()

    def test_retrieve_none(self, fresh_client: sy.Synnax) -> None:
        """Should list no invites for a user without one."""
        assert fresh_client.auth.oidc.invites.retrieve() == []

    def test_retrieve(self) -> None:
        """Should return the invites the Core lists."""
        invite = oidc.invite.Invite(user=uuid4(), expiry=sy.Timestamp.now())
        transport = MockUnaryClient(responses=[_InvitesResponse(invites=[invite])])
        subject = sy.user.resource_id(invite.user)
        assert oidc.Client(transport).invites.retrieve([subject]) == [invite]
        assert _sent(transport) == {
            "subjects": [{"type": "user", "key": str(invite.user)}]
        }

    def test_delete(self) -> None:
        """Should send the keys of the invites to revoke."""
        transport = MockUnaryClient(responses=[Empty()])
        keys = [uuid4(), uuid4()]
        oidc.Client(transport).invites.delete(*keys)
        assert _sent(transport) == {"keys": [str(k) for k in keys]}

    def test_delete_unknown(self, fresh_client: sy.Synnax) -> None:
        """Should ignore unknown keys."""
        fresh_client.auth.oidc.invites.delete(uuid4())
