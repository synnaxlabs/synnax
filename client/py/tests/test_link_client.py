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
from synnax import link, secret
from x import net


@pytest.fixture
def api_key(client: sy.Synnax) -> secret.Secret:
    """The secret of a link, in a Core that has a name, as every link needs."""
    client.core.rename("Core B")
    return client.secrets.create(name=f"Core A API key {uuid4()}", value="key")


def _create(
    client: sy.Synnax, api_key: secret.Secret, name: str | None = None
) -> link.Link:
    return client.links.create(
        link.Link(
            name=name or f"Core A {uuid4()}",
            route=link.DialRoute(address=net.Address(host="core-a.example.com")),
            secret=api_key.key,
        )
    )


@pytest.mark.link
class TestLinkClient:
    def test_create_and_retrieve_by_key(
        self, client: sy.Synnax, api_key: secret.Secret
    ) -> None:
        """Should create a link over TLS and retrieve it with its status."""
        created = _create(client, api_key)
        got = client.links.retrieve(created.key, include_status=True)
        assert isinstance(got.route, link.DialRoute)
        assert got.route.transport.type == "tls"
        assert not got.route.two_way
        assert got.status is not None
        assert got.status.message == "Not connected"
        assert got.status.details == link.StatusDetails(link=created.key)

    def test_create_list(self, client: sy.Synnax, api_key: secret.Secret) -> None:
        """Should create a list of links and return them as a list."""
        names = [f"A {uuid4()}", f"B {uuid4()}"]
        route = link.DialRoute(address=net.Address(host="core-a.example.com"))
        created = client.links.create(
            [link.Link(name=name, route=route, secret=api_key.key) for name in names]
        )
        assert [ln.name for ln in created] == names

    def test_create_missing_secret(
        self, client: sy.Synnax, api_key: secret.Secret
    ) -> None:
        """Should refuse a secret that does not exist."""
        api_key.key = uuid4()
        with pytest.raises(sy.ValidationError, match="does not exist"):
            _create(client, api_key)

    def test_retrieve_one_by_name(
        self, client: sy.Synnax, api_key: secret.Secret
    ) -> None:
        """Should return one link for a plain name and a list for a list of names."""
        created = _create(client, api_key)
        assert client.links.retrieve(name=created.name).key == created.key
        assert [ln.key for ln in client.links.retrieve(name=[created.name])] == [
            created.key
        ]

    def test_dispatch(self, client: sy.Synnax, api_key: secret.Secret) -> None:
        """Should apply a set action and keep the other fields."""
        created = _create(client, api_key)
        name = f"Core C {uuid4()}"
        client.links.dispatch(
            created.key, link.set(link.SetPayload(path=["name"], value=name))
        )
        got = client.links.retrieve(created.key)
        assert got.name == name
        assert got.route == created.route

    def test_delete(self, client: sy.Synnax, api_key: secret.Secret) -> None:
        """Should delete a link."""
        created = _create(client, api_key)
        client.links.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.links.retrieve(created.key)
