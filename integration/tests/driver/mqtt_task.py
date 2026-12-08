#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""MQTT-specific task test cases."""

from abc import abstractmethod
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from typing import override

from examples.mqtt_sim import MQTTSim
from examples.simulators.device_sim import DeviceSim

import synnax as sy
from synnax import mqtt
from tests.driver.simulator_case import CORE_RACK_NAME, SimulatorCase
from tests.driver.task import (
    ReadTaskCase,
    WriteTaskCase,
    create_json_read,
    create_json_write,
)
from x import net
from x.telem import SampleValue, to_float

WRITE_TIMEOUT = 20 * sy.TimeSpan.SECOND


def create_plain_entry(
    client: sy.Synnax,
    *,
    topic: str,
    bindings: list[tuple[sy.icd.JSONField, int]],
    index: sy.icd.JSONField | None = None,
    qos: mqtt.QoS = "at_most_once",
    retained_ignored: bool = False,
) -> mqtt.PlainReadEntry:
    """Create an ICD with one JSON message, named after topic, that holds the fields of
    bindings. Return a plain entry that reads topic as that message.

    :param bindings: Each field of the message, with the channel it writes to.
    :param index: The field of bindings whose channel indexes the others. None stamps
        each sample with its arrival time.
    """
    icd, message = create_json_read(client, topic, bindings, index)
    return mqtt.PlainReadEntry(
        topic=topic,
        qos=qos,
        retained_ignored=retained_ignored,
        icd=icd,
        messages=[message],
    )


def create_plain_target(
    client: sy.Synnax,
    *,
    topic: str,
    bindings: list[tuple[sy.icd.JSONField, int]],
    fields: list[sy.icd.JSONField] | None = None,
) -> mqtt.PlainWriteTarget:
    """Create an ICD with one JSON message, named after topic, that holds the fields of
    bindings and fields. Return a plain target that sends that message to topic.

    :param bindings: Each field that a command channel fills, with the channel.
    :param fields: The other fields of the message. Each sends its default.
    """
    icd, message = create_json_write(client, topic, bindings, fields)
    return mqtt.PlainWriteTarget(topic=topic, icd=icd, message=message)


@contextmanager
def run_reader(
    client: sy.Synnax,
    *,
    device: mqtt.broker.Key,
    name: str,
    channel: str,
    data_type: sy.DataType,
    entry: Callable[[sy.Channel], mqtt.ReadEntry],
) -> Iterator[sy.Channel]:
    """Run a read task of one entry that writes to a new virtual channel. On exit,
    delete the task and the channel.

    :param device: The key of the broker to read from.
    :param name: The name of the read task.
    :param channel: The name of the virtual channel.
    :param data_type: The data type of the virtual channel.
    :param entry: Returns the entry of the task for the virtual channel.
    :returns: A context that yields the virtual channel.
    """
    ch = client.channels.create(
        name=channel, data_type=data_type, virtual=True, retrieve_if_name_exists=True
    )
    reader = mqtt.ReadTask(name=name, device=device, entries=[entry(ch)])
    client.tasks.configure(reader)
    try:
        with reader.run():
            yield ch
    finally:
        client.tasks.delete(reader.key)
        client.channels.delete([ch.key])


def write_until(
    client: sy.Synnax,
    *,
    channel: sy.Channel,
    value: float,
    watched: sy.Channel,
    matches: Callable[[SampleValue], bool] | None = None,
) -> SampleValue:
    """Write ``value`` to ``channel`` until a sample of ``watched`` matches, for at most
    20 seconds. A message sent before its subscriber or Sparkplug birth is ready is
    lost, so each pass writes the value again.

    :param matches: Whether a sample of ``watched`` ends the wait. By default, a sample
        that equals ``value``.
    :returns: The sample that matched.
    :raises AssertionError: If no sample matches in time.
    """
    last: SampleValue | None = None
    timer = sy.Timer()
    with client.open_streamer([watched.key]) as streamer:
        with client.open_writer(
            start=sy.Timestamp.now(), channels=[channel.index, channel.key]
        ) as writer:
            while timer.elapsed() < WRITE_TIMEOUT:
                writer.write({channel.index: sy.Timestamp.now(), channel.key: value})
                frame = streamer.read(timeout=1)
                if frame is None or watched.key not in frame:
                    continue
                last = frame[watched.key][-1]
                done = to_float(last) == value if matches is None else matches(last)
                if done:
                    return last
    raise AssertionError(
        f"{watched.name} did not match within {WRITE_TIMEOUT}, last sample: {last}"
    )


