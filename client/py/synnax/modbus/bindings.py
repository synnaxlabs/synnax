#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence

from pydantic import JsonValue

from freighter import UnaryClient
from synnax import channel, telem
from synnax.exceptions import NotFoundError
from synnax.modbus import server
from synnax.modbus.types_gen import (
    CoilReadChannel,
    CoilWriteChannel,
    DiscreteInputReadChannel,
    HoldingRegisterBitReadChannel,
    HoldingRegisterBitWriteChannel,
    HoldingRegisterReadChannel,
    HoldingRegisterStringReadChannel,
    HoldingRegisterWriteChannel,
    InputRegisterBitReadChannel,
    InputRegisterReadChannel,
    InputRegisterStringReadChannel,
    ReadChannel,
    WriteChannel,
)


def _whole(
    ch: HoldingRegisterReadChannel | InputRegisterReadChannel,
) -> server.WholeValue:
    return server.WholeValue.model_validate(
        {
            "data_type": str(ch.data_type),
            "bytes_swapped": ch.bytes_swapped,
            "words_swapped": ch.words_swapped,
        }
    )


def _read_location(ch: ReadChannel) -> server.Location:
    a = ch.address
    match ch:
        case CoilReadChannel():
            return server.CoilLocation(address=a)
        case DiscreteInputReadChannel():
            return server.DiscreteInputLocation(address=a)
        case HoldingRegisterReadChannel():
            v = _whole(ch)
            return server.HoldingRegisterLocation(address=a, value=v)
        case InputRegisterReadChannel():
            v = _whole(ch)
            return server.InputRegisterLocation(address=a, value=v)
        case HoldingRegisterStringReadChannel():
            s = server.StringValue(length=ch.length, bytes_swapped=ch.bytes_swapped)
            return server.HoldingRegisterLocation(address=a, value=s)
        case InputRegisterStringReadChannel():
            s = server.StringValue(length=ch.length, bytes_swapped=ch.bytes_swapped)
            return server.InputRegisterLocation(address=a, value=s)
        case HoldingRegisterBitReadChannel():
            b = server.BitValue(bit=ch.bit)
            return server.HoldingRegisterLocation(address=a, value=b)
        case InputRegisterBitReadChannel():
            b = server.BitValue(bit=ch.bit)
            return server.InputRegisterLocation(address=a, value=b)


def _read_key(loc: server.Location) -> tuple[object, ...]:
    """Returns the value that a read of loc reads, without the swap overrides, as the
    Core compares reads."""
    if isinstance(loc, (server.CoilLocation, server.DiscreteInputLocation)):
        return (loc.table, loc.address)
    v = loc.value
    if isinstance(v, server.WholeValue):
        return (loc.table, loc.address, v.type, v.data_type)
    if isinstance(v, server.BitValue):
        return (loc.table, loc.address, v.type, v.bit)
    return (loc.table, loc.address, v.type, v.length)


def _write_location(ch: WriteChannel) -> server.WriteLocation:
    a = ch.address
    match ch:
        case CoilWriteChannel():
            return server.CoilWriteLocation(address=a)
        case HoldingRegisterWriteChannel():
            v = server.WholeWriteValue.model_validate({"data_type": str(ch.data_type)})
            return server.HoldingRegisterWriteLocation(address=a, value=v)
        case HoldingRegisterBitWriteChannel():
            b = server.BitWriteValue(bit=ch.bit)
            return server.HoldingRegisterWriteLocation(address=a, value=b)


# The addresses that a write sets, each with the bit it sets, or None for the whole
# address.
def _write_cells(loc: server.WriteLocation) -> dict[tuple[str, int], int | None]:
    if not isinstance(loc, server.HoldingRegisterWriteLocation):
        return {(loc.table, loc.address): None}
    if isinstance(loc.value, server.BitWriteValue):
        return {(loc.table, loc.address): loc.value.bit}
    count = max(1, int(telem.DataType(loc.value.data_type).density) // 2)
    return {(loc.table, loc.address + i): None for i in range(count)}


# Mirrors the Core, which refuses two writes that set the same address, unless each
# sets a different bit of it.
def _overlaps(a: server.WriteLocation, b: server.WriteLocation) -> bool:
    cells = _write_cells(b)
    for cell, bit in _write_cells(a).items():
        if cell not in cells:
            continue
        other = cells[cell]
        if bit is None or other is None or bit == other:
            return True
    return False


def write(
    client: UnaryClient,
    key: server.Key,
    reads: Sequence[ReadChannel] = (),
    writes: Sequence[WriteChannel] = (),
) -> None:
    """Binds the channels of a task to their values on the server. A binding replaces
    the binding of the same channel, a read binding of the same value and index, and a
    write binding that sets one of its addresses.

    :raises NotFoundError: If the server or a read channel does not exist.
    :raises ValidationError: If a binding overlaps another value on the server.
    """
    servers = server.Client(client=client)
    srv = servers.retrieve(key)
    reads = [r for r in reads if r.channel != 0]
    keys = [r.channel for r in reads]
    payloads = channel.Retriever(client=client).retrieve(keys) if keys else []
    indexes = {ch.key: ch.key if ch.is_index else ch.index for ch in payloads}
    missing = [k for k in keys if k not in indexes]
    if missing:
        raise NotFoundError(f"channels {missing} not found")
    next_reads = list(srv.reads)
    for r in reads:
        loc = _read_location(r)
        target = _read_key(loc)
        index = indexes[r.channel]
        read = server.Read(location=loc, index=index, channel=r.channel)
        if read in next_reads:
            continue
        next_reads = [
            b
            for b in next_reads
            if b.channel != r.channel
            and (_read_key(b.location) != target or b.index != index)
        ]
        next_reads.append(read)
    next_writes = list(srv.writes)
    for w in writes:
        if w.channel == 0:
            continue
        wloc = _write_location(w)
        next_writes = [
            b
            for b in next_writes
            if b.channel != w.channel and not _overlaps(b.location, wloc)
        ]
        next_writes.append(server.Write(location=wloc, channel=w.channel))
    actions: list[server.Action] = []
    if next_reads != srv.reads:
        value: list[JsonValue] = [b.model_dump(mode="json") for b in next_reads]
        actions.append(server.set(server.SetPayload(path=["reads"], value=value)))
    if next_writes != srv.writes:
        value = [b.model_dump(mode="json") for b in next_writes]
        actions.append(server.set(server.SetPayload(path=["writes"], value=value)))
    if actions:
        servers.dispatch(key, actions)
