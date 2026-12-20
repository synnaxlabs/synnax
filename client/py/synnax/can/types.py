#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from synnax.bus import task as bus_task
from synnax.can.bus.types_gen import Key as BusKey
from synnax.can.types_gen import ReadConfig, ReadEntry, WriteConfig


class ReadTask(bus_task.ReadTask[ReadConfig, BusKey, ReadEntry]):
    """A read task that reads the frames of a CAN bus as ICD messages and writes their
    fields to Synnax channels.

    :param device: The key of the CAN bus to read from.
    :param name: A human-readable name for the task.
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically.
    :param entries: The devices on the bus and the messages each one sends.
    """

    TYPE = "can_read"
    _config_t = ReadConfig


class WriteTask(bus_task.WriteTask[WriteConfig, BusKey]):
    """A write task that sends ICD messages as frames on a CAN bus from the values
    written to the command channels of its targets.

    :param device: The key of the CAN bus to write to.
    :param name: A human-readable name for the task.
    :param auto_start: Whether to start the task automatically.
    :param targets: The messages to send on the bus.
    """

    TYPE = "can_write"
    _config_t = WriteConfig
