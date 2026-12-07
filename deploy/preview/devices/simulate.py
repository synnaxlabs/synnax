#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Runs the device simulators of the preview host until one fails. Every preview's
Driver reads from them on the host network, so they run slowly to stay cheap.

Usage: simulate.py <host>
"""

import asyncio
import logging
import os
import sys
import threading
import traceback
from collections.abc import Coroutine
from typing import Any

import common
import synnax as sy
from examples.http_sim.server import run_server as run_http
from examples.modbus.server import run_server as run_modbus
from examples.mqtt_sim.server import run_server as run_mqtt
from examples.opcua.sim import run_server as run_opcua

STARTUP_SECONDS = 60
CHECK_SECONDS = 10


async def watch(host: str) -> None:
    """Raises when a simulator port stops accepting connections for three checks in a
    row, so the process ends and Docker restarts it. Some simulators log a failure and
    keep running, so only the ports show it."""
    await asyncio.sleep(STARTUP_SECONDS)
    misses = 0
    while True:
        closed = [p for p in common.PORTS if not await listening(host, p)]
        misses = misses + 1 if closed else 0
        if misses >= 3:
            raise RuntimeError(f"no simulator listens on ports {closed}")
        await asyncio.sleep(CHECK_SECONDS)


async def listening(host: str, port: int) -> bool:
    try:
        _, writer = await asyncio.wait_for(asyncio.open_connection(host, port), 1)
    except OSError:
        return False
    writer.close()
    await writer.wait_closed()
    return True


async def fatal(coro: Coroutine[Any, Any, None]) -> None:
    """Runs a simulator, and ends the process when it ends. A cancelled task group
    cannot stop the Modbus simulator, so the process exits at once and Docker restarts
    it."""
    try:
        await coro
        print("a simulator stopped", file=sys.stderr)
    except Exception:
        traceback.print_exc()
    finally:
        sys.stderr.flush()
        os._exit(1)


async def main(host: str) -> None:
    # Flask logs each request, and every preview polls the HTTP simulator.
    logging.getLogger("werkzeug").setLevel(logging.WARNING)
    # Flask never returns, so it runs in a daemon thread, and the watch sees if it
    # stops.
    threading.Thread(
        target=run_http, args=(common.BIND, common.HTTP_PORT), daemon=True
    ).start()
    rate = 10 * sy.Rate.HZ
    await asyncio.gather(
        fatal(run_opcua(endpoint=common.opcua_endpoint(host), rate=rate)),
        fatal(run_modbus(common.BIND, common.MODBUS_PORT, rate=rate)),
        fatal(run_mqtt(common.BIND, common.MQTT_PORT, rate_hz=2)),
        fatal(watch(host)),
    )


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("usage: simulate.py <host>")
    asyncio.run(main(sys.argv[1]))
