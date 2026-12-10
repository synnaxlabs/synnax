#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import argparse

import pytest
import synnax as sy
from botocore.exceptions import ClientError

from common import (
    ChannelCreateError,
    Channels,
    add_connection_args,
    instance_for,
    instance_prefix,
    secret,
)
from conftest import Client


def parse(*argv: str) -> argparse.Namespace:
    p = argparse.ArgumentParser()
    add_connection_args(p)
    return p.parse_args(argv)


class TestChannels:
    """Tests for the channels the scripts create on the Core."""

    def test_should_create_a_calculation_for_a_new_channel(self) -> None:
        client = Client()
        Channels(client=client, enabled=True).calculated("cost", expression="return a")
        assert client.calculations.of("cost").expression == "return a"

    def test_should_rewrite_the_expression_of_a_calculation(self) -> None:
        client = Client()
        channels = Channels(client=client, enabled=True)
        channels.calculated("cost", expression="return a")
        channels.calculated("cost", expression="return a + b")
        assert len(client.calculations.stored) == 1
        assert client.calculations.of("cost").expression == "return a + b"

    def test_should_keep_an_unchanged_calculation(self) -> None:
        client = Client()
        channels = Channels(client=client, enabled=True)
        channels.calculated("cost", expression="return a")
        channels.calculated("cost", expression="return a")
        assert len(client.calculations.stored) == 1
        assert client.calculations.set == []

    def test_should_raise_when_the_core_refuses_the_expression(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        client = Client()
        channels = Channels(client=client, enabled=True)
        channels.calculated("cost", expression="return a")

        def refuse(key: sy.calculation.Key, expression: str) -> None:
            raise sy.ValidationError("bad expression")

        monkeypatch.setattr(client.calculations, "set_expression", refuse)
        with pytest.raises(ChannelCreateError, match="calculated cost"):
            channels.calculated("cost", expression="return a + b")

    def test_should_raise_when_no_calculation_writes_the_channel(self) -> None:
        client = Client()
        cost = sy.Channel(name="cost", data_type=sy.DataType.FLOAT64, virtual=True)
        client.channels.create([cost], retrieve_if_name_exists=False)
        with pytest.raises(ChannelCreateError, match="calculated cost"):
            Channels(client=client, enabled=True).calculated(
                "cost", expression="return a"
            )

    def test_should_do_nothing_while_disabled(self) -> None:
        client = Client()
        Channels(client=client, enabled=False).calculated("cost", expression="return a")
        assert client.calculations.stored == {}


class TestConnectionArgs:
    """Tests for the connection flags every script shares."""

    def test_should_create_channels_by_default(self) -> None:
        assert parse().create_channels

    def test_should_skip_channel_creation_when_asked(self) -> None:
        assert not parse("--no-create-channels").create_channels


class TestInstanceFor:
    """Tests for matching a runner to its EC2 instance."""

    def test_should_return_the_instance_the_suffix_names(self) -> None:
        found: dict[str, dict] = {"i-0f44aa": {}, "i-0b12cc": {}}
        assert instance_for("ubuntu-build-bot-i-0f44", found=found) == "i-0f44aa"

    def test_should_return_none_without_a_match(self) -> None:
        assert instance_for("ubuntu-build-bot-i-0f44", found={"i-0b12cc": {}}) is None

    def test_should_raise_when_the_suffix_is_ambiguous(self) -> None:
        found: dict[str, dict] = {"i-0f44aa": {}, "i-0f44bb": {}}
        with pytest.raises(LookupError):
            instance_for("ubuntu-build-bot-i-0f44", found=found)

    def test_should_ignore_runners_without_an_instance(self) -> None:
        assert instance_prefix("github-hosted") is None


class SSM:
    """Stands in for the SSM client: serves parameters and records each request."""

    def __init__(self, parameters: dict[str, str]) -> None:
        self.parameters = parameters
        self.requests: list[tuple[str, bool]] = []

    def get_parameter(self, *, Name: str, WithDecryption: bool = False) -> dict:
        self.requests.append((Name, WithDecryption))
        if Name not in self.parameters:
            raise ClientError({"Error": {"Code": "ParameterNotFound"}}, "GetParameter")
        return {"Parameter": {"Value": self.parameters[Name]}}


@pytest.fixture
def ssm(monkeypatch: pytest.MonkeyPatch) -> SSM:
    monkeypatch.delenv("GH_APP_KEY", raising=False)
    monkeypatch.delenv("SYNNAX_PASSWORD", raising=False)
    return SSM({"/runners/gh-app-key": "stored"})


class TestSecret:
    """Tests for reading a secret from the environment or Parameter Store."""

    def test_should_prefer_the_environment(
        self, ssm: SSM, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setenv("GH_APP_KEY", "from-env")
        assert secret("GH_APP_KEY", store=ssm) == "from-env"
        assert ssm.requests == []

    def test_should_read_the_decrypted_parameter(self, ssm: SSM) -> None:
        assert secret("GH_APP_KEY", store=ssm) == "stored"
        assert ssm.requests == [("/runners/gh-app-key", True)]

    def test_should_raise_when_the_parameter_is_missing(self, ssm: SSM) -> None:
        with pytest.raises(ClientError):
            secret("SYNNAX_PASSWORD", store=ssm)
