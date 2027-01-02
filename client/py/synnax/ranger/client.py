#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import functools
import warnings
from collections.abc import Callable, Iterator, Mapping, Sequence
from typing import Any, Literal, overload, override
from uuid import UUID

import numpy as np
from pydantic import JsonValue, PrivateAttr

from freighter import UnaryClient
from synnax import channel, color as color_, framer, label, node
from synnax.exceptions import (
    ConfigurationError,
    MultipleFoundError,
    NotFoundError,
    ValidationError,
)
from synnax.framer.frame import K
from synnax.ranger import actions_gen
from synnax.ranger.metadata import Client as MetadataClient
from synnax.ranger.retrieve import Retriever
from synnax.ranger.types_gen import (
    AttachWarning,
    Configuration,
    Cursor,
    Key,
    Order,
    Payload,
    RetrieveRequest,
    Stage,
    Where,
    WhereInput,
    resource_id,
)
from synnax.ranger.writer import Writer
from synnax.resource import ID
from synnax.signals.signals import Registry
from synnax.state import Latest
from synnax.telem import (
    CrudeSeries,
    CrudeTimeRange,
    CrudeTimeSpan,
    CrudeTimestamp,
    DataType,
    MultiSeries,
    SampleValue,
    TimeRange,
    TimeSpan,
    Timestamp,
)
from synnax.util import key_of, request_where, returns_one, sole
from x import filter
from x.interop import ArrayOperators
from x.lists import normalize
from x.params import deprecate_positional, require_named_params
from x.uuid import NIL

_RANGE_SET_CHANNEL = "sy_range_set"


def _set(path: list[str], value: JsonValue) -> actions_gen.SetAction:
    return actions_gen.set(actions_gen.SetPayload(path=path, value=value))


def _remove(key: str, path: list[str] | None = None) -> actions_gen.RemoveAction:
    return actions_gen.remove(actions_gen.RemovePayload(path=path or [], key=key))


def _insert(
    path: list[str], value: JsonValue, after: str | None = None
) -> actions_gen.InsertAction:
    return actions_gen.insert(
        actions_gen.InsertPayload(path=path, value=value, after=after)
    )


# A string holds every 64-bit timestamp exactly.
def _nanoseconds(time: CrudeTimestamp) -> str:
    return str(int(Timestamp(time)))


class _InternalScopedChannel(ArrayOperators, channel.Payload):
    _cached_range: Range | None = PrivateAttr(None)
    _cached_frame_client: framer.Client | None = PrivateAttr(None)
    _cache: MultiSeries | None = PrivateAttr(None)
    """An internal cache to prevent repeated reads from the same channel."""
    _time: MultiSeries | None = PrivateAttr(None)

    # ArrayOperators clears __hash__, but writes can key data by channel payload.
    __hash__ = channel.Payload.__hash__

    def __init__(
        self,
        rng: Range,
        frame_client: framer.Client,
        payload: channel.Payload,
    ):
        super().__init__(**payload.model_dump())
        self._cached_range = rng
        self._cached_frame_client = frame_client

    @property
    def _range(self) -> Range:
        if self._cached_range is None:
            raise _RANGE_NOT_CREATED
        return self._cached_range

    @property
    def time_range(self) -> TimeRange:
        return self._range.time_range

    @override
    def __array__(
        self, dtype: np.dtype | None = None, copy: bool | None = None
    ) -> np.ndarray:
        return self.read().__array__(dtype, copy)

    def __getitem__(self, index: int) -> SampleValue:
        return self.read().__getitem__(index)

    def to_numpy(self) -> np.ndarray:
        """Converts the channel to a numpy array for matplotlib interop."""
        return self.read().to_numpy()

    @property
    def _frame_client(self) -> framer.Client:
        if self._cached_frame_client is None:
            raise _RANGE_NOT_CREATED
        return self._cached_frame_client

    def read(self) -> MultiSeries:
        if self._cache is None:
            self._cache = self._frame_client.read(self.time_range, self.key)
        return self._cache

    @property
    def time(self) -> MultiSeries:
        """The time of the channel's samples in the range, one time series per series
        of read().

        :raises NotFoundError: If the read holds no time for the channel's samples.
        """
        if self._time is None:
            frame = self._frame_client.read(self.time_range, [self.key])
            self._cache, self._time = frame[self.key], frame.time(self.key)
        return self._time

    @override
    def __str__(self) -> str:
        tr = self.time_range
        return f"{super().__str__()} between {tr.start} and {tr.end}"

    def __len__(self) -> int:
        return len(self.read())


