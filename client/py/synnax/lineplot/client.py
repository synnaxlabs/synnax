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
from synnax import channel as channel_, group as group_, project as project_
from synnax.channel.retrieve import Retriever
from synnax.exceptions import NotFoundError
from synnax.group import member as group_member
from synnax.lineplot import actions_gen
from synnax.lineplot.types_gen import (
    Key,
    LinePlot,
    RetrieveRequest,
    RetrieveResponse,
    TimeXAxisKind,
    ValueXAxisKind,
    Where,
    WhereInput,
    XAxisKind,
)
from synnax.telem import DataType
from synnax.util import DeleteRequest, DispatchRequest, request_where, returns_one, sole
from x import filter
from x.lists import normalize


class _CreateRequest(BaseModel):
    line_plots: list[LinePlot]
    rename_if_taken: bool = False


class _CreateResponse(BaseModel):
    line_plots: list[LinePlot]


class Client:
    """Client for creating, retrieving, editing, and deleting line plots on a Synnax
    Core. A line plot with no project is global.
    """

    _client: UnaryClient
    _channels: Retriever

    def __init__(self, client: UnaryClient, channels: Retriever) -> None:
        self._client = client
        self._channels = channels

    @overload
    def create(
        self,
        *,
        name: str,
        project: project_.Key | None = None,
        rename_if_taken: bool = ...,
    ) -> LinePlot: ...

    @overload
    def create(
        self,
        line_plots: LinePlot,
        *,
        rename_if_taken: bool = ...,
    ) -> LinePlot: ...

    @overload
    def create(
        self,
        line_plots: list[LinePlot],
        *,
        rename_if_taken: bool = ...,
    ) -> list[LinePlot]: ...

    def create(
        self,
        line_plots: LinePlot | list[LinePlot] | None = None,
        *,
        name: str = "",
        project: project_.Key | None = None,
        rename_if_taken: bool = False,
    ) -> LinePlot | list[LinePlot]:
        """Create one or more line plots.

        :param line_plots: A single line plot or a list of them. One with no project is
            global. When omitted, a line plot is created from the ``name`` and
            ``project`` keyword arguments.
        :param name: The name of the line plot to create when ``line_plots`` is omitted.
        :param project: The key of the project that holds the line plot when
            ``line_plots`` is omitted.
        :param rename_if_taken: Whether a line plot whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: The created line plot, or a list of created line plots when
            ``line_plots`` is a list.
        :raises ValidationError: If the name of a line plot is taken.
        """
        is_single = not isinstance(line_plots, list)
        if line_plots is None:
            line_plots = LinePlot(name=name, project=project)
        req = _CreateRequest(
            line_plots=normalize(line_plots), rename_if_taken=rename_if_taken
        )
        res = self._client.send("/lineplot/create", req, _CreateResponse)
        return res.line_plots[0] if is_single else res.line_plots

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
    ) -> LinePlot: ...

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
    ) -> LinePlot: ...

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
    ) -> LinePlot: ...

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
    ) -> list[LinePlot]: ...

    def retrieve(
        self,
        *,
        keys: list[Key] | None = None,
        where: Where | None = None,
        one: bool = False,
        **fields: Any,
    ) -> LinePlot | list[LinePlot]:
        """Retrieves line plots. With no arguments, retrieves every line plot.

        Each filter field takes a value, a list of values, or an operator, and a line
        plot must match every field. A plain ``key`` or ``handle`` returns one line
        plot.

        :param key: Keeps line plots with this key.
        :param handle: Keeps line plots with this handle.
        :param and_: Keeps line plots that match every filter in the list.
        :param or_: Keeps line plots that match any filter in the list.
        :param not_: Keeps line plots that do not match the filter.
        :param where: A filter tree that the line plots must also match.
        :param keys: Keeps line plots with one of these keys.
        :param projects: Keeps the line plots owned by any of these projects.
        :param groups: Keeps line plots in any of these groups.
        :param grouped: Keeps only line plots in a group when True, and only line plots
            in no group when False.
        :param one: Returns one line plot for any filter.
        :returns: One line plot for a plain ``key`` or ``handle`` or when ``one`` is
            set, otherwise a list of line plots. The list leaves out keys that do not
            exist.
        :raises NotFoundError: If one line plot is wanted and none matches.
        :raises MultipleFoundError: If one line plot is wanted and more than one
            matches.
        :raises ValidationError: If a filter field is None.
        """
        single = returns_one(fields, one)
        flat = Where(key=None if keys is None else filter.Set[Key](in_=keys))
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields)
        )
        res = self._client.send("/lineplot/retrieve", req, RetrieveResponse)
        return sole("line plot", req, res.line_plots) if single else res.line_plots

    def rename(self, key: Key, name: str) -> None:
        """Rename a line plot.

        :param key: The key of the line plot to rename.
        :param name: The new name for the line plot.
        """
        payload = actions_gen.SetPayload(path=["name"], value=name)
        self.dispatch(key, actions_gen.set(payload))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a line plot, in order, in one transaction.

        :param key: The key of the line plot.
        :param actions: The actions to apply, such as ``lineplot.add_channel`` and
            ``lineplot.set_axis_bounds``.
        :raises NotFoundError: If no line plot has the given key.
        :raises ValidationError: If an action is invalid.
        """
        req = DispatchRequest[Key, actions_gen.Action](
            key=key, actions=normalize(actions)
        )
        self._client.send("/lineplot/dispatch", req, Empty)

    def set_x_channel(self, key: Key, channel: channel_.Key | None = None) -> None:
        """Plot the lines of a line plot against a channel, or against time when the
        channel is None. A timestamp channel plots against time in the time mode the
        plot has, or absolute time when the plot does not plot against time. Any other
        channel plots against its values. A change of the channel or of what the plot
        plots against returns the x-axis bounds to auto.

        :param key: The key of the line plot.
        :param channel: The key of the x channel, or None to plot against time.
        :raises NotFoundError: If no channel has the key.
        """
        kind: XAxisKind | None = None
        if channel is not None:
            found = self._channels.retrieve(channel)
            if len(found) == 0:
                raise NotFoundError(f"Channel {channel} not found")
            if found[0].data_type != DataType.TIMESTAMP:
                kind = ValueXAxisKind()
        if kind is None:
            # Only a time kind carries state of the plot: its time mode.
            current = self.retrieve(key=key).axes.x1.kind
            kind = (
                TimeXAxisKind(mode=current.mode)
                if isinstance(current, TimeXAxisKind)
                else TimeXAxisKind()
            )
        action = actions_gen.set_x_channel(
            actions_gen.SetXChannelPayload(channel=channel, kind=kind)
        )
        self.dispatch(key, action)

    def delete(self, keys: Key | list[Key]) -> None:
        """Delete one or more line plots by key.

        :param keys: A single line plot key or a list of keys to delete.
        """
        self._client.send(
            "/lineplot/delete", DeleteRequest[Key](keys=normalize(keys)), Empty
        )

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves line plots into a group, or out of their group when group is None.

        :param keys: The key of the record to move, or a list of keys.
        :param group: The key of the group to move the line plots into.
        :raises ValidationError: If the group does not exist.
        """
        group_member.set_group(self._client, "/lineplot/dispatch", keys, group)
