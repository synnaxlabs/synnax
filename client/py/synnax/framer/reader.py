#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from collections.abc import Iterator, Mapping, Sequence

from pydantic import BaseModel

import synnax.channel.payload as channel
from freighter import FileTransport
from synnax import project as project_
from synnax.channel.retrieve import Retriever
from synnax.exceptions import UnexpectedError, ValidationError
from synnax.framer.adapter import ReadFrameAdapter, scope_alignments
from synnax.framer.frame import Frame
from synnax.framer.unit import UnitParams
from synnax.telem import CrudeTimeRange, Reduction, StrideReduction, TimeRange
from x.exceptions import ExceptionPayload, Registry
from x.fs import FilePath

_ENDPOINT = "/frame/read"
_FRAME_CONTENT_TYPE = "application/vnd.synnax.frame"
_HEADER_SIZE = 5
_TERMINATOR_KIND = 1
_UNITS_KIND = 2
_MAX_LATEST = 2**32 - 1
_TRUNCATED = "The Core cut the read short before it finished."


class _Request(BaseModel):
    keys: list[channel.Key]
    untimed_keys: list[channel.Key] = []
    time_ranges: list[TimeRange]
    reduction: Reduction | None = None
    contiguous: bool = False
    latest: int = 0
    units: channel.UnitSelection | None = None
    units_requested: bool = False


class Reader:
    """Reader pulls historical telemetry from the Core in a single request per read."""

    _retriever: Retriever
    _file: FileTransport
    _registry: Registry

    def __init__(
        self, *, retriever: Retriever, file_transport: FileTransport, registry: Registry
    ) -> None:
        self._retriever = retriever
        self._file = file_transport
        self._registry = registry

    def read(
        self,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        channels: channel.Params,
        *,
        reduction: Reduction | None = None,
        untimed: bool = False,
        latest: int = 0,
        project: project_.Lookup | None = None,
        unit: UnitParams | None = None,
    ) -> Frame:
        """Reads every sample the given channels hold within tr.

        :param tr: the time range to read, or a sequence of time ranges in any order.
            The samples of every range arrive in time order.
        :param channels: the channels to read, by key or by name. A frame read by name
            is keyed by name.
        :param reduction: how the Core reduces the samples of each channel. Defaults to
            keeping every sample.
        :param untimed: reads the samples with no time, as a caller that returns one
            bare series needs them.
        :param latest: reads only the newest samples of each channel, up to this many.
            Defaults to 0, for every sample.
        :param project: the project to read each channel name in, by key or by name.
            Without it, a name that several projects hold fails.
        :param unit: the unit to get the samples in, as in the framer Client read.
        :returns: the samples as a frame.
        """
        adapter = ReadFrameAdapter(
            self._retriever.in_project(project),
            reduction=reduction,
        )
        adapter.open(channels, unit)
        units = adapter.take_units()
        req = _Request(
            keys=adapter.keys,
            untimed_keys=adapter.keys if untimed else [],
            time_ranges=to_time_ranges(tr),
            reduction=reduction,
            contiguous=True,
            latest=min(latest, _MAX_LATEST),
            units=units,
            units_requested=units is not None,
        )
        frame = Frame()
        with self._file.stream(_ENDPOINT, req, accept=_FRAME_CONTENT_TYPE) as body:
            for kind, record in _records(body, self._registry):
                if kind == _UNITS_KIND:
                    adapter.fix_units(channel.UnitSelection.model_validate_json(record))
                    continue
                pld = adapter.codec.decode(record)
                scope_alignments(pld.series)
                frame.append(Frame(channels=pld.keys, series=pld.series))
        return adapter.adapt(frame)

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
        """Reads every sample the given channels hold within tr into a CSV file.

        The Core writes the CSV. The header names a ``time`` column, then each channel.
        Each row holds one timestamp, and a cell is empty where its channel has no
        sample at that timestamp. The read fails when the caller may not read a channel,
        or an input of a calculated channel. A channel name or a string, JSON, or bytes
        cell that a spreadsheet would run as a formula, such as ``=x`` or ``-flow``, has
        a ``'`` in front of it that the caller must remove. A cell that starts with
        ``'`` gets one more ``'`` when formula text follows its ``'`` characters.

        :param tr: the time range to read, or a sequence of time ranges in any order.
            The CSV has one header, then the rows of every range in time order.
        :param channels: the channels to read, by key or by name.
        :param dest: the path of the CSV file to write. It must end in .csv.
        :param reduction: keeps every factor-th sample of each channel. Defaults to
            keeping every sample.
        :param project: the project to read each channel name in, by key or by name.
            Without it, a name that several projects hold fails.
        :param unit: the unit to get the samples in, as in the framer Client read_csv.
        """
        self._read_file(tr, channels, dest, reduction, project, unit)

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
        """Reads every sample the given channels hold within tr into an NI TDMS file.

        The Core writes the file. The ``time`` group holds a ``time`` channel with one
        timestamp per row, then the float channels, which hold NaN where they have no
        sample. Every other channel gets a group of its own with its timestamps. The
        read fails when the caller may not read a channel, or an input of a calculated
        channel.

        :param tr: the time range to read, or a sequence of time ranges in any order.
            The file holds the samples of every range in time order.
        :param channels: the channels to read, by key or by name.
        :param dest: the path of the TDMS file to write. It must end in .tdms.
        :param reduction: keeps every factor-th sample of each channel. Defaults to
            keeping every sample.
        :param project: the project to read each channel name in, by key or by name.
            Without it, a name that several projects hold fails.
        :param unit: the unit to get the samples in, as in the framer Client read_csv.
        """
        self._read_file(tr, channels, dest, reduction, project, unit)

    def _read_file(
        self,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        channels: channel.Params,
        dest: FilePath,
        reduction: StrideReduction | None,
        project: project_.Lookup | None,
        unit: UnitParams | None,
    ) -> None:
        adapter = ReadFrameAdapter(self._retriever.in_project(project))
        adapter.open(channels, unit)
        req = _Request(
            keys=adapter.keys,
            time_ranges=to_time_ranges(tr),
            reduction=reduction,
            units=adapter.take_units(),
        )
        self._file.download(_ENDPOINT, req, dest=dest)