class ScopedChannel(ArrayOperators):
    """A channel scoped to a range, returned when a range is indexed or accessed by
    attribute. It can be passed to any function that accepts a numpy array.

    When the query matches several channels, it holds all of them and single-channel
    operations fail. Iterate over it to reach each channel.
    """

    _internal: list[_InternalScopedChannel]
    _query: str

    def __init__(
        self,
        *,
        query: str,
        internal: list[_InternalScopedChannel],
    ):
        self._internal = internal
        self._query = query

    def _guard(self) -> None:
        if len(self._internal) > 1:
            raise MultipleFoundError(
                f"""Multiple channels found for query '{self._query}':
            {[str(ch) for ch in self._internal]}
            """
            )

    @override
    def __array__(
        self, dtype: np.dtype | None = None, copy: bool | None = None
    ) -> np.ndarray:
        self._guard()
        return self._internal[0].__array__(dtype, copy)

    def __getitem__(self, index: int) -> SampleValue:
        self._guard()
        return self._internal[0].__getitem__(index)

    def to_numpy(self) -> np.ndarray:
        """Converts the scoped channel to a numpy array for matplotlib interop."""
        return self.__array__()

    @property
    def key(self) -> channel.Key:
        self._guard()
        return self._internal[0].key

    @property
    def name(self) -> str:
        self._guard()
        return self._internal[0].name

    @property
    def data_type(self) -> DataType:
        self._guard()
        return self._internal[0].data_type

    @property
    def leaseholder(self) -> node.Key:
        self._guard()
        return self._internal[0].leaseholder

    @property
    def time(self) -> MultiSeries:
        """The time of the channel's samples in the range.

        :raises NotFoundError: If the read holds no time for the channel's samples.
        """
        self._guard()
        return self._internal[0].time

    def __iter__(self) -> Iterator[_InternalScopedChannel]:
        return iter(self._internal)

    def __len__(self) -> int:
        return sum(len(ch) for ch in self._internal)


_RANGE_NOT_CREATED = ConfigurationError(
    """Cannot read from a range that has not been created.
Please call client.ranges.create(range) before attempting to read from a range."""
)


class _Clients:
    """Declares the clients and caches of a Range as plain instance attributes. Pydantic
    reads annotations only from model classes, so it does not make these private
    attributes, and normal lookup finds them before Range.__getattr__ runs."""

    _cached_frame_client: framer.Client | None
    _channels: channel.Retriever | None
    _metadata: MetadataClient | None
    _cache: dict[channel.Key, _InternalScopedChannel]
    _scoped: dict[channel.Key | str, ScopedChannel]
    _cached_client: Client | None
    _cached_label_client: label.Client | None


