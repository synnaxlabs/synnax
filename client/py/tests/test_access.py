#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import uuid

import pytest

import synnax as sy
from tests.user import create_user
from x import filter


def _create_policy(name: str, role: sy.Role) -> sy.Policy:
    return sy.Policy(
        name=name,
        objects=[
            sy.resource.ID(type="channel", key=str(uuid.uuid4())),
            sy.resource.ID(type="label", key=str(uuid.uuid4())),
        ],
        actions=["create"],
        role=role.key,
    )


@pytest.mark.access
class TestAccessClient:
    @pytest.fixture(scope="class")
    @classmethod
    def role(cls, client: sy.Synnax) -> sy.Role:
        return client.access.roles.create(sy.Role(name="Policy Owner"))

    @pytest.fixture(scope="class")
    @classmethod
    def two_policies(cls, client: sy.Synnax, role: sy.Role) -> list[sy.Policy]:
        return client.access.policies.create(
            [
                _create_policy("Test Policy 1", role),
                _create_policy("Test Policy 2", role),
            ]
        )

    def test_create_list(self, two_policies: list[sy.Policy]) -> None:
        assert [p.name for p in two_policies] == ["Test Policy 1", "Test Policy 2"]
        for policy in two_policies:
            assert "create" in policy.actions
            assert policy.key is not None

    def test_create_single(self, client: sy.Synnax, role: sy.Role) -> None:
        p = _create_policy("Single Test Policy", role)
        policy = client.access.policies.create(p)
        assert policy.key != ""
        assert policy.actions == ["create"]
        assert policy.name == p.name
        assert policy.objects == p.objects

    def test_create_without_stored_role(self, client: sy.Synnax) -> None:
        """Should reject a policy whose role does not exist."""
        with pytest.raises(sy.ValidationError, match="does not exist"):
            client.access.policies.create(
                sy.Policy(
                    name="Orphan Policy",
                    actions=["retrieve"],
                    role=uuid.uuid4(),
                )
            )

    def test_retrieve_by_role(self, client: sy.Synnax) -> None:
        """Should retrieve the policies of a role."""
        role = client.access.roles.create(sy.Role(name="Policy Holder"))
        policy = client.access.policies.create(
            sy.Policy(name="Role Policy", actions=["retrieve"], role=role.key)
        )
        policies = client.access.policies.retrieve(roles=[role.key])
        assert [p.key for p in policies] == [policy.key]

    def test_retrieve_by_subject(self, client: sy.Synnax) -> None:
        """Should keep the policies of the roles that a subject holds."""
        role = client.access.roles.create(sy.Role(name="holder", description=""))
        other_role = client.access.roles.create(sy.Role(name="other", description=""))
        held, other = client.access.policies.create(
            [
                sy.Policy(name="held", actions=["retrieve"], role=role.key),
                sy.Policy(name="other", actions=["retrieve"], role=other_role.key),
            ]
        )
        user = client.users.create(name=str(uuid.uuid4()), role=role.key)
        subjects = [sy.user.resource_id(user.key)]
        keys = [held.key, other.key]
        matched = client.access.policies.retrieve(subjects=subjects, keys=keys)
        assert [p.key for p in matched] == [held.key]
        unmatched = client.access.policies.retrieve(
            where=sy.access.policy.Where(
                not_=sy.access.policy.Where(subjects=subjects)
            ),
            keys=keys,
        )
        assert [p.key for p in unmatched] == [other.key]

    def test_retrieve_by_subject_not_found(self, client: sy.Synnax) -> None:
        """Should return no policies for a subject that does not exist."""
        res = client.access.policies.retrieve(
            subjects=[sy.resource.ID(type="user", key=str(uuid.uuid4()))]
        )
        assert res == []

    def test_retrieve_key_operator(
        self, two_policies: list[sy.Policy], client: sy.Synnax
    ) -> None:
        """Should retrieve the policies whose key matches an operator."""
        keys = [p.key for p in two_policies]
        res = client.access.policies.retrieve(key={"in": keys})
        assert {p.key for p in res} == set(keys)

    def test_retrieve_plain_key_beside_fields(
        self, two_policies: list[sy.Policy], client: sy.Synnax
    ) -> None:
        """Should return one policy for a plain key beside other fields."""
        key = two_policies[0].key
        assert client.access.policies.retrieve(key=key, internal=False).key == key
        with pytest.raises(sy.NotFoundError, match=r"Found no policy where .+"):
            client.access.policies.retrieve(key=key, internal=True)

    def test_retrieve_or(
        self, two_policies: list[sy.Policy], client: sy.Synnax
    ) -> None:
        """Should retrieve the policies that match any filter in or_."""
        a, b = two_policies
        res = client.access.policies.retrieve(or_=[{"key": a.key}, {"key": [b.key]}])
        assert {p.key for p in res} == {a.key, b.key}

    def test_delete_by_key(
        self, two_policies: list[sy.Policy], client: sy.Synnax
    ) -> None:
        key = two_policies[0].key
        assert key is not None
        client.access.policies.delete(key)
        assert client.access.policies.retrieve(keys=[key]) == []

    def test_retrieve_by_internal_flag(self, client: sy.Synnax, role: sy.Role) -> None:
        """Should filter policies by internal flag."""
        created = client.access.policies.create(
            sy.Policy(
                name="Test Non-Internal Policy",
                objects=[sy.resource.ID(type="channel", key=str(uuid.uuid4()))],
                actions=["retrieve"],
                role=role.key,
            )
        )
        assert created.key is not None

        internal_policies = client.access.policies.retrieve(internal=True)
        assert len(internal_policies) > 0
        assert all(p.internal is True for p in internal_policies)
        assert not any(p.key == created.key for p in internal_policies)

        non_internal_policies = client.access.policies.retrieve(internal=False)
        assert all(p.internal is not True for p in non_internal_policies)
        assert any(p.key == created.key for p in non_internal_policies)


