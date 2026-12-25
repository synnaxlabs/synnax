#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import override

from freighter import UnaryClient
from synnax import channel as channel_, task
from synnax.exceptions import ValidationError
from synnax.rtsp import camera
from synnax.rtsp.types_gen import ReadConfig


class ReadTask(
    task.StarterStopperMixin, task.JSONConfigMixin[ReadConfig], task.Protocol
):
    """A read task that writes one stream of an RTSP camera to a video channel.

    :param device: The key of the camera to read from.
    :param path: The path of the stream to read.
    :param channel: The key of the video channel that receives the stream. Configuring
        the task binds it to the path on the camera, for every task that reads the path.
        When it is 0, the binding on the camera stays as it is.
    :param name: A human-readable name for the task.
    :param data_saving_disabled: Whether to only stream the video for real-time
        consumption instead of saving it permanently within Synnax.
    :param auto_start: Whether to start the task automatically.
    """

    TYPE = "rtsp_read"
    _internal: task.Task
    _channel: channel_.Key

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
        self._channel = channel
        if self._wrap(internal, name, ReadConfig):
            return
        self.config = ReadConfig(
            device=device,
            path=path,
            data_saving_disabled=data_saving_disabled,
            auto_start=auto_start,
        )

    @override
    def write_bindings(self, client: UnaryClient) -> None:
        """Binds the channel of the task to its path on the camera. The binding replaces
        those of the same path and of the same channel.

        :raises NotFoundError: If the camera does not exist.
        :raises ValidationError: If the task has a channel and no camera.
        """
        if self._channel == 0:
            return
        if self.config.device is None:
            raise ValidationError("Select a camera for the task")
        cameras = camera.Client(client=client)
        reads = cameras.retrieve(self.config.device).reads
        read = camera.Read(path=self.config.path, channel=self._channel)
        same = [r for r in reads if read.path == r.path or read.channel == r.channel]
        if [(r.path, r.channel) for r in same] == [(read.path, read.channel)]:
            return
        cameras.dispatch(
            self.config.device,
            [
                *(
                    camera.remove(camera.RemovePayload(path=["reads"], key=r.key))
                    for r in same
                ),
                camera.insert(
                    camera.InsertPayload(
                        path=["reads"], value=read.model_dump(mode="json")
                    )
                ),
            ],
        )
