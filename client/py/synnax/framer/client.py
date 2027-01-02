#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import warnings
from collections.abc import Callable, Mapping, Sequence
from typing import Any, TypeAlias, overload, override

import synnax.channel.payload as channel
from alamos import NOOP, Instrumentation
from freighter import (
    AsyncStreamClient,
    FileTransport,
    StreamClient,
    UnaryClient,
)
from synnax import project as project_
from synnax.channel.retrieve import Retriever
from synnax.exceptions import ValidationError
from synnax.framer.adapter import (
    TIME,
    ReadFrameAdapter,
    WriteFrameAdapter,
    channels_of_write,
    check_labels_of_write,
)
from synnax.framer.deleter import Deleter
from synnax.framer.frame import (
    CrudeFrame,
    Frame,
    FramePayload,
    K,
    is_dataframe,
)
from synnax.framer.iterator import AsyncIterator, Iterator
from synnax.framer.reader import Reader, to_time_ranges
from synnax.framer.streamer import AsyncStreamer, Streamer
from synnax.framer.times_with_data import times_with_data
from synnax.framer.unit import UnitParams
from synnax.framer.usage import DeletePreview, DiskUsage, DiskUsageRequest, Usage
from synnax.framer.writer import (
    AsyncWriter,
    CrudeWriterMode,
    Writer,
    WriterMode,
    open_config,
)
from synnax.telem import (
    CrudeSeries,
    CrudeTimeRange,
    CrudeTimeSpan,
    CrudeTimestamp,
    MultiSeries,
    Reduction,
    Size,
    StrideReduction,
    TimeRange,
    TimeSpan,
)
from x.control import Authority, CrudeAuthority
from x.exceptions import Registry
from x.fs import FilePath
from x.params import deprecate_positional

# A str is a Sequence[str], so a list or tuple of names keeps the overloads disjoint.
# mypy types a list display against a union of sequences as list[object], so a list of
# keys and paths takes an overload of its own.
_FrameParams: TypeAlias = (
    Sequence[channel.Key]
    | Sequence[channel.Payload]
    | list[str]
    | tuple[channel.Key | str, ...]
)


