#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import synnax as sy
from x import payload
from x.strings import random_name


def create_read_entry(
    client: sy.Synnax, framing: sy.icd.Framing | None = None
) -> sy.bus.ReadEntry:
    """Creates an ICD with one message and returns a read entry that binds its field to
    a channel and polls for it."""
    level = sy.icd.UnsignedBinaryField(name="level", start_bit=0, bit_length=8)
    message = sy.icd.Message(
        name="Reading", payload=sy.icd.BinaryPayload(fields=[level])
    )
    ic = client.icds.create(
        sy.ICD(name=random_name(), messages=[message], framing=framing)
    )
    return sy.bus.ReadEntry(
        icd=ic.key,
        messages=[
            sy.icd.ReadMessage(
                message=message.key,
                bindings=[sy.icd.ReadBinding(field=level.key, channel=1234)],
            )
        ],
        poll=sy.bus.Poll(query=b"\x01", rate=sy.Rate(5)),
    )


def create_write_target(
    client: sy.Synnax, framing: sy.icd.Framing | None = None
) -> sy.bus.WriteTarget:
    """Creates an ICD with one message and returns a write target that sends it every
    100ms, with one field bound to a channel and one to a fixed value."""
    valve = sy.icd.UnsignedBinaryField(name="valve", start_bit=0, bit_length=8)
    unit = sy.icd.UnsignedBinaryField(name="unit", start_bit=8, bit_length=8)
    message = sy.icd.Message(
        name="Command", payload=sy.icd.BinaryPayload(fields=[valve, unit])
    )
    ic = client.icds.create(
        sy.ICD(name=random_name(), messages=[message], framing=framing)
    )
    return sy.bus.WriteTarget(
        icd=ic.key,
        message=sy.icd.WriteMessage(
            message=message.key,
            bindings=[
                sy.icd.ChannelWriteBinding(field=valve.key, channel=4321),
                sy.icd.ValueWriteBinding(
                    field=unit.key,
                    value=sy.icd.UnsignedWriteValue(value=payload.Unsigned(1)),
                ),
            ],
        ),
        period=100 * sy.TimeSpan.MILLISECOND,
    )
