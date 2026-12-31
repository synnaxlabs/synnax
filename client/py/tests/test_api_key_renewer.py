#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import logging
import pickle
import queue
from collections.abc import Callable, Iterator
from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from freighter.mock import MockUnaryClient
from synnax.auth.apikey.client import _RetrieveResponse
from synnax.auth.client import _APIKeyRotateResponse
from synnax.exceptions import Busy
from tests.conftest import HOST, PORT

_TIMEOUT = 30
_FAST: dict[str, Any] = {
    "retry_base_interval": sy.TimeSpan.MILLISECOND,
    "retry_max_interval": sy.TimeSpan.MILLISECOND * 4,
}

CreateKey = Callable[[sy.TimeSpan], tuple[str, sy.auth.apikey.APIKey]]


@pytest.fixture
def create_key(client: sy.Synnax) -> Iterator[CreateKey]:
    """Creates API keys with a lifetime, and deletes them after the spec."""
    keys: list[sy.auth.apikey.Key] = []

    def create(lifetime: sy.TimeSpan) -> tuple[str, sy.auth.apikey.APIKey]:
        token, key = client.auth.api_keys.create("renewed", expiry=lifetime)
        keys.append(key.key)
        return token, key

    yield create
    client.auth.api_keys.delete(*keys)


def _connect(token: str, **kwargs: Any) -> sy.Synnax:
    return sy.Synnax(host=HOST, port=PORT, api_key=token, insecure=True, **kwargs)


def _join(renewer: sy.auth.APIKeyRenewer) -> None:
    """Waits until the renewer ends on its own."""
    assert renewer._thread is not None
    renewer._thread.join(_TIMEOUT)
    assert not renewer._thread.is_alive()


def _own_renewer(client: sy.Synnax) -> sy.auth.APIKeyRenewer:
    """Returns the renewer that an open client stops when it closes."""
    finalizer = client._finalizer.peek()
    assert finalizer is not None
    renewer = finalizer[2][0]
    assert isinstance(renewer, sy.auth.APIKeyRenewer)
    return renewer


