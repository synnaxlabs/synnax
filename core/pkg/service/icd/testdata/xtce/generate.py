#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Writes <name>.expected.json for each XTCE fixture: packets and their values, decoded
by space_packet_parser.

Run from this directory with `uv run --with space_packet_parser==6.2.0 python generate.py`.
"""

import json
import pathlib
import struct

import space_packet_parser as spp
from space_packet_parser.common import BoolParameter, StrParameter

# Each packet lists its entries in order, as (name, bits, raw). A raw value of bytes
# is placed as it is; an integer is placed most significant bit first.
PACKETS: dict[str, list[tuple[str, list[tuple[str, int, int | bytes]]]]] = {
    "ccsds": [
        (
            "Housekeeping",
            [
                ("TIME_SEC", 32, 1_700_000_000),
                ("TIME_SUB", 16, 65_535),
                ("HK_MODE", 4, 2),
                ("HK_HEATER", 1, 1),
                ("HK_SPARE", 3, 5),
                ("HK_BUS_V", 12, 3301),
                ("HK_STATUS", 4, 9),
                ("HK_TEMP", 32, struct.pack(">f", 21.5)),
                ("HK_COUNT", 16, -321),
            ],
        ),
        (
            "Housekeeping",
            [
                ("TIME_SEC", 32, 0),
                ("TIME_SUB", 16, 1),
                ("HK_MODE", 4, 1),
                ("HK_HEATER", 1, 0),
                ("HK_SPARE", 3, 0),
                ("HK_BUS_V", 12, 0),
                ("HK_STATUS", 4, 15),
                ("HK_TEMP", 32, struct.pack(">f", -40.25)),
                ("HK_COUNT", 16, 1000),
            ],
        ),
        (
            "Science",
            [
                ("TIME_SEC", 32, 4_294_967_295),
                ("TIME_SUB", 16, 512),
                ("SCI_COUNTS", 32, struct.pack("<I", 0xDEADBEEF)),
                ("SCI_VALUE", 64, struct.pack("<d", -1.2345678e13)),
                ("SCI_DELTA", 16, -32768),
            ],
        ),
    ],
}

APIDS = {"Housekeeping": 100, "Science": 200}


def encode(message: str, entries: list[tuple[str, int, int | bytes]]) -> bytes:
    body_bits = sum(bits for _, bits, _ in entries)
    assert body_bits % 8 == 0
    length = 6 + body_bits // 8
    header = [
        ("VERSION", 3, 0),
        ("TYPE", 1, 0),
        ("SEC_HDR_FLG", 1, 1),
        ("PKT_APID", 11, APIDS[message]),
        ("SEQ_FLGS", 2, 3),
        ("SRC_SEQ_CTR", 14, 1234),
        ("PKT_LEN", 16, length - 7),
    ]
    value = 0
    for _, bits, raw in header + entries:
        if isinstance(raw, bytes):
            raw = int.from_bytes(raw, "big")
        value = (value << bits) | (raw & ((1 << bits) - 1))
    return value.to_bytes(length, "big")


def value_of(v: object) -> float | int:
    # An enumeration decodes to its label and a boolean to a bool, so both compare by
    # their raw values.
    if isinstance(v, (StrParameter, BoolParameter)):
        return int(v.raw_value)
    if isinstance(v, (int, float)):
        return v
    raise TypeError(f"unexpected value {v!r}")


def main() -> None:
    here = pathlib.Path(__file__).parent
    for name, packets in PACKETS.items():
        definition = spp.load_xtce(here / f"{name}.xml")
        out = []
        for message, entries in packets:
            data = encode(message, entries)
            packet = definition.parse_bytes(data)
            for entry, _, raw in entries:
                if isinstance(raw, int):
                    assert packet[entry].raw_value == raw, (entry, packet[entry])
            out.append(
                {
                    "message": message,
                    "data": data.hex(),
                    "values": {k: value_of(v) for k, v in packet.items()},
                }
            )
        path = here / f"{name}.expected.json"
        path.write_text(json.dumps({"packets": out}, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
