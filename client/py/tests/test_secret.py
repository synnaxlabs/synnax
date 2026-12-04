#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from synnax import certificate, rack, secret
from x import filter
from x.testutil import assert_eventually


@pytest.mark.secret
class TestSecret:
    def test_create_stored(self, client: sy.Synnax) -> None:
        """Should create a stored secret."""
        s = client.secrets.create(secret.NewStored(name="Password", value="hunter2"))
        assert isinstance(s, secret.StoredSecret)
        assert s.name == "Password"
        assert s.updated > 0

    def test_create_file(self, client: sy.Synnax) -> None:
        """Should create a file secret on a rack."""
        r = client.racks.create(name="File secret")
        s = client.secrets.create(
            secret.NewFile(name="Client key", filename="client.key", rack=r.key)
        )
        assert isinstance(s, secret.FileSecret)
        assert s.filename == "client.key"
        assert s.rack == r.key

    def test_create_from_keywords(self, client: sy.Synnax) -> None:
        """Should create a stored or file secret from keyword arguments."""
        stored = client.secrets.create(name="Token", value="abc")
        assert isinstance(stored, secret.StoredSecret)
        assert stored.name == "Token"
        r = client.racks.create(name="Keyword file secret")
        file = client.secrets.create(name="Key file", filename="key.pem", rack=r.key)
        assert isinstance(file, secret.FileSecret)
        assert file.filename == "key.pem"
        assert file.rack == r.key

    def test_create_deprecated_file_name(self, client: sy.Synnax) -> None:
        """Should create a file secret from the deprecated file_name argument."""
        r = client.racks.create(name="Deprecated file secret")
        legacy: dict[str, Any] = {"name": "Old", "file_name": "old.pem", "rack": r.key}
        with pytest.deprecated_call():
            file = client.secrets.create(**legacy)
        assert isinstance(file, secret.FileSecret)
        assert file.filename == "old.pem"

    def test_new_file_deprecated_file_name(self) -> None:
        """Should read the deprecated file_name field of NewFile as filename."""
        with pytest.deprecated_call():
            new = secret.NewFile.model_validate(
                {"name": "Old", "file_name": "old.pem", "rack": 1}
            )
        assert new.filename == "old.pem"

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
            client.secrets.create(**kwargs)

    def test_create_multiple(self, client: sy.Synnax) -> None:
        """Should create multiple secrets."""
        r = client.racks.create(name="Multiple secrets")
        secrets = client.secrets.create(
            [
                secret.NewStored(name="Token", value="abc"),
                secret.NewFile(name="Key file", filename="key.pem", rack=r.key),
            ]
        )
        assert isinstance(secrets[0], secret.StoredSecret)
        assert isinstance(secrets[1], secret.FileSecret)

    def test_create_existing_key(self, client: sy.Synnax) -> None:
        """Should refuse a key that exists."""
        first = client.secrets.create(secret.NewStored(name="API key", value="one"))
        with pytest.raises(sy.ValidationError):
            client.secrets.create(
                secret.NewStored(key=first.key, name="API key v2", value="two")
            )
        assert client.secrets.retrieve(key=first.key).name == "API key"

    def test_retrieve_by_keys(self, client: sy.Synnax) -> None:
        """Should retrieve secrets by key."""
        created = client.secrets.create(
            [
                secret.NewStored(name="Multi 1", value="a"),
                secret.NewStored(name="Multi 2", value="b"),
            ]
        )
        retrieved = client.secrets.retrieve(keys=[s.key for s in created])
        assert sorted(s.name for s in retrieved) == ["Multi 1", "Multi 2"]

    def test_retrieve_unused(self, client: sy.Synnax) -> None:
        """Should retrieve empty uses for a secret that nothing uses."""
        s = client.secrets.create(secret.NewStored(name="Unused", value="abc"))
        assert client.secrets.retrieve(key=s.key, include_uses=True).uses == []
        assert client.secrets.retrieve(key=s.key).uses is None

    def test_retrieve_by_where(self, client: sy.Synnax) -> None:
        """Should leave out a key that no secret has."""
        s = client.secrets.create(secret.NewStored(name="Kept", value="a"))
        where = secret.Where(key=filter.Set[secret.Key](in_=[s.key, uuid4()]))
        assert client.secrets.retrieve(where=where) == [s]

    def test_retrieve_key_list(self, client: sy.Synnax) -> None:
        """Should return a list for a list of keys, leaving out a key that no secret
        has."""
        s = client.secrets.create(secret.NewStored(name="Listed", value="a"))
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
        s = client.secrets.create(secret.NewStored(name="Before", value="abc"))
        client.secrets.rename(s.key, "After")
        assert client.secrets.retrieve(key=s.key).name == "After"

    def test_replace_value(self, client: sy.Synnax) -> None:
        """Should replace the value of a stored secret and set updated."""
        s = client.secrets.create(secret.NewStored(name="Token", value="abc"))
        client.secrets.replace_value(s.key, "def")
        got = client.secrets.retrieve(key=s.key)
        assert got.name == "Token"
        assert got.updated > s.updated

    def test_replace_value_empty(self, client: sy.Synnax) -> None:
        """Should reject an empty value."""
        s = client.secrets.create(secret.NewStored(name="Token", value="abc"))
        with pytest.raises(sy.ValidationError):
            client.secrets.replace_value(s.key, "")

    def test_rename_empty(self, client: sy.Synnax) -> None:
        """Should reject an empty name."""
        s = client.secrets.create(secret.NewStored(name="Keep", value="abc"))
        with pytest.raises(sy.PathError, match=r"^name: required$"):
            client.secrets.rename(s.key, "")
        assert client.secrets.retrieve(key=s.key).name == "Keep"

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete secrets."""
        r = client.racks.create(name="Delete")
        secrets = client.secrets.create(
            [
                secret.NewStored(name="Delete 1", value="a"),
                secret.NewFile(name="Delete 2", filename="b", rack=r.key),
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
            name="Grant scanner", type="sift_scan", config={"rate": 1}, rack=r.key
        )
        s = client.secrets.create(secret.NewStored(name="Grant", value="abc"))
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
            name="Grant scanner", type="sift_scan", config={"rate": 1}, rack=r.key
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
            name="Grant scanner", type="sift_scan", config={"rate": 1}, rack=other.key
        )
        s = client.secrets.create(secret.NewStored(name="Grant", value="abc"))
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
            name="Grant scanner", type="sift_scan", config={"rate": 1}, rack=r.key
        )

        def file(name: str, rack_key: int) -> certificate.Certificate:
            return client.certificates.create(
                certificate.FileCertificate(
                    name=name, certificate_path="/etc/synnax/client.crt", rack=rack_key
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
