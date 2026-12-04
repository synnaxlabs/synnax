#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import warnings
from typing import Annotated, Any, Literal
from uuid import uuid4

from pydantic import BaseModel, Field, model_validator

from synnax import rack as rack_
from synnax.secret.types_gen import Key


class NewStored(BaseModel):
    """A secret whose value the Core encrypts and stores. No client can read the value
    back.

    :param key: Replaces the secret with this key when it exists.
    """

    key: Key = Field(default_factory=uuid4)
    name: str
    source: Literal["stored"] = "stored"
    value: str


class NewFile(BaseModel):
    """A secret whose value is a file in the secrets folder of a rack.

    :param key: Replaces the secret with this key when it exists.
    :param rack: The key of the rack that reads the file.
    """

    key: Key = Field(default_factory=uuid4)
    name: str
    source: Literal["file"] = "file"
    filename: str
    rack: rack_.Key

    @model_validator(mode="before")
    @classmethod
    def _read_legacy_file_name(cls, data: Any) -> Any:
        if not isinstance(data, dict) or "file_name" not in data:
            return data
        warnings.warn(
            "The file_name field of NewFile is deprecated. Use filename.",
            DeprecationWarning,
            stacklevel=2,
        )
        data = dict(data)
        legacy = data.pop("file_name")
        data.setdefault("filename", legacy)
        return data


New = Annotated[NewStored | NewFile, Field(discriminator="source")]
