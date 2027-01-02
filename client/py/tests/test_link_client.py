#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pickle
import tarfile
import time
from collections.abc import Iterator
from pathlib import Path
from uuid import uuid4

import pytest

import freighter
import synnax as sy
from synnax import link, secret, tls
from synnax.exceptions import create_registry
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
        assert got.route.user is None
        assert got.status is not None
        # The Core tries the link at once, so its first try can end before the retrieve.
        assert got.status.message in ("Connecting", "Not connected")
        details = got.status.details
        assert details is not None
        assert details.state in ("connecting", "disconnected")
        assert details == link.StatusDetails(link=created.key, state=details.state)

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

    def test_retrieve_one_by_handle(
        self, client: sy.Synnax, api_key: secret.Secret
    ) -> None:
        """Should make a handle from the name and find the link by it."""
        suffix = uuid4().hex
        created = _create(client, api_key, f"Core A {suffix}")
        assert created.handle == f"core_a_{suffix}"
        assert client.links.retrieve(handle=created.handle).key == created.key

    def test_dispatch_handle(self, client: sy.Synnax, api_key: secret.Secret) -> None:
        """Should change a handle, and refuse to clear it."""
        created = _create(client, api_key)
        handle = f"core_c_{uuid4().hex}"
        client.links.dispatch(
            created.key, link.set(link.SetPayload(path=["handle"], value=handle))
        )
        assert client.links.retrieve(handle=handle).key == created.key
        with pytest.raises(sy.ValidationError, match="cannot be empty"):
            client.links.dispatch(
                created.key, link.set(link.SetPayload(path=["handle"], value=""))
            )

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


class _Calls:
    """A middleware that counts the requests that a client sends to create a channel."""

    def __init__(self) -> None:
        self.count = 0

    def __call__(
        self, ctx: freighter.Context, next: freighter.Next
    ) -> freighter.Context:
        # The HTTP transport puts the URL in protocol, so check both fields.
        if "/channel/create" in ctx.target + ctx.protocol:
            self.count += 1
        return next(ctx)


def _call(client: sy.Synnax) -> sy.Channel:
    """Makes one call that no cache answers."""
    return client.channels.create(
        name=f"call_{uuid4().hex}", data_type=sy.DataType.FLOAT32, virtual=True
    )


