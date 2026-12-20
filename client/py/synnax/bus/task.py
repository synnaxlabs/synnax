#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from synnax import task
from synnax.bus.types_gen import BaseReadEntry, ReadEntry, WriteTarget


class ReadTask[C: BaseModel, K, E: BaseReadEntry = ReadEntry](
    task.StarterStopperMixin, task.JSONConfigMixin[C], task.Protocol
):
    """The base of a task that reads the ICD messages of a bus device. A subclass sets
    ``TYPE`` and ``_config_t``, its config type, and documents the parameters. ``E`` is
    the type of the entries of the config.
    """

    _config_t: type[C]
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: K | None = None,
        name: str = "",
        data_saving_disabled: bool = False,
        auto_start: bool = False,
        entries: list[E] | None = None,
    ) -> None:
        if self._wrap(internal, name, self._config_t):
            return
        self.config = self._config_t(
            device=device,
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
            entries=entries if entries is not None else [],
        )


class WriteTask[C: BaseModel, K](
    task.StarterStopperMixin, task.JSONConfigMixin[C], task.Protocol
):
    """The base of a task that sends ICD messages on a bus device. A subclass sets
    ``TYPE`` and ``_config_t``, its config type, and documents the parameters.
    """

    _config_t: type[C]
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: K | None = None,
        name: str = "",
        auto_start: bool = False,
        targets: list[WriteTarget] | None = None,
    ) -> None:
        if self._wrap(internal, name, self._config_t):
            return
        self.config = self._config_t(
            device=device,
            auto_start=auto_start,
            targets=targets if targets is not None else [],
        )
