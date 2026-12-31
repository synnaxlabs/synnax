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

import pytest

import synnax as sy
from tests.bus import new_bus
from tests.test_ethercat_client import _create_master, _create_slave
from tests.test_group_member import DEVICES, MEMBERS, Env
from x import patch


def _member(name: str) -> Callable[[Env], tuple[Any, Any]]:
    def create(e: Env) -> tuple[Any, Any]:
        sub, record, _ = MEMBERS[name](e)
        return sub, record

    return create


CASES: dict[str, Callable[[Env], tuple[Any, Any]]] = {
    **{name: _member(name) for name in DEVICES},
    "can_bus": lambda e: (
        e.client.can.buses,
        e.client.can.buses.create(new_bus(e.rack)),
    ),
    "ethercat_slave": lambda e: (
        e.client.ethercat.slaves,
        _create_slave(e.client, _create_master(e.client, e.rack)),
    ),
}


@pytest.mark.project
class TestDeviceProject:
    @pytest.mark.parametrize("device", sorted(CASES))
    def test_move(self, client: sy.Synnax, device: str) -> None:
        """Should move a device into a project and back out of it."""
        env = Env(client)
        sub, record = CASES[device](env)
        project = env.project.key
        package, name = device.split("_")
        actions = getattr(getattr(sy, package), name)
        in_project = [{"projects": [project]}]
        assert sub.retrieve(and_=in_project) == []
        sub.dispatch(
            record.key,
            actions.set(patch.Set(path=["project"], value=str(project))),
        )
        assert sub.retrieve(record.key).project == project
        assert [r.key for r in sub.retrieve(and_=in_project)] == [record.key]
        sub.dispatch(record.key, actions.remove(patch.Remove(path=[], key="project")))
        assert sub.retrieve(record.key).project is None
        assert sub.retrieve(and_=in_project) == []
