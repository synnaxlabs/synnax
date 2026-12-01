#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID, uuid4

import pytest

import synnax as sy
from x.testutil import assert_eventually, untyped


@pytest.mark.status
class TestStatusClient:
    """Tests for the status client."""

    def test_set_single_status(self, client: sy.Synnax) -> None:
        """Should create a single status."""
        status: sy.Status[None] = sy.Status(
            variant=sy.status.VARIANT_INFO,
            message="Test status message",
            name="Test Status",
        )
        created = client.statuses.set(status)

        assert created.key == status.key
        assert created.variant == sy.status.VARIANT_INFO
        assert created.message == "Test status message"
        assert created.name == "Test Status"
        assert created.time is not None

    def test_set_multiple_statuses(self, client: sy.Synnax) -> None:
        """Should create multiple statuses at once."""
        statuses: list[sy.Status[None]] = [
            sy.Status(variant=sy.status.VARIANT_SUCCESS, message="Task 1 complete"),
            sy.Status(variant=sy.status.VARIANT_ERROR, message="Task 2 failed"),
            sy.Status(variant=sy.status.VARIANT_WARNING, message="Task 3 warning"),
        ]
        created = client.statuses.set(statuses)

        assert len(created) == 3
        assert created[0].variant == sy.status.VARIANT_SUCCESS
        assert created[1].variant == sy.status.VARIANT_ERROR
        assert created[2].variant == sy.status.VARIANT_WARNING

    def test_update_existing_status(self, client: sy.Synnax) -> None:
        """Should update an existing status."""
        key = str(uuid4())
        original: sy.Status[None] = sy.Status(
            key=key,
            variant=sy.status.VARIANT_INFO,
            message="Original message",
        )
        client.statuses.set(original)

        updated: sy.Status[None] = sy.Status(
            key=key,
            variant=sy.status.VARIANT_SUCCESS,
            message="Updated message",
        )
        result = client.statuses.set(updated)

        assert result.key == key
        assert result.variant == sy.status.VARIANT_SUCCESS
        assert result.message == "Updated message"

    def test_retrieve_by_key(self, client: sy.Synnax) -> None:
        """Should retrieve a status by key."""
        status: sy.Status[None] = sy.Status(
            variant=sy.status.VARIANT_INFO, message="Retrievable status"
        )
        created = client.statuses.set(status)

        retrieved = client.statuses.retrieve(key=created.key)

        assert retrieved.key == created.key
        assert retrieved.variant == created.variant
        assert retrieved.message == created.message

    def test_rename(self, client: sy.Synnax) -> None:
        """Should rename a status and keep its message."""
        created = client.statuses.set(
            sy.Status(
                name="Before Rename",
                variant=sy.status.VARIANT_INFO,
                message="Renamed status",
            )
        )
        client.statuses.rename(created.key, "After Rename")
        renamed = client.statuses.retrieve(key=created.key)
        assert renamed.name == "After Rename"
        assert renamed.message == "Renamed status"

    def test_dispatch_labels(self, client: sy.Synnax) -> None:
        """Should set the labels of a status through a dispatch."""
        created = client.statuses.set(
            sy.Status(variant=sy.status.VARIANT_INFO, message="Labeled status")
        )
        lbl = client.labels.create(name=str(uuid4()), color="#FF0000")
        client.statuses.dispatch(
            created.key,
            sy.status.set(sy.status.SetPayload(path=["labels"], value=[str(lbl.key)])),
        )
        assert client.statuses.retrieve(key=created.key).labels == [lbl.key]

    def test_edit_labels_add(self, client: sy.Synnax) -> None:
        """Should add labels and keep the ones the status holds."""
        a = client.labels.create(name=str(uuid4()), color="#FF0000")
        b = client.labels.create(name=str(uuid4()), color="#FF0000")
        created = client.statuses.set(
            sy.Status(variant=sy.status.VARIANT_INFO, message="Labeled", labels=[a.key])
        )
        client.statuses.edit_labels(created.key, added=[b.key])
        labels = client.statuses.retrieve(key=created.key).labels
        assert set(labels) == {a.key, b.key}

    def test_edit_labels_remove(self, client: sy.Synnax) -> None:
        """Should remove labels and keep the others."""
        a = client.labels.create(name=str(uuid4()), color="#FF0000")
        b = client.labels.create(name=str(uuid4()), color="#FF0000")
        created = client.statuses.set(
            sy.Status(
                variant=sy.status.VARIANT_INFO, message="Labeled", labels=[a.key, b.key]
            )
        )
        client.statuses.edit_labels(created.key, removed=[a.key])
        assert client.statuses.retrieve(key=created.key).labels == [b.key]

    def test_edit_labels_add_and_remove(self, client: sy.Synnax) -> None:
        """Should add and remove labels in one edit."""
        a = client.labels.create(name=str(uuid4()), color="#FF0000")
        b = client.labels.create(name=str(uuid4()), color="#FF0000")
        created = client.statuses.set(
            sy.Status(variant=sy.status.VARIANT_INFO, message="Labeled", labels=[a.key])
        )
        client.statuses.edit_labels(created.key, added=[b.key], removed=[a.key])
        assert client.statuses.retrieve(key=created.key).labels == [b.key]

    def test_edit_labels_empty(self, client: sy.Synnax) -> None:
        """Should send nothing for an empty edit."""
        client.statuses.edit_labels(str(uuid4()))

    def test_dispatch_unpatched_path(self, client: sy.Synnax) -> None:
        """Should reject a set on a field that a dispatch cannot change."""
        created = client.statuses.set(
            sy.Status(variant=sy.status.VARIANT_INFO, message="Kept")
        )
        with pytest.raises(sy.ValidationError):
            client.statuses.dispatch(
                created.key,
                sy.status.set(sy.status.SetPayload(path=["message"], value="New")),
            )

    def test_retrieve_multiple_by_keys(self, client: sy.Synnax) -> None:
        """Should retrieve multiple statuses by keys."""
        statuses: list[sy.Status[None]] = [
            sy.Status(variant=sy.status.VARIANT_INFO, message="Status 1"),
            sy.Status(variant=sy.status.VARIANT_SUCCESS, message="Status 2"),
            sy.Status(variant=sy.status.VARIANT_WARNING, message="Status 3"),
        ]
        created = client.statuses.set(statuses)
        keys = [s.key for s in created]

        retrieved = client.statuses.retrieve(keys=keys)

        assert len(retrieved) == 3
        retrieved_keys = {s.key for s in retrieved}
        assert all(k in retrieved_keys for k in keys)

    def test_retrieve_with_search_term(self, client: sy.Synnax) -> None:
        """Should search for statuses by message."""
        unique_term = f"unique_search_{uuid4()}"
        status: sy.Status[None] = sy.Status(
            variant=sy.status.VARIANT_INFO,
            message=f"Status with {unique_term}",
            name=unique_term,
        )
        created = client.statuses.set(status)

        def check() -> None:
            results = client.statuses.retrieve(search_term=unique_term)
            assert len(results) >= 1
            assert any(s.key == created.key for s in results)

        assert_eventually(check)

    def test_retrieve_with_limit(self, client: sy.Synnax) -> None:
        """Should return at most the limit of the matching statuses."""
        statuses: list[sy.Status[None]] = [
            sy.Status(variant=sy.status.VARIANT_INFO, message=f"Paginated status {i}")
            for i in range(5)
        ]
        created = client.statuses.set(statuses)
        keys = [s.key for s in created]

        assert len(client.statuses.retrieve(keys=keys, limit=2)) == 2

    def test_delete_single_status(self, client: sy.Synnax) -> None:
        """Should delete a status by key."""
        status: sy.Status[None] = sy.Status(
            variant=sy.status.VARIANT_INFO, message="To be deleted"
        )
        created = client.statuses.set(status)

        client.statuses.delete(created.key)

        with pytest.raises(
            sy.NotFoundError, match=f'Found no status where key = "{created.key}"'
        ):
            client.statuses.retrieve(key=created.key)

    def test_delete_multiple_statuses(self, client: sy.Synnax) -> None:
        """Should delete multiple statuses."""
        statuses: list[sy.Status[None]] = [
            sy.Status(variant=sy.status.VARIANT_INFO, message=f"Delete me {i}")
            for i in range(3)
        ]
        created = client.statuses.set(statuses)
        keys = [s.key for s in created]

        client.statuses.delete(keys)

        assert client.statuses.retrieve(keys=keys) == []

    def test_delete_idempotent(self, client: sy.Synnax) -> None:
        """Should be idempotent - deleting non-existent status should not error."""
        non_existent_key = str(uuid4())

        # Should not raise an error
        client.statuses.delete(non_existent_key)

    def test_all_variants(self, client: sy.Synnax) -> None:
        """Should support all status variants."""
        variants: list[sy.status.Variant] = [
            sy.status.VARIANT_SUCCESS,
            sy.status.VARIANT_INFO,
            sy.status.VARIANT_WARNING,
            sy.status.VARIANT_ERROR,
            sy.status.VARIANT_LOADING,
        ]

        statuses: list[sy.Status[None]] = [
            sy.Status(variant=variant, message=f"Testing {variant}")
            for variant in variants
        ]
        created = client.statuses.set(statuses)

        assert len(created) == len(variants)
        for i, variant in enumerate(variants):
            assert created[i].variant == variant

    def test_retrieve_with_single_variant_filter(self, client: sy.Synnax) -> None:
        """Should filter statuses by a single variant."""
        statuses: list[sy.Status[None]] = [
            sy.Status(
                variant=sy.status.VARIANT_SUCCESS,
                message="Success status",
            ),
            sy.Status(
                variant=sy.status.VARIANT_ERROR,
                message="Error status",
            ),
            sy.Status(
                variant=sy.status.VARIANT_WARNING,
                message="Warning status",
            ),
        ]
        created = client.statuses.set(statuses)
        keys = [s.key for s in created]

        results = client.statuses.retrieve(keys=keys, variants=["error"])

        assert len(results) == 1
        assert results[0].variant == sy.status.VARIANT_ERROR
        assert results[0].message == "Error status"

    def test_retrieve_with_multiple_variant_filter(self, client: sy.Synnax) -> None:
        """Should filter statuses by multiple variants."""
        statuses: list[sy.Status[None]] = [
            sy.Status(
                variant=sy.status.VARIANT_INFO,
                message="Info status",
            ),
            sy.Status(
                variant=sy.status.VARIANT_ERROR,
                message="Error status",
            ),
            sy.Status(
                variant=sy.status.VARIANT_SUCCESS,
                message="Success status",
            ),
        ]
        created = client.statuses.set(statuses)
        keys = [s.key for s in created]

        results = client.statuses.retrieve(keys=keys, variants=["info", "success"])

        assert len(results) == 2
        result_variants = {s.variant for s in results}
        assert "info" in result_variants
        assert "success" in result_variants
        assert "error" not in result_variants

    def test_where(self, client: sy.Synnax) -> None:
        """Should keep statuses that match a filter tree and the other filters."""
        created = client.statuses.set(
            [
                sy.Status(variant=sy.status.VARIANT_INFO, message="Where 0"),
                sy.Status(variant=sy.status.VARIANT_ERROR, message="Where 1"),
                sy.Status(variant=sy.status.VARIANT_SUCCESS, message="Where 2"),
            ]
        )
        where = sy.status.Where(
            not_=sy.status.Where(
                variant=sy.filter.Set[sy.status.Variant](eq=sy.status.VARIANT_ERROR)
            )
        )
        results = client.statuses.retrieve(where=where, keys=[s.key for s in created])
        assert {s.key for s in results} == {created[0].key, created[2].key}

    def test_empty_keys(self, client: sy.Synnax) -> None:
        """Should retrieve no statuses for an empty list of keys."""
        assert client.statuses.retrieve(keys=[]) == []

    def test_variant_field(self, client: sy.Synnax) -> None:
        """Should keep statuses whose variant is a plain value or in a list."""
        created = client.statuses.set(
            [
                sy.Status(variant=sy.status.VARIANT_INFO, message="Field 0"),
                sy.Status(variant=sy.status.VARIANT_ERROR, message="Field 1"),
                sy.Status(variant=sy.status.VARIANT_SUCCESS, message="Field 2"),
            ]
        )
        keys = [s.key for s in created]
        errors = client.statuses.retrieve(key=keys, variant=sy.status.VARIANT_ERROR)
        assert [s.key for s in errors] == [created[1].key]
        res = client.statuses.retrieve(
            key=keys, variant=[sy.status.VARIANT_INFO, sy.status.VARIANT_SUCCESS]
        )
        assert {s.key for s in res} == {created[0].key, created[2].key}

    def test_labels_field(self, client: sy.Synnax) -> None:
        """Should keep the statuses that hold a label given as a plain value."""
        lbl = client.labels.create(name=str(uuid4()), color="#FF0000")
        created = client.statuses.set(
            [
                sy.Status(variant=sy.status.VARIANT_INFO, message="Labeled"),
                sy.Status(variant=sy.status.VARIANT_INFO, message="Unlabeled"),
            ]
        )
        client.statuses.edit_labels(created[0].key, added=[lbl.key])
        res = client.statuses.retrieve(labels=lbl.key)
        assert [s.key for s in res] == [created[0].key]

    def test_plain_key_beside_fields(self, client: sy.Synnax) -> None:
        """Should return one status for a plain key beside other fields."""
        created = client.statuses.set(
            sy.Status(variant=sy.status.VARIANT_INFO, message="Plain key")
        )
        found = client.statuses.retrieve(
            key=created.key, variant=sy.status.VARIANT_INFO
        )
        assert found.key == created.key
        with pytest.raises(sy.NotFoundError):
            client.statuses.retrieve(key=created.key, variant=sy.status.VARIANT_ERROR)

    def test_one(self, client: sy.Synnax) -> None:
        """Should return one status for any filter when one is set."""
        created = client.statuses.set(
            [
                sy.Status(variant=sy.status.VARIANT_INFO, message="One 0"),
                sy.Status(variant=sy.status.VARIANT_ERROR, message="One 1"),
            ]
        )
        found = client.statuses.retrieve(
            key=[s.key for s in created], variant=sy.status.VARIANT_ERROR, one=True
        )
        assert found.key == created[1].key

    def test_one_with_limit(self, client: sy.Synnax) -> None:
        """Should reject one beside a limit, since a page could hide a match."""
        with pytest.raises(sy.ValidationError, match="cannot set a limit"):
            untyped(client.statuses.retrieve)(key="a", limit=1)

    def test_none_field(self, client: sy.Synnax) -> None:
        """Should reject a field set to None, since it would select every status."""
        with pytest.raises(sy.ValidationError, match="variant is None"):
            untyped(client.statuses.retrieve)(variant=None)

    def test_retrieve_with_no_matching_variants(self, client: sy.Synnax) -> None:
        """Should return empty when no statuses match the variant filter."""
        status: sy.Status[None] = sy.Status(
            variant=sy.status.VARIANT_INFO,
            message="Info only",
        )
        created = client.statuses.set(status)

        results = client.statuses.retrieve(keys=[created.key], variants=["error"])

        assert len(results) == 0

    def test_status_with_description(self, client: sy.Synnax) -> None:
        """Should create status with description."""
        status: sy.Status[None] = sy.Status(
            variant=sy.status.VARIANT_INFO,
            message="Main message",
            description="Detailed description",
        )
        created = client.statuses.set(status)

        assert created.description == "Detailed description"

    def test_set_assigns_key(self, client: sy.Synnax) -> None:
        """Should assign a UUID key to a status set with an empty key."""
        created = client.statuses.set(
            sy.Status(key="", variant=sy.status.VARIANT_INFO, message="No key")
        )
        assert str(UUID(created.key)) == created.key

    def test_set_update_ignores_labels(self, client: sy.Synnax) -> None:
        """Should keep the stored labels on an update and ignore the carried ones."""
        a = client.labels.create(name=str(uuid4()), color="#FF0000")
        b = client.labels.create(name=str(uuid4()), color="#FF0000")
        created = client.statuses.set(
            sy.Status(variant=sy.status.VARIANT_INFO, message="Labeled", labels=[a.key])
        )
        updated = client.statuses.set(
            sy.Status(
                key=created.key,
                variant=sy.status.VARIANT_INFO,
                message="Labeled",
                labels=[b.key],
            )
        )
        assert updated.labels == [a.key]
        retrieved = client.statuses.retrieve(key=created.key)
        assert retrieved.labels == [a.key]

    def test_retrieve_has_labels(self, client: sy.Synnax) -> None:
        """Should keep only the statuses that have one of the labels."""
        lbl = client.labels.create(name=str(uuid4()), color="#FF0000")
        labeled = client.statuses.set(
            sy.Status(
                variant=sy.status.VARIANT_INFO, message="Labeled", labels=[lbl.key]
            )
        )
        client.statuses.set(
            sy.Status(variant=sy.status.VARIANT_INFO, message="Unlabeled")
        )
        res = client.statuses.retrieve(has_labels=[lbl.key])
        assert [s.key for s in res] == [labeled.key]

    def test_resource_id_helper(self) -> None:
        """Should create proper resource ID."""
        key = "test-status-key"
        oid = sy.status.resource_id(key)

        assert oid.type == "status"
        assert oid.key == key

    def test_retrieve_nonexistent_key(self, client: sy.Synnax) -> None:
        """Should raise error when retrieving non-existent status."""
        with pytest.raises(
            sy.NotFoundError, match='Found no status where key = "nonexistent-key"'
        ):
            client.statuses.retrieve(key="nonexistent-key")

    def test_status_persistence(self, client: sy.Synnax) -> None:
        """Should persist status across operations."""
        status: sy.Status[None] = sy.Status(
            variant=sy.status.VARIANT_SUCCESS,
            message="Persistent status",
            name="Persistent",
        )
        created = client.statuses.set(status)
        retrieved = client.statuses.retrieve(key=created.key)
        assert retrieved.key == created.key
        assert retrieved.variant == created.variant
        assert retrieved.message == created.message
        assert retrieved.name == created.name
        updated_status: sy.Status[None] = sy.Status(
            key=created.key,
            variant=sy.status.VARIANT_ERROR,
            message="Updated persistent status",
        )
        client.statuses.set(updated_status)
        final = client.statuses.retrieve(key=created.key)
        assert final.variant == sy.status.VARIANT_ERROR
        assert final.message == "Updated persistent status"


