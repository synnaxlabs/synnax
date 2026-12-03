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


def _whole(data_type: telem.DataType) -> server.WholeValue:
    return server.WholeValue.model_validate({"data_type": str(data_type)})


def _read_location(ch: ReadChannel) -> server.Location:
    a = ch.address
    match ch:
        case CoilReadChannel():
            return server.CoilLocation(address=a)
        case DiscreteInputReadChannel():
            return server.DiscreteInputLocation(address=a)
        case HoldingRegisterReadChannel():
            v = _whole(ch.data_type)
            return server.HoldingRegisterLocation(address=a, value=v)
        case InputRegisterReadChannel():
            v = _whole(ch.data_type)
            return server.InputRegisterLocation(address=a, value=v)
        case HoldingRegisterStringReadChannel():
            s = server.StringValue(length=ch.length)
            return server.HoldingRegisterLocation(address=a, value=s)
        case InputRegisterStringReadChannel():
            s = server.StringValue(length=ch.length)
            return server.InputRegisterLocation(address=a, value=s)
        case HoldingRegisterBitReadChannel():
            b = server.BitValue(bit=ch.bit)
            return server.HoldingRegisterLocation(address=a, value=b)
        case InputRegisterBitReadChannel():
            b = server.BitValue(bit=ch.bit)
            return server.InputRegisterLocation(address=a, value=b)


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


# One write sets each address, so writes of any data type share a slot.
def _write_slot(loc: server.WriteLocation) -> tuple[str, int, int | None]:
    if isinstance(loc, server.HoldingRegisterWriteLocation) and isinstance(
        loc.value, server.BitWriteValue
    ):
        return loc.table, loc.address, loc.value.bit
    return loc.table, loc.address, None


def write(
    client: UnaryClient,
    key: server.Key,
    reads: Sequence[ReadChannel] = (),
    writes: Sequence[WriteChannel] = (),
) -> None:
    """Binds the channels of a task to their values on the server. A binding replaces
    the binding of the same channel and the binding of the same value.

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
        next_reads = [
            b for b in next_reads if b.channel != r.channel and b.location != loc
        ]
        next_reads.append(
            server.Read(location=loc, index=indexes[r.channel], channel=r.channel)
        )
    next_writes = list(srv.writes)
    for w in writes:
        if w.channel == 0:
            continue
        wloc = _write_location(w)
        slot = _write_slot(wloc)
        next_writes = [
            b
            for b in next_writes
            if b.channel != w.channel and _write_slot(b.location) != slot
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
