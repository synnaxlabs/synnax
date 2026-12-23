#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from freighter import UnaryClient
from synnax.group.types_gen import Key
from synnax.transport import send_batch
from synnax.util import DispatchRequest, SetAction
from x import patch
from x.lists import normalize


def set_group[K](
    client: UnaryClient, endpoint: str, keys: K | list[K], group: Key | None
) -> None:
    """Moves records into a group, or out of their group when group is None, in one
    transaction.

    :param client: The client to send the request with.
    :param endpoint: The dispatch endpoint of the records, such as ``/log/dispatch``.
    :param keys: The key of the record to move, or a list of keys.
    :param group: The key of the group to move the records into.
    :raises ValidationError: If the group does not exist.
    """
    value = None if group is None else str(group)
    action = SetAction(set=patch.Set(path=["group"], value=value))
    send_batch(
        client,
        endpoint,
        [
            DispatchRequest[K, SetAction](key=k, actions=[action])
            for k in normalize(keys)
        ],
    )