@pytest.mark.status
class TestStatusOwner:
    """Tests for statuses that a resource owns."""

    def test_set_with_owner(
        self, client: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should store the owner of a status."""
        created = client.statuses.set(
            sy.Status(
                variant=sy.status.VARIANT_INFO,
                message="Owned",
                owner=virtual_channel.resource_id,
            )
        )
        assert created.owner == virtual_channel.resource_id
        assert client.statuses.retrieve(key=created.key).owner == (
            virtual_channel.resource_id
        )

    def test_set_updates_owned_status(
        self, client: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should write to the status the owner holds, whatever key the set carries."""
        first = client.statuses.set(
            sy.Status(
                variant=sy.status.VARIANT_INFO,
                message="First",
                owner=virtual_channel.resource_id,
            )
        )
        second = client.statuses.set(
            sy.Status(
                key=str(uuid4()),
                variant=sy.status.VARIANT_ERROR,
                message="Second",
                owner=virtual_channel.resource_id,
            )
        )
        assert second.key == first.key
        res = client.statuses.retrieve(owners=[virtual_channel.resource_id])
        assert len(res) == 1
        assert res[0].key == first.key
        assert res[0].message == "Second"

    def test_retrieve_by_owners(self, client: sy.Synnax) -> None:
        """Should keep only the statuses the given resources own."""
        channels = [
            client.channels.create(
                name=f"test_{uuid4().hex}",
                virtual=True,
                data_type=sy.DataType.FLOAT64,
            )
            for _ in range(3)
        ]
        created = client.statuses.set(
            [
                sy.Status(
                    variant=sy.status.VARIANT_INFO,
                    message="Owned",
                    owner=ch.resource_id,
                )
                for ch in channels
            ]
        )
        res = client.statuses.retrieve(
            owners=[channels[0].resource_id, str(channels[1].resource_id)]
        )
        assert {s.key for s in res} == {created[0].key, created[1].key}

    def test_delete_owner(self, client: sy.Synnax, virtual_channel: sy.Channel) -> None:
        """Should delete the status of a deleted owner."""
        created = client.statuses.set(
            sy.Status(
                variant=sy.status.VARIANT_INFO,
                message="Owned",
                owner=virtual_channel.resource_id,
            )
        )
        client.channels.delete(virtual_channel.key)
        with pytest.raises(sy.NotFoundError):
            client.statuses.retrieve(key=created.key)
