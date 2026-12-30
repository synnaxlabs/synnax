#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, get_args, override

from pydantic import (
    BaseModel,
    GetCoreSchemaHandler,
    ValidationError,
    ValidatorFunctionWrapHandler,
)
from pydantic_core import CoreSchema, InitErrorDetails, PydanticCustomError
from pydantic_core.core_schema import ErrorType, no_info_wrap_validator_function

_HIDDEN = "[hidden]"

_CORE_ERROR_TYPES = frozenset(get_args(ErrorType))


def _hide_input(data: Any, handler: ValidatorFunctionWrapHandler) -> Any:
    try:
        return handler(data)
    except ValidationError as e:
        hidden = _hide_input_of(e)
    # Raised outside the except block, so the original is not its context.
    raise hidden


def _hide_input_of(err: ValidationError) -> ValidationError:
    lines: list[InitErrorDetails] = []
    for e in err.errors(include_url=False, include_input=False):
        line = InitErrorDetails(type=e["type"], loc=e["loc"], input=_HIDDEN)
        if e["type"] not in _CORE_ERROR_TYPES:
            line["type"] = PydanticCustomError(e["type"], "{msg}", {"msg": e["msg"]})
        elif "ctx" in e:
            line["ctx"] = e["ctx"]
        lines.append(line)
    return ValidationError.from_exception_data(err.title, lines)


class SensitiveModel(BaseModel):
    """Base of a model that holds a secret, such as a password. Its validation errors
    say what is wrong and where, but hold "[hidden]" in place of each input, also when
    another model contains it.

    A model that contains a sensitive one must be a SensitiveModel too, since the input
    of its own errors holds the secret. Give each secret field ``Field(repr=False)`` to
    keep it out of the repr of the model.
    """

    @classmethod
    @override
    def __get_pydantic_core_schema__(
        cls, source: Any, handler: GetCoreSchemaHandler
    ) -> CoreSchema:
        # A wrap model validator would run inside the model validators of a subclass,
        # whose errors would then show their input.
        return no_info_wrap_validator_function(_hide_input, handler(source))
