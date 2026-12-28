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
from x.testutil import untyped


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

    def test_create_many(self, client: sy.Synnax, logix_rack: sy.Rack) -> None:
        a, b = new_controller(logix_rack), new_controller(logix_rack)
        controllers = client.logix.controllers.create([a, b])
        assert [c.name for c in controllers] == [a.name, b.name]

    def test_retrieve_by_rack(self, client: sy.Synnax, logix_rack: sy.Rack) -> None:
        created = client.logix.controllers.create(new_controller(logix_rack))
        controllers = client.logix.controllers.retrieve(rack=logix_rack.key)
        assert [c.key for c in controllers] == [created.key]

    def test_retrieve_status(self, client: sy.Synnax, logix_rack: sy.Rack) -> None:
        created = client.logix.controllers.create(new_controller(logix_rack))
        retrieved = client.logix.controllers.retrieve(created.key, include_status=True)
        assert retrieved.status is not None
        assert retrieved.status.details is not None
        assert retrieved.status.details.controller == created.key

    def test_retrieve_one_by_keyword(
        self, client: sy.Synnax, logix_rack: sy.Rack
    ) -> None:
        created = client.logix.controllers.create(
            new_controller(logix_rack, uuid4().hex)
        )
        by_key: logix.controller.Controller = client.logix.controllers.retrieve(
            key=created.key, rack=logix_rack.key
        )
        by_name: logix.controller.Controller = client.logix.controllers.retrieve(
            name=created.name, search_term=created.name
        )
        assert by_key.key == by_name.key == created.key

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

    def test_retrieve_missing(self, client: sy.Synnax) -> None:
        with pytest.raises(sy.NotFoundError):
            client.logix.controllers.retrieve(uuid4())

    def test_retrieve_none_key(self, client: sy.Synnax) -> None:
        """Should reject a key of None, since it would select every controller."""
        with pytest.raises(sy.ValidationError, match="key is None"):
            untyped(client.logix.controllers.retrieve)(key=None)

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

    def test_dispatch_invalid(self, client: sy.Synnax, logix_rack: sy.Rack) -> None:
        created = client.logix.controllers.create(new_controller(logix_rack))
        with pytest.raises(sy.ValidationError, match="name: required"):
            client.logix.controllers.dispatch(created.key, rename(""))

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        with pytest.raises(sy.NotFoundError):
            client.logix.controllers.dispatch(uuid4(), rename("Missing"))

    def test_delete(self, client: sy.Synnax, logix_rack: sy.Rack) -> None:
        created = client.logix.controllers.create(new_controller(logix_rack))
        client.logix.controllers.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.logix.controllers.retrieve(created.key)
