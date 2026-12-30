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
from synnax import certificate, rack, secret
from x import filter
from x.testutil import assert_eventually, untyped


@pytest.mark.secret
class TestSecret:
    def test_create_stored(self, client: sy.Synnax) -> None:
        """Should create a stored secret."""
        name = f"Password {uuid4()}"
        s = client.secrets.create(secret.NewStored(name=name, value="hunter2"))
        assert isinstance(s, secret.StoredSecret)
        assert s.name == name
        assert s.updated > 0

    def test_create_with_handle(self, client: sy.Synnax) -> None:
        """Should keep a handle, and make one from the name when there is none."""
        id_ = uuid4().hex
        given, made = client.secrets.create(
            [
                secret.NewStored(name=f"Password {id_}", handle=f"db_{id_}", value="a"),
                secret.NewStored(name=f"MQTT Password {id_}", value="b"),
            ]
        )
        assert given.handle == f"db_{id_}"
        assert made.handle == f"mqtt_password_{id_}"

    def test_create_file(self, client: sy.Synnax) -> None:
        """Should create a file secret on a rack."""
        r = client.racks.create(name="File secret")
        s = client.secrets.create(
            secret.NewFile(
                name=f"Client key {uuid4()}", filename="client.key", rack=r.key
            )
        )
        assert isinstance(s, secret.FileSecret)
        assert s.filename == "client.key"
        assert s.rack == r.key

    def test_create_from_keywords(self, client: sy.Synnax) -> None:
        """Should create a stored or file secret from keyword arguments."""
        token = f"Token {uuid4()}"
        stored = client.secrets.create(name=token, value="abc")
        assert isinstance(stored, secret.StoredSecret)
        assert stored.name == token
        r = client.racks.create(name="Keyword file secret")
        file = client.secrets.create(
            name=f"Key file {uuid4()}", filename="key.pem", rack=r.key
        )
        assert isinstance(file, secret.FileSecret)
        assert file.filename == "key.pem"
        assert file.rack == r.key

    @pytest.mark.parametrize(
        "kwargs",
        [
            {"name": "Missing"},
            {"name": "Both", "value": "abc", "filename": "key.pem"},
            {"name": "No rack", "filename": "key.pem"},
            {"value": "abc"},
        ],
    )
    def test_create_from_invalid_keywords(
        self, client: sy.Synnax, kwargs: dict[str, str]
    ) -> None:
        """Should reject keyword arguments without a name and one value or file."""
        with pytest.raises(
            sy.ValidationError,
            match=(
                r"A secret needs a name and exactly one of a value or a filename "
                r"and rack\."
            ),
        ):
            untyped(client.secrets.create)(**kwargs)

    def test_create_multiple(self, client: sy.Synnax) -> None:
        """Should create multiple secrets."""
        r = client.racks.create(name="Multiple secrets")
        secrets = client.secrets.create(
            [
                secret.NewStored(name=f"Token {uuid4()}", value="abc"),
                secret.NewFile(
                    name=f"Key file {uuid4()}", filename="key.pem", rack=r.key
                ),
            ]
        )
        assert isinstance(secrets[0], secret.StoredSecret)
        assert isinstance(secrets[1], secret.FileSecret)

    def test_create_existing_key(self, client: sy.Synnax) -> None:
        """Should refuse a key that exists."""
        api_key = f"API key {uuid4()}"
        first = client.secrets.create(secret.NewStored(name=api_key, value="one"))
        with pytest.raises(sy.ValidationError, match="already exists"):
            client.secrets.create(
                secret.NewStored(
                    key=first.key, name=f"API key v2 {uuid4()}", value="two"
                )
            )
        assert client.secrets.retrieve(key=first.key).name == api_key

    def test_retrieve_by_keys(self, client: sy.Synnax) -> None:
        """Should retrieve secrets by key."""
        multi_1 = f"Multi 1 {uuid4()}"
        multi_2 = f"Multi 2 {uuid4()}"
        created = client.secrets.create(
            [
                secret.NewStored(name=multi_1, value="a"),
                secret.NewStored(name=multi_2, value="b"),
            ]
        )
        retrieved = client.secrets.retrieve(keys=[s.key for s in created])
        assert sorted(s.name for s in retrieved) == [multi_1, multi_2]

    def test_retrieve_unused(self, client: sy.Synnax) -> None:
        """Should retrieve empty uses for a secret that nothing uses."""
        s = client.secrets.create(
            secret.NewStored(name=f"Unused {uuid4()}", value="abc")
        )
        assert client.secrets.retrieve(key=s.key, include_uses=True).uses == []
        assert client.secrets.retrieve(key=s.key).uses is None

    def test_retrieve_by_where(self, client: sy.Synnax) -> None:
        """Should leave out a key that no secret has."""
        s = client.secrets.create(secret.NewStored(name=f"Kept {uuid4()}", value="a"))
        where = secret.Where(key=filter.Set[secret.Key](in_=[s.key, uuid4()]))
        assert client.secrets.retrieve(where=where) == [s]

    def test_retrieve_key_list(self, client: sy.Synnax) -> None:
        """Should return a list for a list of keys, leaving out a key that no secret
        has."""
        s = client.secrets.create(secret.NewStored(name=f"Listed {uuid4()}", value="a"))
        assert client.secrets.retrieve(key=[s.key, uuid4()]) == [s]

    def test_retrieve_with_search_term(self, client: sy.Synnax) -> None:
        """Should search for secrets by name."""
        name = f"searchable-secret-{uuid4()}"
        created = client.secrets.create(secret.NewStored(name=name, value="abc"))

        def check() -> None:
            assert created in client.secrets.retrieve(search_term=name)

        assert_eventually(check)

    def test_retrieve_by_name(self, client: sy.Synnax) -> None:
        """Should return one secret for a plain name."""
        name = f"named-secret-{uuid4()}"
        created = client.secrets.create(secret.NewStored(name=name, value="abc"))
        assert client.secrets.retrieve(name=name) == created

    def test_order_and_after(self, client: sy.Synnax) -> None:
        """Should page through the matching secrets in name order from a cursor."""
        prefix = uuid4()
        created = client.secrets.create(
            [secret.NewStored(name=f"{prefix} {n}", value="v") for n in "CAB"]
        )
        keys = [s.key for s in created]
        order = secret.Order(field="name")
        first = client.secrets.retrieve(key=keys, order=order, limit=2)
        assert [s.name for s in first] == [f"{prefix} A", f"{prefix} B"]
        after = secret.Cursor(key=first[-1].key, name=first[-1].name)
        second = client.secrets.retrieve(key=keys, order=order, after=after)
        assert [s.name for s in second] == [f"{prefix} C"]

    def test_retrieve_missing(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no secret has the key."""
        key = uuid4()
        with pytest.raises(
            sy.NotFoundError, match=f'Found no secret where key = "{key}"'
        ):
            client.secrets.retrieve(key)

    def test_rename(self, client: sy.Synnax) -> None:
        """Should rename a secret."""
        after = f"After {uuid4()}"
        s = client.secrets.create(
            secret.NewStored(name=f"Before {uuid4()}", value="abc")
        )
        client.secrets.rename(s.key, after)
        assert client.secrets.retrieve(key=s.key).name == after

    def test_replace_value(self, client: sy.Synnax) -> None:
        """Should replace the value of a stored secret and set updated."""
        name = f"Token {uuid4()}"
        s = client.secrets.create(secret.NewStored(name=name, value="abc"))
        client.secrets.replace_value(s.key, "def")
        got = client.secrets.retrieve(key=s.key)
        assert got.name == name
        assert got.updated > s.updated

    def test_replace_value_empty(self, client: sy.Synnax) -> None:
        """Should reject an empty value."""
        s = client.secrets.create(
            secret.NewStored(name=f"Token {uuid4()}", value="abc")
        )
        with pytest.raises(sy.ValidationError, match="value: required"):
            client.secrets.replace_value(s.key, "")

    def test_rename_empty(self, client: sy.Synnax) -> None:
        """Should reject an empty name."""
        name = f"Keep {uuid4()}"
        s = client.secrets.create(secret.NewStored(name=name, value="abc"))
        with pytest.raises(sy.PathError, match=r"^name: required$"):
            client.secrets.rename(s.key, "")
        assert client.secrets.retrieve(key=s.key).name == name

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete secrets."""
        r = client.racks.create(name="Delete")
        secrets = client.secrets.create(
            [
                secret.NewStored(name=f"Delete 1 {uuid4()}", value="a"),
                secret.NewFile(name=f"Delete 2 {uuid4()}", filename="b", rack=r.key),
            ]
        )
        client.secrets.delete([s.key for s in secrets])
        key = secrets[0].key
        with pytest.raises(
            sy.NotFoundError, match=f'Found no secret where key = "{key}"'
        ):
            client.secrets.retrieve(key)

    def test_grant(self, client: sy.Synnax) -> None:
        """Should return the key of a new grant each time."""
        r = client.racks.create(name="Grant rack")
        t = client.tasks.create(
            name=f"Grant scanner {uuid4()}",
            type="sift_scan",
            config={"rate": 1},
            rack=r.key,
        )
        s = client.secrets.create(
            secret.NewStored(name=f"Grant {uuid4()}", value="abc")
        )
        first = client.secrets.grant(
            rack.resource_id(r.key), s.key, task=t.key, type_="test_connection"
        )
        second = client.secrets.grant(
            rack.resource_id(r.key),
            [s.key],
            task=t.key,
            type_="test_connection",
            args={"connection": {"uri": "sift.example.com"}},
        )
        assert first != second

    def test_grant_missing(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no secret has a key."""
        r = client.racks.create(name="Grant rack")
        t = client.tasks.create(
            name=f"Grant scanner {uuid4()}",
            type="sift_scan",
            config={"rate": 1},
            rack=r.key,
        )
        key = uuid4()
        with pytest.raises(sy.NotFoundError, match=f"Secrets with keys \\[{key}\\]"):
            client.secrets.grant(
                rack.resource_id(r.key), key, task=t.key, type_="test_connection"
            )

    def test_grant_task_on_other_rack(self, client: sy.Synnax) -> None:
        """Should raise ValidationError when the task is not on the subject rack."""
        r = client.racks.create(name="Grant rack")
        other = client.racks.create(name="Other rack")
        t = client.tasks.create(
            name=f"Grant scanner {uuid4()}",
            type="sift_scan",
            config={"rate": 1},
            rack=other.key,
        )
        s = client.secrets.create(
            secret.NewStored(name=f"Grant {uuid4()}", value="abc")
        )
        with pytest.raises(sy.ValidationError, match="is not on rack:"):
            client.secrets.grant(
                rack.resource_id(r.key), s.key, task=t.key, type_="test_connection"
            )

    def test_grant_certificates(self, client: sy.Synnax) -> None:
        """Should grant a file certificate of the subject rack, and refuse one of
        another rack."""
        r = client.racks.create(name="Grant rack")
        other = client.racks.create(name="Other rack")
        t = client.tasks.create(
            name=f"Grant scanner {uuid4()}",
            type="sift_scan",
            config={"rate": 1},
            rack=r.key,
        )

        def file(name: str, rack_key: int) -> certificate.Certificate:
            return client.certificates.create(
                certificate.FileCertificate(
                    name=name, path="/etc/synnax/client.crt", rack=rack_key
                )
            )

        own = file("Own", r.key)
        client.secrets.grant(
            rack.resource_id(r.key),
            [],
            task=t.key,
            type_="test_connection",
            certificates=own.key,
        )
        foreign = file("Foreign", other.key)
        with pytest.raises(
            sy.ValidationError,
            match=f'certificate "Foreign" is a file of rack {other.key}, not of rack:',
        ):
            client.secrets.grant(
                rack.resource_id(r.key),
                [],
                task=t.key,
                type_="test_connection",
                certificates=[foreign.key],
            )
