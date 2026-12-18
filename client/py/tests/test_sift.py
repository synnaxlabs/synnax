#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, ClassVar
from uuid import UUID

import pytest
from pydantic import ValidationError

import synnax as sy
from x import net
from x.strings import random_name


def _create_environment(
    client: sy.Synnax, rack: sy.Rack
) -> sy.sift.environment.Environment:
    api_key = client.secrets.create(name="Sift API key", value="key").key
    return client.sift.environments.create(
        sy.sift.environment.Environment(
            rack=rack.key,
            name=random_name(),
            address=net.Address(host="localhost", port=1),
            transport=sy.sift.environment.PlaintextTransport(),
            api_key=api_key,
        )
    )


@pytest.fixture
def sift_environment(client: sy.Synnax) -> sy.sift.environment.Environment:
    """A Sift environment on the rack of the Core, at an unreachable address."""
    rack = client.racks.retrieve(embedded=True, integrations=sy.sift.INTEGRATION)[0]
    return _create_environment(client, rack)


@pytest.mark.sift
class TestSiftStreamTask:
    KEY = UUID("22222222-2222-4222-8222-222222222222")

    def test_config_defaults(self) -> None:
        """Should fill the config from the arguments and default the rest."""
        tsk = sy.sift.StreamTask(device=self.KEY, asset="Stand 1", channels=[1, 2])
        assert tsk.config.device == self.KEY
        assert tsk.config.asset == "Stand 1"
        assert tsk.config.channels == [1, 2]
        assert tsk.config.labels == []
        assert tsk.config.auto_start is False

    def test_parse_internal(self) -> None:
        """Should parse the config of a stored task."""
        internal = sy.Task(
            name="stream",
            type=sy.sift.StreamTask.TYPE,
            config={"device": str(self.KEY), "asset": "Stand 1", "channels": [3]},
        )
        cfg = sy.sift.StreamTask(internal).config
        assert cfg.device == self.KEY
        assert cfg.channels == [3]

    def test_no_environment(self) -> None:
        """Should leave the environment empty when the task names none."""
        assert sy.sift.StreamTask(asset="Stand 1").config.device is None


@pytest.mark.sift
class TestSiftUpload:
    def test_no_range_or_time_range(
        self, client: sy.Synnax, sift_environment: sy.sift.environment.Environment
    ) -> None:
        """Should raise when the upload names no data."""
        with pytest.raises(RuntimeError, match="a range or a time range is required"):
            sy.sift.upload(
                client.tasks, sift_environment, asset="Stand 1", channels=[1]
            )

    def test_future_time_range(
        self,
        client: sy.Synnax,
        sift_environment: sy.sift.environment.Environment,
        indexed_pair: tuple[sy.Channel, sy.Channel],
    ) -> None:
        """Should send the time range to the Core, which rejects a future one."""
        _, data = indexed_pair
        start = sy.Timestamp.now() + sy.TimeSpan.HOUR
        with pytest.raises(RuntimeError, match="starts in the future"):
            sy.sift.upload(
                client.tasks,
                sift_environment,
                asset="Stand 1",
                channels=[data.key],
                time_range=sy.TimeRange(start, start + sy.TimeSpan.SECOND),
            )

    def test_range(
        self,
        client: sy.Synnax,
        sift_environment: sy.sift.environment.Environment,
        indexed_pair: tuple[sy.Channel, sy.Channel],
    ) -> None:
        """Should upload a range, and name the status after it."""
        _, data = indexed_pair
        end = sy.Timestamp.now() - sy.TimeSpan.SECOND
        rng = client.ranges.create(
            name=random_name(),
            time_range=sy.TimeRange(end - sy.TimeSpan.SECOND, end),
        )
        key = sy.sift.upload(
            client.tasks,
            sift_environment,
            asset="Stand 1",
            channels=[data.key],
            range_key=rng.key,
        )
        stat = client.statuses.retrieve(key=key)
        assert stat.name == rng.name
        assert sy.sift.UploadDetails.model_validate(stat.details).range == rng.key
        client.statuses.delete(key)

    def test_environment_without_scan_task(self, client: sy.Synnax) -> None:
        """Should raise when the rack of the environment runs no Sift scan task."""
        rack = client.racks.create(
            sy.Rack(name=random_name(), integrations=[sy.sift.INTEGRATION])
        )
        env = _create_environment(client, rack)
        with pytest.raises(sy.NotFoundError):
            sy.sift.upload(
                client.tasks,
                env,
                asset="Stand 1",
                channels=[1],
                time_range=sy.TimeRange(sy.Timestamp(0), sy.Timestamp(1)),
            )

    def test_returns_status_key(
        self,
        client: sy.Synnax,
        sift_environment: sy.sift.environment.Environment,
        indexed_pair: tuple[sy.Channel, sy.Channel],
    ) -> None:
        """Should return the key of the status that reports the upload."""
        _, data = indexed_pair
        end = sy.Timestamp.now() - sy.TimeSpan.SECOND
        key = sy.sift.upload(
            client.tasks,
            sift_environment,
            asset="Stand 1",
            channels=[data.key],
            time_range=sy.TimeRange(end - sy.TimeSpan.SECOND, end),
        )
        assert key.startswith("sift_upload:")
        stat = client.statuses.retrieve(key=key)
        assert stat.name == "Stand 1"
        assert sy.sift.UploadDetails.model_validate(stat.details).positions == []
        client.statuses.delete(key)

    @pytest.mark.parametrize("form", ["tuple", "mapping"])
    def test_crude_time_range(
        self,
        client: sy.Synnax,
        sift_environment: sy.sift.environment.Environment,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        form: str,
    ) -> None:
        """Should upload a time range given as a tuple or a mapping."""
        _, data = indexed_pair
        end = sy.Timestamp.now() - sy.TimeSpan.SECOND
        start = end - sy.TimeSpan.SECOND
        tr: sy.telem.CrudeTimeRange = (
            (start, end) if form == "tuple" else {"start": start, "end": end}
        )
        key = sy.sift.upload(
            client.tasks,
            sift_environment,
            asset="Stand 1",
            channels=[data.key],
            time_range=tr,
        )
        assert key.startswith("sift_upload:")
        client.statuses.delete(key)


