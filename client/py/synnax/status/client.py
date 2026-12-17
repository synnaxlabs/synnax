#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, Literal, overload

from pydantic import BaseModel, JsonValue

from freighter import Empty, UnaryClient
from synnax import label
from synnax.resource import ID, CrudeID
from synnax.status import actions_gen
from synnax.status.types_gen import (
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Status,
    Variant,
    Where,
    WhereInput,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize
from x.params import require_named_params


class _SetRequest[D](BaseModel):
    statuses: list[Status[D]]


class _SetResponse(BaseModel):
    statuses: list[Status[JsonValue]]


_SET_ENDPOINT = "/status/set"
_RETRIEVE_ENDPOINT = "/status/retrieve"
_DELETE_ENDPOINT = "/status/delete"

SET_CHANNEL = "sy_status_set"
DELETE_CHANNEL = "sy_status_delete"


class Client:
    """Client for managing statuses in a Synnax cluster.

    Statuses are standardized messages used to communicate state across the Synnax
    platform. They support different variants (success, info, warning, error, loading,
    disabled), and a rack, task, device, or channel can own one.
    """

    client: UnaryClient

    def __init__(self, transport: UnaryClient) -> None:
        """Initialize the status client.

        :param transport: The unary transport client to use for communication.
        """
        self.client = transport

    @overload
    def set[D](self, status: Status[D]) -> Status[JsonValue]: ...

    @overload
    def set[D](self, status: list[Status[D]]) -> list[Status[JsonValue]]: ...

    def set[D](
        self, status: Status[D] | list[Status[D]] | None = None
    ) -> Status[JsonValue] | list[Status[JsonValue]]:
        """Creates or updates one or more statuses. A status with an owner updates the
        status that owner already holds, whatever its key. A create stores the labels a
        status carries. An update keeps the stored labels: change them with
        ``edit_labels``.

        :param status: A single status or a list of statuses to set.
        :returns: Each status as stored, with its key and labels resolved. A single
            status when ``status`` is a single status.

        Create a status that a task owns:

        >>> status = client.statuses.set(
        ...     Status(
        ...         variant="warning",
        ...         name="Tank pressure",
        ...         message="Above 600 psi",
        ...         description="Vent the tank before you continue.",
        ...         owner=task.resource_id,
        ...     )
        ... )
        """
        if status is None:
            raise ValueError("status parameter is required")

        single = not isinstance(status, list)
        statuses = status if isinstance(status, list) else [status]

        res = self.client.send(
            _SET_ENDPOINT, _SetRequest(statuses=statuses), _SetResponse
        ).statuses

        if single:
            return res[0]
        return res

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        variant: filter.SetInput[Variant] = ...,
        labels: label.Key | list[label.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> Status[JsonValue]: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        variant: filter.SetInput[Variant] = ...,
        labels: label.Key | list[label.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        variants: list[Variant] | None = ...,
        has_labels: list[label.Key] | None = ...,
        owners: list[CrudeID] | None = ...,
        search_term: str = ...,
        one: Literal[True],
    ) -> Status[JsonValue]: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        variant: filter.SetInput[Variant] = ...,
        labels: label.Key | list[label.Key] = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        variants: list[Variant] | None = ...,
        has_labels: list[label.Key] | None = ...,
        owners: list[CrudeID] | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        one: Literal[False] = ...,
    ) -> list[Status[JsonValue]]: ...

    @require_named_params(example_params=("key", "'status-key-123'"))
    def retrieve(
        self,
        *,
        where: Where | None = None,
        keys: list[Key] | None = None,
        variants: list[Variant] | None = None,
        has_labels: list[label.Key] | None = None,
        owners: list[CrudeID] | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Status[JsonValue] | list[Status[JsonValue]]:
        """Retrieves statuses from the Core. With no arguments, retrieves every status.

        Each filter field takes a value, a list of values, or an operator, and a status
        must match every field. A plain ``key`` returns one status.

        :param key: Keeps statuses with this key.
        :param variant: Keeps statuses with this variant, such as "error".
        :param labels: Keeps statuses that have this label, or any label in the list.
        :param and_: Keeps statuses that match every filter in the list.
        :param or_: Keeps statuses that match any filter in the list.
        :param not_: Keeps statuses that do not match the filter.
        :param where: A filter tree that the statuses must also match.
        :param keys: Keeps statuses with one of these keys.
        :param variants: Keeps statuses with one of these variants.
        :param has_labels: Keeps statuses that have one of these labels.
        :param owners: Keeps the statuses these resources own.
        :param search_term: A fuzzy search term matched against status names and
            messages.
        :param limit: The maximum number of statuses to retrieve.
        :param order: The order of the statuses. Defaults to no set order.
        :param after: Retrieves the statuses past this position in the order: the key of
            the last status of the page before, and its value of the order field.
        :param one: Returns one status for any filter.
        :returns: One status for a plain ``key`` or when ``one`` is set, otherwise a
            list of statuses. The list leaves out keys that do not exist.
        :raises NotFoundError: If one status is wanted and none matches.
        :raises MultipleFoundError: If one status is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one status is wanted
            beside a limit or a cursor.

        Retrieve the status of a task:

        >>> statuses = client.statuses.retrieve(owners=[task.resource_id])
        """
        single = returns_one(fields, one, limit=limit, after=after)
        flat = Where(
            key=None if keys is None else filter.Set[Key](in_=keys),
            variant=None if variants is None else filter.Set[Variant](in_=variants),
            labels=has_labels,
            owners=None if owners is None else [ID(o) for o in owners],
        )
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
        )
        res = self.client.send(_RETRIEVE_ENDPOINT, req, RetrieveResponse).statuses
        return sole("status", req, res) if single else res

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a status, in order, in one transaction.

        :param key: The key of the status.
        :param actions: The actions to apply, such as ``status.set`` on the name or
            labels of the status.
        :raises NotFoundError: If no status has the given key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self.client.send("/status/dispatch", req, Empty)

    def rename(self, key: Key, name: str) -> None:
        """Renames a status.

        :param key: The key of the status to rename.
        :param name: The new name for the status.
        :raises NotFoundError: If no status has the given key.
        """
        self.dispatch(
            key, actions_gen.set(actions_gen.SetPayload(path=["name"], value=name))
        )

    def edit_labels(
        self,
        key: Key,
        *,
        added: list[label.Key] | None = None,
        removed: list[label.Key] | None = None,
    ) -> None:
        """Adds and removes labels on a status in one transaction. The labels it holds
        that the edit does not name stay in place.

        :param key: The key of the status.
        :param added: The keys of the labels to add.
        :param removed: The keys of the labels to remove.
        :raises NotFoundError: If no status has the given key.
        """
        # An after key that no entry has puts the entry last, in the order of added.
        actions: list[actions_gen.Action] = [
            actions_gen.insert(
                actions_gen.InsertPayload(path=["labels"], value=str(k), after=str(k))
            )
            for k in added or []
        ]
        actions += [
            actions_gen.remove(actions_gen.RemovePayload(path=["labels"], key=str(k)))
            for k in removed or []
        ]
        if actions:
            self.dispatch(key, actions)

    def delete(self, keys: Key | list[Key]) -> None:
        """Delete statuses by their keys.

        This operation is idempotent - deleting a non-existent status will not
        raise an error.

        :param keys: A single key or list of keys to delete.

        Examples:
            Delete a single status:
                >>> client.statuses.delete("my-status")

            Delete multiple statuses:
                >>> client.statuses.delete(["status-1", "status-2", "status-3"])
        """
        self.client.send(
            _DELETE_ENDPOINT, DeleteRequest[Key](keys=normalize(keys)), Empty
        )
