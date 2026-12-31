#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import http.client
import io
import urllib.error
import urllib.request
from email.message import Message

import pytest

import http_read

URL = "https://example.com/data"


def _status(code: int) -> urllib.error.HTTPError:
    return urllib.error.HTTPError(URL, code, "status", Message(), None)


def _serve(
    monkeypatch: pytest.MonkeyPatch, *answers: bytes | Exception
) -> list[bytes | Exception]:
    """Gives each request the next answer, and returns the answers not yet given."""
    left = list(answers)

    def urlopen(url: str, timeout: float) -> io.BytesIO:
        answer = left.pop(0)
        if isinstance(answer, Exception):
            raise answer
        return io.BytesIO(answer)

    monkeypatch.setattr(urllib.request, "urlopen", urlopen)
    return left


class TestRead:
    """Tests for reading a URL with retries."""

    @pytest.mark.parametrize(
        "error",
        [
            _status(502),
            _status(429),
            ConnectionResetError("reset"),
            http.client.IncompleteRead(b"cut"),
        ],
    )
    def test_should_retry_an_error_that_passes(
        self, monkeypatch: pytest.MonkeyPatch, error: Exception
    ) -> None:
        _serve(monkeypatch, error, b"body")
        sleeps: list[float] = []
        assert http_read.read(URL, sleep=sleeps.append) == b"body"
        assert sleeps == [10]

    def test_should_raise_the_last_error_after_three_tries(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        left = _serve(monkeypatch, _status(500), _status(502), _status(503), b"late")
        sleeps: list[float] = []
        with pytest.raises(urllib.error.HTTPError) as raised:
            http_read.read(URL, sleep=sleeps.append)
        assert raised.value.code == 503
        assert sleeps == [10, 30]
        assert left == [b"late"]

    def test_should_raise_any_other_status_at_once(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        _serve(monkeypatch, _status(404), b"late")
        sleeps: list[float] = []
        with pytest.raises(urllib.error.HTTPError):
            http_read.read(URL, sleep=sleeps.append)
        assert sleeps == []
