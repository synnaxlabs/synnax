#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, Literal, overload

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax import group as group_
from synnax.group import member as group_member
from synnax.rtsp.camera import actions_gen
from synnax.rtsp.camera.types_gen import (
    Camera,
    Cursor,
    Key,
    Order,
    RetrieveRequest,
    RetrieveResponse,
    Where,
)
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x.lists import normalize

SET_CHANNEL = "sy_rtsp_camera_set"
DELETE_CHANNEL = "sy_rtsp_camera_delete"


class _CreateRequest(BaseModel):
    cameras: list[Camera]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    cameras: list[Camera] = Field(default_factory=list)


class Client:
    """Creates, retrieves, edits, and deletes RTSP cameras in a Core."""

    _client: UnaryClient

    def __init__(self, *, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(self, cameras: Camera, *, rename_if_taken: bool = ...) -> Camera: ...

    @overload
    def create(
        self, cameras: list[Camera], *, rename_if_taken: bool = ...
    ) -> list[Camera]: ...

    def create(
        self, cameras: Camera | list[Camera], *, rename_if_taken: bool = False
    ) -> Camera | list[Camera]:
        """Creates RTSP cameras. Use ``dispatch`` to edit a camera that exists.

        :param cameras: The camera to create, or a list of cameras.
        :param rename_if_taken: Whether a camera whose name is taken gets the first free
            number, such as ``"PLC (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created camera, or the list of created cameras.
        :raises ValidationError: If a camera is invalid, its key exists, or it names a
            rack, secret, or certificate that does not exist.
        """
        res = self._client.send(
            "/rtsp/camera/create",
            _CreateRequest(cameras=normalize(cameras), rename_if_taken=rename_if_taken),
            _CreateResponse,
        )
        return res.cameras[0] if isinstance(cameras, Camera) else res.cameras

    @overload
    def retrieve(self, key: Key, *, include_status: bool = ...) -> Camera: ...

    @overload
    def retrieve(
        self,
        *,
        name: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Camera: ...

    @overload
    def retrieve(
        self,
        *,
        handle: str,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        **fields: Any,
    ) -> Camera: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        include_status: bool = ...,
        one: Literal[True],
        **fields: Any,
    ) -> Camera: ...

    @overload
    def retrieve(
        self,
        *,
        where: Where | None = ...,
        search_term: str = ...,
        order: Order | None = ...,
        limit: int | None = ...,
        after: Cursor | None = ...,
        include_status: bool = ...,
        one: Literal[False] = ...,
        **fields: Any,
    ) -> list[Camera]: ...

    def retrieve(
        self,
        key: Key | None = None,
        *,
        where: Where | None = None,
        search_term: str = "",
        order: Order | None = None,
        limit: int | None = None,
        after: Cursor | None = None,
        include_status: bool = False,
        one: bool = False,
        **fields: Any,
    ) -> Camera | list[Camera]:
        """Retrieves RTSP cameras. With no arguments, retrieves every camera.

        Each filter field (``key``, ``handle``, ``name``, and ``rack``) takes a value, a
        list of values, or an operator, and a camera must match every field.

        :param key: Retrieves the one camera with this key.
        :param where: A filter tree that the cameras must also match.
        :param search_term: A fuzzy search term matched against camera names.
        :param order: Sorts the cameras. With no order, they come in no set order.
        :param limit: The maximum number of cameras to retrieve.
        :param after: Retrieves the cameras strictly past this position in their order.
        :param include_status: Whether to populate the status of each camera.
        :param one: Returns one camera for any filter.
        :returns: One camera for a plain ``key``, ``handle``, or ``name`` or when
            ``one`` is set, otherwise a list of cameras.
        :raises NotFoundError: If one camera is wanted and none matches.
        :raises MultipleFoundError: If one camera is wanted and more than one matches.
        """
        if key is not None:
            fields["key"] = key
        single = returns_one(fields, one, limit=limit, after=after)
        req = RetrieveRequest(
            where=request_where(Where, where, fields),
            search_term=search_term,
            order=order,
            limit=limit,
            after=after,
            include_status=include_status,
        )
        res = self._client.send("/rtsp/camera/retrieve", req, RetrieveResponse)
        return sole("RTSP camera", req, res.cameras) if single else res.cameras

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to an RTSP camera in one transaction. Paths take the
        snake_case field names of the camera.

        :param key: The key of the camera to edit.
        :param actions: The action to apply, or a list of actions applied in order.
        :raises NotFoundError: If no camera has the given key.
        :raises ValidationError: If an action fails or the result is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/rtsp/camera/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Deletes RTSP cameras with their statuses.

        :param keys: The key of the camera to delete, or a list of keys.
        """
        req = DeleteRequest[Key](keys=normalize(keys))
        self._client.send("/rtsp/camera/delete", req, Empty)

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves RTSP cameras into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the RTSP cameras into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/rtsp/camera/dispatch", keys, group)
