#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from freighter import UnaryClient
from synnax.link.copy.types_gen import Config, Plan


class _PlanRequest(BaseModel):
    config: Config


class Client:
    """Plans the tasks of the type ``link_copy``, which copy channels to a Core."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    def plan(self, config: Config) -> Plan:
        """Shows what the start of a copy task does on the other Core, and changes
        nothing.

        :param config: The config of the task, saved or not.
        :raises AccessDenied: If the caller lacks permission to create tasks or to
            retrieve the link.
        :raises NotFoundError: If the link does not exist.
        :raises LinkDown: If the link is down.
        :raises ValidationError: If a task cannot copy with the config.
        """
        return self._client.send("/link/copy/plan", _PlanRequest(config=config), Plan)
