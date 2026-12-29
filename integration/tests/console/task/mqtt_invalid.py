#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""MQTT invalid configuration tests through the Console.

The Console form blocks invalid settings before they reach the Driver and renders a
field error. No field shows the error for a config with no enabled entries, so the
footer shows that failure. A broker that is down and a channel another task writes are
only found at runtime, so the Driver reports those.
"""

from examples.mqtt_sim import MQTTSim

from console.task.mqtt import BROKER_FIELD_LABEL, MQTTRead
from synnax import mqtt
from tests.console.task.mqtt_case import MQTTCase
from x import net

TOPIC = "plant/sensors"
WILDCARD_TOPIC = "plant/+"
NO_ENTRIES_ERROR = "At least one entry must be enabled"


class MQTTInvalidConfig(MQTTCase):
    """Verify invalid MQTT read task configurations are rejected.

    A new task takes the only configured broker, so a second broker leaves it empty.

    Tests (run sequentially on one task page):
        1. No broker selected: the form blocks the deploy.
        2. Wildcard topic: the form blocks the deploy at the topic field.
        3. No enabled entries: the form blocks the deploy, the footer shows the
           failure, and the task does not start.
        4. Broker down: the Driver warns until the broker returns, then runs.
        5. Duplicate channel: a second task that writes a channel of the first one
           is rejected while the first one runs.
    """

    second: mqtt.broker.Broker | None = None

    def delete_test_servers(self) -> None:
        """Delete the second broker too."""
        super().delete_test_servers()
        if self.second is not None:
            self.client.mqtt.brokers.delete(self.second.key)
            self.second = None

    def run(self) -> None:
        page = self.test_no_device()
        self.test_wildcard_topic(page)
        self.test_no_enabled_entries(page)
        self.test_broker_down(page)
        self.test_duplicate_channel(page)

    def test_no_device(self) -> MQTTRead:
        self.log("Testing: No broker selected")
        rack = self.client.racks.retrieve(name=self.rack_name)
        self.second = self.client.mqtt.brokers.create(
            mqtt.broker.Broker(
                rack=rack.key,
                name=f"{self.device_name} 2",
                address=net.Address(host=MQTTSim.host, port=MQTTSim.port),
            ),
            rename_if_taken=True,
        )
        page = self.create_page(MQTTRead, prefix="MQTT Console Invalid")
        self.assert_device_required(page, label=BROKER_FIELD_LABEL)
        return page

    def test_wildcard_topic(self, page: MQTTRead) -> None:
        self.log("Testing: Wildcard topic")
        self.select_broker(page)
        page.add_topics([TOPIC])
        page.select_entry(TOPIC)
        page.set_topic(WILDCARD_TOPIC)
        page.deploy(expect=None)
        message = page.field_help_text("Topic")
        assert message == "Topic must not hold the wildcards + or #", (
            f"Topic field should report the wildcard, got '{message}'"
        )
        self.assert_not_deployed(page, label="wildcard topic")

    def test_no_enabled_entries(self, page: MQTTRead) -> None:
        self.log("Testing: No enabled entries")
        page.set_topic(TOPIC)
        page.disable_entry(TOPIC)
        page.deploy(expect=None)
        status = page.wait_for_status_variant(("error",))
        assert status.message == "Failed to start task", (
            f"The footer should report the failed start, got '{status.message}'"
        )
        assert NO_ENTRIES_ERROR in status.description, (
            f"The footer should hold the form's error, got '{status.description}'"
        )
        assert not page.is_running(), "The task should not start with no entries"

    def test_broker_down(self, page: MQTTRead) -> None:
        """Deploy against a stopped broker; the task warns, then reads once the
        broker is back."""
        self.log("Testing: Broker down (runtime)")
        page.enable_entry(TOPIC)
        self.cleanup_simulator()
        self.assert_driver_rejects(page, label="broker down")
        self.start_simulator()
        page.wait_for_status(page.STARTED_MESSAGE, timeout=60000)
        self.console.tasks.wait_for_state(page.page_name, "running")

    def test_duplicate_channel(self, page: MQTTRead) -> None:
        """Deploy a second task that reads into a channel of the first one while that
        one runs; the Driver rejects the writer."""
        self.log("Testing: Duplicate channel (two tasks on same channel)")
        # Page objects locate their pane by task type, so the first tab closes before a
        # second read task opens.
        self.console.close_all_tabs()
        second = self.create_page(MQTTRead, prefix="MQTT Console Duplicate")
        self.select_broker(second)
        second.add_topics([TOPIC])
        field = second.fields(TOPIC)[0]
        [entry] = mqtt.ReadTask(self.retrieve_task(page.page_name)).config.entries
        assert isinstance(entry, mqtt.PlainReadEntry)
        held = self.client.channels.retrieve(entry.messages[0].bindings[0].channel)
        second.set_channel(TOPIC, field, held.name)
        self.assert_driver_rejects(second, label="duplicate channel")
        self.console.tasks.stop(page.page_name)
