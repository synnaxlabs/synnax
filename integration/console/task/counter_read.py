#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.page import PageType
from console.task.channels.counter import Counter
from console.task.ni import NITask


class CounterRead(NITask[Counter]):
    """NI Counter Read Task automation interface."""

    page_type: PageType = "ni_counter_read"
    pluto_label: str = ".console-task-configure--ni_counter_read"
