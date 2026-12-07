#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Ports of the simulators. The preview host names each simulator container, and the
container name is its host on the preview network."""

BIND = "0.0.0.0"
OPCUA_PORT = 4841
MODBUS_PORT = 5020
HTTP_PORT = 8081
MQTT_PORT = 1884
PORTS = (OPCUA_PORT, MODBUS_PORT, HTTP_PORT, MQTT_PORT)


def opcua_endpoint(host: str) -> str:
    """Returns the endpoint of the OPC UA simulator. The server binds to its host, and
    clients connect to it."""
    return f"opc.tcp://{host}:{OPCUA_PORT}/freeopcua/server/"
