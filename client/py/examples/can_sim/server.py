#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A CAN device on a Linux SocketCAN interface that sends a reading frame at its rate,
answers OBD-II requests, and records the other frames that it receives."""

import asyncio
import contextlib
import math
import os
import socket
import struct
import sys
import tempfile
import time
from pathlib import Path
from typing import override

import synnax as sy
from examples.simulators.device_sim import DeviceSim
from synnax import can

FRAME = struct.Struct("=IB3x8s")
"""The layout of a classic Linux can_frame: the identifier, the data length, three
bytes of padding, and eight bytes of data."""
IFF_UP = 0x1
"""The flag of /sys/class/net/<interface>/flags that is set while the interface is
up."""
EXTENDED_FLAG = 0x80000000
"""The bit of the identifier word of a frame that marks an extended identifier."""
REMOTE_FLAG = 0x40000000
"""The bit of the identifier word of a frame that marks a remote frame."""
STANDARD_MASK = 0x7FF
"""The bits of a standard identifier."""
EXTENDED_MASK = 0x1FFFFFFF
"""The bits of an extended identifier."""


def reading(i: int, rate: float) -> bytes:
    """Return the data of reading frame i at rate: a temperature and a pressure in
    hundredths, each a little-endian 16-bit unsigned integer."""
    t = i / rate
    temperature = round((20 + 5 * math.sin(t)) * 100)
    pressure = round((100 + 2 * math.cos(t)) * 100)
    return struct.pack("<HH", temperature, pressure)


COOLANT_TEMPERATURE = 0x05
"""The OBD-II parameter of the coolant temperature: one byte in degrees Celsius, less
40."""
INTAKE_PRESSURE = 0x0B
"""The OBD-II parameter of the intake manifold pressure: one byte in kilopascals."""


def obd_request(parameter: int) -> bytes:
    """Return the data of the OBD-II request for the current value of parameter: the
    count of the bytes that follow, mode 1, the parameter, and zeros up to 8 bytes."""
    return bytes([2, 1, parameter, 0, 0, 0, 0, 0])


def answer(request: bytes, t: float) -> bytes | None:
    """Return the data of the reply to the OBD-II request at t seconds, or None when the
    device does not answer it. A device ignores a request of fewer than 8 bytes."""
    values = {
        COOLANT_TEMPERATURE: round(20 + 5 * math.sin(t)) + 40,
        INTAKE_PRESSURE: round(100 + 2 * math.cos(t)),
    }
    for parameter, value in values.items():
        if request == obd_request(parameter):
            return bytes([3, 0x41, parameter, value, 0, 0, 0, 0])
    return None


def record(frame: bytes) -> bytes:
    """Return the line of a received frame: the hexadecimal identifier, "#", and the
    data in hexadecimal, such as b"321#00004841\\n"."""
    word, length, data = FRAME.unpack(frame)
    mask = EXTENDED_MASK if word & EXTENDED_FLAG else STANDARD_MASK
    return f"{word & mask:x}#{data[:length].hex()}\n".encode()


def bind(interface: str, *receive: int) -> socket.socket:
    """Return a raw CAN socket on interface that reads only the frames with the
    standard identifiers receive.

    :raises RuntimeError: If the host is not Linux, which alone has SocketCAN.
    """
    if sys.platform == "linux":
        sock = socket.socket(socket.AF_CAN, socket.SOCK_RAW, socket.CAN_RAW)
        mask = STANDARD_MASK | EXTENDED_FLAG | REMOTE_FLAG
        sock.setsockopt(
            socket.SOL_CAN_RAW,
            socket.CAN_RAW_FILTER,
            b"".join(struct.pack("=II", i, mask) for i in receive),
        )
        sock.bind((interface,))
        return sock
    raise RuntimeError("the CAN simulator needs the SocketCAN of Linux")


async def run_server(
    interface: str,
    *,
    send: int,
    receive: int,
    request: int,
    reply: int,
    rate: float,
    received: str,
) -> None:
    """Send reading frames with the standard identifier send at rate on interface,
    answer each frame with the standard identifier request with one that has the
    identifier reply, and write a line for each frame with the standard identifier
    receive to the file at received. The file exists once the socket is bound. A frame
    that the interface has no room for is dropped."""
    sock = bind(interface, receive, request)
    sock.setblocking(False)
    out = os.open(received, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    start = time.monotonic()

    def transmit(identifier: int, data: bytes) -> None:
        with contextlib.suppress(BlockingIOError):
            sock.send(FRAME.pack(identifier, len(data), data))

    def on_frames() -> None:
        with contextlib.suppress(BlockingIOError):
            while True:
                frame = sock.recv(FRAME.size)
                word, length, data = FRAME.unpack(frame)
                if word != request:
                    os.write(out, record(frame))
                    continue
                answered = answer(data[:length], time.monotonic() - start)
                if answered is not None:
                    transmit(reply, answered)

    asyncio.get_running_loop().add_reader(sock, on_frames)
    i = 0
    while True:
        transmit(send, reading(i, rate))
        i += 1
        await asyncio.sleep(max(0.0, start + i / rate - time.monotonic()))


class CANSim(DeviceSim):
    """A CAN device on interface that sends the reading frame with the identifier
    read_id at its rate, answers the OBD-II requests with the identifier request_id with
    the identifier reply_id, and records the frames with the identifier write_id."""

    description = "CAN device simulator"
    interface = "vcan0"
    read_id = 0x123
    write_id = 0x321
    request_id = 0x7DF
    reply_id = 0x7E8
    received_path = os.path.join(tempfile.gettempdir(), "synnax-can-sim.rx")
    device_name = "CAN Sim Device"

    @staticmethod
    def available() -> bool:
        """Return true when the host is Linux and has interface, up."""
        if sys.platform == "linux":
            flags = Path(f"/sys/class/net/{CANSim.interface}/flags")
            try:
                return bool(int(flags.read_text(encoding="utf-8"), 16) & IFF_UP)
            except FileNotFoundError:
                return False
        else:
            return False

    @override
    async def _run_server(self) -> None:
        await run_server(
            self.interface,
            send=self.read_id,
            receive=self.write_id,
            request=self.request_id,
            reply=self.reply_id,
            rate=float(self.rate),
            received=self.received_path,
        )

    @staticmethod
    def received() -> list[str]:
        """Return the lines of the frames that the client has sent, oldest first. A
        line that has no newline yet is left out."""
        return Path(CANSim.received_path).read_bytes().decode().split("\n")[:-1]

    @override
    def _require_port_free(self) -> None:
        if not self.available():
            raise RuntimeError(f"{self.interface} is missing or down on this host")
        # A file that a killed simulator left would pass the ready check at once.
        with contextlib.suppress(FileNotFoundError):
            os.unlink(self.received_path)

    @override
    def _wait_for_ready(self) -> None:
        """Poll until the server has bound its socket and made the file of received
        frames."""
        assert self.process is not None, "start() must run before _wait_for_ready()"
        timer = sy.Timer()
        while timer.elapsed() < self.startup_timeout:
            if not self.process.is_alive():
                raise RuntimeError(
                    f"Server process died during startup "
                    f"(exit code: {self.process.exitcode})"
                )
            if os.path.exists(self.received_path):
                return
            sy.sleep(0.1)
        raise RuntimeError(
            f"CAN simulator not on {self.interface} after {self.startup_timeout}"
        )

    @override
    def _wait_for_port_closed(self, timeout: sy.TimeSpan) -> None:
        """Remove the file of received frames. The socket closes with the process."""
        with contextlib.suppress(FileNotFoundError):
            os.unlink(self.received_path)

    @staticmethod
    def create_bus(client: sy.Synnax, rack_key: int) -> can.bus.Bus:
        """Returns the CAN bus of the sim on a rack."""
        return can.bus.Bus(
            rack=rack_key,
            name=CANSim.device_name,
            adapter=can.bus.SocketcanAdapter(interface=CANSim.interface),
        )
