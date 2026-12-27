#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable

from freighter import UnaryClient
from synnax.access import policy, role
from synnax.access.action import Action
from synnax.access.granted import Granted, allow_request, scope_allows
from synnax.auth.types_gen import Session


class Client:
    policies: policy.Client
    roles: role.Client
    granted: Granted

    def __init__(
        self,
        transport: UnaryClient,
        session: Callable[[], Session | None],
    ):
        self.policies = policy.Client(client=transport)
        self.roles = role.Client(client=transport)
        self.granted = Granted(self.policies, session)


__all__ = [
    "Action",
    "Client",
    "Granted",
    "allow_request",
    "scope_allows",
]
