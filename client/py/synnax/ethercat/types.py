#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence
from typing import Literal

from synnax import task
from synnax.ethercat import slave as slave_
from synnax.ethercat.types_gen import (
    ReadChannel,
    ReadConfig,
    SlaveStartupParameters,
    WriteChannel,
    WriteConfig,
)
from synnax.exceptions import MultipleFoundError, NotFoundError
from synnax.telem import CrudeRate, Rate


class ReadTask(
    task.StarterStopperMixin, task.JSONConfigMixin[ReadConfig], task.Protocol
):
    """A read task for sampling data from EtherCAT slave devices.

    Each channel reads one PDO entry by its CoE address. Use find_entry to get the
    address of an entry by name.

    :param name: A human-readable name for the task.
    :param sample_rate: The rate at which to sample data from slaves (Hz).
    :param stream_rate: The rate at which data is streamed to Synnax (Hz).
    :param data_saving_disabled: Whether to only stream data for real-time consumption
        instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when configured.
    :param channels: The input channels to acquire data from (EntryReadChannel).
    :param startup_parameters: The CoE objects the task writes to each slave before the
        slave moves to SAFE-OP, such as the range of an input.
    """

    TYPE = "ethercat_read"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        name: str = "",
        sample_rate: CrudeRate = 10,
        stream_rate: CrudeRate = 5,
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        channels: Sequence[ReadChannel] | None = None,
        startup_parameters: Sequence[SlaveStartupParameters] | None = None,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = ReadConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = ReadConfig(
            sample_rate=Rate(sample_rate),
            stream_rate=Rate(stream_rate),
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            channels=list(channels) if channels is not None else [],
            startup_parameters=(
                list(startup_parameters) if startup_parameters is not None else []
            ),
        )
        task.assign_keys(self.config.channels)


class WriteTask(
    task.StarterStopperMixin, task.JSONConfigMixin[WriteConfig], task.Protocol
):
    """A write task for sending commands to EtherCAT slave devices.

    If a channel specifies a state_channel, the current PDO value is written back to
    Synnax at the configured state_rate.

    :param name: A human-readable name for the task.
    :param state_rate: Rate at which state feedback is written to Synnax (Hz).
    :param execution_rate: Rate at which commands are executed on the bus (Hz).
    :param data_saving_disabled: Whether to only stream state data for real-time
        consumption instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically when configured.
    :param channels: The output channels to write to (EntryWriteChannel).
    """

    TYPE = "ethercat_write"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        name: str = "",
        state_rate: CrudeRate = 25,
        execution_rate: CrudeRate = 1000,
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        channels: Sequence[WriteChannel] | None = None,
    ) -> None:
        if internal is not None:
            self._internal = internal
            self.config = WriteConfig.model_validate(internal.config)
            return
        self._internal = task.Task(name=name, type=self.TYPE)
        self.config = WriteConfig(
            state_rate=Rate(state_rate),
            execution_rate=Rate(execution_rate),
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            channels=list(channels) if channels is not None else [],
        )
        task.assign_keys(self.config.channels)


def find_entry(
    slave: slave_.Slave,
    name: str,
    *,
    pdo_name: str | None = None,
    direction: Literal["input", "output"] = "input",
) -> slave_.InputEntry | slave_.OutputEntry:
    """Finds the PDO entry with the given name among the scanned entries of a slave.

    Entries that share a CoE address are the same object, so they count as one match.

    :param slave: The EtherCAT slave.
    :param name: The entry name (e.g. "Input").
    :param pdo_name: The name of the PDO that holds the entry (e.g. "Channel 1").
        Necessary when more than one PDO holds an entry with the same name.
    :param direction: "input" for TxPDO entries, "output" for RxPDO entries.
    :returns: The entry, with the index, sub_index, and data_type for an entry
        channel.
    :raises NotFoundError: If no entry matches.
    :raises MultipleFoundError: If entries at different addresses match.
    """
    entries: Sequence[slave_.InputEntry | slave_.OutputEntry] = (
        slave.pdos.inputs if direction == "input" else slave.pdos.outputs
    )
    matches: dict[tuple[int, int], slave_.InputEntry | slave_.OutputEntry] = {}
    for entry in entries:
        if entry.name != name or (pdo_name is not None and entry.pdo_name != pdo_name):
            continue
        matches.setdefault((entry.index, entry.sub_index), entry)
    target = f"{direction} entry {name!r}"
    if pdo_name is not None:
        target += f" in PDO {pdo_name!r}"
    if len(matches) == 0:
        raise NotFoundError(f"no {target} on module {slave.name!r}")
    if len(matches) > 1:
        found = ", ".join(_format(e) for e in matches.values())
        message = f"{target} on module {slave.name!r} matches {found}"
        if pdo_name is None:
            message += ". Pass pdo_name to pick one"
        raise MultipleFoundError(message)
    return next(iter(matches.values()))


def _format(entry: slave_.InputEntry | slave_.OutputEntry) -> str:
    address = f"0x{entry.index:04X}:{entry.sub_index:02X}"
    return address if entry.pdo_name is None else f"{address} ({entry.pdo_name})"
