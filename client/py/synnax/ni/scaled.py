#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from typing import Any

from pydantic import BaseModel, model_validator

from synnax import scale as scale_


class Scaled(BaseModel):
    """Holds the scale of a port.

    Attributes:
        scale: Is the key of the scale that turns the value of the port into the value
            of the channel, if any. An output uses it backwards.
    """

    scale: scale_.Key | None = None

    @model_validator(mode="before")
    @classmethod
    def _refuse_custom_scale(cls, data: Any) -> Any:
        """Refuses the custom_scale keyword that releases up to 0.62 took, unless it
        asks for no scale. Pydantic would drop it, and the channel would then hold volts
        where it held psi."""
        if not isinstance(data, dict):
            return data
        if data.get("custom_scale") in (None, {"type": "none"}):
            return data
        raise ValueError(
            "custom_scale is removed. Create a scale with client.scales.create, and "
            "pass its key as scale. The range is now in the unit of the port."
        )
