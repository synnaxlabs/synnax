#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


import synnax as sy
from console.case import ConsoleCase
from x import random_name


class SharedChannelsCase(ConsoleCase):
    """A Console case that creates a shared data channel for its tests and deletes it
    on teardown."""

    suffix: str
    shared_data: str

    def setup(self) -> None:
        super().setup()
        self.suffix = random_name()
        self.shared_data = f"shared_data_{self.suffix}"
        self.console.channels.create(
            name=self.shared_data, data_type=sy.DataType.FLOAT32
        )

    def teardown(self) -> None:
        with self._try_to("delete channel"):
            self.console.channels.delete([self.shared_data])
        super().teardown()
