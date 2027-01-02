#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from typing import Any, Literal, overload, override

from pydantic import PrivateAttr

from freighter import Empty, UnaryClient
from synnax import framer, group as group_, node, project as project_
from synnax.channel.actions import Action
from synnax.channel.payload import Key, Params, lookups
from synnax.channel.retrieve import Retriever, list_where, lookup_request
from synnax.channel.types_gen import (
    CountLimitedResponse,
    Cursor,
    New,
    Order,
    Payload,
    RetrieveRequest,
    UnitKey,
    Use,
    Where,
    WhereInput,
    resource_id,
)
from synnax.channel.writer import Writer
from synnax.exceptions import ValidationError
from synnax.resource import ID
from synnax.telem import (
    CrudeDataType,
    CrudeSeries,
    CrudeTimeRange,
    CrudeTimestamp,
    DataType,
    MultiSeries,
    TimeRange,
)
from synnax.util import DispatchRequest, request_where, returns_one, sole
from x import control, filter
from x.lists import normalize


class Channel(Payload):
    """A channel is a logical collection of samples emitted by or representing the
    values of a single source. See https://docs.synnaxlabs.com/reference/channels for an
    introduction to channels and how they work.
    """

    _cached_frame_client: framer.Client | None = PrivateAttr(None)
    _client: Client | None = PrivateAttr(None)

    def __init__(
        self,
        *,
        data_type: CrudeDataType,
        name: str = "",
        handle: str = "",
        leaseholder: node.Key = 0,
        key: Key = 0,
        virtual: bool = False,
        concurrency: control.Concurrency = control.Concurrency.exclusive,
        group: group_.Key | None = None,
        uses: list[Use] | None = None,
        calculated: bool = False,
        path: str | None = None,
        description: str = "",
        project: project_.Key | None = None,
        unit: str = "",
        units: dict[UnitKey, str] | None = None,
        unit_key: UnitKey = 0,
        _frame_client: framer.Client | None = None,
        _client: Client | None = None,
    ) -> None:
        """Initializes a new Channel using the given parameters. It's important to note
        that this does not create the Channel in the cluster. To create the channel,
        call client.channels.create(channel).

        :param data_type: The data type of the samples in the channel. For example,
            `"float32"`.
        :param name: Free text that people read, at most 1,024 characters. It can
            repeat. Empty shows the handle.
        :param handle: What paths, Arc programs, files, and scripts name the channel by.
            The Core makes one from the name when it is empty.
        :param leaseholder: The node that holds the lease for this channel. If you don't
        know what this is, leave it at the default value of 0.
        :param virtual: Boolean indicating whether the channel is virtual. Virtual
        channels do not store any data, and are used for streaming purposes only.
        :param group: The group the channel sits in, if any.
        :param uses: The records that read or write the channel, set only when a
            retrieve asks for them.
        :param calculated: Whether a calculation writes the channel. The Core sets it.
        :param path: The handles of the channel's folders from the top, then its
            handle, joined by '.', set only when a retrieve asks for it.
        :param description: Free text that says what the channel holds, at most 1,024
            characters.
        :param project: The project that holds the channel, or None when global.
        :param unit: The unit of new samples and of reads, such as `"psi"`. Empty means
            no unit.
        :param units: The text of each unit that the channel has had, by its key. The
            Core sets it.
        :param unit_key: The key in `units` that new samples are in. The Core sets it.
        :returns: The created channel.
        :param _frame_client: The backing client for reading and writing data to and
        from the channel. This is provided by the Synnax py during calls to
        .channels.create() and .channels.retrieve() and should not be set by the caller.
        """
        super().__init__(
            data_type=DataType(data_type),
            name=name,
            handle=handle,
            leaseholder=leaseholder,
            key=key,
            virtual=virtual,
            concurrency=concurrency,
            group=group,
            uses=uses,
            calculated=calculated,
            path=path,
            description=description,
            project=project,
            unit=unit,
            units=units,
            unit_key=unit_key,
        )
        self._cached_frame_client = _frame_client
        self._client = _client

    @overload
    def read(
        self,
        start_or_range: CrudeTimeRange,
    ) -> MultiSeries: ...

    @overload
    def read(
        self,
        start_or_range: CrudeTimestamp,
        end: CrudeTimestamp,
    ) -> MultiSeries: ...

    def read(
        self,
        start_or_range: CrudeTimestamp | CrudeTimeRange,
        end: CrudeTimestamp | None = None,
    ) -> MultiSeries:
        """Reads telemetry from the channel between the two timestamps.

        :param start_or_range: The starting timestamp of the range to read from, or the
            whole range, such as a (start, end) tuple.
        :param end: The ending timestamp of the range to read from.
        :returns: A tuple containing a numpy array of the telemetry and a TimeRange
        representing the range of telemetry. The start of the time range represents
        the timestamp of the first sample in the array.
        :raises ContiguityError: If the telemetry between start and end is
            non-contiguous.
        """
        tr = TimeRange(start_or_range, end)
        return self._frame_client.read(tr, self.key)

    def write(
        self,
        start: CrudeTimestamp,
        data: CrudeSeries,
        *,
        time: CrudeSeries | None = None,
        arrival_timed: bool = False,
        unit: framer.UnitParams | None = None,
    ) -> None:
        """Writes telemetry to the channel starting at the given timestamp.

        :param start: The starting timestamp of the first sample in data. With
        arrival_timed, where the time range that the write claims begins, so pass the
        current time.
        :param data: The telemetry to write to the channel.
        :param time: The time of each sample in data.
        :param arrival_timed: When True, the Core stamps the samples when they arrive,
        so the write holds no time.
        :param unit: The unit of the samples, such as "psi", or a mapping of channel to
        unit. It wins over the unit of a series. A channel that it does not name takes
        samples in its own unit, and a write of a series in another unit fails. The unit
        of a channel stays as it is.
        :returns: None.
        """
        self._frame_client.write(
            start, self.key, data, time=time, arrival_timed=arrival_timed, unit=unit
        )

    def rename(self, name: str) -> None:
        """Renames the channel. Its handle follows the name, as in
        ``client.channels.rename``. This object keeps its old handle.

        :param name: The new name for the channel.
        :returns: None.
        """
        if self._client is None:
            raise ValidationError("Cannot rename a channel that has not been created.")
        self._client.rename(self.key, name)
        self.name = name

    @property
    def resource_id(self) -> ID:
        return resource_id(self.key)

    @property
    def _frame_client(self) -> framer.Client:
        if self._cached_frame_client is None:
            raise ValidationError(
                "Cannot read from or write to channel that has not been created."
            )
        return self._cached_frame_client

    @override
    def __hash__(self) -> int:
        return hash(self.key)

    @override
    def __eq__(self, other: object) -> bool:
        if not isinstance(other, Channel):
            return NotImplemented
        return self.key == other.key

    def to_payload(self) -> Payload:
        return Payload(**self.model_dump(exclude={"uses", "path"}))

    def _to_new(self) -> New:
        return New.model_validate(self.to_payload(), from_attributes=True)


