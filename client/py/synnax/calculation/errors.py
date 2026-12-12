#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from synnax.calculation.types_gen import Key
from x.exceptions import Error, ExceptionPayload, Provider


class ExpressionChangedError(Error):
    """Raised by a set of the expression of a calculation whose base and new
    expression both differ from the stored expression."""

    TYPE = "sy.calculation.expression_changed"
    key: Key
    """Is the key of the calculation."""
    expression: str
    """Is the stored expression of the calculation."""

    def __init__(self, key: Key, expression: str) -> None:
        super().__init__("the expression changed after the edit started")
        self.key = key
        self.expression = expression


class _Encoded(BaseModel):
    key: Key
    expression: str


def _decode(encoded: ExceptionPayload) -> Exception | None:
    if encoded.type != ExpressionChangedError.TYPE:
        return None
    data = _Encoded.model_validate_json(encoded.data or "")
    return ExpressionChangedError(data.key, data.expression)


def _encode(_: Exception) -> ExceptionPayload | None:
    return None


EXCEPTION_PROVIDER = Provider(encode=_encode, decode=_decode)
"""Decodes an ExpressionChangedError with its expression. Register it before the Core's
provider, which decodes every other ``sy.`` type."""
