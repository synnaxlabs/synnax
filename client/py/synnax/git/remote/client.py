#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, Literal, overload

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax.git.remote import actions_gen
from synnax.git.remote.types_gen import (
    Cursor,
    Key,
    Remote,
    RetrieveRequest,
    RetrieveResponse,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    remotes: list[Remote]


_CreateResponse = _CreateRequest


class Client:
    """Connects a Core to the Git repository of its configuration. A Core has one Git
    remote at most.

    A status with the remote as its owner tells how the last fetch went:

    >>> client.statuses.retrieve(owners=[git.remote.resource_id(remote.key)])
    """

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    def create(self, remote: Remote) -> Remote:
        """Connects the Core to a repository. The Core fetches it at once, and then once
        a minute.

        :param remote: The remote to create.
        :returns: The created remote.
        :raises ValidationError: If a field of the remote is invalid, or the Core has a
            remote already.
        :raises AccessDenied: If the caller may not create a remote.
        """
        req = _CreateRequest(remotes=[remote])
        return self._client.send("/git/remote/create", req, _CreateResponse).remotes[0]

    @overload
    def retrieve(self, key: Key) -> Remote: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: Literal[True],
    ) -> Remote: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        one: Literal[False] = ...,
    ) -> list[Remote]: ...

    def retrieve(
        self,
        key: filter.SetInput[Key] | None = None,
        *,
        where: Where | None = None,
        search_term: str = "",
        limit: int | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Remote | list[Remote]:
        """Retrieves the Git remote of the Core. With no arguments, returns a list that
        is empty when the Core has no remote.

        :param key: Keeps remotes with this key.
        :param and_: Keeps remotes that match every filter in the list.
        :param or_: Keeps remotes that match any filter in the list.
        :param not_: Keeps remotes that do not match the filter.
        :param where: A filter tree that the remotes must also match.
        :param search_term: Keeps the remotes whose addresses match, closest match
            first.
        :param limit: The most remotes to return.
        :param after: Retrieves the remotes past this position.
        :param one: Returns one remote for any filter.
        :returns: One remote for a plain ``key`` or when ``one`` is set, otherwise a
            list of remotes.
        :raises NotFoundError: If one remote is wanted and none matches.
        :raises ValidationError: If a filter field is None, or if one remote is wanted
            beside a limit or a cursor.
        :raises AccessDenied: If the caller may not retrieve a matching remote.
        """
        if key is not None:
            fields["key"] = key
        single = returns_one(fields, one, limit=limit, after=after)
        req = RetrieveRequest(
            where=request_where(Where, where, fields),
            search_term=search_term,
            limit=limit,
            after=after,
        )
        res = self._client.send("/git/remote/retrieve", req, RetrieveResponse)
        return sole("Git remote", req, res.remotes) if single else res.remotes

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a remote in one transaction. The Core then fetches the
        repository at once. Paths take the snake_case field names of the remote.

        :param key: The key of the remote to edit.
        :param actions: The action to apply, or a list of actions applied in order.
        :raises NotFoundError: If no remote has the given key.
        :raises ValidationError: If an action fails or the result is invalid.
        :raises AccessDenied: If the caller may not update the remote.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/git/remote/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Disconnects the Core from the repository. The Core keeps what it fetched, and
        the secrets and certificates of the remote stay.

        :param keys: The key of the remote to delete, or a list of keys.
        :raises AccessDenied: If the caller may not delete the remote.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/git/remote/delete", req, Empty)
