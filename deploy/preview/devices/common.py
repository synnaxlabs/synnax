#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Addresses of the shared simulators. The preview host starts their container with
the network alias HOST."""

HOST = "preview-sim"
BIND = "0.0.0.0"
OPCUA_PORT = 4841
MODBUS_PORT = 5020
HTTP_PORT = 8081
MQTT_PORT = 1884
# The OPC UA server binds to the host of its endpoint, and clients connect to it.
OPCUA_ENDPOINT = f"opc.tcp://{HOST}:{OPCUA_PORT}/freeopcua/server/"