class TestSiftEnvironmentResource:
    """Tests for the typed Sift environment resource."""

    KEY = UUID("11111111-1111-4111-8111-111111111111")
    API_KEY = UUID("33333333-3333-4333-8333-333333333333")
    ENVIRONMENT: ClassVar[dict[str, Any]] = {
        "rack": 1,
        "name": "Sift Production",
        "address": {"host": "api.siftstack.com"},
        "api_key": API_KEY,
    }

    def test_applies_the_defaults(self) -> None:
        """Should parse an environment and fill in its defaults."""
        env = sy.sift.environment.Environment.model_validate(self.ENVIRONMENT)
        assert env.address.port is None
        assert isinstance(env.transport, sy.sift.environment.TLSTransport)
        assert isinstance(env.transport.server_trust, sy.tls.SystemRootsServerTrust)
        assert env.transport.client_certificate is None
        assert env.api_key == self.API_KEY

    def test_parses_a_plaintext_transport_and_port(self) -> None:
        """Should parse a plaintext transport and an address with a port."""
        env = sy.sift.environment.Environment.model_validate(
            {
                **self.ENVIRONMENT,
                "address": {"host": "localhost", "port": 50051},
                "transport": {"type": "plaintext"},
            }
        )
        assert env.address.port == 50051
        assert isinstance(env.transport, sy.sift.environment.PlaintextTransport)

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"address": {"host": ""}},
            {"address": {"host": "api.siftstack.com", "port": 0}},
            {"transport": {"type": "ssl"}},
            {"api_key": "sk-123"},
        ],
    )
    def test_rejects_an_invalid_environment(self, change: dict[str, Any]) -> None:
        """Should reject an empty name or host, a zero port, an unknown transport,
        and a plaintext API key."""
        with pytest.raises(ValidationError):
            sy.sift.environment.Environment.model_validate(
                {**self.ENVIRONMENT, **change}
            )

    def test_resource_id(self) -> None:
        """Should name the environment by its key under the sift_environment type."""
        rid = sy.sift.environment.resource_id(self.KEY)
        assert rid.type == "sift_environment"
        assert rid.key == str(self.KEY)
