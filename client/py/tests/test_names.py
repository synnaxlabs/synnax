#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from synnax import certificate
from synnax.schematic import symbol
from tests.test_certificate import PEM

Create = Callable[..., Any]
"""Creates a record from its name, with the keyword arguments of its create."""


@pytest.fixture
def creates(client: sy.Synnax) -> dict[str, Create]:
    """The create of each record type whose names are unique, in one new project."""
    project = client.projects.create(name=f"Stand 3 {uuid4()}").key
    rack = client.racks.create(name=f"Rack {uuid4()}").key
    role = client.access.roles.create(sy.Role(name=f"Holder {uuid4()}")).key
    return {
        "certificate": lambda name, **kw: client.certificates.create(
            certificate.NewStored(name=name, pem=PEM), **kw
        ),
        "color": lambda name, **kw: client.colors.create(
            name=name, light="#0000FF", **kw
        ),
        "enumeration": lambda name, **kw: client.enumerations.create(name=name, **kw),
        "icd": lambda name, **kw: client.icds.create(name=name, **kw),
        "label": lambda name, **kw: client.labels.create(
            name=name, color="#0000FF", **kw
        ),
        "line_plot": lambda name, **kw: client.line_plots.create(
            name=name, project=project, **kw
        ),
        "log": lambda name, **kw: client.logs.create(name=name, project=project, **kw),
        "panel": lambda name, **kw: client.panels.create(
            name=name, project=project, **kw
        ),
        "policy": lambda name, **kw: client.access.policies.create(
            sy.Policy(name=name, actions=["retrieve"], role=role), **kw
        ),
        "project": lambda name, **kw: client.projects.create(name=name, **kw),
        "role": lambda name, **kw: client.access.roles.create(sy.Role(name=name), **kw),
        "schematic": lambda name, **kw: client.schematics.create(
            name=name, project=project, **kw
        ),
        "secret": lambda name, **kw: client.secrets.create(
            name=name, value="abc", **kw
        ),
        "symbol": lambda name, **kw: client.schematics.symbols.create(
            symbol.Symbol(
                name=name,
                data=symbol.Spec(drawing=symbol.SVGDrawing(markup="<svg></svg>")),
            ),
            **kw,
        ),
        "table": lambda name, **kw: client.tables.create(
            name=name, project=project, **kw
        ),
        "task": lambda name, **kw: client.tasks.create(
            name=name, type="labjack_read", rack=rack, **kw
        ),
        "video": lambda name, **kw: client.videos.create(
            name=name, project=project, **kw
        ),
    }


TYPES = [
    "certificate",
    "color",
    "enumeration",
    "icd",
    "label",
    "line_plot",
    "log",
    "panel",
    "policy",
    "project",
    "role",
    "schematic",
    "secret",
    "symbol",
    "table",
    "task",
    "video",
]


@pytest.mark.parametrize("record", TYPES)
class TestNames:
    """Tests for the names of new records, which are unique in their place."""

    def test_taken(self, creates: dict[str, Create], record: str) -> None:
        """Should refuse a name that is taken."""
        name = f"Fridge {uuid4()}"
        creates[record](name)
        with pytest.raises(sy.ValidationError, match="already exists"):
            creates[record](name)

    def test_rename_if_taken(self, creates: dict[str, Create], record: str) -> None:
        """Should number a name that is taken with rename_if_taken."""
        name = f"Fridge {uuid4()}"
        creates[record](name, rename_if_taken=True)
        assert creates[record](name, rename_if_taken=True).name == f"{name} (1)"
