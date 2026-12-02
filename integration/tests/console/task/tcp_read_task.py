#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from console.task.bus import TCPRead
from synnax import tcp
from tests.console.task.tcp_case import TCPCase

# The simulator sends a temperature and a pressure on each line: "21.500,101.300".
# Each maps to the range its values stay in.
FIELDS = {"temperature": (15.0, 25.0), "pressure": (98.0, 102.0)}


class TCPReadTask(TCPCase):
    """Configure, start, and stop a TCP read task through the Console form, with an
    entry whose text message the form defines field by field."""

    def run(self) -> None:
        page = self.test_create_task()
        self.test_define_message(page)
        self.test_deploy(page)
        channels = self.test_stored_message(page)
        self.test_data_flow(page, channels)
        self.test_reopen_config(page, [self.device_name, *FIELDS])

    def test_create_task(self) -> TCPRead:
        """A new task is not deployed; select the simulator's device."""
        self.log("Testing: Create TCP read task")
        page = self.create_page(TCPRead, prefix="TCP Console Read")
        self.assert_not_deployed(page, label="new task")
        page.pick_device(self.device_name)
        return page

    def test_define_message(self, page: TCPRead) -> None:
        """Add an entry, give its text message a field for each value of a line, and
        give its ICD the framing that splits the stream into lines."""
        self.log("Testing: Define the message of an entry")
        page.add_text_message()
        for position, name in enumerate(FIELDS):
            page.add_field(name, position=position)
        fields = page.fields()
        assert fields == list(FIELDS), f"Fields should be {list(FIELDS)}, got {fields}"
        page.set_delimited_framing(self.device_name)

    def test_stored_message(self, page: TCPRead) -> dict[str, int]:
        """The entry reads a text message of an ICD named after the device. Each line
        holds the fields at their positions, and the ICD splits the stream at each
        newline. Returns the channel that holds each field, by field name."""
        self.log("Testing: The ICD holds the message the form defined")
        [entry] = tcp.ReadTask(self.retrieve_task(page.page_name)).config.entries
        ic = self.client.icds.retrieve(key=entry.icd)
        assert ic.name == self.device_name, (
            f"The ICD should be named {self.device_name}, got {ic.name}"
        )
        assert ic.framing == sy.icd.DelimitedFraming(), (
            f"The ICD should split lines at each newline, got {ic.framing}"
        )
        [read] = entry.messages
        message = next((m for m in ic.messages if m.key == read.message), None)
        assert message is not None, f"The ICD should hold message {read.message}"
        payload = message.payload
        assert isinstance(payload, sy.icd.TextPayload), (
            f"The message should be text, got {payload}"
        )
        positions = [
            (f.name, f.position)
            for f in payload.fields
            if isinstance(f, sy.icd.DelimitedTextField)
        ]
        expected = [(name, i) for i, name in enumerate(FIELDS)]
        assert positions == expected, (
            f"Fields should sit at {expected}, got {payload.fields}"
        )
        names = {f.key: f.name for f in payload.fields}
        return {names[b.field]: b.channel for b in read.bindings}

    def test_data_flow(self, page: TCPRead, channels: dict[str, int]) -> None:
        """Deploy created a channel for each field. Each one samples at the rate of the
        simulator and holds the values of its field."""
        self.log("Testing: Data flows on the created channels")
        assert set(channels) == set(FIELDS) and all(channels.values()), (
            f"Every field needs a channel, got {channels}"
        )
        self.assert_sample_count(page, keys=list(channels.values()))
        for name, key in channels.items():
            low, high = FIELDS[name]
            values = self.client.read(sy.TimeRange.MAX, key).to_numpy()
            assert low <= values.min() and values.max() <= high, (
                f"{name} should stay in [{low}, {high}], "
                f"got {values.min()} to {values.max()}"
            )