class Client:
    """Reads and writes segmented telemetry in a Synnax cluster. Do not create it
    directly. Use it through the synnax.Synnax class.
    """

    _stream_client: StreamClient
    _async_client: AsyncStreamClient
    _unary_client: UnaryClient
    _channels: Retriever
    _deleter: Deleter
    _registry: Registry
    _reader: Reader
    instrumentation: Instrumentation

    def __init__(
        self,
        *,
        stream_client: StreamClient,
        async_client: AsyncStreamClient,
        unary_client: UnaryClient,
        file_transport: FileTransport,
        retriever: Retriever,
        deleter: Deleter,
        registry: Registry,
        instrumentation: Instrumentation = NOOP,
    ) -> None:
        self._stream_client = stream_client
        self._async_client = async_client
        self._unary_client = unary_client
        self._channels = retriever
        self._deleter = deleter
        self._registry = registry
        self._reader = Reader(
            retriever=retriever, file_transport=file_transport, registry=registry
        )
        self.instrumentation = instrumentation

    @override
    def __reduce__(self) -> tuple[Any, ...]:
        raise TypeError(
            "cannot pickle an object that came from a Synnax client, because it holds "
            "open connections. Pass its key or name, and retrieve it in the other "
            "process."
        )

    @deprecate_positional("authorities")
    def open_writer(
        self,
        start: CrudeTimestamp | None = None,
        channels: channel.Params | None = None,
        *,
        authorities: CrudeAuthority | list[CrudeAuthority] = Authority.ABSOLUTE,
        name: str = "",
        group: int = 0,
        strict: bool = False,
        suppress_warnings: bool = True,
        mode: CrudeWriterMode = WriterMode.PERSIST_STREAM,
        err_on_unauthorized: bool = False,
        enable_auto_commit: bool = True,
        auto_index_persist_interval: CrudeTimeSpan = TimeSpan.SECOND,
        time_groups: Sequence[channel.Params] | None = None,
        arrival_timed: bool = False,
        time_of: channel.Key | str | channel.Payload | None = None,
        err_on_extra_chans: bool = True,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Writer:
        """Opens a new writer on the given channels.

        :param start: Sets where the time range that the writer claims begins. The claim
        keeps late data of other callers out, and that of a writer that only persists
        also keeps their deletes out. With no start, the writer claims no time until its
        first write, in every mode. A writer fails to open when stored data on any of
        its channels holds start.
        :param channels: The channels to write to. This can be a single channel name, a
        list of channel names, a single channel key, or a list of channel keys.
        :param authorities: The control authority to set for each channel on the writer.
        Defaults to absolute authority. If not working with concurrent control, it's
        best to leave this as the default.
        :param name: The name of the writer used in its control subject. Defaults to
        "<owner> (<qualifier>)": the user or rack that logged in, and its API key name
        or username.
        :param group: A number that streamers can list in exclude_groups to leave out
        the frames of this writer. It has no effect on control. Defaults to 0, which is
        no group.
        :param strict: Sets whether the writer will fail to write if the data for a
        particular channel does not exactly match this data type. When False, the
        default, the writer will automatically convert the data to the correct type if
        possible.
        :param suppress_warnings: When False, the writer issues a Python warning when it
        converts samples to the data type of their channel. Defaults to True.
        :param mode: sets the persistence and streaming mode of the writer. The default
        mode is WriterMode.PERSIST_STREAM. See the WriterMode documentation for more.
        :param err_on_unauthorized: sets whether the writer fails to open when another
        writer controls one of its channels. If False, the writer opens, and the Core
        drops its writes to the channels that it does not control.
        :param enable_auto_commit: determines whether the writer will automatically
        commit. If enable_auto_commit is true, then the writer will commit after each
        write, and the Core saves those commits to disk as auto_index_persist_interval
        says.
        :param auto_index_persist_interval: The least time between two saves of auto
        commits to the disk of the Core. When the Core stops without warning, it can
        lose the samples of the last interval. To save every auto commit, set it to
        TimeSpan(-1). Zero gives the default of 1 second. A number counts nanoseconds.
        The interval has no effect when enable_auto_commit is False.
        :param time_groups: The channels that share their times, as a list of groups.
        Each data channel is in one group, and a write holds all or none of the channels
        of a group. Without `time_groups`, all the channels of the writer share one
        time, and a write can hold some of them.
        :param arrival_timed: When True, the Core stamps the samples when a write
        arrives, so a write holds no time. The first sample of a write gets the time of
        its arrival, and each later sample is 1 nanosecond after the one before it. The
        stamps of a writer always increase.
        :param time_of: A stored channel that already holds a sample at the time of each
        sample of the writer. Use it to add results to stored data. A write still gives
        the time of each sample, as frame.time(channel) returns it, and fails when
        time_of has no stored sample at one of them. While the disk of the Core is full,
        a write fails with a DiskFullError.
        :param project: The project to read each channel name in: its key, its name, or
        the project. A name starts at the top of the project or of the Global tier.
        Without it, a name that several projects hold fails with a MultipleFoundError. A
        channel key needs no project.
        :param unit: The unit of the samples, such as "psi", or a mapping of channel to
        unit. It wins over the unit of a series. A channel that it does not name takes
        samples in its own unit, and a write of a series in another unit fails. The unit
        of a channel stays as it is.
        :param err_on_extra_chans: When True, the default, a write that holds a channel
        that the writer is not open on raises a ValidationError. When False, a write of
        a Frame or a DataFrame leaves out a channel name that the writer is not open on.
        Other writes still raise.
        :raises ValidationError: If channels or time_groups names "time", which holds
        the time of a write. Open the writer on the key of a channel named "time".
        """
        if channels is None:
            raise ValidationError("open_writer requires channels")
        adapter = WriteFrameAdapter(
            retriever=self._channels.in_project(project),
            err_on_extra_chans=err_on_extra_chans,
            strict_data_types=strict,
            suppress_warnings=suppress_warnings,
        )
        adapter.update(
            channels,
            time_groups=time_groups,
            time_of=time_of,
            arrival_timed=arrival_timed,
            unit=unit,
        )
        return Writer(
            start=start,
            adapter=adapter,
            client=self._stream_client,
            registry=self._registry,
            authorities=authorities,
            name=name,
            group=group,
            mode=mode,
            err_on_unauthorized=err_on_unauthorized,
            enable_auto_commit=enable_auto_commit,
            auto_index_persist_interval=auto_index_persist_interval,
            arrival_timed=arrival_timed,
        )

    async def open_async_writer(
        self,
        start: CrudeTimestamp | None = None,
        channels: channel.Params | None = None,
        *,
        authorities: CrudeAuthority | list[CrudeAuthority] = Authority.ABSOLUTE,
        name: str = "",
        group: int = 0,
        strict: bool = False,
        suppress_warnings: bool = True,
        mode: CrudeWriterMode = WriterMode.PERSIST_STREAM,
        err_on_unauthorized: bool = False,
        enable_auto_commit: bool = True,
        auto_index_persist_interval: CrudeTimeSpan = TimeSpan.SECOND,
        time_groups: Sequence[channel.Params] | None = None,
        arrival_timed: bool = False,
        time_of: channel.Key | str | channel.Payload | None = None,
        err_on_extra_chans: bool = True,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> AsyncWriter:
        """Opens a new writer for asyncio code on the given channels. The parameters are
        those of open_writer.

        :returns: An AsyncWriter on the given channels. See the AsyncWriter
            documentation for more.
        """
        if channels is None:
            raise ValidationError("open_async_writer requires channels")
        adapter = WriteFrameAdapter(
            retriever=self._channels.in_project(project),
            err_on_extra_chans=err_on_extra_chans,
            strict_data_types=strict,
            suppress_warnings=suppress_warnings,
        )
        # The channel retrieve is a blocking request, so it runs off the event loop.
        await asyncio.to_thread(
            adapter.update,
            channels,
            time_groups=time_groups,
            time_of=time_of,
            arrival_timed=arrival_timed,
            unit=unit,
        )
        w = AsyncWriter(
            client=self._async_client, adapter=adapter, registry=self._registry
        )
        await w._open(
            open_config(
                adapter=adapter,
                start=start,
                name=name,
                group=group,
                authorities=authorities,
                mode=mode,
                err_on_unauthorized=err_on_unauthorized,
                enable_auto_commit=enable_auto_commit,
                auto_index_persist_interval=auto_index_persist_interval,
                arrival_timed=arrival_timed,
            )
        )
        return w

    @deprecate_positional("chunk_size", "reduction")
    def open_iterator(
        self,
        tr: CrudeTimeRange,
        channels: channel.Params,
        *,
        chunk_size: int = 100000,
        reduction: Reduction | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Iterator:
        """Opens a new iterator over the given channels within the provided time range.

        :param channels: A list of channel keys to iterator over.
        :param tr: A time range to iterate over.
        :param chunk_size: The most samples of each channel to read in a chunk with
            AUTO_SPAN. A chunk of many channels holds fewer. Defaults to 100000.
        :param reduction: How the Core reduces the samples of each channel. A
            StrideReduction keeps every factor-th sample. A LimitReduction reduces each
            channel to about point_limit points. Defaults to keeping every sample.
        :param project: The project to read each channel name in: its key, its name, or
            the project. A name starts at the top of the project or of the Global tier.
            Without it, a name that several projects hold fails with a
            MultipleFoundError. A channel key needs no project.
        :param unit: The unit to get the samples in, such as "psi", or a mapping of
            channel to unit. A channel that it does not name comes in its own unit.
            Samples that do not convert come as they were recorded, and their series has
            a target_unit. "stored" gives the samples of every channel as they were
            recorded.
        :returns: An Iterator over the given channels within the provided time
        range. See the Iterator documentation for more.
        """
        return self._open_iterator(
            tr,
            channels,
            chunk_size,
            reduction,
            untimed=False,
            project=project,
            unit=unit,
        )

    def _open_iterator(
        self,
        tr: CrudeTimeRange,
        channels: channel.Params,
        chunk_size: int,
        reduction: Reduction | None,
        *,
        untimed: bool,
        project: project_.Lookup | None,
        unit: UnitParams | None,
    ) -> Iterator:
        adapter = ReadFrameAdapter(
            self._channels.in_project(project),
            reduction=reduction,
        )
        adapter.open(channels, unit)
        return Iterator(
            tr=tr,
            adapter=adapter,
            client=self._stream_client,
            chunk_size=chunk_size,
            reduction=reduction,
            instrumentation=self.instrumentation,
            untimed=untimed,
        )

    async def open_async_iterator(
        self,
        tr: CrudeTimeRange,
        channels: channel.Params,
        *,
        chunk_size: int = 100000,
        reduction: Reduction | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> AsyncIterator:
        """Opens a new iterator for asyncio code over the given channels within the
        provided time range.

        :param tr: A time range to iterate over.
        :param channels: The channels to iterate over. This can be a single channel
            name, a list of channel names, a single channel key, or a list of channel
            keys.
        :param chunk_size: The most samples of each channel to read in a chunk with
            AUTO_SPAN. A chunk of many channels holds fewer. Defaults to 100000.
        :param reduction: How the Core reduces the samples of each channel. A
            StrideReduction keeps every factor-th sample. A LimitReduction reduces each
            channel to about point_limit points. Defaults to keeping every sample.
        :param project: The project to read each channel name in: its key, its name, or
            the project. A name starts at the top of the project or of the Global tier.
            Without it, a name that several projects hold fails with a
            MultipleFoundError. A channel key needs no project.
        :param unit: The unit to get the samples in, such as "psi", or a mapping of
            channel to unit. A channel that it does not name comes in its own unit.
            Samples that do not convert come as they were recorded, and their series has
            a target_unit. "stored" gives the samples of every channel as they were
            recorded.
        :returns: An AsyncIterator over the given channels within the provided time
            range. See the AsyncIterator documentation for more.
        """
        adapter = ReadFrameAdapter(
            self._channels.in_project(project),
            reduction=reduction,
        )
        # The channel retrieve is a blocking request, so it runs off the event loop.
        await asyncio.to_thread(adapter.open, channels, unit)
        i = AsyncIterator(
            tr=tr,
            adapter=adapter,
            client=self._async_client,
            chunk_size=chunk_size,
            reduction=reduction,
        )
        await i._open()
        return i

    @overload
    def write(
        self,
        start: CrudeTimestamp,
        channels: CrudeFrame[K],
        *,
        arrival_timed: bool = False,
        strict: bool = False,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> None: ...

    @overload
    def write(
        self,
        start: CrudeTimestamp,
        channels: Mapping[channel.Key | str, CrudeSeries],
        *,
        arrival_timed: bool = False,
        strict: bool = False,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> None: ...

    @overload
    def write(
        self,
        start: CrudeTimestamp,
        channels: channel.Params,
        series: CrudeSeries | list[CrudeSeries],
        *,
        time: CrudeSeries | None = None,
        arrival_timed: bool = False,
        strict: bool = False,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> None: ...

    def write(
        self,
        start: CrudeTimestamp,
        channels: channel.Params | CrudeFrame[K],
        series: CrudeSeries | list[CrudeSeries] | None = None,
        *,
        time: CrudeSeries | None = None,
        arrival_timed: bool = False,
        strict: bool = False,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> None:
        """Writes telemetry to the channels and commits it before it returns.

        :param start: The time of the first sample. With arrival_timed, where the time
        range that the write claims begins, so pass the current time.
        :param channels: One channel or a list of channels with their data in series, or
        a frame, a mapping, or a DataFrame that holds both.
        :param series: The data of channels, when channels holds no data.
        :param time: The time of each sample, for a write of one channel. Other writes
        hold "time" in their data, which is always the time of the samples, never a
        channel of that name.
        :param arrival_timed: When True, the Core stamps the samples when they arrive,
        so the write holds no time.
        :param strict: When True, the write fails if the type of a series is not the
        data type of its channel. When False, the series is converted.
        :param project: The project to read each channel name in: its key, its name, or
        the project. A name starts at the top of the project or of the Global tier.
        Without it, a name that several projects hold fails with a MultipleFoundError. A
        channel key needs no project.
        :param unit: The unit of the samples, such as "psi", or a mapping of channel to
        unit. It wins over the unit of a series. A channel that it does not name takes
        samples in its own unit, and a write of a series in another unit fails. The unit
        of a channel stays as it is.
        :raises ValidationError: If time is given for a write of more than one channel,
        or if "time" is the time of no channel in the write, or if a label reads as
        a key and is also the name of a top-level channel with another key.
        :raises ValueError: If a cell of a DataFrame is missing.
        :raises DiskFullError: If the disk of the Core is full. Write the samples again
        later.
        """
        timed: dict[channel.Key | str | channel.Payload, Any] | None = None
        if time is not None:
            if not isinstance(channels, (channel.Key, str, channel.Payload)):
                raise ValidationError(
                    'time is only for a write of one channel. Put "time" in the data.'
                )
            timed = {TIME: time, channels: series}
        check_labels_of_write(self._channels.in_project(project), channels)
        with self.open_writer(
            start=start,
            channels=channels_of_write(channels),
            arrival_timed=arrival_timed,
            strict=strict,
            mode=WriterMode.PERSIST,
            err_on_unauthorized=True,
            auto_index_persist_interval=TimeSpan.MAX,
            project=project,
            unit=unit,
        ) as w:
            if isinstance(channels, (Mapping, Frame, FramePayload)) or is_dataframe(
                channels
            ):
                w.write(channels)
            elif series is None:
                raise ValidationError(f"No series provided for channels {channels}")
            elif timed is not None:
                w.write(timed)
            else:
                w.write(channels, series)

    @overload
    def read(
        self,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        channels: channel.Key | str | channel.Payload,
        *,
        reduction: Reduction | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> MultiSeries: ...

    @overload
    def read(
        self,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        channels: _FrameParams,
        *,
        reduction: Reduction | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Frame: ...

    @overload
    def read(
        self,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        channels: list[channel.Key | str],
        *,
        reduction: Reduction | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Frame: ...

    @deprecate_positional("reduction")
    def read(
        self,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        channels: channel.Params,
        *,
        reduction: Reduction | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> MultiSeries | Frame:
        """Reads telemetry from the channels between the two timestamps.

        :param tr: The time range to read from, as a TimeRange or a (start, end) tuple,
        or a sequence of time ranges in any order. The samples of every range
        arrive in time order.
        :param channels: A channel, a key, or a name, or a sequence of them.
        :param reduction: How the Core reduces the samples of each channel. A
        StrideReduction keeps every factor-th sample. A LimitReduction reduces each
        channel to about point_limit points. Defaults to keeping every sample.
        :param project: The project to read each channel name in: its key, its name, or
        the project. A name starts at the top of the project or of the Global tier.
        Without it, a name that several projects hold fails with a MultipleFoundError. A
        channel key needs no project.
        :param unit: The unit to get the samples in, such as "psi", or a mapping of
        channel to unit. A channel that it does not name comes in its own unit. Samples
        that do not convert come as they were recorded, and their series has a
        target_unit. "stored" gives the samples of every channel as they were recorded.
        :returns: A MultiSeries for one channel, key, or name. A Frame for a sequence,
        even a sequence with one item. A Frame holds the time of each channel: get it
        with time, as in ``frame.time("temperature")``. A channel with no data in the
        time range gives an empty series.
        """
        single = isinstance(channels, (channel.Key, str, channel.Payload))
        frame = self._reader.read(
            tr,
            channels,
            reduction=reduction,
            untimed=single,
            project=project,
            unit=unit,
        )
        if not single:
            return frame
        # A read of one channel holds only its series, however the lookup keyed them.
        return MultiSeries(frame.series)

    def times_with_data(
        self,
        tr: CrudeTimeRange,
        channel: channel.Key | str,
        *,
        project: project_.Lookup | None = None,
    ) -> list[TimeRange]:
        """Reads when a channel holds stored samples, and none of the samples. A new
        time range starts where the storage of the channel was interrupted: a new writer
        opened, a device went offline, or a delete took samples. A pause inside one
        recording does not start one.

        :param tr: The time range to look in.
        :param channel: The key or name of the channel.
        :param project: The project to read each channel name in: its key, its name, or
        the project. A name starts at the top of the project or of the Global tier.
        Without it, a name that several projects hold fails with a MultipleFoundError. A
        channel key needs no project.
        :returns: The time ranges in time order, cut to tr, with none that overlap or
        touch. It is empty when the channel stores nothing in tr.
        :raises NotFoundError: If the channel does not exist.
        :raises AccessDenied: If the caller may not read the channel.
        :raises ValidationError: If the channel is calculated, since it stores no
        samples.
        """
        return times_with_data(
            self._unary_client, self._channels.in_project(project), tr, channel
        )

    @deprecate_positional("dest", "reduction")
    def read_csv(
        self,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        channels: channel.Params,
        *,
        dest: FilePath,
        reduction: StrideReduction | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> None:
        """
        Reads telemetry from the channels between the two timestamps into a CSV file.
        The Core writes the CSV, so the client never holds the whole export in memory.

        :param tr: The time range to read from, as a TimeRange or a (start, end) tuple,
        or a sequence of time ranges in any order. The CSV has one header,
        then the rows of every range in time order.
        :param channels: The keys or names of the channels to read from.
        :param dest: The path of the CSV file to write. It must end in .csv.
        :param reduction: Keeps every factor-th sample of each channel. Defaults to
        keeping every sample.
        :param project: The project to read each channel name in: its key, its name, or
        the project. A name starts at the top of the project or of the Global tier.
        Without it, a name that several projects hold fails with a MultipleFoundError. A
        channel key needs no project.
        :param unit: The unit to get the samples in, such as "psi", or a mapping of
        channel to unit. A channel that it does not name comes in its own unit. "stored"
        gives the samples of every channel as they were recorded. The read fails when
        the samples of a channel do not come in one unit.
        """
        self._reader.read_csv(
            tr, channels, dest=dest, reduction=reduction, project=project, unit=unit
        )

    @deprecate_positional("dest", "reduction")
    def read_tdms(
        self,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        channels: channel.Params,
        *,
        dest: FilePath,
        reduction: StrideReduction | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> None:
        """
        Reads telemetry from the channels between the two timestamps into an NI TDMS
        file. The Core writes the file, so the client never holds the whole export in
        memory.

        :param tr: The time range to read from, as a TimeRange or a (start, end) tuple,
        or a sequence of time ranges in any order. The file holds the samples
        of every range in time order.
        :param channels: The keys or names of the channels to read from.
        :param dest: The path of the TDMS file to write. It must end in .tdms.
        :param reduction: Keeps every factor-th sample of each channel. Defaults to
        keeping every sample.
        :param project: The project to read each channel name in: its key, its name, or
        the project. A name starts at the top of the project or of the Global tier.
        Without it, a name that several projects hold fails with a MultipleFoundError. A
        channel key needs no project.
        :param unit: The unit to get the samples in, such as "psi", or a mapping of
        channel to unit. A channel that it does not name comes in its own unit. "stored"
        gives the samples of every channel as they were recorded. The read fails when
        the samples of a channel do not come in one unit.
        """
        self._reader.read_tdms(
            tr, channels, dest=dest, reduction=reduction, project=project, unit=unit
        )

    @overload
    def read_latest(
        self,
        channels: channel.Key | str | channel.Payload,
        *,
        n: int = 1,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> MultiSeries: ...

    @overload
    def read_latest(
        self,
        channels: _FrameParams,
        *,
        n: int = 1,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Frame: ...

    @overload
    def read_latest(
        self,
        channels: list[channel.Key | str],
        *,
        n: int = 1,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Frame: ...

    @deprecate_positional("n")
    def read_latest(
        self,
        channels: channel.Params,
        *,
        n: int = 1,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Frame | MultiSeries:
        """Reads the latest n samples from the given channels. If fewer than n samples
        are available, returns only the samples that exist.

        :param channels: A channel, a key, or a name, or a sequence of them.
        :param n: The maximum number of samples to read from each channel.
        :param project: The project to read each channel name in: its key, its name, or
            the project. A name starts at the top of the project or of the Global tier.
            Without it, a name that several projects hold fails with a
            MultipleFoundError. A channel key needs no project.
        :param unit: The unit to get the samples in, such as "psi", or a mapping of
            channel to unit. A channel that it does not name comes in its own unit.
            Samples that do not convert come as they were recorded, and their series has
            a target_unit. "stored" gives the samples of every channel as they were
            recorded.
        :returns: A MultiSeries for one channel, key, or name. A Frame for a sequence,
        even a sequence with one item.
        """
        single = isinstance(channels, (channel.Key, str, channel.Payload))
        aggregate = Frame()
        if n > 0:
            aggregate = self._reader.read(
                TimeRange.MAX,
                channels,
                untimed=single,
                latest=n,
                project=project,
                unit=unit,
            )
        if not single:
            return aggregate
        return MultiSeries(aggregate.series)

    @deprecate_positional(
        "downsample_factor", "throttle_rate", "exclude_groups", "keep_alive"
    )
    def open_streamer(
        self,
        channels: channel.Params,
        *,
        downsample_factor: int = 1,
        throttle_rate: float = 0,
        exclude_groups: list[int] | None = None,
        keep_alive: CrudeTimeSpan | None = None,
        on_missed: Callable[[], None] | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Streamer:
        """Opens a new streamer on the given channels. The streamer will immediately
        being receiving frames of data from the given channels.

        :param channels: The channels to stream from. This can be a single channel name,
        a list of channel names, a single channel key, or a list of channel keys.
        :param downsample_factor: The downsample factor to use for the streamer.
        :param throttle_rate: The highest rate, in Hz, at which the Core sends data to
        the client. Each send holds at most one frame of written samples and one frame
        of calculated samples. Defaults to 0 (no throttling).
        :param exclude_groups: Writer group IDs whose frames should be filtered out by
        the Core. Used for telemetry bypass deduplication.
        :param keep_alive: Deprecated and ignored. Set keep_alive on the client.
        :param on_missed: Called when the streamer misses changes, because the Core
        dropped frames when the streamer fell behind or because the caller's access
        changed. Called once for each run of drops, and once each time the Core finds
        that the access changed, which can cover several access changes. Called after
        a logged warning. The stream continues, and the missed changes never arrive.
        :param project: The project to read each channel name in: its key, its name, or
        the project. A name starts at the top of the project or of the Global tier.
        Without it, a name that several projects hold fails with a MultipleFoundError. A
        channel key needs no project.
        :param unit: The unit to get the samples in, such as "psi", or a mapping of
        channel to unit. A channel that it does not name comes in its own unit. Samples
        that do not convert come as they were recorded, and their series has a
        target_unit. "stored" gives the samples of every channel as they were recorded.
        """
        _warn_streamer_keep_alive(keep_alive, stacklevel=4)
        adapter = ReadFrameAdapter(self._channels.in_project(project))
        adapter.open(channels, unit)
        return Streamer(
            adapter=adapter,
            client=self._stream_client,
            downsample_factor=downsample_factor,
            throttle_rate=throttle_rate,
            exclude_groups=exclude_groups,
            on_missed=on_missed,
        )

    @deprecate_positional(
        "downsample_factor", "throttle_rate", "exclude_groups", "keep_alive"
    )
    async def open_async_streamer(
        self,
        channels: channel.Params,
        *,
        downsample_factor: int = 1,
        throttle_rate: float = 0,
        exclude_groups: list[int] | None = None,
        keep_alive: CrudeTimeSpan | None = None,
        on_missed: Callable[[], None] | None = None,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> AsyncStreamer:
        _warn_streamer_keep_alive(keep_alive, stacklevel=3)
        adapter = ReadFrameAdapter(self._channels.in_project(project))
        # The channel retrieve is a blocking request, so it runs off the event loop.
        await asyncio.to_thread(adapter.open, channels, unit)
        s = AsyncStreamer(
            adapter=adapter,
            client=self._async_client,
            downsample_factor=downsample_factor,
            throttle_rate=throttle_rate,
            exclude_groups=exclude_groups,
            on_missed=on_missed,
        )
        await s._open()
        return s

    def delete(
        self,
        channels: channel.Params,
        tr: CrudeTimeRange,
        *,
        project: project_.Lookup | None = None,
        keep_ranges: bool = False,
    ) -> None:
        """
        delete deletes data in the specified channels in the specified time range.
        The time range is start-inclusive and end-exclusive. Deleting all data in a
        channel does not delete the channel: use client.channels.delete() for that.
        In a video channel, a delete keeps the frames that the first frame after the
        time range needs, back to its keyframe.
        :param channels: channels to delete data from.
        :param tr: time range to delete data from.
        :param project: The project to read each channel name in: its key, its name, or
        the project. A name starts at the top of the project or of the Global tier.
        Without it, a name that several projects hold fails with a MultipleFoundError. A
        channel key needs no project.
        :param keep_ranges: keeps the data inside every range that exists when the
            delete starts, also a range that the user cannot see.
        """
        self._deleter.delete(channels, tr, project=project, keep_ranges=keep_ranges)

    def preview_delete(
        self,
        channels: channel.Params,
        tr: CrudeTimeRange,
        *,
        project: project_.Lookup | None = None,
        keep_ranges: bool = False,
    ) -> DeletePreview:
        """
        Returns what delete would take with the same arguments, and deletes nothing. The
        sizes are estimates, because the Core reads no samples for them.
        :param channels: channels the delete would take data from.
        :param tr: time range the delete would take data from.
        :param project: The project to read each channel name in, as in delete.
        :param keep_ranges: true for a delete that keeps the data inside every range.
        :returns: the size of the data, the disk space that comes back, and the ranges
            that lose data.
        """
        return self._deleter.preview(
            channels, tr, project=project, keep_ranges=keep_ranges
        )

    def disk_usage(
        self,
        channels: channel.Params | None = None,
        time_ranges: CrudeTimeRange | Sequence[CrudeTimeRange] = (),
        *,
        project: project_.Lookup | None = None,
    ) -> DiskUsage:
        """
        Returns the disk space that the data of channels uses.
        :param channels: channels to measure. By default, every channel that the user
            can read. An empty list asks the Core nothing, so the answer holds no disk.
        :param time_ranges: a time range to measure, or a sequence of them. By default,
            all time.
        :param project: The project to read each channel name in, as in delete.
        :returns: the usage of each channel, and the size in each time range.
        """
        refs = [] if channels is None else channel.lookups(channels)
        ranges = to_time_ranges(time_ranges)
        if channels is not None and len(refs) == 0:
            # The Core reads a request with no channels as one for every channel.
            return DiskUsage(
                channels=[],
                clocks=Usage(size=Size(0), deleted=Size(0)),
                time_ranges=[Size(0) for _ in ranges],
                unread=[],
            )
        names = [r for r in refs if isinstance(r, str)]
        return self._unary_client.send(
            "/frame/disk-usage",
            DiskUsageRequest(
                keys=[r for r in refs if not isinstance(r, str)],
                names=names,
                project=(
                    None
                    if project is None or len(names) == 0
                    else project_.look_up_key(self._unary_client, project)
                ),
                time_ranges=ranges,
            ),
            DiskUsage,
        )


def _warn_streamer_keep_alive(
    keep_alive: CrudeTimeSpan | None, stacklevel: int
) -> None:
    if keep_alive is not None:
        warnings.warn(
            "the keep_alive argument of a streamer is deprecated and ignored: set "
            "keep_alive on the Synnax client",
            DeprecationWarning,
            stacklevel=stacklevel,
        )
