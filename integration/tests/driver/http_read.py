#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import urllib.request

from examples.http_sim import STATS_PATH, HTTPSlowSim

import synnax as sy
from framework.utils import create_channel
from synnax import http
from tests.driver.http_task import (
    HTTPReadTaskCase,
    create_read_endpoint,
    read_channel_keys,
)
from tests.driver.task import assert_streamed_values, create_states
from x import payload


class HTTPReadFloat(HTTPReadTaskCase):
    task_name = "HTTP Read Float"

    @staticmethod
    def create_channels(
        client: sy.Synnax,
    ) -> tuple[list[http.ReadEndpoint], list[int]]:
        temp_key = create_channel(
            client,
            name="http_temperature",
            data_type=sy.DataType.FLOAT64,
        ).key
        pressure_key = create_channel(
            client,
            name="http_pressure",
            data_type=sy.DataType.FLOAT64,
        ).key
        endpoints = [
            create_read_endpoint(
                client,
                path="/api/v1/data",
                bindings=[
                    (
                        sy.icd.FloatJSONField(
                            name="temperature", pointer="/temperature"
                        ),
                        temp_key,
                    ),
                    (
                        sy.icd.FloatJSONField(name="pressure", pointer="/pressure"),
                        pressure_key,
                    ),
                ],
            ),
        ]
        return endpoints, [temp_key, pressure_key]


class HTTPReadMultipleEndpoints(HTTPReadTaskCase):
    task_name = "HTTP Read Multiple Endpoints"

    @staticmethod
    def create_channels(
        client: sy.Synnax,
    ) -> tuple[list[http.ReadEndpoint], list[int]]:
        temp_key = create_channel(
            client,
            name="http_data_temperature",
            data_type=sy.DataType.FLOAT64,
        ).key
        sensor_key = create_channel(
            client,
            name="http_metrics_sensor_0",
            data_type=sy.DataType.FLOAT64,
        ).key
        endpoints = [
            create_read_endpoint(
                client,
                path="/api/v1/data",
                bindings=[
                    (
                        sy.icd.FloatJSONField(
                            name="temperature", pointer="/temperature"
                        ),
                        temp_key,
                    )
                ],
            ),
            create_read_endpoint(
                client,
                path="/api/v1/metrics",
                bindings=[
                    (
                        sy.icd.FloatJSONField(
                            name="sensor_0", pointer="/sensors/sensor_0"
                        ),
                        sensor_key,
                    )
                ],
            ),
        ]
        return endpoints, [temp_key, sensor_key]


