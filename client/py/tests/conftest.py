#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
from collections.abc import Callable, Iterator
from typing import Any
from uuid import UUID

import pytest

import synnax as sy
from tests.channel import RetrieveCounter
from tests.proxy import Proxy
from tests.task_targets import TaskTargets
from x.strings import random_name
from x.testutil import assert_eventually

HOST = os.environ.get("SYNNAX_TEST_HOST", "localhost")
PORT = int(os.environ.get("SYNNAX_TEST_PORT", "9090"))
USERNAME = "synnax"
PASSWORD = "synnax-test-password"

# Fixtures that reach the Core. Every other Core fixture depends on one of these.
CORE_FIXTURES = frozenset(
    (
        "client",
        "login_info",
        "fresh_client",
        "counted_client",
        "proxy",
        "stalled_proxy",
    )
)


@pytest.fixture(scope="session")
def login_info() -> tuple[str, int, str, str]:
    return HOST, PORT, USERNAME, PASSWORD


@pytest.fixture(scope="session")
def client() -> sy.Synnax:
    return sy.Synnax(
        host=HOST,
        port=PORT,
        username=USERNAME,
        password=PASSWORD,
        insecure=True,
    )


@pytest.fixture
def fresh_client() -> Iterator[sy.Synnax]:
    """A client of the test's own, closed after the test, for a test that changes the
    state of a client, such as its middleware or signal handlers."""
    c = sy.Synnax(
        host=HOST, port=PORT, username=USERNAME, password=PASSWORD, insecure=True
    )
    yield c
    c.close()


@pytest.fixture(scope="session")
def empty_role(client: sy.Synnax) -> sy.Role:
    """A role with no policies, for users that need no permissions."""
    return client.access.roles.create(sy.Role(name=f"Empty {random_name()}"))


@pytest.fixture
def counted_client() -> tuple[sy.Synnax, RetrieveCounter]:
    """A client that counts the channel retrieve requests it sends."""
    c = sy.Synnax(
        host=HOST,
        port=PORT,
        username=USERNAME,
        password=PASSWORD,
        insecure=True,
    )
    counter = RetrieveCounter()
    c._transport.use(counter)
    return c, counter


def _connect(proxy: Proxy, **kwargs: Any) -> sy.Synnax:
    return sy.Synnax(
        host=proxy.host,
        port=proxy.port,
        username=USERNAME,
        password=PASSWORD,
        insecure=True,
        **kwargs,
    )


# Fails a stream 3 s after the Core sent its last keep-alive.
_SHORT_KEEP_ALIVE = {"keep_alive": 1, "keep_alive_timeout": 3}


@pytest.fixture
def proxy() -> Iterator[Proxy]:
    p = Proxy(HOST, PORT)
    yield p
    p.close()


@pytest.fixture
def proxied_client(proxy: Proxy) -> sy.Synnax:
    return _connect(proxy)


@pytest.fixture
def keep_alive_client(proxy: Proxy) -> sy.Synnax:
    return _connect(proxy, **_SHORT_KEEP_ALIVE)


@pytest.fixture
def stalled_proxy() -> Iterator[Proxy]:
    """A proxy that stalls each WebSocket right after the Core's first message."""
    p = Proxy(HOST, PORT, stall_after_open=True)
    yield p
    p.close()


@pytest.fixture
def stalled_keep_alive_client(stalled_proxy: Proxy) -> sy.Synnax:
    return _connect(stalled_proxy, **_SHORT_KEEP_ALIVE)


@pytest.fixture
def stored_channel(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=f"test_{random_name()}_data", data_type=sy.DataType.FLOAT64
    )


@pytest.fixture
def virtual_channel(client: sy.Synnax) -> sy.Channel:
    v = random_name()
    return client.channels.create(
        name=f"test_{v}_virtual",
        virtual=True,
        data_type=sy.DataType.FLOAT64,
    )


@pytest.fixture
def task_targets(client: sy.Synnax) -> TaskTargets:
    return TaskTargets(client)


@pytest.fixture
def rack(client: sy.Synnax) -> sy.Rack:
    """A new rack that no Driver serves."""
    return client.racks.create(name=random_name())


@pytest.fixture(scope="session")
def silent_rack(client: sy.Synnax) -> sy.Rack:
    """A rack that no Driver serves, whose outage the Core has already reported. The
    outage comes 5 to 10 seconds after the create, and it ends any command wait it
    lands in, so a test that waits for a command takes this rack."""
    r = client.racks.create(name=random_name())
    owner = sy.rack.resource_id(r.key)
    [created] = client.statuses.retrieve(owners=[owner])

    def outage_reported() -> None:
        [current] = client.statuses.retrieve(owners=[owner])
        assert current.time != created.time

    assert_eventually(outage_reported, timeout=15)
    return r


@pytest.fixture
def logix_rack(client: sy.Synnax) -> sy.Rack:
    """A new rack that runs Logix, as the Core needs for a Logix controller."""
    return client.racks.create(sy.Rack(name=random_name(), integrations=["logix"]))


@pytest.fixture
def create_routing_key(client: sy.Synnax) -> Callable[[], UUID]:
    """Returns a function that creates a secret for a PagerDuty routing key and returns
    its key. A task config can only name a secret that exists."""

    def create() -> UUID:
        return client.secrets.create(
            name=f"PagerDuty routing key {random_name()}", value="1" * 32
        ).key

    return create


def pytest_addoption(parser: pytest.Parser) -> None:
    parser.addoption(
        "--run-multi-node",
        action="store_true",
        default=False,
        help="Run tests marked as multi-node",
    )


def pytest_configure(config: pytest.Config) -> None:
    config.addinivalue_line(
        "markers", "multi-node: tests that run only when a flag is provided"
    )


# Runs before the `-m` filter, which reads the `core` marks.
@pytest.hookimpl(tryfirst=True)
def pytest_collection_modifyitems(
    config: pytest.Config, items: list[pytest.Item]
) -> None:
    for item in items:
        if CORE_FIXTURES.intersection(getattr(item, "fixturenames", ())):
            item.add_marker(pytest.mark.core)
    if config.getoption("--run-multi-node"):
        return
    skip_multi_node = pytest.mark.skip(reason="Need --run-multi-node option to run")
    for item in items:
        if "multi_node" in item.keywords:
            item.add_marker(skip_multi_node)
