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
from synnax import secret
from synnax.sift import environment
from x import filter, net


@pytest.fixture
def rack(client: sy.Synnax) -> sy.Rack:
    return client.racks.create(
        sy.Rack(name="sift_environment_rack", integrations=["sift"])
    )


@pytest.fixture
def api_key(client: sy.Synnax) -> secret.Secret:
    return client.secrets.create(name=f"Sift API key {uuid4()}", value="sift-key")


def _create(
    client: sy.Synnax,
    rack: sy.Rack,
    api_key: secret.Secret,
    name: str | None = None,
) -> environment.Environment:
    return client.sift.environments.create(
        environment.Environment(
            rack=rack.key,
            name=name or f"Production {uuid4()}",
            address=net.Address(host="api.siftstack.com"),
            api_key=api_key.key,
        )
    )


@pytest.mark.parametrize("api_key", [None, "absent"])
def test_parse_without_api_key(api_key: str | None) -> None:
    """Should parse an environment that has no API key."""
    data: dict[str, object] = {
        "key": str(uuid4()),
        "rack": 1,
        "name": "Production",
        "address": {"host": "api.siftstack.com"},
    }
    if api_key is None:
        data["api_key"] = None
    assert environment.Environment.model_validate(data).api_key is None


@pytest.mark.sift
class TestSiftEnvironmentClient:
    def test_create_without_api_key(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should store an environment with no API key and an error status."""
        created = client.sift.environments.create(
            environment.Environment(
                rack=rack.key,
                name=f"No key {uuid4()}",
                address=net.Address(host="api.siftstack.com"),
            )
        )
        got = client.sift.environments.retrieve(created.key, include_status=True)
        assert got.api_key is None
        assert got.status is not None
        assert got.status.variant == "error"
        assert got.status.message == "API key not set"

    def test_create_and_retrieve_by_key(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should create an environment over TLS and retrieve it with its status."""
        created = _create(client, rack, api_key)
        got = client.sift.environments.retrieve(created.key, include_status=True)
        assert got.address.host == "api.siftstack.com"
        assert got.transport.type == "tls"
        assert got.rack == rack.key
        assert got.status is not None
        assert got.status.details is not None
        assert got.status.details.environment == created.key

    def test_create_rack_without_sift(
        self, client: sy.Synnax, api_key: secret.Secret
    ) -> None:
        """Should reject an environment on a rack that does not run Sift."""
        plain = client.racks.create(name="sift_environment_plain_rack")
        with pytest.raises(
            sy.ValidationError, match="does not run the sift integration"
        ):
            _create(client, plain, api_key)

    def test_create_list(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should create a list of environments and return them as a list."""
        names = [f"A {uuid4()}", f"B {uuid4()}"]
        created = client.sift.environments.create(
            [
                environment.Environment(
                    rack=rack.key,
                    name=name,
                    address=net.Address(host="api.siftstack.com"),
                    api_key=api_key.key,
                )
                for name in names
            ]
        )
        assert [e.handle for e in created] == names

    def test_retrieve_one_by_name(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should return one environment for a plain name or for one=True."""
        name = f"sift_{uuid4().hex}"
        created = _create(client, rack, api_key, name)
        assert client.sift.environments.retrieve(name=name).key == created.key
        got = client.sift.environments.retrieve(rack=rack.key, one=True)
        assert got.key == created.key

    def test_retrieve_name_order(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should sort the environments by name and page through them in that order."""
        suffix = uuid4()
        a, b, c = f"A {suffix}", f"B {suffix}", f"C {suffix}"
        for name in (c, a, b):
            _create(client, rack, api_key, name)
        order = environment.Order(field="name", descending=True)
        first = client.sift.environments.retrieve(rack=rack.key, order=order, limit=2)
        assert [e.handle for e in first] == [c, b]
        after = environment.Cursor(key=first[-1].key, name=first[-1].handle)
        rest = client.sift.environments.retrieve(
            rack=rack.key, order=order, after=after
        )
        assert [e.handle for e in rest] == [a]

    def test_retrieve_where_joins_fields(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should match a where tree and the filter fields together."""
        first = _create(client, rack, api_key)
        _create(client, rack, api_key)
        where = environment.Where(
            key=filter.Set[environment.Key](in_=[first.key, uuid4()])
        )
        got = client.sift.environments.retrieve(where=where, rack=rack.key)
        assert [e.key for e in got] == [first.key]

    def test_retrieve_by_filter(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should retrieve the environments that a filter field selects."""
        first = _create(client, rack, api_key)
        second = _create(client, rack, api_key)
        got = client.sift.environments.retrieve(rack=rack.key)
        assert {e.key for e in got} == {first.key, second.key}

    def test_retrieve_pages(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should page through every environment once with a limit and a cursor."""
        created = {_create(client, rack, api_key).key for _ in range(3)}
        first = client.sift.environments.retrieve(rack=rack.key, limit=2)
        assert len(first) == 2
        after = environment.Cursor(key=first[-1].key)
        second = client.sift.environments.retrieve(rack=rack.key, after=after)
        assert len(second) == 1
        assert {e.key for e in first} | {e.key for e in second} == created

    def test_retrieve_one_with_page(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should reject a limit or a cursor on a retrieve of one named environment."""
        created = _create(client, rack, api_key)
        with pytest.raises(sy.ValidationError, match="cannot set a limit or a cursor"):
            client.sift.environments.retrieve(name=created.name, limit=1)
        with pytest.raises(sy.ValidationError, match="cannot set a limit or a cursor"):
            client.sift.environments.retrieve(
                name=created.name, after=environment.Cursor(key=created.key)
            )

    def test_dispatch(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should apply set actions in order and keep the other fields."""
        created = _create(client, rack, api_key)
        name = f"Staging {uuid4()}"
        client.sift.environments.dispatch(
            created.key,
            [
                environment.set(environment.SetPayload(path=["name"], value=name)),
                environment.set(
                    environment.SetPayload(
                        path=["transport"], value={"type": "plaintext"}
                    )
                ),
            ],
        )
        got = client.sift.environments.retrieve(created.key)
        assert got.name == name
        assert got.transport.type == "plaintext"
        assert got.address == created.address

    def test_dispatch_invalid(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should raise a validation error and keep the environment unchanged."""
        created = _create(client, rack, api_key)
        with pytest.raises(sy.ValidationError, match="name: required"):
            client.sift.environments.dispatch(
                created.key,
                environment.set(environment.SetPayload(path=["name"], value="")),
            )
        assert client.sift.environments.retrieve(created.key).name == created.name

    def test_dispatch_not_found(self, client: sy.Synnax) -> None:
        """Should raise a not found error for a key that no environment has."""
        with pytest.raises(sy.NotFoundError):
            client.sift.environments.dispatch(
                uuid4(),
                environment.set(environment.SetPayload(path=["name"], value="X")),
            )

    def test_delete(
        self, client: sy.Synnax, rack: sy.Rack, api_key: secret.Secret
    ) -> None:
        """Should delete an environment."""
        created = _create(client, rack, api_key)
        client.sift.environments.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.sift.environments.retrieve(created.key)
