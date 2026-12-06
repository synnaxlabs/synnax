#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Runs the shared device simulators of the preview host, until it is stopped. Every
preview's Driver reads from them on the host network, so they run slowly to stay cheap.
"""

import asyncio
import logging

import common
import synnax as sy
from examples.http_sim.server import run_server as run_http
from examples.modbus.server import run_server as run_modbus
from examples.mqtt_sim.server import run_server as run_mqtt
from examples.opcua.sim import run_server as run_opcua


async def main() -> None:
    # Flask logs each request, and every preview polls the HTTP simulator.
    logging.getLogger("werkzeug").setLevel(logging.WARNING)
    rate = 10 * sy.Rate.HZ
    async with asyncio.TaskGroup() as tg:
        tg.create_task(run_opcua(endpoint=common.OPCUA_ENDPOINT, rate=rate))
        tg.create_task(run_modbus(common.BIND, common.MODBUS_PORT, rate=rate))
        tg.create_task(run_mqtt(common.BIND, common.MQTT_PORT, rate_hz=2))
        tg.create_task(asyncio.to_thread(run_http, common.BIND, common.HTTP_PORT))


if __name__ == "__main__":
    asyncio.run(main())
