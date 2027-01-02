#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Annotated, Literal
from uuid import uuid4

from pydantic import BaseModel, Field

from synnax import rack as rack_
from synnax.secret.types_gen import Key
from x.handle import Handle
from x.sensitive import SensitiveModel


class NewStored(SensitiveModel):
    """A secret whose value the Core encrypts and stores. No client can read the value
    back.

    :param key: Replaces the secret with this key when it exists.
    :param handle: The text that files and scripts name it by. When empty, the Core
        makes one from the name.
    """

    key: Key = Field(default_factory=uuid4)
    handle: Handle = ""
    name: str
    source: Literal["stored"] = "stored"
    value: str = Field(repr=False)


class NewFile(BaseModel):
    """A secret whose value is a file in the secrets folder of a rack.

    :param key: Replaces the secret with this key when it exists.
    :param handle: The text that files and scripts name it by. When empty, the Core
        makes one from the name.
    :param rack: The key of the rack that reads the file.
    """

    key: Key = Field(default_factory=uuid4)
    handle: Handle = ""
    name: str
    source: Literal["file"] = "file"
    filename: str
    rack: rack_.Key


New = Annotated[NewStored | NewFile, Field(discriminator="source")]
