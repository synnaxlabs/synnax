#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest

import synnax as sy
from synnax import video
from synnax.exceptions import NotFoundError, ValidationError
from x.strings import random_name


@pytest.fixture
def project(client: sy.Synnax) -> sy.Project:
    return client.projects.create(name=f"Video Project {uuid4()}")


@pytest.fixture
def camera(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=random_name(), data_type=sy.DataType.FLOAT32, virtual=True
    )


@pytest.mark.video
class TestVideo:
    def test_resource_id(self) -> None:
        """Should build the resource ID of a video view."""
        key = uuid4()
        assert video.resource_id(key).type == video.TYPE_RESOURCE_ID.type
        assert video.resource_id(key).key == str(key)

    def test_create(
        self, client: sy.Synnax, project: sy.Project, camera: sy.Channel
    ) -> None:
        """Should create a video view of a channel from keyword arguments."""
        made = client.videos.create(
            name="Test Stand", project=project.key, channel=camera.key
        )
        assert made.channel == camera.key
        assert client.videos.retrieve(key=made.key) == made

    def test_create_at_range(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create a video view that opens at a range."""
        rng = client.ranges.create(
            name="Hot fire",
            time_range=sy.TimeStamp.now().span_range(1 * sy.TimeSpan.SECOND),
        )
        made = client.videos.create(
            name="Test Stand", project=project.key, range=rng.key
        )
        assert made.range == rng.key

    def test_create_many(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create a list of video views, which may show no channel."""
        made = client.videos.create(
            [sy.Video(name=name, project=project.key) for name in ("A", "B")]
        )
        assert [(v.name, v.channel) for v in made] == [("A", None), ("B", None)]

    def test_create_global(self, client: sy.Synnax) -> None:
        """Should create a global video view from a Video with no project."""
        made = client.videos.create(sy.Video(name=f"Global {uuid4()}"))
        try:
            assert client.videos.retrieve(key=made.key).project is None
        finally:
            client.videos.delete(made.key)

    def test_create_missing_channel(
        self, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should raise when the Core never issued the channel."""
        with pytest.raises(ValidationError, match="never issued"):
            client.videos.create(name="Missing", project=project.key, channel=404)

    def test_dispatch_channel(
        self, client: sy.Synnax, project: sy.Project, camera: sy.Channel
    ) -> None:
        """Should set the channel and then remove it."""
        key = client.videos.create(name="Test Stand", project=project.key).key
        payload = video.SetPayload(path=["channel"], value=camera.key)
        client.videos.dispatch(key, video.set(payload))
        assert client.videos.retrieve(key=key).channel == camera.key
        client.videos.dispatch(key, video.remove(video.RemovePayload(key="channel")))
        assert client.videos.retrieve(key=key).channel is None

    def test_dispatch_range(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should set the range, keep it after its delete, and then remove it."""
        rng = client.ranges.create(
            name="Hot fire",
            time_range=sy.TimeStamp.now().span_range(1 * sy.TimeSpan.SECOND),
        )
        key = client.videos.create(name="Test Stand", project=project.key).key
        payload = video.SetPayload(path=["range"], value=str(rng.key))
        client.videos.dispatch(key, video.set(payload))
        client.ranges.delete(rng.key)
        assert client.videos.retrieve(key=key).range == rng.key
        client.videos.dispatch(key, video.remove(video.RemovePayload(key="range")))
        assert client.videos.retrieve(key=key).range is None

    def test_rename_missing(self, client: sy.Synnax) -> None:
        """Should raise when no video view has the key."""
        with pytest.raises(NotFoundError):
            client.videos.rename(uuid4(), "Missing")
