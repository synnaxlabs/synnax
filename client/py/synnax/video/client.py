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
from synnax import channel as channel_, group as group_, project as project_, ranger
from synnax.group import member as group_member
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from synnax.video import actions_gen
from synnax.video.types_gen import (
    Key,
    RetrieveRequest,
    RetrieveResponse,
    Video,
    Where,
    WhereInput,
)
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    videos: list[Video]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    videos: list[Video]


class Client:
    """Client for creating, retrieving, editing, and deleting video views in a Synnax
    Core.

    A video view is a Console visualization that shows the video of one channel.
    """

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    @overload
    def create(
        self,
        *,
        name: str,
        project: project_.Key | None = None,
        channel: channel_.Key | None = None,
        range: ranger.Key | None = None,
        rename_if_taken: bool = ...,
    ) -> Video: ...

    @overload
    def create(
        self,
        videos: Video,
        *,
        rename_if_taken: bool = ...,
    ) -> Video: ...

    @overload
    def create(
        self,
        videos: list[Video],
        *,
        rename_if_taken: bool = ...,
    ) -> list[Video]: ...

    def create(
        self,
        videos: Video | list[Video] | None = None,
        *,
        name: str = "",
        project: project_.Key | None = None,
        channel: channel_.Key | None = None,
        range: ranger.Key | None = None,
        rename_if_taken: bool = False,
    ) -> Video | list[Video]:
        """Create one or more video views.

        :param videos: A single video view or a list of them. One with no project is
            global. When omitted, a video view is created from the keyword arguments.
        :param name: The name of the video view to create when ``videos`` is omitted.
        :param project: The key of the project that holds the video view when ``videos``
            is omitted.
        :param channel: The key of the channel that the video view shows when ``videos``
            is omitted.
        :param range: The key of the range that the video view opens at when ``videos``
            is omitted. Without one, the video view opens at live video.
        :param rename_if_taken: Whether a video view whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created video view, or a list of them when ``videos`` is a list.
        :raises ValidationError: If the name of a video view is taken.
        """
        is_single = not isinstance(videos, list)
        if videos is None:
            videos = Video(name=name, project=project, channel=channel, range=range)
        req = _CreateRequest(videos=normalize(videos), rename_if_taken=rename_if_taken)
        res = self._client.send("/video/create", req, _CreateResponse)
        return res.videos[0] if is_single else res.videos

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        one: bool = ...,
    ) -> Video: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        projects: project_.Key | list[project_.Key] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        one: bool = ...,
    ) -> Video: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        projects: project_.Key | list[project_.Key] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        one: Literal[True],
    ) -> Video: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        projects: project_.Key | list[project_.Key] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        keys: list[Key] | None = ...,
        one: Literal[False] = ...,
    ) -> list[Video]: ...

    def retrieve(
        self,
        *,
        keys: list[Key] | None = None,
        where: Where | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Video | list[Video]:
        """Retrieves video views. With no arguments, retrieves every video view.

        Each filter field takes a value, a list of values, or an operator, and a video
        view must match every field. A plain ``key`` or ``handle`` returns one video
        view.

        :param key: Keeps video views with this key.
        :param handle: Keeps video views with this handle.
        :param and_: Keeps video views that match every filter in the list.
        :param or_: Keeps video views that match any filter in the list.
        :param not_: Keeps video views that do not match the filter.
        :param where: A filter tree that the video views must also match.
        :param keys: Keeps video views with one of these keys.
        :param projects: Keeps the video views owned by any of these projects.
        :param groups: Keeps video views in any of these groups.
        :param grouped: Keeps only video views in a group when True, and only video
            views in no group when False.
        :param one: Returns one video view for any filter.
        :returns: One video view for a plain ``key`` or ``handle`` or when ``one`` is
            set, otherwise a list. The list leaves out keys that do not exist.
        :raises NotFoundError: If one video view is wanted and none matches.
        :raises MultipleFoundError: If one video view is wanted and more than one
            matches.
        :raises ValidationError: If a filter field is None.
        """
        single = returns_one(fields, one)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields)
        )
        res = self._client.send("/video/retrieve", req, RetrieveResponse)
        return sole("video view", req, res.videos) if single else res.videos

    def rename(self, key: Key, name: str) -> None:
        """Rename a video view.

        :param key: The key of the video view to rename.
        :param name: The new name for the video view.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a video view, in order, in one transaction.

        :param key: The key of the video view.
        :param actions: The actions to apply, such as ``video.set``.
        :raises NotFoundError: If no video view has the given key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/video/dispatch", req, Empty)

    def delete(self, keys: Key | list[Key]) -> None:
        """Delete one or more video views by key.

        :param keys: A single video view key or a list of keys to delete.
        """
        self._client.send(
            "/video/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves video views into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the video views into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/video/dispatch", keys, group)