class MQTTBrokerCase(SimulatorCase):
    """Runs the mock MQTT plant and connects its broker on the rack of the Driver
    inside the Core."""

    sim_classes = [MQTTSim]
    rack_name = CORE_RACK_NAME

    broker: mqtt.broker.Broker | None = None

    @override
    def _connect_device_for(self, sim_cls: type[DeviceSim]) -> None:
        # The MQTT sim has a typed broker, not a device. It connects here, before the
        # task setup that needs the broker.
        if issubclass(sim_cls, MQTTSim):
            self.broker = self._connect_broker()
        else:
            super()._connect_device_for(sim_cls)

    def _connect_broker(self) -> mqtt.broker.Broker:
        """Get or create the broker of the simulator on the device rack."""
        rack = self.device_rack().key
        try:
            existing = self.client.mqtt.brokers.retrieve(name=MQTTSim.device_name)
        except sy.NotFoundError:
            return self.client.mqtt.brokers.create(
                mqtt.broker.Broker(
                    rack=rack,
                    name=MQTTSim.device_name,
                    address=net.Address(host=MQTTSim.host, port=MQTTSim.port),
                )
            )
        # A sim broker only exists for its sim, so one found here is a leftover from a
        # killed teardown; adopt it so this run's teardown reclaims it.
        if existing.rack != rack:
            self.client.mqtt.brokers.dispatch(
                existing.key,
                mqtt.broker.set(mqtt.broker.SetPayload(path=["rack"], value=rack)),
            )
        return existing

    def broker_key(self) -> mqtt.broker.Key:
        """Return the key of the broker of the simulator."""
        assert self.broker is not None
        return self.broker.key

    def delete_test_servers(self) -> None:
        super().delete_test_servers()
        self.delete_broker()

    def delete_broker(self) -> None:
        """Delete the broker of the simulator. Its bindings keep their channels from
        deletion, so a teardown that deletes channels calls this first."""
        if self.broker is None:
            return
        self.client.mqtt.brokers.delete(self.broker.key)
        self.broker = None

    def teardown(self) -> None:
        """Run the remaining teardown, which deletes the tasks, then delete the
        broker."""
        try:
            super().teardown()
        finally:
            with self._try_to("delete the MQTT broker"):
                self.delete_broker()


class MQTTReadTaskCase(MQTTBrokerCase, ReadTaskCase[mqtt.ReadTask]):
    """Base class for MQTT read task tests."""

    EVENT_DRIVEN = True
    # The rate at which the simulator publishes each topic.
    SAMPLE_RATE = 10 * sy.Rate.HZ
    TASK_DURATION = 3 * sy.TimeSpan.SECOND

    @staticmethod
    @abstractmethod
    def create_channels(client: sy.Synnax) -> list[mqtt.ReadEntry]:
        """Create the channels of the task and return its entries."""
        ...

    def create(
        self,
        *,
        device: sy.Device,
        task_name: str,
        sample_rate: sy.Rate,
        stream_rate: sy.Rate,
    ) -> mqtt.ReadTask:
        return mqtt.ReadTask(
            name=task_name,
            device=self.broker_key(),
            entries=self.create_channels(self.client),
        )

    def _channel_keys(self, task: mqtt.ReadTask) -> list[int]:
        keys: list[int] = []
        for entry in task.config.entries:
            if isinstance(entry, mqtt.SparkplugReadEntry):
                keys.append(entry.channel)
                continue
            keys.extend(
                b.channel for m in entry.messages for b in m.bindings if b.channel != 0
            )
        return keys


class MQTTWriteTaskCase(MQTTBrokerCase, WriteTaskCase[mqtt.WriteTask]):
    """Base class for MQTT write task tests."""

    @staticmethod
    @abstractmethod
    def create_channels(client: sy.Synnax) -> list[mqtt.WriteTarget]:
        """Create the command channels of the task and return its targets."""
        ...

    def create(
        self,
        *,
        device: sy.Device,
        task_name: str,
        sample_rate: sy.Rate,
        stream_rate: sy.Rate,
    ) -> mqtt.WriteTask:
        return mqtt.WriteTask(
            name=task_name,
            device=self.broker_key(),
            targets=self.create_channels(self.client),
        )

    def _channel_keys(self, task: mqtt.WriteTask) -> list[int]:
        keys: list[int] = []
        for t in task.config.targets:
            if isinstance(t, mqtt.SparkplugWriteTarget):
                keys.append(t.channel)
            else:
                keys.extend(
                    b.channel
                    for b in t.message.bindings
                    if isinstance(b, sy.icd.ChannelWriteBinding) and b.channel != 0
                )
        return keys
