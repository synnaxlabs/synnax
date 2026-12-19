#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from collections.abc import Sequence

from freighter import UnaryClient
from synnax import channel, telem
from synnax.channel.types_gen import RetrieveRequest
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
from x import filter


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


def _bind(
    path: str,
    binding: server.Read | server.Write,
    replaced: Sequence[server.Read | server.Write],
) -> list[server.Action]:
    """Returns the actions that put binding in the list at path in place of replaced.
    The binding needs a key that no other binding ever had. With a reused key, the Core
    would skip the insert, or a remove from a stale copy would delete a newer binding.
    """
    value = binding.model_dump(mode="json")
    # No entry has an empty key, so the binding goes last.
    insert = server.InsertPayload(path=[path], value=value, after="")
    return [
        *(
            server.remove(server.RemovePayload(path=[path], key=b.key))
            for b in replaced
        ),
        server.insert(insert),
    ]


def write(
    client: UnaryClient,
    key: server.Key,
    reads: Sequence[ReadChannel] = (),
    writes: Sequence[WriteChannel] = (),
) -> None:
    """Binds the channels of a task to their values on the server. A binding replaces
    the binding of the same channel, a read binding of the same value whose channel has
    the same index, and a write binding that sets one of its addresses. A virtual
    channel has no index, so its read replaces no read of another channel. A read
    binding whose channel the caller cannot retrieve stays.

    :raises NotFoundError: If the server or a read channel does not exist.
    :raises ValidationError: If another deploy bound the channel of a binding, or an
        address of a write binding, at the same time.
    """
    servers = server.Client(client=client)
    srv = servers.retrieve(key)
    reads = [r for r in reads if r.channel != 0]
    keys = [r.channel for r in reads]
    retriever = channel.Retriever(client=client)
    indexes = {
        ch.key: ch.key if ch.is_index else ch.index for ch in retriever.retrieve(keys)
    }
    missing = [k for k in keys if k not in indexes]
    if missing:
        raise NotFoundError(f"channels not found matching {json.dumps(missing)}")
    values = {_read_key(_read_location(r)) for r in reads}
    others = [
        b.channel
        for b in srv.reads
        if _read_key(b.location) in values and b.channel not in indexes
    ]
    if others:
        # Keys under "and" filter, so the Core leaves out the channels of other tasks
        # that the caller cannot retrieve instead of denying the request.
        by_key = channel.Where(key=filter.Set[channel.Key](in_=others))
        req = RetrieveRequest(where=channel.Where(and_=[by_key]))
        for ch in retriever.filter(req):
            indexes[ch.key] = ch.key if ch.is_index else ch.index
    actions: list[server.Action] = []
    stored_reads = list(srv.reads)
    for r in reads:
        loc = _read_location(r)
        target = _read_key(loc)
        index = indexes[r.channel]
        if any(b.location == loc and b.channel == r.channel for b in stored_reads):
            continue
        read = server.Read(location=loc, channel=r.channel)
        same_reads = [
            b
            for b in stored_reads
            if b.channel == r.channel
            or (
                index != 0
                and _read_key(b.location) == target
                and indexes.get(b.channel) == index
            )
        ]
        actions += _bind("reads", read, same_reads)
        stored_reads = [b for b in stored_reads if b not in same_reads] + [read]
    stored_writes = list(srv.writes)
    for w in writes:
        if w.channel == 0:
            continue
        wloc = _write_location(w)
        if any(b.location == wloc and b.channel == w.channel for b in stored_writes):
            continue
        new = server.Write(location=wloc, channel=w.channel)
        same_writes = [
            b
            for b in stored_writes
            if b.channel == w.channel or _overlaps(b.location, wloc)
        ]
        actions += _bind("writes", new, same_writes)
        stored_writes = [b for b in stored_writes if b not in same_writes] + [new]
    if actions:
        servers.dispatch(key, actions)
