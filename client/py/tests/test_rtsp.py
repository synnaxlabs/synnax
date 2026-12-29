#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import ClassVar
from uuid import UUID, uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from x import net


@pytest.fixture
def rtsp_rack(client: sy.Synnax) -> sy.Rack:
    """Creates a rack that runs RTSP."""
    return client.racks.create(sy.Rack(name=f"RTSP {uuid4()}", integrations=["rtsp"]))


@pytest.fixture
def rtsp_camera(client: sy.Synnax, rtsp_rack: sy.Rack) -> sy.rtsp.camera.Camera:
    """Creates an RTSP camera on a rack that runs RTSP."""
    return client.rtsp.cameras.create(_new_camera(rtsp_rack))


def _new_camera(rack: sy.Rack) -> sy.rtsp.camera.Camera:
    return sy.rtsp.camera.Camera(
        rack=rack.key,
        name=f"Camera {uuid4()}",
        address=net.Address(host="camera.example.com"),
    )


def _new_video(client: sy.Synnax) -> sy.channel.Key:
    return client.channels.create(name=f"video_{uuid4().hex}", data_type="video").key


@pytest.mark.rtsp
class TestCameraClient:
    """Tests for the RTSP camera client."""

    def test_create_retrieve_delete(
        self, client: sy.Synnax, rtsp_rack: sy.Rack
    ) -> None:
        """Should create a camera, retrieve it by key and name, and delete it."""
        created = client.rtsp.cameras.create(_new_camera(rtsp_rack))
        assert client.rtsp.cameras.retrieve(created.key).name == created.name
        assert client.rtsp.cameras.retrieve(name=created.name).key == created.key
        client.rtsp.cameras.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.rtsp.cameras.retrieve(created.key)

    def test_create_and_retrieve_a_list(
        self, client: sy.Synnax, rtsp_rack: sy.Rack
    ) -> None:
        """Should create a list of cameras and retrieve them as a list."""
        created = client.rtsp.cameras.create([_new_camera(rtsp_rack) for _ in range(2)])
        keys = [c.key for c in created]
        got = client.rtsp.cameras.retrieve(key=keys)
        assert sorted(c.key for c in got) == sorted(keys)
        assert len(client.rtsp.cameras.retrieve(rack=rtsp_rack.key, limit=1)) == 1

    def test_create_with_a_password(
        self, client: sy.Synnax, rtsp_rack: sy.Rack
    ) -> None:
        """Should store a login that names its password by secret."""
        camera = _new_camera(rtsp_rack)
        password = client.secrets.create(name=f"Camera {uuid4()}", value="abc").key
        camera.auth = sy.rtsp.camera.UsernameAuth(username="viewer", password=password)
        created = client.rtsp.cameras.create(camera)
        assert client.rtsp.cameras.retrieve(created.key).auth == camera.auth

    def test_create_missing_secret(self, client: sy.Synnax, rtsp_rack: sy.Rack) -> None:
        """Should refuse a login that names a secret the Core does not hold."""
        camera = _new_camera(rtsp_rack)
        camera.auth = sy.rtsp.camera.UsernameAuth(username="viewer", password=uuid4())
        with pytest.raises(sy.ValidationError, match=r"secret \S+ does not exist"):
            client.rtsp.cameras.create(camera)

    def test_create_username_with_a_colon(
        self, client: sy.Synnax, rtsp_rack: sy.Rack
    ) -> None:
        """Should refuse a user name that a camera cannot tell from its password."""
        camera = _new_camera(rtsp_rack)
        camera.auth = sy.rtsp.camera.UsernameAuth(username="a:b")
        with pytest.raises(
            sy.ValidationError, match="must not be empty or hold a colon"
        ):
            client.rtsp.cameras.create(camera)

    def test_create_on_a_rack_without_rtsp(self, client: sy.Synnax) -> None:
        """Should refuse a camera on a rack that does not run RTSP."""
        plain = client.racks.create(name=f"Plain {uuid4()}")
        with pytest.raises(
            sy.ValidationError, match="does not run the rtsp integration"
        ):
            client.rtsp.cameras.create(_new_camera(plain))

    def test_dispatch(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should apply a set action and keep the other fields."""
        name = f"Renamed {uuid4()}"
        client.rtsp.cameras.dispatch(
            rtsp_camera.key,
            sy.rtsp.camera.set(sy.rtsp.camera.SetPayload(path=["name"], value=name)),
        )
        stored = client.rtsp.cameras.retrieve(rtsp_camera.key)
        assert stored.name == name
        assert stored.address == rtsp_camera.address

    def test_dispatch_to_a_missing_camera(self, client: sy.Synnax) -> None:
        """Should raise a NotFoundError for a camera that does not exist."""
        with pytest.raises(sy.NotFoundError):
            client.rtsp.cameras.dispatch(
                uuid4(),
                sy.rtsp.camera.set(sy.rtsp.camera.SetPayload(path=["name"], value="X")),
            )


@pytest.mark.rtsp
class TestCamera:
    """Tests for the typed RTSP camera resource."""

    KEY = UUID("22222222-2222-4222-8222-222222222222")
    CAMERA: ClassVar[dict[str, object]] = {
        "key": KEY,
        "rack": 1,
        "name": "Test Stand Camera",
        "address": {"host": "camera.example.com"},
    }

    def test_defaults(self) -> None:
        """Should use plaintext and no login by default."""
        camera = sy.rtsp.camera.Camera.model_validate(self.CAMERA)
        assert camera.address.port is None
        assert camera.transport == sy.tls.PlaintextTransport()
        assert camera.auth == sy.rtsp.camera.NoneAuth()

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"address": {"host": ""}},
            {"auth": {"type": "username", "username": "a", "password": "x"}},
        ],
    )
    def test_invalid(self, change: dict[str, object]) -> None:
        """Should reject a camera that the Core refuses."""
        with pytest.raises(ValidationError):
            sy.rtsp.camera.Camera.model_validate({**self.CAMERA, **change})

    def test_resource_id(self) -> None:
        """Should name the camera by its key under the rtsp_camera type."""
        assert sy.rtsp.camera.resource_id(self.KEY).type == "rtsp_camera"
        assert sy.rtsp.camera.resource_id(self.KEY).key == str(self.KEY)


@pytest.mark.rtsp
class TestReadTask:
    """Tests for the RTSP read task."""

    def test_create_and_retrieve(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should store a read task and retrieve it with its config."""
        task = sy.rtsp.ReadTask(
            name=f"Video {uuid4()}",
            device=rtsp_camera.key,
            path="/cam/realmonitor?channel=1&subtype=0",
            data_saving_disabled=True,
        )
        client.tasks.configure(task)
        got = sy.rtsp.ReadTask(client.tasks.retrieve(name=task.name))
        assert got.config.device == rtsp_camera.key
        assert got.config.path == "/cam/realmonitor?channel=1&subtype=0"
        assert got.config.data_saving_disabled is True
        assert got.config.auto_start is False

    def test_configure_keeps_the_channel(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should store the channel that the task names."""
        channel = _new_video(client)
        task = sy.rtsp.ReadTask(
            name=f"Video {uuid4()}",
            device=rtsp_camera.key,
            path="/live",
            channel=channel,
        )
        client.tasks.configure(task)
        got = sy.rtsp.ReadTask(client.tasks.retrieve(name=task.name))
        assert got.config.channel == channel

    def test_configure_a_channel_with_no_video(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should refuse a channel that holds no video."""
        channel = client.channels.create(
            name=f"value_{uuid4().hex}", data_type="float32", virtual=True
        ).key
        task = sy.rtsp.ReadTask(
            name=f"Video {uuid4()}",
            device=rtsp_camera.key,
            path="/live",
            channel=channel,
        )
        with pytest.raises(sy.ValidationError, match="a camera needs a video channel"):
            client.tasks.configure(task)

    def test_configure_creates_the_channel(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should create the video channel of a task that names none."""
        task = sy.rtsp.ReadTask(
            name=f"Video {uuid4()}", device=rtsp_camera.key, path="/live"
        )
        client.tasks.configure(task)
        got = sy.rtsp.ReadTask(client.tasks.retrieve(name=task.name))
        channel = client.channels.retrieve(got.config.channel)
        assert channel.data_type == sy.DataType.VIDEO

    def test_configure_with_no_camera(self, client: sy.Synnax) -> None:
        """Should refuse a task that names no camera."""
        task = sy.rtsp.ReadTask(name=f"Video {uuid4()}", path="/live")
        with pytest.raises(sy.ValidationError, match="choose a camera"):
            client.tasks.configure(task)

    def test_configure_with_a_missing_camera(self, client: sy.Synnax) -> None:
        """Should refuse a task whose camera does not exist."""
        task = sy.rtsp.ReadTask(name=f"Video {uuid4()}", device=uuid4(), path="/live")
        with pytest.raises(sy.ValidationError, match="does not exist"):
            client.tasks.configure(task)

    def test_rejects_a_device_that_is_not_a_key(self) -> None:
        """Should reject a device that is not a camera key."""
        with pytest.raises(ValidationError):
            sy.rtsp.ReadConfig.model_validate({"device": "camera-1"})