class Range(Payload, _Clients):
    """A range is a user-defined region of a cluster's data. It's identified by a name,
    time range, and uniquely generated key. See
    https://docs.synnaxlabs.com/reference/ranges for an introduction to ranges and how
    they work.

    An unknown attribute reads the channel of that handle. A Range attribute, such as
    name or metadata, comes first: index the range to read a channel with such a handle.
    """

    @deprecate_positional("name", "time_range", "key", "color", "parent")
    def __init__(
        self,
        *,
        name: str,
        time_range: CrudeTimeRange,
        key: Key = NIL,
        color: color_.Crude | color_.Ref | None = None,
        labels: Sequence[label.Key] = (),
        parent: Key | Payload | None = None,
        has_children: bool = False,
        configuration: Configuration | None = None,
        _frame_client: framer.Client | None = None,
        _channel_retriever: channel.Retriever | None = None,
        _metadata: MetadataClient | None = None,
        _client: Client | None = None,
        _label_client: label.Client | None = None,
    ):
        """Initializes a new Range. This does not create the range in the cluster. To
        create it, call client.ranges.create(range).

        :param name: A human-readable name for the range. This should represent the data
            that the range contains i.e. "Hotfire 1", "Print 22", or "Tank Burst Test.".
        :param time_range: The time region spanned by the range, start inclusive and end
            exclusive.
        :param key: A UUID that uniquely identifies the range. This is typically not
            set by the user, and is generated by the cluster upon creating the range.
        :param color: An optional display color: a reference, or a color such as
            ``"#FF0000"`` that the range keeps as a fixed color. None means the range
            has no color.
        :param labels: The keys of the labels to attach to the range.
        :param parent: The parent range, or its key. None means the range has no parent.
        :param has_children: Whether other ranges are nested in the range. The Core
            sets it on each retrieve, and it is never stored.
        :param configuration: The configuration that a person attached to the range. The
            Core sets it, and a create ignores it.
        :param _frame_client: The backing client for reading and writing data to
            and from the cluster. This is provided by Synnax during calls to
            .ranges.create() and .ranges.retrieve(), and should not be set by the user.
        :param _channel_retriever: The backing client for retrieving channels to
            and from the cluster. This is provided by Synnax during calls to
            .ranges.create() and .ranges.retrieve(), and should not be set by the user.
        """
        super().__init__(
            name=name,
            time_range=TimeRange(time_range),
            key=key,
            color=None if color is None else color_.to_ref(color),
            labels=list(labels),
            parent=key_of("range", parent) if isinstance(parent, Payload) else parent,
            has_children=has_children,
            configuration=configuration,
        )
        self._cached_frame_client = _frame_client
        self._channels = _channel_retriever
        self._metadata = _metadata
        self._cached_client = _client
        self._cached_label_client = _label_client
        self._cache = {}
        self._scoped = {}

    def _get_scoped_channel(
        self, channels: list[channel.Payload], query: str
    ) -> ScopedChannel:
        if len(channels) == 0:
            raise NotFoundError(f"Channel matching {query} not found")
        return ScopedChannel(query=query, internal=self._splice_cached(channels))

    def __getattr__(self, query: str) -> ScopedChannel:
        # A missing private or special attribute is not a channel query. Index the
        # range to query a channel whose name starts with an underscore.
        if query.startswith("_"):
            raise AttributeError(
                f"{type(self).__name__!r} object has no attribute {query!r}"
            )
        return self[query]

    def __getitem__(self, name: str | channel.Key) -> ScopedChannel:
        scoped = self._scoped.get(name)
        if scoped is None:
            channels = self._channel_retriever.retrieve(name)
            scoped = self._get_scoped_channel(channels, name.__str__())
            self._scoped[name] = scoped
        return scoped

    def _splice_cached(
        self, channels: list[channel.Payload]
    ) -> list[_InternalScopedChannel]:
        results = []
        for pld in channels:
            cached = self._cache.get(pld.key, None)
            if cached is None:
                cached = _InternalScopedChannel(
                    rng=self,
                    frame_client=self._frame_client,
                    payload=pld,
                )
                self._cache[pld.key] = cached
            results.append(cached)
        return results

    @property
    def resource_id(self) -> ID:
        return resource_id(self.key)

    @property
    def metadata(self) -> MetadataClient:
        """The metadata of the range."""
        if self._metadata is None:
            raise _RANGE_NOT_CREATED
        return self._metadata

    @property
    def meta_data(self) -> MetadataClient:
        """Deprecated: use metadata. The next minor release removes it."""
        warnings.warn(
            "Range.meta_data is deprecated. Use Range.metadata.",
            DeprecationWarning,
            stacklevel=2,
        )
        return self.metadata

    @property
    def _frame_client(self) -> framer.Client:
        if self._cached_frame_client is None:
            raise _RANGE_NOT_CREATED
        return self._cached_frame_client

    @property
    def _client(self) -> Client:
        if self._cached_client is None:
            raise _RANGE_NOT_CREATED
        return self._cached_client

    @property
    def _label_client(self) -> label.Client:
        if self._cached_label_client is None:
            raise _RANGE_NOT_CREATED
        return self._cached_label_client

    @property
    def _channel_retriever(self) -> channel.Retriever:
        if self._channels is None:
            raise _RANGE_NOT_CREATED
        return self._channels

    def to_payload(self) -> Payload:
        return Payload(
            name=self.name,
            time_range=self.time_range,
            key=self.key,
            color=self.color,
            labels=self.labels,
            parent=self.parent,
            has_children=self.has_children,
            configuration=self.configuration,
        )

    @overload
    def write(
        self,
        channels: channel.Params,
        series: CrudeSeries | list[CrudeSeries],
        *,
        time: CrudeSeries | None = None,
        arrival_timed: bool = False,
        unit: framer.UnitParams | None = None,
    ) -> None: ...

    @overload
    def write(
        self,
        channels: framer.CrudeFrame[K],
        *,
        arrival_timed: bool = False,
        unit: framer.UnitParams | None = None,
    ) -> None: ...

    @overload
    def write(
        self,
        channels: Mapping[channel.Key | str, CrudeSeries],
        *,
        arrival_timed: bool = False,
        unit: framer.UnitParams | None = None,
    ) -> None: ...

    def write(
        self,
        channels: channel.Params | framer.CrudeFrame[K],
        series: CrudeSeries | list[CrudeSeries] | None = None,
        *,
        time: CrudeSeries | None = None,
        arrival_timed: bool = False,
        unit: framer.UnitParams | None = None,
    ) -> None:
        """Writes telemetry to the channels, starting at the start of the range. The
        parameters are those of Client.write.
        """
        start = self.time_range.start
        if not isinstance(channels, (int, str, channel.Payload, Sequence)):
            if series is not None:
                raise TypeError(
                    "channels must be a channel key, name, or list when series is "
                    "provided"
                )
            if time is not None:
                raise ValidationError(
                    'time is only for a write of one channel. Put "time" in the data.'
                )
            self._frame_client.write(
                start, channels, arrival_timed=arrival_timed, unit=unit
            )
            return
        if series is None:
            raise ValidationError(f"No series provided for channels {channels}")
        self._frame_client.write(
            start,
            channels,
            series,
            time=time,
            arrival_timed=arrival_timed,
            unit=unit,
        )

    def create_child_range(
        self,
        *,
        name: str,
        time_range: CrudeTimeRange,
        color: color_.Crude | color_.Ref | None = None,
        key: Key = NIL,
    ) -> Range:
        return self._client.create(
            Range(name=name, time_range=time_range, color=color, key=key, parent=self)
        )

    def retrieve_parent(self) -> Range | None:
        """Retrieves the parent of the range from the Core.

        :returns: The parent range, or None when the range has no parent.
        :raises NotFoundError: If the range does not exist in the Core.
        """
        return self._client.retrieve_parent(self.key)

    def retrieve_children(self) -> list[Range]:
        """Retrieves the ranges whose parent is this range from the Core."""
        return self._client.retrieve(parents=[self.key])

    def retrieve_labels(self) -> list[label.Label]:
        """Retrieves the labels that the Core stores on the range."""
        keys = self._client.retrieve(key=self.key).labels
        # A retrieve with no keys returns every label.
        if len(keys) == 0:
            return []
        return self._label_client.retrieve(keys=keys)

    def add_label(self, *labels: label.Key) -> None:
        """Adds labels to the range.

        :param labels: The keys of the labels to add.
        """
        # An after key that no entry has puts the entry last, in the order of labels.
        self._client.dispatch(
            self.key, [_insert(["labels"], str(k), str(k)) for k in labels]
        )

    def remove_label(self, *labels: label.Key) -> None:
        """Removes labels from the range.

        :param labels: The keys of the labels to remove.
        """
        self._client.dispatch(self.key, [_remove(str(k), ["labels"]) for k in labels])

    def attach_configuration(self) -> list[AttachWarning]:
        """Attaches the configuration of the Core to the range: the commit that each
        unit last applied, and whether the records of the unit differed from it. A unit
        is one project, or the Global tier. It replaces the configuration that the range
        had. Read it later from ``configuration`` on a range that you retrieve again.

        :returns: A warning for each unit that has applied no commit, whose commit the
            Core could not fetch from the Git host, whose records differ from its
            commit, that the Core did not compare, or whose tasks run an older config.
            It leaves out the units and tasks that you cannot retrieve.
        :raises ValidationError: If no unit has applied a commit.
        """
        return self._client.attach_configuration(self.key)