@pytest.mark.auth
class TestAPIKeyRenewer:
    """Renewal against a live Core."""

    def test_stream_outlives_first_expiry(
        self, client: sy.Synnax, create_key: CreateKey, virtual_channel: sy.Channel
    ) -> None:
        """Should keep an open stream past the first expiry of the key, wait out half of
        each new lifetime, and save a token that logs in.
        """
        lifetime = sy.TimeSpan.SECOND * 4
        token, key = create_key(lifetime)
        saves: list[tuple[sy.Timestamp, str]] = []
        name = virtual_channel.name
        keyed = _connect(
            token,
            save_api_key=lambda new: saves.append((sy.Timestamp.now(), new)),
            api_key_renew_lead=0.5,
        )
        with (
            keyed.open_streamer(name) as streamer,
            client.open_writer(sy.Timestamp.now(), name) as writer,
        ):
            sent = 0.0
            while len(saves) < 3 or sy.Timestamp.now() < key.expires:
                sent += 1
                writer.write(name, [sent])
                frame = streamer.read(timeout=_TIMEOUT)
                assert frame is not None
                assert frame[name][-1] == sent
        keyed.close()
        assert saves[2][0] - saves[0][0] > lifetime * 0.75
        _connect(saves[-1][1]).close()

    def test_failed_save(self, create_key: CreateKey) -> None:
        """Should keep the old token in use while the save fails, and save again."""
        token, _ = create_key(sy.TimeSpan.SECOND * 20)
        keyed = _connect(token)
        used: list[sy.auth.Proof] = []
        saved: queue.Queue[str] = queue.Queue()

        def save(new: str) -> None:
            used.append(keyed.auth.proof)
            if len(used) < 3:
                # The error of a request that the save sends must not end the renewal.
                raise [OSError("disk full"), sy.AuthError("refused")][len(used) - 1]
            saved.put(new)

        renewer = sy.auth.APIKeyRenewer(keyed.auth, save=save, renew_lead=0.99, **_FAST)
        renewer.start()
        new = saved.get(timeout=_TIMEOUT)
        renewer.stop()
        assert used[:3] == [sy.auth.APIKeyProof(key=token)] * 3
        # The key can be due again before the stop.
        while not saved.empty():
            new = saved.get()
        assert keyed.auth.proof == sy.auth.APIKeyProof(key=new)
        keyed.close()

    def test_stop_during_failed_save(self, create_key: CreateKey) -> None:
        """Should stop between two tries of a save, with the old token in use."""
        token, _ = create_key(sy.TimeSpan.SECOND * 20)
        keyed = _connect(token)
        tried: queue.Queue[str] = queue.Queue()

        def save(new: str) -> None:
            tried.put(new)
            raise OSError("disk full")

        renewer = sy.auth.APIKeyRenewer(keyed.auth, save=save, renew_lead=0.99)
        renewer.start()
        tried.get(timeout=_TIMEOUT)
        renewer.stop()
        assert keyed.auth.proof == sy.auth.APIKeyProof(key=token)
        keyed.close()
        _connect(token).close()

    def test_warns_without_save(
        self, create_key: CreateKey, caplog: pytest.LogCaptureFixture
    ) -> None:
        """Should warn before the expiry and keep the token when nothing saves it."""
        token, key = create_key(sy.TimeSpan.SECOND * 20)
        with caplog.at_level(logging.WARNING, "synnax.auth.renewer"):
            keyed = _connect(token)
            renewer = sy.auth.APIKeyRenewer(keyed.auth, renew_lead=0.99)
            renewer.start()
            _join(renewer)
        (message,) = caplog.messages
        assert f"expires at {key.expires}" in message
        assert keyed.auth.proof == sy.auth.APIKeyProof(key=token)
        keyed.close()

    def test_refused_key(
        self,
        client: sy.Synnax,
        create_key: CreateKey,
        caplog: pytest.LogCaptureFixture,
    ) -> None:
        """Should log an error and stop when the Core refuses the key."""
        token, key = create_key(sy.TimeSpan.DAY)
        keyed = _connect(token)
        # The renewer of the client itself would also find the key deleted.
        _own_renewer(keyed).stop()
        client.auth.api_keys.delete(key.key)
        renewer = sy.auth.APIKeyRenewer(keyed.auth, save=lambda _: None)
        renewer.start()
        _join(renewer)
        (record,) = caplog.records
        assert record.levelname == "ERROR"
        assert "the Core refused the key" in record.getMessage()
        keyed.close()

    def test_close_stops_renewal(self, create_key: CreateKey) -> None:
        """Should end the renewal thread when the client closes."""
        token, _ = create_key(sy.TimeSpan.DAY)
        keyed = _connect(token, save_api_key=lambda _: None)
        renewer = _own_renewer(keyed)
        assert renewer._thread is not None
        assert renewer._thread.is_alive()
        keyed.close()
        assert not renewer._thread.is_alive()

    def test_close_from_save(self, create_key: CreateKey) -> None:
        """Should let the save close the client."""
        token, _ = create_key(sy.TimeSpan.SECOND * 20)
        closed: queue.Queue[str] = queue.Queue()

        def save(new: str) -> None:
            keyed.close()
            closed.put(new)

        keyed = _connect(token, save_api_key=save, api_key_renew_lead=0.9)
        new = closed.get(timeout=_TIMEOUT)
        _connect(new).close()

    def test_pickle(self, create_key: CreateKey) -> None:
        """Should refuse to pickle a client that renews its key."""
        token, _ = create_key(sy.TimeSpan.DAY)
        keyed = _connect(token, save_api_key=lambda _: None)
        with pytest.raises(TypeError, match="save_api_key"):
            pickle.dumps(keyed)
        keyed.close()

    def test_rotate_with_failed_save(self, create_key: CreateKey) -> None:
        """Should raise the error of the save, and keep the old token in use."""
        token, _ = create_key(sy.TimeSpan.DAY)
        keyed = _connect(token)

        def save(_: str) -> None:
            raise OSError("disk full")

        with pytest.raises(OSError, match="disk full"):
            keyed.auth.rotate_api_key(save)
        assert keyed.auth.proof == sy.auth.APIKeyProof(key=token)
        keyed.close()


_START = sy.Timestamp(sy.TimeSpan.DAY * 365)
_ID = uuid4()
_TOKEN = "syk_" + "A" * 64


def _key(expires: sy.Timestamp) -> sy.auth.apikey.APIKey:
    return sy.auth.apikey.APIKey(
        key=sy.auth.api_key_id(_TOKEN),
        subject=sy.resource.ID(key=str(_ID), type="user"),
        name="mock",
        created=_START,
        expires=expires,
        rotated=_START,
    )


class _Clock:
    """Gives the times in order, one for each read, and then stays at the last one."""

    def __init__(self, *times: sy.Timestamp) -> None:
        self._times = list(times)
        self.last = times[0]

    def __call__(self) -> sy.Timestamp:
        if self._times:
            self.last = self._times.pop(0)
        return self.last