@pytest.mark.link
class TestOpenLink:
    """The test Core has a link to itself, so it is both the Core that passes the calls
    of a person on and the linked Core."""

    @pytest.fixture(scope="class")
    def visitor(self, client: sy.Synnax) -> sy.User:
        owner = client.access.roles.retrieve(name="Owner")
        return client.users.create(name=f"link_{uuid4()}", role=owner.key)

    @pytest.fixture(scope="class")
    def key(
        self,
        client: sy.Synnax,
        visitor: sy.User,
        login_info: tuple[str, int, str, str],
    ) -> link.Key:
        host, port, _, _ = login_info
        client.core.rename("Core B")
        token, _ = client.auth.api_keys.create(
            "link", subject=sy.user.resource_id(visitor.key)
        )
        stored = client.secrets.create(name=f"Core A API key {uuid4()}", value=token)
        created = client.links.create(
            link.Link(
                name=f"Core A {uuid4()}",
                route=link.DialRoute(
                    address=net.Address(host=host, port=port),
                    transport=tls.PlaintextTransport(),
                ),
                secret=stored.key,
            )
        )
        until = time.monotonic() + 10
        status = client.links.retrieve(created.key, include_status=True).status
        while status is None or status.message != "Connected":
            assert time.monotonic() < until, f"the link did not connect: {status}"
            time.sleep(0.05)
            status = client.links.retrieve(created.key, include_status=True).status
        return created.key

    @pytest.fixture
    def linked(self, fresh_client: sy.Synnax, key: link.Key) -> Iterator[sy.Synnax]:
        opened = fresh_client.links.open(key)
        yield opened
        opened.close()

    @staticmethod
    def _end_sessions(client: sy.Synnax, visitor: sy.User) -> None:
        """Ends each session that the Core opened for people on the linked Core."""
        passed = [
            s.key
            for s in client.auth.sessions.retrieve([sy.user.resource_id(visitor.key)])
            if s.scope is not None and ", through " in s.scope.name
        ]
        assert len(passed) > 0
        client.auth.sessions.delete(*passed)

    def test_open(self, linked: sy.Synnax, visitor: sy.User) -> None:
        """Should call the linked Core as the user of the link."""
        assert linked.auth.subject == sy.user.resource_id(visitor.key)

    def test_no_proof(self, linked: sy.Synnax) -> None:
        """Should never give the linked Core the login of the person on this one."""
        assert linked.auth.proof is None
        with pytest.raises(sy.ValidationError):
            linked.auth.rotate_api_key()

    def test_open_by_name(self, client: sy.Synnax, key: link.Key) -> None:
        """Should open a link by its name, and read its own links."""
        name = client.links.retrieve(key).name
        with client.links.open(name) as opened:
            assert opened.links.retrieve(key).name == name
        assert not opened.auth.authenticated

    def test_open_by_key_text(self, client: sy.Synnax, key: link.Key) -> None:
        """Should read a text in the format of a key as a key."""
        with client.links.open(str(key)) as opened:
            assert opened.links.retrieve(key).key == key

    def test_open_missing(self, client: sy.Synnax) -> None:
        """Should refuse a link that does not exist."""
        with pytest.raises(sy.NotFoundError):
            client.links.open(uuid4())

    def test_open_down(self, client: sy.Synnax, api_key: secret.Secret) -> None:
        """Should name the linked Core when it is off."""
        off = client.links.create(
            link.Link(
                name=f"Core A {uuid4()}",
                route=link.DialRoute(address=net.Address(host="127.0.0.1", port=1)),
                secret=api_key.key,
            )
        )
        try:
            with pytest.raises(sy.LinkDown, match=off.name):
                client.links.open(off.key)
        finally:
            client.links.delete(off.key)

    @pytest.mark.parametrize(
        ("type_", "exc"),
        [
            ("sy.link.down", sy.LinkDown),
            ("sy.link.release", sy.LinkReleaseMismatch),
            ("sy.link.unknown", sy.LinkError),
        ],
    )
    def test_decode(self, type_: str, exc: type[sy.LinkError]) -> None:
        """Should decode each link error type the Core sends."""
        err = create_registry().decode(
            freighter.ExceptionPayload(type=type_, data="refused")
        )
        assert type(err) is exc
        assert str(err) == "refused"

    def test_write_and_stream(
        self, client: sy.Synnax, linked: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should stream the live samples of the linked Core."""
        with linked.open_streamer(virtual_channel.key) as streamer:
            with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as writer:
                writer.write({virtual_channel.key: [1.0, 2.0]})
                frame = streamer.read(timeout=10)
        assert frame is not None
        assert list(frame[virtual_channel.key]) == [1.0, 2.0]

    def test_stream_calculated(
        self, client: sy.Synnax, linked: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should stream the live results of a calculation of the linked Core."""
        calculated = client.calculations.create(
            name=f"calculated_{uuid4().hex}",
            expression=f"return {virtual_channel.name} * 2",
        )
        with linked.open_streamer(calculated.output) as streamer:
            with client.open_writer(sy.Timestamp.now(), virtual_channel.key) as writer:
                writer.write({virtual_channel.key: [1.0, 2.0]})
                frame = streamer.read(timeout=10)
        assert frame is not None
        assert list(frame[calculated.output]) == [2.0, 4.0]

    def test_ended_session(
        self,
        client: sy.Synnax,
        fresh_client: sy.Synnax,
        linked: sy.Synnax,
        visitor: sy.User,
    ) -> None:
        """Should send a call twice when the linked Core ends its session, and keep the
        login of the client that opened the link."""
        calls = _Calls()
        linked._transport.use(calls)
        _call(linked)
        assert calls.count == 1
        assert fresh_client.auth.session is not None
        before = fresh_client.auth.session.key
        self._end_sessions(client, visitor)
        _call(linked)
        assert calls.count == 3
        assert fresh_client.auth.renew().key == before

    def test_open_after_ended_session(
        self,
        client: sy.Synnax,
        fresh_client: sy.Synnax,
        linked: sy.Synnax,
        key: link.Key,
        visitor: sy.User,
    ) -> None:
        """Should open a link whose last session ended."""
        _call(linked)
        self._end_sessions(client, visitor)
        with fresh_client.links.open(key) as again:
            assert _call(again).key != 0

    def test_revoked_session(
        self, client: sy.Synnax, fresh_client: sy.Synnax, linked: sy.Synnax
    ) -> None:
        """Should refuse calls once a person ends the session of the client that opened
        the link, and work again once that client logs in."""
        _call(linked)
        assert fresh_client.auth.session is not None
        client.auth.sessions.delete(fresh_client.auth.session.key)
        for _ in range(2):
            with pytest.raises(sy.SessionRevoked):
                _call(linked)
        fresh_client.auth.authenticate()
        assert _call(linked).key != 0

    def test_close(self, fresh_client: sy.Synnax, key: link.Key) -> None:
        """Should keep the login of the client that opened the link."""
        assert fresh_client.auth.session is not None
        before = fresh_client.auth.session.key
        fresh_client.links.open(key).close()
        assert fresh_client.auth.renew().key == before

    def test_pickle(self, fresh_client: sy.Synnax, key: link.Key) -> None:
        """Should reach the linked Core from a copy of the client."""
        with fresh_client.links.open(key) as opened:
            copied = pickle.loads(pickle.dumps(opened))
            assert copied.auth.subject == opened.auth.subject
            parent = copied._arguments["_linked"].client
            assert parent.auth.authenticated
            copied.close()
            assert not parent.auth.authenticated
            assert fresh_client.auth.authenticated

    def test_backups(
        self, client: sy.Synnax, linked: sy.Synnax, key: link.Key, tmp_path: Path
    ) -> None:
        """Should list, download, and delete the backups that a link keeps."""

        def of_link(caller: sy.Synnax) -> list[link.backup.Backup]:
            return [b for b in caller.links.backups.retrieve() if b.name == name]

        name = client.links.retrieve(key).name
        backups = link.Backups(keep=1).model_dump(mode="json")
        client.links.dispatch(
            key, link.set(link.SetPayload(path=["backups"], value=backups))
        )
        dest = tmp_path / "backup.tar"
        try:
            until = time.monotonic() + 20
            while len(of_link(client)) == 0:
                assert time.monotonic() < until, "the link made no backup"
                time.sleep(0.05)
            [stored] = of_link(client)
            assert of_link(linked) == [stored]
            with pytest.raises(sy.AccessDenied):
                linked.links.backups.download(stored, dest)
            with pytest.raises(ValueError, match=r"must end in \.tar"):
                client.links.backups.download(stored, tmp_path / "backup.zip")
            client.links.backups.download(stored, dest)
            assert dest.stat().st_size == stored.size
            with tarfile.open(dest) as archive:
                names = archive.getnames()
            assert any(name.startswith("kv/MANIFEST-") for name in names)
        finally:
            client.links.dispatch(key, link.remove(link.RemovePayload(key="backups")))
            client.links.backups.delete(of_link(client))
        assert of_link(client) == []
        with pytest.raises(sy.NotFoundError):
            client.links.backups.download(stored, dest)
