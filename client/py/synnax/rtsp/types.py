#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from synnax import task
from synnax.rtsp import camera
from synnax.rtsp.types_gen import ReadConfig


class ReadTask(
    task.StarterStopperMixin, task.JSONConfigMixin[ReadConfig], task.Protocol
):
    """A read task that writes one stream of an RTSP camera to a video channel.

    :param device: The key of the camera to read from.
    :param path: The path of the stream to read. The camera binds it to the channel
        that receives the video.
    :param name: A human-readable name for the task.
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
        name: str = "",
        auto_start: bool = False,
    ) -> None:
        if self._wrap(internal, name, ReadConfig):
            return
        self.config = ReadConfig(device=device, path=path, auto_start=auto_start)
