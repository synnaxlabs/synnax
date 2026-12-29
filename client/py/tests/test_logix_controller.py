#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest

import synnax as sy
from synnax import logix
from x import net, patch


def new_controller(
    rack: sy.Rack, name: str | None = None
) -> logix.controller.Controller:
    return logix.controller.Controller(
        rack=rack.key,
        name=str(uuid4()) if name is None else name,
        address=net.Address(host="localhost"),
    )


def rename(name: str) -> logix.controller.Action:
    return logix.controller.set(patch.Set(path=["name"], value=name))


@pytest.mark.logix
class TestLogixControllerClient:
    def test_create_and_retrieve(self, client: sy.Synnax, logix_rack: sy.Rack) -> None:
        created = client.logix.controllers.create(new_controller(logix_rack))
        retrieved = client.logix.controllers.retrieve(created.key)
        assert retrieved == created
        assert retrieved.path == "1,0"

    def test_retrieve_order(self, client: sy.Synnax, logix_rack: sy.Rack) -> None:
        """Should page through controllers by name without regard to case."""
        token = uuid4().hex
        names = [f"{token}b", f"{token}A", f"{token}c"]
        client.logix.controllers.create([new_controller(logix_rack, n) for n in names])
        order = logix.controller.Order(field="name")
        pages: list[list[logix.controller.Controller]] = []
        after: logix.controller.Cursor | None = None
        while page := client.logix.controllers.retrieve(
            name=names, order=order, after=after, limit=2
        ):
            pages.append(page)
            after = logix.controller.Cursor(key=page[-1].key, name=page[-1].name)
        assert [len(p) for p in pages] == [2, 1]
        assert [c.name for p in pages for c in p] == sorted(names, key=str.lower)

    def test_dispatch_keeps_separate_edits(
        self, client: sy.Synnax, logix_rack: sy.Rack
    ) -> None:
        created = client.logix.controllers.create(new_controller(logix_rack))
        name = f"Renamed {uuid4()}"
        client.logix.controllers.dispatch(created.key, rename(name))
        client.logix.controllers.dispatch(
            created.key,
            logix.controller.set(patch.Set(path=["path"], value="1,3")),
        )
        stored = client.logix.controllers.retrieve(created.key)
        assert stored.name == name
        assert stored.path == "1,3"
