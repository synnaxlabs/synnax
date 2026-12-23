#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from collections.abc import Iterator, Sequence

from pydantic import BaseModel

import synnax.channel.payload as channel
from freighter import FileTransport
from synnax.channel.retrieve import Retriever
from synnax.exceptions import UnexpectedError
from synnax.framer.adapter import ReadFrameAdapter, scope_alignments
from synnax.framer.frame import Frame
from synnax.telem import Reduction, StrideReduction, TimeRange
from x.exceptions import ExceptionPayload, Registry
from x.fs import FilePath

_ENDPOINT = "/frame/read"
_FRAME_CONTENT_TYPE = "application/vnd.synnax.frame"
_HEADER_SIZE = 5
_TERMINATOR_KIND = 1
_TRUNCATED = "The Core cut the read short before it finished."


class _Request(BaseModel):
    keys: list[channel.Key]
    untimed_keys: list[channel.Key] = []
    time_ranges: list[TimeRange]
    reduction: Reduction | None = None
    timestamps_included: bool = False
    contiguous: bool = False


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
        tr: TimeRange | Sequence[TimeRange],
        channels: channel.Params,
        *,
        reduction: Reduction | None = None,
        timestamps_included: bool = False,
        untimed: bool = False,
    ) -> Frame:
        """Reads every sample the given channels hold within tr.

        :param tr: the time range to read, or a sequence of time ranges in any order.
            The samples of every range arrive in time order.
        :param channels: the channels to read, by key or by name. A frame read by name
            is keyed by name.
        :param reduction: how the Core reduces the samples of each channel. Defaults to
            keeping every sample.
        :param timestamps_included: also reads the index channels of the channels
            that channels leaves out.
        :param untimed: reads the samples with no time, as a caller that returns one
            bare series needs them.
        :returns: the samples as a frame.
        """
        adapter = ReadFrameAdapter(
            self._retriever,
            reduction=reduction,
            timestamps_included=timestamps_included,
            read_clock=None if untimed else self.read_clock,
        )
        adapter.update(channels)
        req = _Request(
            keys=adapter.keys,
            untimed_keys=adapter.keys if untimed else [],
            time_ranges=_time_ranges(tr),
            reduction=reduction,
            contiguous=True,
        )
        frame = Frame()
        with self._file.stream(_ENDPOINT, req, accept=_FRAME_CONTENT_TYPE) as body:
            for record in _records(body, self._registry):
                pld = adapter.codec.decode(record)
                scope_alignments(pld.series)
                frame.append(Frame(channels=pld.keys, series=pld.series))
        return adapter.adapt(frame)

    def read_clock(self, clock: channel.Key) -> None:
        """Reads no samples of a clock, to learn whether the caller may read it.

        :raises AccessDenied: If the caller may not read the clock.
        """
        req = _Request(keys=[clock], time_ranges=[TimeRange(0, 0)])
        with self._file.stream(_ENDPOINT, req, accept=_FRAME_CONTENT_TYPE) as body:
            for _ in _records(body, self._registry):
                pass

    def read_csv(
        self,
        tr: TimeRange | Sequence[TimeRange],
        channels: channel.Params,
        *,
        dest: FilePath,
        reduction: StrideReduction | None = None,
    ) -> None:
        """Reads every sample the given channels hold within tr into a CSV file.

        The Core writes the CSV. The header names a ``time`` column, then each channel.
        An index channel has no column of its own: its timestamps are in the ``time``
        column. Each row holds one timestamp, and a cell is empty where its channel has
        no sample at that timestamp. A channel with no index, such as a calculated
        channel, takes the timestamps of its clock, and the read fails when the caller
        may not read that clock. A channel name or a string, JSON, or bytes cell that a
        spreadsheet would run as a formula, such as ``=x`` or ``-flow``, has a ``'`` in
        front of it that the caller must remove. A cell that starts with ``'`` gets one
        more ``'`` when formula text follows its ``'`` characters.

        :param tr: the time range to read, or a sequence of time ranges in any order.
            The CSV has one header, then the rows of every range in time order.
        :param channels: the channels to read, by key or by name.
        :param dest: the path of the CSV file to write. It must end in .csv.
        :param reduction: keeps every factor-th sample of each channel. Defaults to
            keeping every sample.
        """
        self._read_file(tr, channels, dest, reduction)

    def read_tdms(
        self,
        tr: TimeRange | Sequence[TimeRange],
        channels: channel.Params,
        *,
        dest: FilePath,
        reduction: StrideReduction | None = None,
    ) -> None:
        """Reads every sample the given channels hold within tr into an NI TDMS file.

        The Core writes the file. The ``time`` group holds a ``time`` channel with one
        timestamp per row, then the float channels, which hold NaN where they have no
        sample. An index channel has no channel of its own: its timestamps are in the
        ``time`` channel. Every other channel gets a group of its own with its
        timestamps. A channel with no index, such as a calculated channel, takes the
        timestamps of its clock, and the read fails when the caller may not read that
        clock.

        :param tr: the time range to read, or a sequence of time ranges in any order.
            The file holds the samples of every range in time order.
        :param channels: the channels to read, by key or by name.
        :param dest: the path of the TDMS file to write. It must end in .tdms.
        :param reduction: keeps every factor-th sample of each channel. Defaults to
            keeping every sample.
        """
        self._read_file(tr, channels, dest, reduction)

    def _read_file(
        self,
        tr: TimeRange | Sequence[TimeRange],
        channels: channel.Params,
        dest: FilePath,
        reduction: StrideReduction | None,
    ) -> None:
        adapter = ReadFrameAdapter(self._retriever)
        adapter.update(channels)
        req = _Request(
            keys=adapter.keys,
            time_ranges=_time_ranges(tr),
            reduction=reduction,
            timestamps_included=True,
        )
        self._file.download(_ENDPOINT, req, dest=dest)


def _time_ranges(tr: TimeRange | Sequence[TimeRange]) -> list[TimeRange]:
    return [tr] if isinstance(tr, TimeRange) else list(tr)


def _records(body: Iterator[bytes], registry: Registry) -> Iterator[bytes]:
    """Yields the payload of every data record in a frame-encoded read body.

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
            yield payload
            continue
        if size == 0:
            return
        raise registry.decode(
            ExceptionPayload.model_validate_json(payload)
        ) or UnexpectedError(_TRUNCATED)
