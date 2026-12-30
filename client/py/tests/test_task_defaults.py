#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import importlib
import pkgutil
from typing import Any
from uuid import uuid4

import pytest
from pydantic import BaseModel

import synnax
from synnax import arc, link, task


def _task_types(base: type[Any]) -> list[type[Any]]:
    """Lists the classes under base that a user constructs, which set TYPE."""
    found: list[type[Any]] = []
    cls: type[Any]
    for cls in base.__subclasses__():
        if cls.__module__.startswith("synnax.") and hasattr(cls, "TYPE"):
            found.append(cls)
        found.extend(_task_types(cls))
    return found


# Synnax loads a module on first use, and a class has no subclasses until they load.
for module in pkgutil.walk_packages(synnax.__path__, "synnax."):
    importlib.import_module(module.name)

TASK_TYPES = sorted(
    set(_task_types(task.JSONConfigMixin)),
    key=lambda cls: f"{cls.__module__}.{cls.__name__}",
)
assert len(TASK_TYPES) > 0, "found no task types"

REQUIRED: dict[type[Any], dict[str, Any]] = {
    arc.task.Task: {"arc_key": uuid4()},
    link.backup.Task: {"link": uuid4()},
    link.copy.Task: {"link": uuid4()},
}
"""The arguments that a new task cannot be made without."""


@pytest.mark.parametrize(
    "cls", TASK_TYPES, ids=lambda cls: f"{cls.__module__}.{cls.__name__}"
)
class TestTaskDefaults:
    """Tests that the keyword defaults of a task are the defaults of its schema."""

    def test_config(self, cls: type[Any]) -> None:
        """Should build the config that the schema defaults give."""
        required = REQUIRED.get(cls, {})
        config: BaseModel = cls(**required).config
        default = type(config)(**required)
        assert config.model_dump(exclude={"key"}) == default.model_dump(exclude={"key"})
