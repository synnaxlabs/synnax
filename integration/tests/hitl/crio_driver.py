#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from tests.hitl.crio_case import CRIOCase


class CRIODriver(CRIOCase):
    """Checks that the Driver on the cRIO enrolls a rack with NI, matches the version of
    the embedded Driver, and that the Core sees it stop and start again."""

    def run(self) -> None:
        self.test_lifecycle("ni")
