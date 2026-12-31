#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from synnax import channel as channel_, task
from synnax.rtsp import camera
from synnax.rtsp.types_gen import ReadConfig


class ReadTask(
    task.StarterStopperMixin, task.JSONConfigMixin[ReadConfig], task.Protocol
):
    """A read task that writes one stream of an RTSP camera to a video channel.

    :param device: The key of the camera to read from.
    :param path: The path of the stream to read.
    :param channel: The key of the video channel that receives the stream. When
        it is 0, configuring the task creates a channel, so a script that configures the
        task again names the channel to keep writing to it.
    :param name: A human-readable name for the task.
    :param data_saving_disabled: Whether to only stream the video for real-time
        consumption instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically.
    """

    TYPE = "rtsp_read"
    _internal: task.Task

    def __init__(
        self,
        internal: task.Task | None = None,
        *,
        device: camera.Key | None = None,
        path: str = "",
        channel: channel_.Key = 0,
        name: str = "",
        data_saving_disabled: bool = False,
        auto_start: bool = False,
    ) -> None:
        if self._wrap(internal, name, ReadConfig):
            return
        self.config = ReadConfig(
            device=device,
            path=path,
            channel=channel,
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
        )
