#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.can_sim import COOLANT_TEMPERATURE, INTAKE_PRESSURE, CANSim, obd_request

import synnax as sy
from synnax import can
from tests.driver.bus_task import READING
from tests.driver.can_read import CANRead
from tests.driver.task import create_index
from x import payload


class CANPoll(CANRead):
    """Polls the CAN simulator for two OBD-II values on a virtual SocketCAN interface.
    Each request is a message of the ICD with the CAN ID of the requests, and names the
    reply as its answer. Both replies have one CAN ID, and their third byte names the
    value."""

    task_name = "CAN Poll"
    channel_prefix = "can_poll"

    def create_indexes(self) -> list[int]:
        # Each reply holds one of the two values, so each value has its own times.
        return [
            create_index(self.client, f"{self.channel_prefix}_{name}_time").key
            for name in READING
        ]

    def icd(self, name: str) -> sy.ICD:
        parameter = sy.icd.UnsignedBinaryField(name="parameter", start_bit=16)
        fields: list[sy.icd.BinaryField] = [
            parameter,
            sy.icd.UnsignedBinaryField(
                name="temperature",
                start_bit=24,
                offset=-40,
                multiplexor=parameter.key,
                multiplex_values=[COOLANT_TEMPERATURE],
            ),
            sy.icd.UnsignedBinaryField(
                name="pressure",
                start_bit=24,
                multiplexor=parameter.key,
                multiplex_values=[INTAKE_PRESSURE],
            ),
        ]
        reply = sy.icd.Message(
            name="reply",
            payload=sy.icd.BinaryPayload(
                identifier=sy.icd.CANIdentifier(id=CANSim.reply_id), fields=fields
            ),
        )
        requests = [
            sy.icd.Message(
                name=f"request {p:#04x}",
                payload=sy.icd.BinaryPayload(
                    identifier=sy.icd.CANIdentifier(id=CANSim.request_id),
                    fields=[
                        sy.icd.UnsignedBinaryField(
                            name=f"byte {i + 1}",
                            start_bit=i * 8,
                            default=payload.Unsigned(b),
                        )
                        for i, b in enumerate(obd_request(p))
                    ],
                ),
                replies=[reply.key],
            )
            for p in (COOLANT_TEMPERATURE, INTAKE_PRESSURE)
        ]
        return sy.ICD(name=name, messages=[reply, *requests])

    def task(self, *, name: str, entries: list[sy.bus.ReadEntry]) -> can.ReadTask:
        task = super().task(name=name, entries=entries)
        ic = self.client.icds.retrieve(key=entries[0].icd)
        task.config.entries[0].requests = [
            sy.bus.Request(
                key=m.name,
                message=sy.icd.WriteMessage(message=m.key),
                rate=self.SAMPLE_RATE,
            )
            for m in ic.messages
            if m.name.startswith("request")
        ]
        return task