def to_time_ranges(tr: CrudeTimeRange | Sequence[CrudeTimeRange]) -> list[TimeRange]:
    """Returns the time ranges in tr. A tuple is one (start, end) time range, unless it
    is empty or its first item is a time range.

    :raises ValidationError: If an item of a sequence is not a time range.
    """
    if isinstance(tr, (TimeRange, Mapping)):
        return [TimeRange(tr)]
    if isinstance(tr, tuple) and len(tr) > 0 and not _is_time_range(tr[0]):
        return [TimeRange(tr)]
    items = list(tr)
    for item in items:
        if not _is_time_range(item):
            raise ValidationError(
                f"{item!r} is not a time range. Give one time range as a (start, end) "
                "tuple."
            )
    return [TimeRange(item) for item in items]


def _is_time_range(value: object) -> bool:
    return isinstance(value, (TimeRange, tuple, Mapping))


def _records(body: Iterator[bytes], registry: Registry) -> Iterator[tuple[int, bytes]]:
    """Yields the kind and the payload of every record in a frame-encoded read body.

    The terminator ends the iteration, raising the error it carries when the read failed
    partway. A body that ends without one was cut short in transit.
    """
    buf = bytearray()

    def fill(size: int) -> bool:
        while len(buf) < size:
            chunk = next(body, None)
            if chunk is None:
                return False
            buf.extend(chunk)
        return True

    while True:
        if not fill(_HEADER_SIZE):
            raise UnexpectedError(_TRUNCATED)
        kind = buf[0]
        size = int.from_bytes(buf[1:_HEADER_SIZE], "little")
        if not fill(_HEADER_SIZE + size):
            raise UnexpectedError(_TRUNCATED)
        with memoryview(buf) as view:
            payload = bytes(view[_HEADER_SIZE : _HEADER_SIZE + size])
        del buf[: _HEADER_SIZE + size]
        if kind != _TERMINATOR_KIND:
            yield kind, payload
            continue
        if size == 0:
            return
        raise registry.decode(
            ExceptionPayload.model_validate_json(payload)
        ) or UnexpectedError(_TRUNCATED)
