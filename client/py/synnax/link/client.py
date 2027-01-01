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

from freighter import Empty, FileTransport, UnaryClient
from synnax.link import actions_gen, backup
from synnax.link.types_gen import (
    Cursor,
    Key,
    Link,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from synnax.util import (
    DeleteRequest,
    DispatchRequest,
    parse_key,
    request_where,
    returns_one,
    sole,
)
from x.lists import normalize

SET_CHANNEL = "sy_core_link_set"
DELETE_CHANNEL = "sy_core_link_delete"


class _CreateRequest(BaseModel):
    links: list[Link]


class _CreateResponse(BaseModel):
    links: list[Link] = Field(default_factory=list)


class Client[C]:
    """Creates, retrieves, edits, and deletes links from a Core to other Cores. C is the
    client of a whole Core that open returns."""

    _client: UnaryClient
    backups: backup.Client
    """The client of the backups that this Core keeps of the linked Cores."""

    def __init__(
        self,
        *,
        client: UnaryClient,
        file_transport: FileTransport,
        connect: Callable[[Key], C],
    ) -> None:
        self._client = client
        self.backups = backup.Client(client=client, file_transport=file_transport)
        self._connect = connect

    def open(self, link: Key | str) -> C:
        """Opens a client of the Core that a link leads to. This Core passes its calls
        on, and they can do what both the caller here and the user of the link can. Its
        own links lead one Core further.

        Close the client when you are done with it, or open it in a with statement. It
        uses the login of this client, so close it before this one, which does not
        close it.

        :param link: The key or the name of the link. A string in the format of a key
            is a key, and any other string is a name.
        :raises NotFoundError: If no link has the key or the name.
        :raises LinkError: If this Core cannot send calls through the link, such as
            LinkDown for a Core that is off.
        """
        if isinstance(link, str):
            link = parse_key(link) or self.retrieve(name=link).key
        return self._connect(link)

    @overload
    def create(self, links: Link) -> Link: ...

    @overload
    def create(self, links: list[Link]) -> list[Link]: ...

    def create(
        self,
        links: Link | list[Link],
    ) -> Link | list[Link]:
        """Creates links.

        :param links: The link to create, or a list of links.
        :returns: The created link, or the list of created links.
        :raises ValidationError: If a link is invalid or its key, name, or handle
            exists, if this Core has no name, if another link has its user, or if it
            names a secret or a certificate that does not exist or is a file of a rack
            other than this Core's own.
        """
        res = self._client.send(
            "/link/create",
            _CreateRequest(links=normalize(links)),
            _CreateResponse,
        )
        return res.links[0] if isinstance(links, Link) else res.links

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Link: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Link: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Link: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Link: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
        **fields: Any,
    ) -> list[Link]: ...

    def retrieve(
        self,
        key: Key | None = None,
        *,
        where: Where | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Link | list[Link]:
        """Retrieves links. With no arguments, retrieves every link.

        Each filter field (``key``, ``handle``, ``name``, and ``users``) takes a value,
        a list of values, or an operator, and a link must match every field.

        :param key: Retrieves the one link with this key.
        :param where: A filter tree that the links must also match.
        :param search_term: A fuzzy search term matched against link names and handles.
        :param limit: The maximum number of links to retrieve.
        :param order: The order of the links. Defaults to no set order.
        :param after: Retrieves the links past this position in the order: the
            key of the last link of the page before, and its value of the order
            field.
        :param include_status: Whether to populate the status of each link.
        :param one: Returns one link for any filter.
        :returns: One link for a plain ``key``, ``handle``, or ``name`` or when ``one``
            is set, otherwise a list of links.
        :raises NotFoundError: If one link is wanted and none matches.
        :raises MultipleFoundError: If one link is wanted and more than one
            matches.
        :raises ValidationError: If one link is wanted and ``limit`` or
            ``after`` is set.
        """
        if key is not None:
            fields["key"] = key
        single = returns_one(fields, one, limit=limit, after=after)
        req = RetrieveRequest(
            where=request_where(Where, where, fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
            include_status=include_status,
        )
        res = self._client.send("/link/retrieve", req, RetrieveResponse)
        return sole("link", req, res.links) if single else res.links

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a link in one transaction. Paths take the
        snake_case field names of the link.

        :param key: The key of the link to edit.
        :param actions: The action to apply, or a list of actions applied in order.
        :raises NotFoundError: If no link has the given key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/link/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes links with their statuses.

        :param keys: The key of the link to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/link/delete", req, Empty)