class HTTPReadParameters(HTTPReadTaskCase):
    """Sends requests whose parameters or body change what the simulator answers, and
    checks each answer.

    The first request fills its path from a path parameter and sends the default of a
    query parameter, so the simulator scales the temperature to 20. The second sends one
    query parameter with the endpoint's value and one with its default, so the simulator
    counts 2. The third sends the default of a header parameter, so the simulator
    authenticates the API key. The fourth sends a QUERY request with a body, which the
    simulator echoes.
    """

    task_name = "HTTP Read Parameters"
    # The value of the channel of each endpoint, in the order of the endpoints.
    EXPECTED = [20.0, 2.0, 1.0, 3.0]

    def run(self) -> None:
        self.test_task_exists()
        self.test_start_and_stop()
        self.test_requests_reach_the_server()

    def test_requests_reach_the_server(self) -> None:
        """The simulator answers each request with the value that its parameters or its
        body select."""
        assert self.tsk is not None
        self.log("Testing: Requests reach the server")
        keys = read_channel_keys(self.tsk)
        with self.client.open_streamer(keys) as streamer, self.tsk.run():
            assert_streamed_values(
                self.client,
                streamer,
                expected=dict(zip(keys, self.EXPECTED, strict=True)),
                task_name=self.task_name,
            )

    @staticmethod
    def create_channels(
        client: sy.Synnax,
    ) -> tuple[list[http.ReadEndpoint], list[int]]:
        f64, i64, u8 = sy.DataType.FLOAT64, sy.DataType.INT64, sy.DataType.UINT8
        temp_key = create_channel(
            client, name="http_parameters_temperature", data_type=f64
        ).key
        count_key = create_channel(
            client, name="http_parameters_count", data_type=i64
        ).key
        auth_key = create_channel(client, name="http_parameters_auth", data_type=u8).key
        echo_key = create_channel(
            client, name="http_parameters_echo", data_type=f64
        ).key
        endpoints = [
            create_read_endpoint(
                client,
                path="/api/v1/{resource}",
                bindings=[
                    (
                        sy.icd.FloatJSONField(
                            name="temperature", pointer="/temperature"
                        ),
                        temp_key,
                    )
                ],
                parameters=[
                    (sy.icd.HTTPParameter(name="resource", location="path"), "data"),
                    (
                        sy.icd.HTTPParameter(
                            name="scale", location="query", default="0"
                        ),
                        None,
                    ),
                ],
            ),
            create_read_endpoint(
                client,
                path="/api/v1/query",
                bindings=[
                    (sy.icd.IntegerJSONField(name="count", pointer="/count"), count_key)
                ],
                parameters=[
                    (sy.icd.HTTPParameter(name="a", location="query"), "1"),
                    (
                        sy.icd.HTTPParameter(name="b", location="query", default="2"),
                        None,
                    ),
                ],
            ),
            create_read_endpoint(
                client,
                path="/auth/api-key",
                bindings=[
                    (
                        sy.icd.UnsignedJSONField(
                            name="auth",
                            pointer="/auth",
                            states=create_states(
                                client, "http_parameters_auth", ["none", "api_key"]
                            ),
                        ),
                        auth_key,
                    )
                ],
                parameters=[
                    (
                        sy.icd.HTTPParameter(
                            name="X-API-Key", location="header", default="sim-key"
                        ),
                        None,
                    ),
                ],
            ),
            create_read_endpoint(
                client,
                method="QUERY",
                path="/api/v1/echo",
                bindings=[
                    (
                        sy.icd.FloatJSONField(name="echo", pointer="/echo/value"),
                        echo_key,
                    )
                ],
                body=sy.icd.JSONPayload(
                    fields=[
                        sy.icd.FloatJSONField(
                            name="value", pointer="/value", default=payload.Float(3.0)
                        )
                    ]
                ),
            ),
        ]
        return endpoints, [temp_key, count_key, auth_key, echo_key]


class HTTPReadCappedFanOut(HTTPReadTaskCase):
    """Polls more endpoints than the device allows in flight at once.

    The slow sim sleeps on every request, so the cap is visible in the peak in-flight
    count the server reports.
    """

    task_name = "HTTP Read Capped Fan Out"
    sim_classes = [HTTPSlowSim]
    TASK_DURATION = 1 * sy.TimeSpan.SECOND
    # Seven endpoints against a cap of 3 leaves a short last round.
    POINTERS = [
        ("/api/v1/data", "/temperature"),
        ("/api/v1/data", "/pressure"),
        ("/api/v1/metrics", "/sensors/sensor_0"),
        ("/api/v1/metrics", "/sensors/sensor_1"),
        ("/api/v1/status", "/uptime"),
        ("/health/detailed", "/uptime_seconds"),
        ("/api/v1/device", "/temperature"),
    ]

    def run(self) -> None:
        self.test_task_exists()
        self.test_start_and_stop()
        self.test_peak_in_flight()

    def test_peak_in_flight(self) -> None:
        """The server never saw more requests at once than the device allows."""
        self.log("Testing: Peak in-flight requests")
        url = f"http://{HTTPSlowSim.host}:{HTTPSlowSim.port}{STATS_PATH}"
        with urllib.request.urlopen(url, timeout=5) as res:
            peak = json.load(res)["peak_in_flight"]
        cap = HTTPSlowSim.max_concurrent_requests
        self.log(f"Peak in-flight {peak}, cap {cap}")
        if peak != cap:
            self.fail(f"Expected a peak of {cap} requests in flight, got {peak}")

    @staticmethod
    def create_channels(
        client: sy.Synnax,
    ) -> tuple[list[http.ReadEndpoint], list[int]]:
        endpoints = []
        keys = []
        for i, (path, pointer) in enumerate(HTTPReadCappedFanOut.POINTERS):
            key = create_channel(
                client,
                name=f"http_capped_{i}",
                data_type=sy.DataType.FLOAT64,
            ).key
            keys.append(key)
            endpoints.append(
                create_read_endpoint(
                    client,
                    path=path,
                    bindings=[
                        (
                            sy.icd.FloatJSONField(
                                name=pointer.rsplit("/", 1)[-1], pointer=pointer
                            ),
                            key,
                        )
                    ],
                )
            )
        return endpoints, keys
