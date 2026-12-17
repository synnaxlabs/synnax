#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import threading


class LoopResponse:
    """Checks whether the event loop answers while a worker waits."""

    def __init__(self) -> None:
        self._loop = asyncio.get_running_loop()
        self._reply = threading.Event()
        self.received = False

    def request(self) -> None:
        self._reply.clear()
        self._loop.call_soon_threadsafe(self._reply.set)

    def wait(self) -> None:
        self.received = self._reply.wait(timeout=5)

    def request_and_wait(self) -> None:
        self.request()
        self.wait()
