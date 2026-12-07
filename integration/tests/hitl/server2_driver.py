#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from tests.hitl.server2_case import Server2Case


class Server2Driver(Server2Case):
    """Checks that the Linux Driver on server-2 enrolls a rack with serial, matches the
    version of the embedded Driver, and that the Core sees it stop and start again."""

    def run(self) -> None:
        self.test_lifecycle("serial")