@pytest.mark.auth
class TestAPIKeyRenewerRetry:
    """Answers that a live Core does not give on request."""

    def _run(
        self,
        responses: list[Any],
        errors: list[Exception | None] | None = None,
        **kwargs: Any,
    ) -> sy.auth.Client:
        transport = MockUnaryClient(responses=responses, response_errors=errors)
        auth = sy.auth.Client(
            transport=transport, proof=sy.auth.APIKeyProof(key=_TOKEN)
        )
        renewer = sy.auth.APIKeyRenewer(auth, **_FAST, **kwargs)
        renewer.start()
        _join(renewer)
        assert transport.responses == []
        return auth

    def test_retries_rotation(self, caplog: pytest.LogCaptureFixture) -> None:
        """Should try again when the Core is not reached, is busy, or leaves out the
        key, and leave alone a key that never expires.
        """
        due = _RetrieveResponse(keys=[_key(_START)])
        rotated = _APIKeyRotateResponse(token="new", key=_key(sy.Timestamp.MAX))
        auth = self._run(
            [_RetrieveResponse(), due, rotated],
            [None, None, sy.Unreachable(message="gone"), Busy("busy"), None],
            save=lambda _: None,
            now=_Clock(_START),
        )
        assert auth.proof == sy.auth.APIKeyProof(key="new")
        assert len(caplog.records) == 3

    @pytest.mark.parametrize("skew", [sy.TimeSpan.HOUR, -sy.TimeSpan.HOUR])
    def test_clock_skew(self, skew: sy.TimeSpan) -> None:
        """Should renew at the lead by the clock of the Core, when the clock of the host
        is ahead or behind.
        """
        due = _START + sy.TimeSpan.MINUTE
        key = _key(due + sy.TimeSpan.MINUTE)
        clock = _Clock(due + skew - sy.TimeSpan.MILLISECOND, due + skew)
        saved: list[sy.Timestamp] = []
        self._run(
            [
                _RetrieveResponse(keys=[key]),
                _RetrieveResponse(keys=[key]),
                _APIKeyRotateResponse(token="new", key=_key(sy.Timestamp.MAX)),
            ],
            save=lambda _: saved.append(clock.last),
            renew_lead=0.5,
            clock_skew=lambda: skew,
            now=clock,
        )
        assert saved == [due + skew]

    def test_lifetime_since_rotation(self) -> None:
        """Should measure the lifetime from the last rotation, not from the creation."""
        due = _START + sy.TimeSpan.MINUTE
        key = _key(due + sy.TimeSpan.MINUTE)
        key.created = _START - sy.TimeSpan.DAY
        clock = _Clock(due - sy.TimeSpan.MILLISECOND, due)
        saved: list[sy.Timestamp] = []
        self._run(
            [
                _RetrieveResponse(keys=[key]),
                _RetrieveResponse(keys=[key]),
                _APIKeyRotateResponse(token="new", key=_key(sy.Timestamp.MAX)),
            ],
            save=lambda _: saved.append(clock.last),
            renew_lead=0.5,
            now=clock,
        )
        assert saved == [due]

    def test_renewed_by_another_client(self, caplog: pytest.LogCaptureFixture) -> None:
        """Should not warn when another client renewed the key during the wait."""
        due = _START + sy.TimeSpan.MINUTE
        self._run(
            [
                _RetrieveResponse(keys=[_key(due + sy.TimeSpan.MINUTE)]),
                _RetrieveResponse(keys=[_key(sy.Timestamp.MAX)]),
            ],
            renew_lead=0.5,
            now=_Clock(due - sy.TimeSpan.MILLISECOND, due),
        )
        assert caplog.messages == []


@pytest.mark.auth
class TestAPIKeyRenewerOptions:
    """The options of the client that set the renewal."""

    def test_password_client(self, fresh_client: sy.Synnax) -> None:
        """Should start no thread for a client that logged in with a password."""
        renewer = sy.auth.APIKeyRenewer(fresh_client.auth)
        renewer.start()
        assert renewer._thread is None
        renewer.stop()

    def test_save_without_api_key(self) -> None:
        """Should refuse to renew a key that the caller did not give."""
        with pytest.raises(sy.ValidationError, match="needs the api_key argument"):
            sy.Synnax(save_api_key=lambda _: None)

    @pytest.mark.parametrize("lead", [0, 1, -0.5, float("nan")])
    def test_invalid_lead(self, lead: float) -> None:
        """Should refuse a lead that is not a part of the lifetime."""
        with pytest.raises(sy.ValidationError, match="renew lead"):
            _connect(_TOKEN, api_key_renew_lead=lead)
