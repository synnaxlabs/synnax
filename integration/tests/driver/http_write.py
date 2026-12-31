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
from typing import override

from examples.http_sim import MAX_SETPOINT, HTTPSim

import synnax as sy
from framework.utils import create_channel
from synnax import http
from tests.driver.http_task import HTTPWriteTaskCase
from tests.driver.task import StatusWatch, is_running
from x import http as xhttp


def create_endpoint(
    client: sy.Synnax,
    *,
    method: xhttp.Method,
    path: str,
    bindings: list[tuple[sy.icd.JSONField, int]],
    fields: list[sy.icd.JSONField] | None = None,
) -> http.WriteEndpoint:
    """Create an ICD with one JSON request, named after method and path, that holds the
    fields of bindings and fields. Return an endpoint that sends that request.

    :param bindings: Each field that a command channel fills, with the channel.
    :param fields: The other fields of the message. Each sends its default.
    """
    name = f"{method} {path}"
    message = sy.icd.Message(
        name=name,
        payload=sy.icd.JSONPayload(fields=[f for f, _ in bindings] + (fields or [])),
        http=sy.icd.HTTPRequest(method=method, path=path),
    )
    ic = client.icds.create(name=name, messages=[message], rename_if_taken=True)
    return http.WriteEndpoint(
        icd=ic.key,
        message=sy.icd.WriteMessage(
            message=message.key,
            bindings=[
                sy.icd.ChannelWriteBinding(field=f.key, channel=ch)
                for f, ch in bindings
            ],
        ),
    )


class HTTPWriteSetpoint(HTTPWriteTaskCase):
    task_name = "HTTP Write Setpoint"

    @staticmethod
    def create_channels(
        client: sy.Synnax,
    ) -> tuple[list[http.WriteEndpoint], list[int]]:
        cmd_key = create_channel(
            client,
            name="http_setpoint_cmd",
            data_type=sy.DataType.FLOAT64,
        ).key
        endpoint = create_endpoint(
            client,
            method="PUT",
            path="/api/v1/setpoint",
            bindings=[(sy.icd.FloatJSONField(name="value", pointer="/value"), cmd_key)],
        )
        return [endpoint], [cmd_key]


class HTTPWriteRefusedSetpoint(HTTPWriteSetpoint):
    """Verify that a command the server refuses with a 400 shows a warning, does not
    stop the task, and does not keep the next command from the server."""

    task_name = "HTTP Write Refused Setpoint"

    @override
    def run(self) -> None:
        assert self.tsk is not None
        timeout = self.COMMAND_TIMEOUT
        (cmd_key,) = self._channel_keys(self.tsk)
        with (
            StatusWatch(self.client, [self.tsk.key]) as watch,
            self.tsk.run(timeout=timeout),
            self.client.open_writer(
                start=sy.Timestamp.now(),
                channels=[cmd_key],
                name=f"{self.task_name}_test_writer",
            ) as writer,
        ):
            self.log("Testing: Refused command")
            writer.write(["time", cmd_key], [sy.Timestamp.now(), MAX_SETPOINT + 1])
            dropped = watch.wait(
                lambda s: s.message == "Dropped command",
                timeout=timeout,
                expected='"Dropped command"',
            )
            if not is_running(dropped) or "returned 400" not in dropped.description:
                self.fail(f"Expected a running task and a 400, got {dropped}")

            self.log("Testing: Command after the refused command")
            writer.write(["time", cmd_key], [sy.Timestamp.now(), 50.0])
            watch.wait(
                lambda s: (
                    s.variant == "success" and is_running(s) and s.time > dropped.time
                ),
                timeout=timeout,
                expected="a running task with no warning",
            )
            url = f"http://{HTTPSim.host}:{HTTPSim.port}/api/v1/device"
            with urllib.request.urlopen(url, timeout=5) as res:
                setpoint = json.load(res)["setpoint"]
            if setpoint != 50.0:
                self.fail(f"Expected a setpoint of 50, got {setpoint}")


class HTTPWriteControl(HTTPWriteTaskCase):
    task_name = "HTTP Write Control"

    @staticmethod
    def create_channels(
        client: sy.Synnax,
    ) -> tuple[list[http.WriteEndpoint], list[int]]:
        cmd_key = create_channel(
            client,
            name="http_power_cmd",
            data_type=sy.DataType.FLOAT64,
        ).key
        endpoint = create_endpoint(
            client,
            method="POST",
            path="/api/v1/control",
            bindings=[(sy.icd.FloatJSONField(name="power", pointer="/power"), cmd_key)],
            fields=[
                sy.icd.StringJSONField(name="mode", pointer="/mode", default="AUTO")
            ],
        )
        return [endpoint], [cmd_key]
