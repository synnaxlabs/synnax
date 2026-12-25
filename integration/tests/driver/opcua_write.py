#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from examples.opcua import OPCUATLSAuthSim, OPCUATLSSim

import synnax as sy
from tests.driver.opcua_task import (
    OPCUASecuredWriteTaskCase,
    OPCUAWriteTaskCase,
    write_channels,
)


class OPCUAWriteFloat(OPCUAWriteTaskCase):
    task_name = "OPCUA Write Float"

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.WriteChannel]:
        return write_channels(client, "opcua_cmd")


class OPCUATLSWriteFloat(OPCUASecuredWriteTaskCase):
    task_name = "OPCUA TLS Write Float"
    sim_classes = [OPCUATLSSim]

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.WriteChannel]:
        return write_channels(client, "opcua_encrypted_cmd")


class OPCUATLSAuthWriteFloat(OPCUASecuredWriteTaskCase):
    task_name = "OPCUA TLS Auth Write Float"
    sim_classes = [OPCUATLSAuthSim]

    @staticmethod
    def create_channels(client: sy.Synnax) -> list[sy.opcua.WriteChannel]:
        return write_channels(client, "enc_userpass_cmd")
