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
    """Holds the scale of an input.

    Attributes:
        scale: Is the key of the scale that turns the reading into the value of the
            channel, if any.
    """

    scale: scale_.Key | None = None

    @model_validator(mode="before")
    @classmethod
    def _refuse_custom_scale(cls, data: Any) -> Any:
        """Refuses the custom_scale keyword that releases up to 0.62 took, unless it is
        a scale of type "none". Pydantic would drop it, and the channel would then hold
        volts where it held psi."""
        if not isinstance(data, dict) or "custom_scale" not in data:
            return data
        custom = data["custom_scale"]
        if isinstance(custom, dict):
            kind = custom.get("type")
        else:
            kind = getattr(custom, "type", None)
        if kind == "none":
            return data
        raise ValueError(
            "custom_scale is removed. Create a scale with client.scales.create, and "
            "pass its key as scale. The range is now in the unit of the reading."
        )
