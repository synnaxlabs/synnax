#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import traceback
from typing import Any

import pytest
from pydantic import BaseModel, Field, ValidationError, field_validator
from pydantic_core import PydanticCustomError

from x.sensitive import HIDDEN, SensitiveModel

SECRET = "made-up-value"


class Login(SensitiveModel):
    username: str = Field(min_length=2)
    password: str = Field(max_length=20, repr=False)

    @field_validator("username")
    @classmethod
    def _check_username(cls, v: str) -> str:
        if v == "root":
            raise ValueError("username is reserved")
        if v == "guest":
            raise PydanticCustomError(
                "guest", "guests {verb} log in", {"verb": "never"}
            )
        return v


class Request(SensitiveModel):
    login: Login


class Plain(BaseModel):
    login: Login


def fail(model: type[BaseModel], data: Any) -> ValidationError:
    with pytest.raises(ValidationError) as exc:
        model.model_validate(data)
    return exc.value


def text_of(err: ValidationError) -> str:
    """Every form that a caller can log the error in."""
    forms = [str(err), repr(err), str(err.errors()), err.json()]
    return "\n".join([*forms, *traceback.format_exception(err)])


class TestSensitiveModel:
    """The errors and the repr of a model that holds a secret."""

    def test_should_validate_as_a_plain_model(self) -> None:
        login = Login(username="ada", password=SECRET)
        assert login.password == SECRET
        assert Login.model_validate_json(login.model_dump_json()) == login

    @pytest.mark.parametrize(
        ("model", "data"),
        [
            (Login, {"password": SECRET}),
            (Login, {"username": "ada", "password": SECRET * 2}),
            (Login, {"username": "ada", "password": [SECRET]}),
            (Login, SECRET),
            (Request, {"login": {"password": SECRET}}),
            (Request, {"logn": {"username": "ada", "password": SECRET}}),
            (Plain, {"login": {"password": SECRET}}),
        ],
    )
    def test_should_hide_the_input(self, model: type[BaseModel], data: Any) -> None:
        err = fail(model, data)
        assert SECRET not in text_of(err)
        assert err.errors()[0]["input"] == HIDDEN
        assert err.__context__ is None

    @pytest.mark.parametrize(
        ("username", "kind", "message"),
        [
            ("a", "string_too_short", "String should have at least 2 characters"),
            ("root", "value_error", "Value error, username is reserved"),
            ("guest", "guest", "guests never log in"),
        ],
    )
    def test_should_keep_the_place_and_the_reason(
        self, username: str, kind: str, message: str
    ) -> None:
        err = fail(Request, {"login": {"username": username, "password": SECRET}})
        [line] = err.errors()
        assert line["loc"] == ("login", "username")
        assert line["type"] == kind
        assert line["msg"] == message
        assert err.title == "Request"

    def test_should_keep_a_field_with_no_repr_out_of_the_repr(self) -> None:
        login = Login(username="ada", password=SECRET)
        assert "ada" in repr(login)
        assert SECRET not in repr(login) + str(login) + repr(Plain(login=login))
