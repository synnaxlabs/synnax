#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from synnax.resource import ID
from x.strings import random_name
from x.testutil import assert_eventually


def create_silent_racks(client: sy.Synnax, count: int) -> list[sy.Rack]:
    """Creates racks that no Driver serves, and waits until the Core has reported each
    as down. The report comes 5 to 10 seconds after the create, and it ends any command
    wait it lands in."""
    racks = [client.racks.create(name=random_name()) for _ in range(count)]
    owners: list[str | ID] = [sy.rack.resource_id(r.key) for r in racks]
    created = {s.key: s.time for s in client.statuses.retrieve(owners=owners)}

    def outages_reported() -> None:
        current = client.statuses.retrieve(owners=owners)
        assert len(current) == count
        assert all(s.time != created[s.key] for s in current)

    assert_eventually(outages_reported, timeout=15)
    return racks
