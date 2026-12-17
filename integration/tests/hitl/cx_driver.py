#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from tests.hitl.cx_case import CXCase


class CXDriver(CXCase):
    """Checks that the Linux Driver on the CX enrolls a rack with EtherCAT, matches the
    version of the embedded Driver, and that the Core sees it stop and start again."""

    def run(self) -> None:
        self.test_lifecycle("ethercat")