class Client:
    _frame_client: framer.Client
    _channels: channel.Retriever
    _retriever: Retriever
    _writer: Writer
    _unary_client: UnaryClient
    _signals: Registry
    _labels: label.Client

    def __init__(
        self,
        *,
        unary_client: UnaryClient,
        frame_client: framer.Client,
        writer: Writer,
        retriever: Retriever,
        channel_retriever: channel.Retriever,
        signals: Registry,
        labels: label.Client,
    ) -> None:
        self._unary_client = unary_client
        self._frame_client = frame_client
        self._writer = writer
        self._retriever = retriever
        self._channels = channel_retriever
        self._signals = signals
        self._labels = labels

    @overload
    def create(
        self,
        *,
        name: str,
        time_range: CrudeTimeRange,
        color: color_.Crude | color_.Ref | None = None,
        retrieve_if_name_exists: bool = False,
        labels: Sequence[label.Key] = (),
        parent: Key | Payload | None = None,
        key: Key = NIL,
    ) -> Range:
        """Creates a named range spanning a region of time. This range is persisted
        to the cluster and is visible to all clients.

        :param name: The name of the range
        :param time_range: The time range of the range. This time range must be valid
        i.e. its start time must be less than or equal to its end time.
        :param retrieve_if_name_exists: If true, returns the existing range with the
        same name instead of creating one. When several ranges have that name, returns
        the one with the same time range, and raises NotFoundError or
        MultipleFoundError when none or several match.
        :param labels: The keys of the labels to attach to the range.
        :param parent: The parent range, or its key.
        """

    @overload
    def create(
        self,
        ranges: Range,
        *,
        retrieve_if_name_exists: bool = False,
    ) -> Range:
        """Creates the given range. This range is persisted to the cluster and is
        visible to all clients.

        :param ranges: The range to create
        :param retrieve_if_name_exists: If true, returns the existing range with the
        same name instead of creating one. When several ranges have that name, returns
        the one with the same time range, and raises NotFoundError or
        MultipleFoundError when none or several match.
        """

    @overload
    def create(
        self,
        ranges: list[Range],
        *,
        retrieve_if_name_exists: bool = False,
    ) -> list[Range]:
        """Creates the given ranges. These ranges are persisted to the cluster and are
        visible to all clients.

        :param ranges: The ranges to create
        :param retrieve_if_name_exists: If true, returns every existing range with one
        of the given names, and creates only the ranges whose names do not exist.
        """

    def create(
        self,
        ranges: Range | list[Range] | None = None,
        *,
        key: Key = NIL,
        name: str = "",
        time_range: CrudeTimeRange | None = None,
        color: color_.Crude | color_.Ref | None = None,
        retrieve_if_name_exists: bool = False,
        labels: Sequence[label.Key] = (),
        parent: Key | Payload | None = None,
    ) -> Range | list[Range]:
        is_single = True
        if ranges is None:
            to_create = [
                Range(
                    key=key,
                    name=name,
                    time_range=time_range if time_range is not None else TimeRange.ZERO,
                    color=color,
                    labels=labels,
                    parent=parent,
                ).to_payload()
            ]
        elif isinstance(ranges, Range):
            to_create = [ranges.to_payload()]
        else:
            is_single = False
            to_create = [r.to_payload() for r in ranges]

        res: list[Range] = []
        if retrieve_if_name_exists:
            res = self.retrieve(names=[r.name for r in to_create])
            if is_single and len(res) > 1:
                name, time_range = to_create[0].name, to_create[0].time_range
                filtered = [r for r in res if r.time_range == time_range]
                if len(filtered) == 0:
                    raise NotFoundError(
                        f"""
                        retrieve_if_name_exists was set to true, but {len(res)} ranges
                        were found matching {name} but none had the same time range as
                        passed to create. Synnax can't figure out which one you want!
                        """
                    )
                if len(filtered) > 1:
                    raise MultipleFoundError(
                        f"""
                    retrieve_if_name_exists was set to true, but {len(res)} ranges were
                    found that matched {name} and had time range {time_range}. Synnax
                    can't figure out which one you want!
                    """
                    )
                res = [filtered[0]]
            existing_names = {r.name for r in res}
            to_create = [r for r in to_create if r.name not in existing_names]
        if len(to_create) > 0:
            res.extend(self._sugar(self._writer.create(to_create)))
        return res if not is_single else res[0]

    @overload
    def retrieve(
        self,
        *,
        key: Key,
        name: filter.StringInput = ...,
        overlaps: CrudeTimeRange = ...,
        labels: label.Key | list[label.Key] = ...,
        parents: Key | list[Key] = ...,
        ancestors: Key | list[Key] = ...,
        nested: bool = ...,
        labeled: bool = ...,
        stages: Stage | list[Stage] = ...,
        recent: CrudeTimeSpan = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> Range: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        name: str,
        overlaps: CrudeTimeRange = ...,
        labels: label.Key | list[label.Key] = ...,
        parents: Key | list[Key] = ...,
        ancestors: Key | list[Key] = ...,
        nested: bool = ...,
        labeled: bool = ...,
        stages: Stage | list[Stage] = ...,
        recent: CrudeTimeSpan = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        search_term: str = ...,
        one: bool = ...,
    ) -> Range: ...

    @overload
    def retrieve(
        self,
        *,
        key: filter.SetInput[Key] = ...,
        name: filter.StringInput = ...,
        overlaps: CrudeTimeRange = ...,
        labels: label.Key | list[label.Key] = ...,
        parents: Key | list[Key] = ...,
        ancestors: Key | list[Key] = ...,
        nested: bool = ...,
        labeled: bool = ...,
        stages: Stage | list[Stage] = ...,
        recent: CrudeTimeSpan = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        names: list[str] | tuple[str, ...] | None = ...,
        keys: list[Key] | tuple[Key, ...] | None = ...,
        overlaps_with: CrudeTimeRange | None = ...,
        has_labels: list[label.Key] | None = ...,
        search_term: str = ...,
        one: Literal[True],
    ) -> Range: ...

    @overload
    def retrieve(
        self,
        *,
        key: list[Key] | filter.SetDict[Key] | filter.Set[Key] = ...,
        name: list[str] | filter.StringDict | filter.String = ...,
        overlaps: CrudeTimeRange = ...,
        labels: label.Key | list[label.Key] = ...,
        parents: Key | list[Key] = ...,
        ancestors: Key | list[Key] = ...,
        nested: bool = ...,
        labeled: bool = ...,
        stages: Stage | list[Stage] = ...,
        recent: CrudeTimeSpan = ...,
        and_: list[WhereInput] = ...,
        or_: list[WhereInput] = ...,
        not_: WhereInput = ...,
        where: Where | None = ...,
        names: list[str] | tuple[str, ...] | None = ...,
        keys: list[Key] | tuple[Key, ...] | None = ...,
        overlaps_with: CrudeTimeRange | None = ...,
        has_labels: list[label.Key] | None = ...,
        search_term: str = ...,
        limit: int | None = ...,
        order: Order | None = ...,
        after: Cursor | None = ...,
        one: Literal[False] = ...,
    ) -> list[Range]: ...

    @require_named_params(example_params=("name", "My Range"))
    def retrieve(
        self,
        *,
        where: Where | None = None,
        names: list[str] | tuple[str, ...] | None = None,
        keys: list[Key] | tuple[Key, ...] | None = None,
        overlaps_with: CrudeTimeRange | None = None,
        has_labels: list[label.Key] | None = None,
        search_term: str = "",
        limit: int | None = None,
        order: Order | None = None,
        after: Cursor | None = None,
        one: bool = False,
        **fields: Any,
    ) -> Range | list[Range]:
        """Retrieves ranges from the Core. With no arguments, retrieves every range.

        Each filter field takes a value, a list of values, or an operator, and a range
        must match every field. A plain ``key`` or ``name`` returns one range.

        :param key: Keeps ranges with this key.
        :param name: Keeps ranges with this name.
        :param overlaps: Keeps ranges whose time range overlaps this one.
        :param labels: Keeps ranges that have this label, or any label in the list.
        :param parents: Keeps the ranges nested in this range, or in any range in the
            list.
        :param ancestors: Keeps the ranges nested at any depth in this range, or in any
            range in the list.
        :param nested: Keeps the ranges nested in a range, or top-level ranges when
            false.
        :param labeled: Keeps ranges that have a label, or ranges with none when false.
        :param stages: Keeps ranges in this stage, or in any stage in the list, at the
            Core's clock.
        :param recent: Keeps ranges that overlap the span ending now, or starting now if
            negative. A number counts nanoseconds, as in a range record.
        :param and_: Keeps ranges that match every filter in the list.
        :param or_: Keeps ranges that match any filter in the list.
        :param not_: Keeps ranges that do not match the filter.
        :param where: A filter tree that the ranges must also match.
        :param names: Keeps ranges with one of these names.
        :param keys: Keeps ranges with one of these keys.
        :param overlaps_with: Keeps ranges whose time range overlaps this one.
        :param has_labels: Keeps ranges that have one of these labels.
        :param search_term: A fuzzy search term matched against range names.
        :param limit: The maximum number of ranges to retrieve.
        :param order: The order of the ranges. Defaults to no set order.
        :param after: Retrieves the ranges past this position in the order: the key of
            the last range of the page before, and its value of the order field.
        :param one: Returns one range for any filter.
        :returns: One range for a plain ``key`` or ``name`` or when ``one`` is set,
            otherwise a list of ranges. The list leaves out keys that do not exist.
        :raises NotFoundError: If one range is wanted and none matches.
        :raises MultipleFoundError: If one range is wanted and more than one matches.
        :raises ValidationError: If a filter field is None, or if one range is wanted
            beside a limit or a cursor.
        """
        single = returns_one(fields, one, limit=limit, after=after)
        if fields.get("recent") is not None:
            fields["recent"] = TimeSpan(fields["recent"])
        if fields.get("overlaps") is not None:
            fields["overlaps"] = TimeRange(fields["overlaps"])
        flat = Where(
            key=None if keys is None else filter.Set[Key](in_=list(keys)),
            name=None if names is None else filter.String(in_=list(names)),
            overlaps=None if overlaps_with is None else TimeRange(overlaps_with),
            labels=has_labels,
        )
        req = RetrieveRequest(
            where=request_where(Where, filter.merge(where, flat), fields),
            search_term=search_term,
            limit=limit,
            order=order,
            after=after,
        )
        ranges = self._sugar(self._retriever.retrieve(req))
        return sole("range", req, ranges) if single else ranges

    def delete(
        self,
        key: Key | list[Key] | tuple[Key, ...],
    ) -> None:
        self._writer.delete(normalize(key))

    def dispatch(
        self, key: Key, actions: actions_gen.Action | list[actions_gen.Action]
    ) -> None:
        """Applies actions to a range, in order, in one transaction.

        :param key: The key of the range.
        :param actions: The actions to apply, such as ``ranger.set`` and
            ``ranger.remove``. A timestamp in an action is a string of its exact
            nanoseconds.
        :raises NotFoundError: If no range has the given key.
        :raises ValidationError: If an action is invalid.
        """
        self._writer.dispatch(key, normalize(actions))

    def rename(self, key: Key, name: str) -> None:
        """Renames a range.

        :param key: The key of the range to rename.
        :param name: The new name for the range.
        """
        self.dispatch(key, _set(["name"], name))

    def set_end(self, key: Key, end: CrudeTimestamp) -> None:
        """Sets the end of the time range of a range.

        :param key: The key of the range.
        :param end: The new end of the time range.
        :raises NotFoundError: If no range has the given key.
        """
        self.dispatch(key, _set(["time_range", "end"], _nanoseconds(end)))

    def set_time_range(self, key: Key, time_range: CrudeTimeRange) -> None:
        """Sets the start and end of a range.

        :param key: The key of the range.
        :param time_range: The new time range.
        :raises NotFoundError: If no range has the given key.
        :raises ValidationError: If the start is after the end.
        """
        time_range = TimeRange(time_range)
        value: JsonValue = {
            "start": _nanoseconds(time_range.start),
            "end": _nanoseconds(time_range.end),
        }
        self.dispatch(key, _set(["time_range"], value))

    def set_color(self, key: Key, color: color_.Crude | color_.Ref | None) -> None:
        """Sets the color of a range, or clears it when color is None.

        :param key: The key of the range.
        :param color: The new color: a reference, or a color such as ``"#FF0000"``
            that the range keeps as a fixed color.
        :raises NotFoundError: If no range has the given key.
        """
        if color is None:
            self.dispatch(key, _remove("color"))
        else:
            ref = color_.to_ref(color).model_dump(mode="json")
            self.dispatch(key, _set(["color"], ref))

    def set_parent(self, key: Key, parent: Key | Payload | None) -> None:
        """Nests a range in a parent range, or makes it a top-level range when parent
        is None.

        :param key: The key of the range.
        :param parent: The parent range, or its key.
        :raises NotFoundError: If no range has the given key.
        :raises ValidationError: If the parent is the range itself or a range nested
            in it, or if it is a range that was not created.
        """
        if parent is None:
            self.dispatch(key, _remove("parent"))
            return
        parent_key = key_of("range", parent) if isinstance(parent, Payload) else parent
        self.dispatch(key, _set(["parent"], str(parent_key)))

    def get_metadata(self, key: Key | str) -> MetadataClient:
        """Returns a client for the metadata of the range with the given key. It
        does not check that the range exists.

        :raises ValueError: If key is a string that is not a UUID.
        """
        return MetadataClient(rng=UUID(str(key)), client=self._unary_client)

    def retrieve_parent(self, key: Key) -> Range | None:
        """Retrieves the parent of a range.

        :param key: The key of the range.
        :returns: The parent range, or None when the range has no parent.
        :raises NotFoundError: If no range has the given key.
        """
        parent = self.retrieve(key=key).parent
        if parent is None:
            return None
        return self.retrieve(key=parent)

    def attach_configuration(self, key: Key) -> list[AttachWarning]:
        """Attaches the configuration of the Core to a range: the commit that each unit
        last applied, and whether the records of the unit differed from it. A unit is
        one project, or the Global tier. It replaces the configuration that the range
        had.

        :param key: The key of the range.
        :returns: A warning for each unit that has applied no commit, whose commit the
            Core could not fetch from the Git host, whose records differ from its
            commit, that the Core did not compare, or whose tasks run an older config.
            It leaves out the units and tasks that you cannot retrieve.
        :raises NotFoundError: If no range has the given key.
        :raises ValidationError: If no unit has applied a commit.
        """
        return self._writer.attach_configuration(key)

    def search(
        self,
        term: str,
    ) -> list[Range]:
        return self._sugar(self._retriever.retrieve(RetrieveRequest(search_term=term)))

    def _sugar(self, ranges: list[Payload]) -> list[Range]:
        result: list[Range] = []
        for r in ranges:
            # A shallow copy, since a dump would turn the color into a dict.
            rng = Range(
                **dict(r),
                _frame_client=self._frame_client,
                _channel_retriever=self._channels,
                _metadata=self.get_metadata(r.key),
                _client=self,
                _label_client=self._labels,
            )
            result.append(rng)
        return result

    def on_create(self, f: Callable[[Range], None]) -> Callable[[Latest], None]:
        @functools.wraps(f)
        def wrapper(state: Latest) -> None:
            # One commit sets every range it holds in one frame.
            samples = state.series(_RANGE_SET_CHANNEL)
            for r in self._sugar([Payload.model_validate(s) for s in samples]):
                f(r)

        return self._signals.on([_RANGE_SET_CHANNEL], filter_f=lambda s: True)(wrapper)