@pytest.mark.access
@pytest.mark.role
class TestRoleClient:
    @pytest.fixture(scope="class")
    @classmethod
    def two_roles(cls, client: sy.Synnax) -> list[sy.Role]:
        return client.access.roles.create(
            [
                sy.Role(name="Admin", description="Administrator role"),
                sy.Role(name="Auditor", description="Read-only auditor role"),
            ]
        )

    def test_create_list(self, two_roles: list[sy.Role]) -> None:
        """Should create multiple roles."""
        assert len(two_roles) == 2
        assert two_roles[0].name == "Admin"
        assert two_roles[0].description == "Administrator role"
        assert two_roles[0].key is not None
        assert two_roles[1].name == "Auditor"
        assert two_roles[1].description == "Read-only auditor role"
        assert two_roles[1].key is not None

    def test_create_single(self, client: sy.Synnax) -> None:
        """Should create a single role."""
        role = client.access.roles.create(
            sy.Role(name="Editor", description="Can edit resources")
        )
        assert role.key is not None
        assert role.name == "Editor"
        assert role.description == "Can edit resources"

    def test_retrieve_by_key(self, two_roles: list[sy.Role], client: sy.Synnax) -> None:
        """Should retrieve a role by key."""
        role = client.access.roles.retrieve(key=two_roles[0].key)
        assert role.key == two_roles[0].key
        assert role.name == two_roles[0].name

    def test_retrieve_where(self, two_roles: list[sy.Role], client: sy.Synnax) -> None:
        """Should keep roles that match a filter tree and the given keys."""
        where = sy.access.role.Where(
            not_=sy.access.role.Where(
                key=filter.Set[sy.access.role.Key](eq=two_roles[0].key)
            )
        )
        roles = client.access.roles.retrieve(
            where=where, keys=[two_roles[0].key, two_roles[1].key]
        )
        assert [r.key for r in roles] == [two_roles[1].key]

    def test_retrieve_by_name(self, client: sy.Synnax) -> None:
        """Should return one role for a plain name."""
        role = client.access.roles.create(sy.Role(name=str(uuid.uuid4())))
        assert client.access.roles.retrieve(name=role.name).key == role.key

    def test_retrieve_key_operator(
        self, two_roles: list[sy.Role], client: sy.Synnax
    ) -> None:
        """Should retrieve the roles whose key matches an operator."""
        keys = [r.key for r in two_roles]
        roles = client.access.roles.retrieve(key={"in": keys})
        assert {r.key for r in roles} == set(keys)

    def test_retrieve_plain_key_beside_fields(
        self, two_roles: list[sy.Role], client: sy.Synnax
    ) -> None:
        """Should return one role for a plain key beside other fields."""
        key = two_roles[0].key
        assert client.access.roles.retrieve(key=key, internal=False).key == key
        with pytest.raises(sy.NotFoundError, match=r"Found no role where .+"):
            client.access.roles.retrieve(key=key, internal=True)

    def test_retrieve_or(self, client: sy.Synnax) -> None:
        """Should retrieve the roles that match any filter in or_."""
        a, b = client.access.roles.create(
            [sy.Role(name=str(uuid.uuid4())), sy.Role(name=str(uuid.uuid4()))]
        )
        roles = client.access.roles.retrieve(or_=[{"name": a.name}, {"key": [b.key]}])
        assert {r.key for r in roles} == {a.key, b.key}

    def test_retrieve_multiple(
        self, two_roles: list[sy.Role], client: sy.Synnax
    ) -> None:
        """Should retrieve multiple roles."""
        roles = client.access.roles.retrieve(keys=[two_roles[0].key, two_roles[1].key])
        assert len(roles) == 2

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete a role."""
        role = client.access.roles.create(
            sy.Role(name="Temporary", description="Test role")
        )
        assert role.key is not None
        client.access.roles.delete(role.key)
        with pytest.raises(
            sy.NotFoundError, match=rf"Found no role where .*{role.key}"
        ):
            client.access.roles.retrieve(role.key)

    def test_delete_cascades(self, client: sy.Synnax) -> None:
        """Should delete the policies of a role."""
        role = client.access.roles.create(sy.Role(name="Doomed"))
        policy = client.access.policies.create(
            sy.Policy(name="Doomed Policy", actions=["retrieve"], role=role.key)
        )
        client.access.roles.delete(role.key)
        assert client.access.policies.retrieve(keys=[policy.key]) == []

    def test_delete_held(self, client: sy.Synnax) -> None:
        """Should reject deleting a role that a user holds."""
        role = client.access.roles.create(sy.Role(name="Held"))
        user = client.users.create(name=str(uuid.uuid4()), role=role.key)
        with pytest.raises(
            sy.ValidationError,
            match=f"cannot delete role Held because user {user.name} uses it",
        ):
            client.access.roles.delete(role.key)
        assert client.access.roles.retrieve(key=role.key).key == role.key

    def test_assign_on_create(
        self, two_roles: list[sy.Role], client: sy.Synnax
    ) -> None:
        """Should give a new user the role it is created with."""
        user = client.users.create(name=str(uuid.uuid4()), role=two_roles[0].key)
        assert user.role == two_roles[0].key
        assert client.users.retrieve(key=user.key).role == two_roles[0].key

    def test_set_role(self, two_roles: list[sy.Role], client: sy.Synnax) -> None:
        """Should replace the role of each given user."""
        users = client.users.create(
            users=[
                sy.user.User(name=str(uuid.uuid4()), role=two_roles[0].key)
                for _ in range(2)
            ]
        )
        keys = [u.key for u in users]
        client.users.set_role(keys, two_roles[1].key)
        retrieved = client.users.retrieve(keys=keys)
        assert [u.role for u in retrieved] == [two_roles[1].key] * 2

    def test_set_role_root(self, two_roles: list[sy.Role], client: sy.Synnax) -> None:
        """Should reject changing the role of the root user."""
        [p] = client.auth.passwords.retrieve(usernames=["synnax"])
        root = next(
            u
            for u in client.users.retrieve()
            if sy.user.resource_id(u.key) == p.subject
        )
        with pytest.raises(
            sy.ValidationError, match="cannot change the role of root user synnax"
        ):
            client.users.set_role(root.key, two_roles[0].key)

    def test_set_role_not_found(
        self, two_roles: list[sy.Role], client: sy.Synnax
    ) -> None:
        """Should raise NotFoundError for a user that does not exist."""
        key = uuid.uuid4()
        with pytest.raises(sy.NotFoundError, match=rf"Users with keys \[{key}\]"):
            client.users.set_role(key, two_roles[0].key)

    def test_retrieve_users_by_role(
        self, client: sy.Synnax, empty_role: sy.Role
    ) -> None:
        """Should retrieve the users that hold a role."""
        role = client.access.roles.create(sy.Role(name="Holders"))
        holder = client.users.create(name=str(uuid.uuid4()), role=role.key)
        client.users.create(name=str(uuid.uuid4()), role=empty_role.key)
        users = client.users.retrieve(roles=[role.key])
        assert [u.key for u in users] == [holder.key]

    def test_retrieve_by_internal_flag(self, client: sy.Synnax) -> None:
        """Should filter roles by internal flag."""
        created = client.access.roles.create(
            sy.Role(name="Test Non-Internal Role", description="Test role")
        )
        assert created.key is not None

        internal_roles = client.access.roles.retrieve(internal=True)
        assert {r.name for r in internal_roles} >= {"Owner", "Engineer", "Driver"}
        assert all(r.internal is True for r in internal_roles)
        assert not any(r.key == created.key for r in internal_roles)

        non_internal_roles = client.access.roles.retrieve(internal=False)
        assert all(r.internal is not True for r in non_internal_roles)
        assert any(r.key == created.key for r in non_internal_roles)


@pytest.mark.access
@pytest.mark.auth
class TestAccessAuthClient:
    def test_new_user_cannot_create_users(
        self,
        client: sy.Synnax,
        login_info: tuple[str, int, str, str],
        empty_role: sy.Role,
    ) -> None:
        """Should prevent a user with no permissions from creating other users."""
        host, port, _, _ = login_info
        username = str(uuid.uuid4())
        create_user(client, username, "pwd2", empty_role.key)
        client2 = sy.Synnax(
            host=host,
            port=port,
            username=username,
            password="pwd2",
            insecure=True,
        )

        with pytest.raises(sy.AccessDenied):
            client2.users.create(name="Test User", role=empty_role.key)


_SUBJECT = sy.user.resource_id(uuid.uuid4())
_RANGES = sy.resource.ID(type="range")


def _range(key: str) -> sy.resource.ID:
    return sy.resource.ID(type="range", key=key)


def _policy(
    objects: list[sy.resource.ID], actions: list[sy.access.Action]
) -> sy.Policy:
    return sy.Policy(name="test", objects=objects, actions=actions, role=uuid.uuid4())


class TestAllowRequest:
    """Tests for deciding a request from policies, as the Core does."""

    def test_instance_match(self) -> None:
        """Should allow an object that a policy names."""
        p = _policy([_range("a")], ["retrieve"])
        assert sy.access.allow_request(_SUBJECT, _range("a"), "retrieve", [p])
        assert not sy.access.allow_request(_SUBJECT, _range("b"), "retrieve", [p])

    def test_type_match(self) -> None:
        """Should allow every object of a type that a policy names with no key."""
        p = _policy([_RANGES], ["retrieve"])
        objects = [_range("a"), _range("b")]
        assert sy.access.allow_request(_SUBJECT, objects, "retrieve", [p])
        channel = sy.resource.ID(type="channel", key="1")
        assert not sy.access.allow_request(_SUBJECT, channel, "retrieve", [p])

    def test_action(self) -> None:
        """Should deny an action that no policy holds."""
        p = _policy([_RANGES], ["retrieve"])
        assert not sy.access.allow_request(_SUBJECT, _range("a"), "delete", [p])

    def test_every_object(self) -> None:
        """Should deny the request when one object is not covered."""
        p = _policy([_range("a")], ["retrieve"])
        objects = [_range("a"), _range("b")]
        assert not sy.access.allow_request(_SUBJECT, objects, "retrieve", [p])

    def test_own_records(self) -> None:
        """Should let a subject retrieve itself and its policies, and nothing more."""
        p = _policy([], [])
        assert sy.access.allow_request(_SUBJECT, _SUBJECT, "retrieve", [p])
        assert not sy.access.allow_request(_SUBJECT, _SUBJECT, "update", [p])
        own = sy.access.policy.resource_id(p.key)
        assert sy.access.allow_request(_SUBJECT, own, "retrieve", [p])
        assert not sy.access.allow_request(_SUBJECT, own, "delete", [p])

    def test_empty(self) -> None:
        """Should deny with no policies, and allow with no objects."""
        assert not sy.access.allow_request(_SUBJECT, _range("a"), "retrieve", [])
        assert sy.access.allow_request(_SUBJECT, [], "retrieve", [])


@pytest.mark.access
class TestGranted:
    """Tests for permission questions about a user."""

    def test_retrieve(self, client: sy.Synnax) -> None:
        """Should answer from the policies of the grantee's role."""
        role = client.access.roles.create(sy.Role(name=str(uuid.uuid4())))
        client.access.policies.create(
            sy.Policy(
                name=str(uuid.uuid4()),
                objects=[_RANGES],
                actions=["retrieve"],
                role=role.key,
            )
        )
        grantee = client.users.create(name=str(uuid.uuid4()), role=role.key)
        assert client.access.granted.retrieve(grantee, _RANGES, "retrieve")
        assert not client.access.granted.retrieve(grantee, _RANGES, "delete")

    def test_retrieve_own_role(
        self, client: sy.Synnax, login_info: tuple[str, int, str, str]
    ) -> None:
        """Should answer for a user whose role cannot retrieve policies."""
        role = client.access.roles.create(sy.Role(name=str(uuid.uuid4())))
        client.access.policies.create(
            sy.Policy(
                name=str(uuid.uuid4()),
                objects=[_RANGES],
                actions=["retrieve"],
                role=role.key,
            )
        )
        username = str(uuid.uuid4())
        grantee = create_user(client, username, "seldon", role.key)
        host, port, _, _ = login_info
        user_client = sy.Synnax(
            host=host,
            port=port,
            username=username,
            password="seldon",
            insecure=True,
        )
        assert user_client.access.granted.retrieve(grantee, _RANGES, "retrieve")
        user_client.close()

    def test_retrieve_other_user_without_policy_access(
        self, client: sy.Synnax, login_info: tuple[str, int, str, str]
    ) -> None:
        """Should raise AccessDenied when the caller cannot retrieve every policy and
        asks about a user of another role, since the Core leaves out the policies it
        cannot see.
        """
        role = client.access.roles.create(sy.Role(name=str(uuid.uuid4())))
        client.access.policies.create(
            sy.Policy(
                name=str(uuid.uuid4()),
                objects=[_RANGES],
                actions=["retrieve"],
                role=role.key,
            )
        )
        other_role = client.access.roles.create(sy.Role(name=str(uuid.uuid4())))
        username = str(uuid.uuid4())
        create_user(client, username, "seldon", role.key)
        other = client.users.create(name=str(uuid.uuid4()), role=other_role.key)
        host, port, _, _ = login_info
        user_client = sy.Synnax(
            host=host,
            port=port,
            username=username,
            password="seldon",
            insecure=True,
        )
        with pytest.raises(sy.AccessDenied):
            user_client.access.granted.retrieve(other, _RANGES, "retrieve")
        user_client.close()

    def test_retrieve_other_user_same_role(
        self, client: sy.Synnax, login_info: tuple[str, int, str, str]
    ) -> None:
        """Should answer for another user that holds the caller's role, since a caller
        can retrieve the policies of its own role.
        """
        role = client.access.roles.create(sy.Role(name=str(uuid.uuid4())))
        client.access.policies.create(
            sy.Policy(
                name=str(uuid.uuid4()),
                objects=[_RANGES],
                actions=["retrieve"],
                role=role.key,
            )
        )
        username = str(uuid.uuid4())
        create_user(client, username, "seldon", role.key)
        coworker = client.users.create(name=str(uuid.uuid4()), role=role.key)
        host, port, _, _ = login_info
        user_client = sy.Synnax(
            host=host,
            port=port,
            username=username,
            password="seldon",
            insecure=True,
        )
        assert user_client.access.granted.retrieve(coworker, _RANGES, "retrieve")
        assert not user_client.access.granted.retrieve(coworker, _RANGES, "delete")
        user_client.close()