class Client:
    """The core py class for executing channel operations against a Synnax cluster."""

    _client: UnaryClient
    _frame_client: framer.Client
    _retriever: Retriever
    _creator: Writer

    def __init__(
        self,
        *,
        client: UnaryClient,
        frame_client: framer.Client,
        retriever: Retriever,
        creator: Writer,
    ):
        self._client = client
        self._frame_client = frame_client
        self._retriever = retriever
        self._creator = creator

    def delete(
        self, channels: Params, *, project: project_.Lookup | None = None
    ) -> None:
        """Deletes one or more channels from the cluster.

        :param channels: The keys or the paths of the channels.
        :param project: The project to read each path in, as retrieve does.
        :raises MultipleFoundError: If several projects hold a channel at a path, and no
            project is given.
        """
        self._creator.delete(channels, project)

    def count_limited(self) -> int:
        """Retrieves how many channels count against the license channel limit (not
        built-in, not virtual).

        :returns: The number of channels.
        :raises AccessDenied: If the caller cannot retrieve every channel.
        """
        return self._client.send(
            "/channel/count-limited", Empty(), CountLimitedResponse
        ).count

    @overload
    def create(
        self,
        *,
        data_type: CrudeDataType,
        name: str = "",
        handle: str = "",
        leaseholder: node.Key = 0,
        virtual: bool = False,
        group: group_.Key | None = None,
        description: str = "",
        project: project_.Key | None = None,
        unit: str = "",
        retrieve_if_exists: bool = False,
    ) -> Channel: ...

    @overload
    def create(
        self, channels: Channel, *, retrieve_if_exists: bool = False
    ) -> Channel: ...

    @overload
    def create(
        self, channels: list[Channel], *, retrieve_if_exists: bool = False
    ) -> list[Channel]: ...

    def create(
        self,
        channels: Channel | list[Channel] | None = None,
        *,
        data_type: CrudeDataType | None = None,
        name: str = "",
        handle: str = "",
        leaseholder: node.Key = 0,
        virtual: bool = False,
        group: group_.Key | None = None,
        description: str = "",
        project: project_.Key | None = None,
        unit: str = "",
        retrieve_if_exists: bool = False,
    ) -> Channel | list[Channel]:
        """Creates new channel(s) in the Synnax cluster.

        Overload 1:
        :param data_type: The data type of the samples in the channel. For example,
            `"float32"`.
        :param name: Free text that people read. It can repeat.
        :param handle: What paths, Arc programs, files, and scripts name the channel by.
            When it is empty, the Core makes one from the name, such as ``pt_01`` for
            ``"PT 01"``.
        :param leaseholder: The node that holds the lease for this channel. If you don't
        know what this is, leave it at the default value of 0.
        :param virtual: Boolean indicating whether the channel is virtual. Virtual
        channels do not store any data, and are used for streaming purposes only. To
        compute a channel from others, use ``client.calculations.create``.
        :param group: The group to create the channel in, if any.
        :param description: Free text that says what the channel holds.
        :param project: The project to create the channel at the top of. With neither a
            project nor a group, the channel is global. A channel in a group is in the
            project of the group.
        :param unit: The unit of the samples, such as `"psi"`. It has no effect while
            the channel holds no numbers.
        :param retrieve_if_exists: Boolean indicating whether to retrieve the
        channel with the same handle at the same place, if one exists.
        :returns: The created channel.
        :raises ValidationError: If the channel has no data type, or if its handle is
            taken or invalid.

        Overload 2:

        :param channels: A single channel to create.
        :param retrieve_if_exists: Boolean indicating whether to retrieve the
        channel with the same handle at the same place, if one exists.
        :returns: The created channel.

        Overload 3:

        :param channels: A list of channels to create.
        :param retrieve_if_exists: Boolean indicating whether to retrieve each
        channel with the same handle at the same place, if one exists.
        :returns: The created channels.
        """

        _channels: list[New]
        if channels is None:
            if data_type is None:
                raise ValidationError("a channel needs a data type")
            _channels = [
                New(
                    name=name,
                    handle=handle,
                    leaseholder=leaseholder,
                    data_type=DataType(data_type),
                    virtual=virtual,
                    group=group,
                    description=description,
                    project=project,
                    unit=unit,
                )
            ]
        elif isinstance(channels, Channel):
            _channels = [channels._to_new()]
        else:
            _channels = [c._to_new() for c in channels]

        created = self._sugar(self._creator.create(_channels, retrieve_if_exists))
        return created if isinstance(channels, list) else created[0]

    @overload
    def retrieve(
        self,
        channel: Key | str,
        *,
        leaseholder: filter.SetInput[node.Key] = ...,
        data_type: filter.SetInput[DataType] = ...,
        builtin: filter.BoolInput = ...,
        virtual: bool = ...,
        calculated: bool = ...,
        used: filter.BoolInput = ...,
        path: filter.SetInput[str] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        within: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        global_: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        data_types: list[CrudeDataType] | None = ...,
        not_data_types: list[CrudeDataType] | None = ...,
        node_key: node.Key | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        include_path: bool = ...,
        project: project_.Lookup | None = ...,
        one: bool = ...,
    ) -> Channel: ...

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        handle: filter.StringInput = ...,
        leaseholder: filter.SetInput[node.Key] = ...,
        data_type: filter.SetInput[DataType] = ...,
        builtin: filter.BoolInput = ...,
        virtual: bool = ...,
        calculated: bool = ...,
        used: filter.BoolInput = ...,
        path: filter.SetInput[str] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        within: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        global_: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        include_path: bool = ...,
        project: project_.Lookup | None = ...,
        one: bool = ...,
    ) -> Channel: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        handle: str,
        leaseholder: filter.SetInput[node.Key] = ...,
        data_type: filter.SetInput[DataType] = ...,
        builtin: filter.BoolInput = ...,
        virtual: bool = ...,
        calculated: bool = ...,
        used: filter.BoolInput = ...,
        path: filter.SetInput[str] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        within: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        global_: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        include_path: bool = ...,
        project: project_.Lookup | None = ...,
        one: bool = ...,
    ) -> Channel: ...

    @overload
    def retrieve(
        self,
        channel: list[Key]
        | list[str]
        | list[Key | str]
        | tuple[Key | str, ...]
        | None = ...,
        *,
        key: filter.SetInput[Key] = ...,
        handle: filter.StringInput = ...,
        leaseholder: filter.SetInput[node.Key] = ...,
        data_type: filter.SetInput[DataType] = ...,
        builtin: filter.BoolInput = ...,
        virtual: bool = ...,
        calculated: bool = ...,
        used: filter.BoolInput = ...,
        path: filter.SetInput[str] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        within: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        global_: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        data_types: list[CrudeDataType] | None = ...,
        not_data_types: list[CrudeDataType] | None = ...,
        node_key: node.Key | None = ...,
        search_term: str = ...,
        include_uses: bool = ...,
        include_path: bool = ...,
        project: project_.Lookup | None = ...,
        one: Literal[True],
    ) -> Channel: ...

    @overload
    def retrieve(
        self,
        channel: list[Key]
        | list[str]
        | list[Key | str]
        | tuple[Key | str, ...]
        | None = ...,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        handle: list[str] | filter.StringDict | filter.String = ...,
        leaseholder: filter.SetInput[node.Key] = ...,
        data_type: filter.SetInput[DataType] = ...,
        builtin: filter.BoolInput = ...,
        virtual: bool = ...,
        calculated: bool = ...,
        used: filter.BoolInput = ...,
        path: filter.SetInput[str] = ...,
        groups: group_.Key | list[group_.Key] = ...,
        within: group_.Key | list[group_.Key] = ...,
        grouped: bool = ...,
        projects: project_.Key | list[project_.Key] = ...,
        global_: bool = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        data_types: list[CrudeDataType] | None = ...,
        not_data_types: list[CrudeDataType] | None = ...,
        node_key: node.Key | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        include_uses: bool = ...,
        include_path: bool = ...,
        project: project_.Lookup | None = ...,
        one: Literal[False] = ...,
    ) -> list[Channel]: ...

    def retrieve(
        self,
        channel: Params | None = None,
        *,
        where: Where | None = None,
        data_types: list[CrudeDataType] | None = None,
        not_data_types: list[CrudeDataType] | None = None,
        node_key: node.Key | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        include_uses: bool = False,
        include_path: bool = False,
        project: project_.Lookup | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Channel | list[Channel]:
        """Retrieves channels from the Core. With no arguments, retrieves every
        channel.

        Each filter field takes a value, a list of values, or an operator, and a
        channel must match every field. A plain ``key`` or ``handle``, or a single
        key or path as ``channel``, returns one channel.

        :param channel: The key or path of one channel, or a list of keys and paths.
            The Core reads each string as a path: one with no '.' is the channel of that
            handle at the top level, so pass a key as an int. A path matches in
            any case; to match a pattern, use where with a handle regex. A list leaves
            out the keys and paths that no channel holds. An empty list retrieves no
            channels. To retrieve every channel, leave out channel.
        :param key: Keeps channels with this key.
        :param handle: Keeps channels with this handle, in any case. Two folders can
            hold one handle.
        :param leaseholder: Keeps channels whose leaseholder is this node.
        :param data_type: Keeps channels with this data type.
        :param builtin: Keeps only built-in or only other channels.
        :param virtual: Keeps only virtual channels, calculated ones included, or only
            the other channels.
        :param used: Keeps channels with a stored read or write link, or those with
            none when false. Records the caller cannot retrieve count.
        :param calculated: Keeps only the channels that calculations write, or only
            the other channels.
        :param path: Keeps channels at this full path: the handles of the channel's
            folders from the top, then its handle, joined by '.', such as
            ``"stand.pt_01"``. Takes a path, a list of paths, or an operator.
        :param groups: Keeps channels in any of these groups.
        :param within: Keeps channels in any of these groups or in any group under
            them.
        :param grouped: Keeps only channels in a group when True, and only channels in
            no group when False.
        :param projects: Keeps channels in any of these projects.
        :param global_: Keeps only channels in no project when True, and only channels
            in a project when False.
        :param and_: Keeps channels that match every filter in the list.
        :param or_: Keeps channels that match any filter in the list.
        :param not_: Keeps channels that do not match the filter.
        :param where: A filter tree that the channels must also match.
        :param data_types: Keeps channels with one of these data types.
        :param not_data_types: Drops channels with one of these data types.
        :param node_key: Keeps channels whose leaseholder is this node.
        :param search_term: Fuzzy matches channel handles and names.
        :param limit: The maximum number of channels to retrieve.
        :param order: The order of the channels. Defaults to no set order.
        :param after: Retrieves the channels past this position in the order: the key of
            the last channel of the page before, and its value of the order field.
        :param include_uses: Attaches the records that read or write each channel
            and that the caller can retrieve. A task config shows as its task.
        :param include_path: Attaches each channel's path. A channel gets None when the
            subject cannot retrieve every folder on its path.
        :param project: The project to read each path in: its key, its name, or the
            project. A path starts at the top of the project or of the Global tier.
            Without it, a path that several projects hold fails when it names one
            channel or an item of a list, and a filter returns the channel of each
            project. A channel key needs no project.
        :param one: Returns one channel for any filter.
        :returns: One channel when one is wanted, otherwise a list of channels. The
            list leaves out keys that do not exist.
        :raises NotFoundError: If one channel is wanted and none matches. For one path,
            the error names the paths of the channels of its handle that the caller can
            see.
        :raises AccessDenied: If channel names, by key or path, a channel that the
            caller cannot retrieve.
        :raises MultipleFoundError: If one channel is wanted and more than one
            matches, or if a list holds a path at which several projects hold a channel.
        :raises ValidationError: If a filter field is None, or if one channel is
            wanted beside a limit or a cursor.
        """
        # A key names one channel in every project.
        by_key = channel is not None and all(
            not isinstance(r, str) for r in lookups(channel)
        )
        retriever = self._retriever.in_project(None if by_key else project)
        if isinstance(channel, str) and (
            where is None
            and not fields
            and data_types is None
            and not_data_types is None
            and node_key is None
            and not search_term
            and limit is None
            and order is None
            and after is None
        ):
            lookup = lookup_request(channel, retriever.project_key())
            lookup.include_uses = include_uses
            lookup.include_path = include_path
            return self._sugar(retriever.filter(lookup))[0]
        positional = isinstance(channel, (Key, str))
        selected = Where()
        if isinstance(channel, Key):
            selected = Where(key=filter.Set[Key](eq=channel))
        elif channel is not None:
            selected = list_where(channel) or Where(key=filter.Set[Key](in_=[]))
        single = returns_one(fields, one or positional, limit=limit, after=after)
        flat = Where(
            key=selected.key,
            path=selected.path,
            or_=selected.or_,
            leaseholder=(
                None if node_key is None else filter.Set[node.Key](eq=node_key)
            ),
            data_type=(
                None
                if data_types is None
                else filter.Set[DataType](in_=_data_types(data_types))
            ),
            not_=(
                None
                if not_data_types is None
                else Where(
                    data_type=filter.Set[DataType](in_=_data_types(not_data_types))
                )
            ),
        )
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
            include_uses=include_uses,
            include_path=include_path,
            project=retriever.project_key(),
        )
        if channel is None or positional or by_key:
            res = retriever.filter(req)
        else:
            res = retriever.at_paths(channel, req)
        sug = self._sugar(res)
        if not single:
            return sug
        return sole("channel", req, sug)

    @overload
    def rename(self, keys: Key, names: str) -> None:
        """Renames a channel in the cluster.

        :param keys: The key of the channel to rename.
        :param names: The new name for the channel.
        :returns: None.
        """

    @overload
    def rename(
        self, keys: list[Key] | tuple[Key, ...], names: list[str] | tuple[str, ...]
    ) -> None:
        """Renames one or more channels in the cluster. A handle that the old name gives
        follows the new name, and Arc programs and calculations that name it follow the
        handle. It stays when a person set it, or when another channel has the new
        handle. A channel with no name takes the handle of its first name, also when a
        person set the old one. To change a handle alone, dispatch a set of it.

        :param keys: The keys of the channels to rename.
        :param names: The new names for the channels.
        :returns: None.
        """

    def rename(
        self,
        keys: Key | list[Key] | tuple[Key, ...],
        names: str | list[str] | tuple[str, ...],
    ) -> None:
        """Renames one or more channels in the cluster. A handle that the old name gives
        follows the new name, and Arc programs and calculations that name it follow the
        handle. It stays when a person set it, or when another channel has the new
        handle. A channel with no name takes the handle of its first name, also when a
        person set the old one. To change a handle alone, dispatch a set of it.

        :param keys: The keys of the channels to rename.
        :param names: The new names for the channels.
        :returns: None.
        """
        self._creator.rename(normalize(keys), normalize(names))

    def set_group(self, keys: Key | list[Key], group: group_.Key | None = None) -> None:
        """Moves channels into a group, or out of their group when group is None. A
        channel that leaves its group stays in its project.

        :param keys: The key of the channel to move, or a list of keys.
        :param group: The key of the group to move the channels into.
        """
        self._creator.set_group(normalize(keys), group)

    def dispatch(self, key: Key, actions: Action | list[Action]) -> None:
        """Applies actions to a channel, in order, in one transaction. Path actions
        edit only the channel's handle, name, description, group, project, and data
        type.

        :param key: The key of the channel.
        :param actions: The actions to apply, such as ``channel.rename``.
        :raises NotFoundError: If no channel has the key.
        :raises ValidationError: If the channel cannot hold an action.
        """
        req = DispatchRequest[Key, Action](key=key, actions=normalize(actions))
        self._client.send("/channel/dispatch", req, Empty)

    def _sugar(self, channels: list[Payload]) -> list[Channel]:
        sugared: list[Channel] = []
        for c in channels:
            ch = Channel.model_validate(c, from_attributes=True)
            ch._cached_frame_client = self._frame_client
            ch._client = self
            sugared.append(ch)
        return sugared


def _data_types(data_types: list[CrudeDataType]) -> list[DataType]:
    return [DataType(dt) for dt in data_types]
