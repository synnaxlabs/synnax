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
from pydantic import JsonValue, ValidationError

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


def _reads(
    client: sy.Synnax, camera: sy.rtsp.camera.Camera
) -> list[tuple[str, sy.channel.Key]]:
    stored = client.rtsp.cameras.retrieve(camera.key)
    return [(r.path, r.channel) for r in stored.reads]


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
        client.rtsp.cameras.dispatch(
            rtsp_camera.key,
            sy.rtsp.camera.set(
                sy.rtsp.camera.SetPayload(path=["name"], value="Renamed")
            ),
        )
        stored = client.rtsp.cameras.retrieve(rtsp_camera.key)
        assert stored.name == "Renamed"
        assert stored.address == rtsp_camera.address

    def test_dispatch_duplicate_path(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should refuse two reads of one path."""
        reads: list[JsonValue] = [
            {"key": "a", "path": "/live", "channel": 1},
            {"key": "b", "path": "/live", "channel": 2},
        ]
        with pytest.raises(sy.ValidationError, match="duplicates the read of /live"):
            client.rtsp.cameras.dispatch(
                rtsp_camera.key,
                sy.rtsp.camera.set(
                    sy.rtsp.camera.SetPayload(path=["reads"], value=reads)
                ),
            )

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
        """Should use plaintext, no login, and no reads by default."""
        camera = sy.rtsp.camera.Camera.model_validate(self.CAMERA)
        assert camera.address.port is None
        assert camera.transport == sy.tls.PlaintextTransport()
        assert camera.auth == sy.rtsp.camera.NoneAuth()
        assert camera.reads == []

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"address": {"host": ""}},
            {"auth": {"type": "username", "username": "a", "password": "x"}},
            {"reads": [{"path": "live", "channel": 1}]},
            {"reads": [{"path": "/live 1", "channel": 1}]},
            {"reads": [{"path": "/live", "channel": 0}]},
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

    def test_configure_binds_the_channel(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should bind the channel to the path once, however often it is configured."""
        channel = _new_video(client)
        for _ in range(2):
            client.tasks.configure(
                sy.rtsp.ReadTask(
                    name=f"Video {uuid4()}",
                    device=rtsp_camera.key,
                    path="/live",
                    channel=channel,
                )
            )
        assert _reads(client, rtsp_camera) == [("/live", channel)]

    def test_configure_replaces_the_bindings_of_its_path_and_channel(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should replace the binding of the same path and of the same channel, and keep
        the others."""
        old, moved, kept = (_new_video(client) for _ in range(3))
        reads: list[JsonValue] = [
            {"key": "a", "path": "/live", "channel": old},
            {"key": "b", "path": "/other", "channel": moved},
            {"key": "c", "path": "/kept", "channel": kept},
        ]
        client.rtsp.cameras.dispatch(
            rtsp_camera.key,
            sy.rtsp.camera.set(sy.rtsp.camera.SetPayload(path=["reads"], value=reads)),
        )
        client.tasks.configure(
            sy.rtsp.ReadTask(
                name=f"Video {uuid4()}",
                device=rtsp_camera.key,
                path="/live",
                channel=moved,
            )
        )
        assert sorted(_reads(client, rtsp_camera)) == [
            ("/kept", kept),
            ("/live", moved),
        ]

    def test_configure_with_no_channel_keeps_the_bindings(
        self, client: sy.Synnax, rtsp_camera: sy.rtsp.camera.Camera
    ) -> None:
        """Should leave the camera as it is when the task names no channel."""
        channel = _new_video(client)
        for ch in (channel, 0):
            client.tasks.configure(
                sy.rtsp.ReadTask(
                    name=f"Video {uuid4()}",
                    device=rtsp_camera.key,
                    path="/live",
                    channel=ch,
                )
            )
        assert _reads(client, rtsp_camera) == [("/live", channel)]

    def test_configure_a_channel_with_no_camera(self, client: sy.Synnax) -> None:
        """Should refuse a channel when the task names no camera."""
        task = sy.rtsp.ReadTask(name=f"Video {uuid4()}", path="/live", channel=1)
        with pytest.raises(sy.ValidationError, match="Select a camera for the task"):
            client.tasks.configure(task)

    def test_configure_a_channel_with_a_missing_camera(self, client: sy.Synnax) -> None:
        """Should refuse a channel when the camera does not exist."""
        task = sy.rtsp.ReadTask(
            name=f"Video {uuid4()}", device=uuid4(), path="/live", channel=1
        )
        with pytest.raises(sy.NotFoundError):
            client.tasks.configure(task)

    def test_rejects_a_device_that_is_not_a_key(self) -> None:
        """Should reject a device that is not a camera key."""
        with pytest.raises(ValidationError):
            sy.rtsp.ReadConfig.model_validate({"device": "camera-1"})
