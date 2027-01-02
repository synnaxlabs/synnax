#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json

import pytest

import freighter
import synnax as sy
from synnax.exceptions import create_registry
from x.exceptions import ExceptionPayload


class TestCreateRegistry:
    def test_freighter(self) -> None:
        """Should decode the errors of Freighter."""
        pld = ExceptionPayload(type=freighter.EOF.TYPE, data="EOF")
        assert isinstance(create_registry().decode(pld), freighter.EOF)

    def test_path_error(self) -> None:
        """Should decode the error that a path error wraps."""
        data = json.dumps(
            {
                "path": ["channel", "name"],
                "error": {"type": sy.NotFoundError.TYPE, "data": "missing"},
            }
        )
        err = create_registry().decode(
            ExceptionPayload(type=sy.PathError.TYPE, data=data)
        )
        assert isinstance(err, sy.PathError)
        assert err.path == ["channel", "name"]
        assert isinstance(err.error, sy.NotFoundError)


class TestError:
    """Tests for the base of the exception classes that Synnax defines."""

    @pytest.mark.parametrize(
        "type_",
        [
            "sy.auth",
            "sy.auth.invalid-credentials",
            "sy.auth.invalid_token",
            "sy.auth.invalid_token.session_revoked",
            "sy.auth.invalid_token.password_changed",
            "sy.auth.expired_token",
            "sy.auth.session_ended",
            "sy.auth.access_denied",
            "sy.control",
            "sy.control.unauthorized",
            "sy.control.subject_taken",
            "sy.license",
            "sy.license.missing",
            "sy.license.expired",
            "sy.license.invalid",
            "sy.license.edition",
            "sy.license.fingerprint",
            "sy.license.too_many",
            "sy.query",
            "sy.query.not_found",
            "sy.query.multiple_results",
            "sy.idempotency.in_progress",
            "sy.storage.full",
            "sy.route",
            "sy.unexpected",
            "sy.validation",
            "sy.unknown",
            "freighter.unreachable",
            "freighter.stream_closed",
            "freighter.eof",
            "freighter.interrupted",
            "arc",
            "unknown",
        ],
    )
    def test_decode(self, type_: str) -> None:
        """Should decode each error type that the Core sends into an Error."""
        err = create_registry().decode(ExceptionPayload(type=type_, data="refused"))
        assert isinstance(err, sy.Error)

    def test_decode_subject_taken(self) -> None:
        """Should decode a writer that the Core refused for its control subject as a
        ControlError."""
        err = create_registry().decode(
            ExceptionPayload(type="sy.control.subject_taken", data="refused")
        )
        assert type(err) is sy.ControlError
        assert str(err) == "refused"

    def test_decode_in_progress(self) -> None:
        """Should decode a keyed create whose earlier send still runs as an
        InProgressError."""
        err = create_registry().decode(
            ExceptionPayload(type="sy.idempotency.in_progress", data="in progress")
        )
        assert type(err) is sy.InProgressError
        assert str(err) == "in progress"

    def test_decode_disk_full(self) -> None:
        """Should decode a write that the Core refused for its full disk as a
        DiskFullError."""
        err = create_registry().decode(
            ExceptionPayload(type="sy.storage.full", data="the disk is full")
        )
        assert type(err) is sy.DiskFullError
        assert str(err) == "the disk is full"

    @pytest.mark.parametrize(
        ("type_", "exc"),
        [
            ("sy.validation.provider_linked", sy.ProviderLinked),
            ("sy.validation.account_linked", sy.AccountLinked),
            ("sy.validation.pull_first", sy.PullFirst),
            ("sy.validation.crossed_link", sy.CrossedLinkError),
            ("sy.validation.crossed_link.global", sy.GlobalLinkError),
        ],
    )
    def test_decode_link_refused(self, type_: str, exc: type[sy.Error]) -> None:
        """Should decode a refused link as its own ValidationError."""
        err = create_registry().decode(ExceptionPayload(type=type_, data="refused"))
        assert type(err) is exc
        assert isinstance(err, sy.ValidationError)
        assert str(err) == "refused"

    def test_decode_path(self) -> None:
        """Should decode a path error and its cause into Errors."""
        cause = {"type": "sy.validation", "data": "required"}
        err = create_registry().decode(
            ExceptionPayload(
                type="sy.validation.path",
                data=json.dumps({"path": ["name"], "error": cause}),
            )
        )
        assert isinstance(err, sy.PathError)
        assert isinstance(err.error, sy.Error)
        assert str(err) == "name: required"
        assert err.prefix == ""
        assert err.others == []

    def test_decode_around_path(self) -> None:
        """Should decode the text before a path error and the errors beside it."""

        def pathed(path: list[str], text: str, **around: object) -> dict[str, str]:
            cause = {"type": "sy.validation", "data": text}
            return {
                "type": "sy.validation.path",
                "data": json.dumps({"path": path, "error": cause, **around}),
            }

        err = create_registry().decode(
            ExceptionPayload(
                **pathed(
                    ["channels", "0"],
                    "no channel",
                    prefix="logs/events.json",
                    others=[
                        {"type": "sy.validation", "data": "plain"},
                        pathed(["name"], "taken", prefix="logs/faults.json"),
                    ],
                )
            )
        )
        assert isinstance(err, sy.PathError)
        assert str(err) == (
            "logs/events.json: channels.0: no channel\n"
            "plain\n"
            "logs/faults.json: name: taken"
        )
        assert err.path == ["channels", "0"]
        plain, nested = err.others
        assert isinstance(plain, sy.ValidationError)
        assert isinstance(nested, sy.PathError)
        assert nested.prefix == "logs/faults.json"
        assert nested.path == ["name"]

    @pytest.mark.parametrize(
        "exc",
        [
            sy.ConfigurationError,
            sy.ContiguityError,
            freighter.EOF,
            freighter.StreamClosed,
            freighter.Unreachable,
            sy.WriterClosed,
        ],
    )
    def test_local(self, exc: type[Exception]) -> None:
        """Should make each Synnax exception that the client raises locally an Error."""
        assert issubclass(exc, sy.Error)


def test_exports_the_connection_errors() -> None:
    """Should export the errors of Freighter that a caller can catch."""
    assert sy.StreamClosed is freighter.StreamClosed
    assert sy.Unreachable is freighter.Unreachable
    assert sy.Timeout is freighter.Timeout
