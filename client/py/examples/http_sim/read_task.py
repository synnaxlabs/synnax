#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This example demonstrates how to read data from a mock HTTP server using
the HTTP driver.

Before running this example:
1. Start the mock HTTP server:
   uv run python examples/http_sim/server.py

2. Connect the HTTP server in Synnax:
   uv run python examples/http_sim/connect_server.py

3. Run this script:
   uv run python examples/http_sim/read_task.py

The mock server exposes GET /api/v1/data returning:
    {"temperature": 23.5, "pressure": 101.3, "humidity": 45.0}
"""

import sys

import numpy as np

import synnax as sy
from synnax import http

client = sy.Synnax()

srv = client.http.servers.retrieve(name="HTTP Server")

# Create an index channel for timestamps
http_time = client.channels.create(
    name="http_time",
    is_index=True,
    data_type=sy.DataType.TIMESTAMP,
    retrieve_if_name_exists=True,
)

# Create data channels
temperature = client.channels.create(
    name="http_temperature",
    index=http_time.key,
    data_type=sy.DataType.FLOAT64,
    retrieve_if_name_exists=True,
)

pressure = client.channels.create(
    name="http_pressure",
    index=http_time.key,
    data_type=sy.DataType.FLOAT64,
    retrieve_if_name_exists=True,
)

humidity = client.channels.create(
    name="http_humidity",
    index=http_time.key,
    data_type=sy.DataType.FLOAT64,
    retrieve_if_name_exists=True,
)

# The ICD holds the request and its reply. The request is a GET with no body, and the
# reply is the JSON document that the server answers with. The read task sends the
# request and binds the fields of the reply to channels.
temperature_field = sy.icd.FloatJSONField(name="Temperature", pointer="/temperature")
pressure_field = sy.icd.FloatJSONField(name="Pressure", pointer="/pressure")
humidity_field = sy.icd.FloatJSONField(name="Humidity", pointer="/humidity")
data = sy.icd.Message(
    name="GET /api/v1/data response",
    payload=sy.icd.JSONPayload(
        fields=[temperature_field, pressure_field, humidity_field]
    ),
)
request = sy.icd.Message(
    name="GET /api/v1/data",
    payload=sy.icd.TextPayload(),
    http=sy.icd.HTTPRequest(method="GET", path="/api/v1/data"),
    replies=[data.key],
)
server = client.icds.create(name="HTTP Server", messages=[request, data])

tsk = http.ReadTask(
    name="HTTP Py - Read Task",
    device=srv.key,
    rate=1,  # Poll at 1 Hz
    endpoints=[
        http.ReadEndpoint(
            icd=server.key,
            request=sy.icd.WriteMessage(message=request.key),
            messages=[
                sy.icd.ReadMessage(
                    message=data.key,
                    bindings=[
                        sy.icd.ReadBinding(
                            field=temperature_field.key, channel=temperature.key
                        ),
                        sy.icd.ReadBinding(
                            field=pressure_field.key, channel=pressure.key
                        ),
                        sy.icd.ReadBinding(
                            field=humidity_field.key, channel=humidity.key
                        ),
                    ],
                ),
            ],
        ),
    ],
)

# Configure the task with Synnax
try:
    client.tasks.configure(tsk)
    print("✓ Task configured successfully")
except Exception as e:
    print(f"✗ Task configuration failed: {e}")
    sys.exit(1)

print("=" * 70)
print("Starting HTTP Read Task")
print("=" * 70)
print("Polling GET /api/v1/data at 1 Hz...")
print("Running continuously - Press Ctrl+C to stop\n")

print(f"{'Sample':<10} {'Temp (°C)':>12} {'Pressure (kPa)':>16} {'Humidity (%)':>14}")
print("-" * 70)

sample_count = 0
try:
    print("\033[?25l", end="", flush=True)

    with (
        tsk.run(),
        client.open_streamer(
            ["http_temperature", "http_pressure", "http_humidity"]
        ) as streamer,
    ):
        while True:
            frame = streamer.read()
            if "http_temperature" in frame:
                temp = frame["http_temperature"].as_(np.float64)[-1]
                pres = frame["http_pressure"].as_(np.float64)[-1]
                hum = frame["http_humidity"].as_(np.float64)[-1]
                sample_count += 1
                print(
                    f"{sample_count:<10} {temp:>12.2f} {pres:>16.2f} {hum:>14.2f}",
                    end="\r",
                    flush=True,
                )

except KeyboardInterrupt:
    print("\n" + "-" * 70)
    print("✓ Read task stopped by user")
    print(f"\nCollected {sample_count} samples")
    print("=" * 70)
finally:
    print("\033[?25h", end="", flush=True)
