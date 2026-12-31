#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import threading
import typing
from collections.abc import Callable, Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import override

import pytest

import synnax as sy
from freighter import REQUEST_SIZE_LIMIT, HTTPClient, RequestTooLarge
from freighter.url import URL
from synnax.exceptions import create_registry
from x.codec import JSONCodec

# What the apply route returns with no token or picks, encoded by the Core's JSON codec:
# a plan of the delete with no entries.
EMPTY_APPLIED_PLAN = (
    '{"type":"delete","plan":{"entries":[],"kept":0,"token":"",'
    '"records":[{"type":"channel","key":"1048577"}]}}'
)


CHANGE = sy.impact.delete_channels([1048577])


class FakeCore:
    """Answers each POST with the next status and body, as a Core over HTTP."""

    def __init__(self) -> None:
        self.replies: list[tuple[int, str]] = []
        self.sent: list[tuple[str, dict[str, object]]] = []
        core = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                n = int(self.headers.get("Content-Length", 0))
                core.sent.append((self.path, json.loads(self.rfile.read(n))))
                status, body = core.replies.pop(0)
                data = body.encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            @override
            def log_message(self, *_: object) -> None:
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        http = HTTPClient(
            url=URL(host="127.0.0.1", port=self.server.server_address[1]),
            codec=JSONCodec(),
            registry=create_registry(),
        )
        self.client = sy.impact.Client(http, http)

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()


@pytest.fixture
def core() -> Iterator[FakeCore]:
    c = FakeCore()
    yield c
    c.close()


@pytest.mark.impact
def test_synnax_impact_return_annotation_resolves() -> None:
    """Should resolve the return type of Synnax.impact to impact.Client"""
    build = sy.Synnax.impact._build
    assert typing.get_type_hints(build)["return"] is sy.impact.Client


@pytest.mark.impact
def test_apply_with_no_options_returns_after_the_core_applies(core: FakeCore) -> None:
    """Should return from an apply with no options once the Core has applied it"""
    core.replies.append((200, EMPTY_APPLIED_PLAN))
    applied = core.client.apply(CHANGE)
    assert applied.entries == []


@pytest.mark.impact
def test_send_a_pick_under_the_text_form_of_its_record(core: FakeCore) -> None:
    """Should send a pick under the text form of its record"""
    core.replies.append((200, EMPTY_APPLIED_PLAN))
    record = sy.resource.ID("ni_device:01A2B3C4")
    core.client.plan(CHANGE, picks=[sy.impact.Pick(record=record, effect="delete")])
    assert core.sent[0][1]["picks"] == {"ni_device:01A2B3C4": "delete"}


@pytest.mark.impact
def test_raise_a_validation_error_for_two_picks_on_one_record(core: FakeCore) -> None:
    """Should raise a validation error for two picks on one record, before a request"""
    record = sy.resource.ID("ni_device:01A2B3C4")
    picks = [
        sy.impact.Pick(record=record, effect="delete"),
        sy.impact.Pick(record=record, effect="detach"),
    ]
    with pytest.raises(
        sy.ValidationError, match=r"^two picks for the record ni_device:01A2B3C4$"
    ):
        core.client.apply(CHANGE, picks=picks)
    assert core.sent == []


@pytest.mark.impact
@pytest.mark.parametrize(
    "send",
    [lambda c: c.plan(CHANGE), lambda c: c.apply(CHANGE)],
    ids=["plan", "apply"],
)
def test_raise_too_large_for_the_core_http_413(
    core: FakeCore, send: Callable[[sy.impact.Client], object]
) -> None:
    """Should raise a TooLargeError caused by the HTTP 413 for a change"""
    core.replies.append((413, ""))
    with pytest.raises(
        sy.TooLargeError,
        match=r"^the Core or a proxy on the way refused the change as too large$",
    ) as exc:
        send(core.client)
    assert isinstance(exc.value.__cause__, RequestTooLarge)
    assert exc.value.__cause__.size is None
    assert len(core.sent) == 1


_LARGE = sy.impact.edit_channel(1048577, "a", name="a" * REQUEST_SIZE_LIMIT)


@pytest.mark.impact
@pytest.mark.parametrize(
    "send",
    [lambda c: c.plan(_LARGE), lambda c: c.apply(_LARGE)],
    ids=["plan", "apply"],
)
def test_raise_too_large_before_a_send_of_a_large_change(
    core: FakeCore, send: Callable[[sy.impact.Client], object]
) -> None:
    """Should raise a TooLargeError before it sends a change larger than the Core
    takes"""
    with pytest.raises(
        sy.TooLargeError,
        match=r"^the change is larger than the Core takes in one request$",
    ) as exc:
        send(core.client)
    assert isinstance(exc.value.__cause__, RequestTooLarge)
    assert exc.value.__cause__.limit == REQUEST_SIZE_LIMIT
    assert core.sent == []
