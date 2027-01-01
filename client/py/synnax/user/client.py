#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from typing import Any, Literal, overload

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax import resource
from synnax.access import role as role_
from synnax.transport import send_batch
from synnax.user import actions_gen
from synnax.user.types_gen import (
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    User,
    Where,
    WhereInput,
    resource_id,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize
from x.params import require_named_params


class _CreateRequest(BaseModel):
    users: list[User]


class _CreateResponse(BaseModel):
    users: list[User]


class _RetrieveResponse(BaseModel):
    users: list[User] = Field(default_factory=list)


class Client:
    client: UnaryClient

    def __init__(
        self,
        transport: UnaryClient,
        change_username: Callable[[resource.ID, str], None],
    ) -> None:
        self.client = transport
        self._change_username = change_username

    @overload
    def create(self, *, name: str, role: role_.Key, key: Key | None = None) -> User: ...

    @overload
    def create(self, *, user: User) -> User: ...

    @overload
    def create(self, *, users: list[User]) -> list[User]: ...

    @require_named_params(example_params=("user", "User(name='Hari Seldon')"))
    def create(
        self,
        *,
        name: str | None = None,
        role: role_.Key | None = None,
        key: Key | None = None,
        user: User | None = None,
        users: list[User] | None = None,
    ) -> User | list[User]:
        """Creates users with no password. Give a user its first password with
        client.auth.passwords.create.
        """
        if name is not None:
            if role is None:
                raise ValueError("role is required when name is provided")
            user = (
                User(name=name, role=role)
                if key is None
                else User(name=name, key=key, role=role)
            )
        single = user is not None
        if user is not None:
            users = [user]
        if users is None:
            raise ValueError("Either name, user, or users must be provided")
        res = self.client.send(
            "/user/create", _CreateRequest(users=users), _CreateResponse
        ).users
        if single:
            return res[0]
        return res

    def change_username(self, key: Key, username: str) -> None:
        """Changes the username of the user's password. Sessions stay open. A client
        that logged in with the password logs in again under the new username.

        :raises NotFoundError: if the user has no password.
        :raises AuthError: if another user holds the username.
        :raises AccessDenied: if the caller may not retrieve or update the user.
        :raises ValidationError: if the username breaks the username rule of the Core.
        :raises pydantic.ValidationError: if the username is empty, has more than 64
            characters, or holds a space, a control character, or an invisible
            character.
        """
        self._change_username(resource_id(key), username)

    def rename(self, key: Key, name: str) -> None:
        """Renames a user. The username stays the same.

        :param key: The key of the user to rename.
        :param name: The new name for the user.
        :raises NotFoundError: If no user has the given key.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a user, in order, in one transaction.

        :param key: The key of the user.
        :param actions: The actions to apply, such as ``user.set``.
        :raises NotFoundError: If no user has the key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self.client.send("/user/dispatch", req, Empty)

    def set_role(self, keys: Key | list[Key], role: role_.Key) -> None:
        """Gives a role to the users with the given keys. The role replaces the role
        each user holds. The Core changes all of the users in one transaction.

        :param keys: The keys of the users.
        :param role: The key of the role to give.
        :raises ValidationError: If one of the users is a root user or the role does
            not exist.
        :raises NotFoundError: If one of the users does not exist.
        """
        action = actions_gen.set(actions_gen.SetPayload(path=["role"], value=str(role)))
        send_batch(
            self.client,
            "/user/dispatch",
            [
                DispatchRequest[Key, actions_gen.Action](key=k, actions=[action])
                for k in normalize(keys)
            ],
        )

    def set_disabled(self, key: Key, disabled: bool) -> None:
        """Disables or enables a user. A disabled user cannot log in with any method,
        and the Core ends their sessions and open streams. Their credentials stay, and
        work again once the user is enabled.

        :param key: The key of the user.
        :param disabled: Whether the user cannot log in.
        :raises ValidationError: If the user is a root user.
        :raises NotFoundError: If no user has the key.
        :raises AccessDenied: If the caller may not update the user, or may not delete
            the user when this ends a session.
        """
        payload = actions_gen.SetPayload(path=["disabled"], value=disabled)
        self.dispatch(key, actions_gen.set(payload))

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        roles: role_.Key | list[role_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> User: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        roles: role_.Key | list[role_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        one: Literal[True],
    ) -> User: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        roles: role_.Key | list[role_.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        one: Literal[False] = ...,
    ) -> list[User]: ...

    @require_named_params(example_params=("key", "UUID('...')"))
    def retrieve(
        self,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> User | list[User]:
        """Retrieves users from the Core. With no arguments, retrieves every user.

        Each filter field takes a value, a list of values, or an operator, and a user
        must match every field. A plain ``key`` returns one user.

        :param key: Keeps users with this key.
        :param roles: Keeps the users that hold any of these roles.
        :param and_: Keeps users that match every filter in the list.
        :param or_: Keeps users that match any filter in the list.
        :param not_: Keeps users that do not match the filter.
        :param where: A filter tree that the users must also match.
        :param keys: Keeps users with one of these keys.
        :param search_term: A fuzzy search term matched against user names.
        :param limit: The maximum number of users to retrieve.
        :param order: The order of the users. Defaults to no set order.
        :param after: Retrieves the users past this position in the order: the key of
            the last user of the page before, and its value of the order field.
        :param one: Returns one user for any filter.
        :returns: One user for a plain ``key`` or when ``one`` is set, otherwise a
            list of users. The list leaves out keys that do not exist.
        :raises NotFoundError: If one user is wanted and none matches.
        :raises MultipleFoundError: If one user is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one user is wanted
            beside a limit or a cursor.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
        )
        res = self.client.send("/user/retrieve", req, _RetrieveResponse)
        return sole("user", req, res.users) if single else res.users

    def delete(self, keys: Key | list[Key] | None = None) -> None:
        self.client.send(
            "/user/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )
