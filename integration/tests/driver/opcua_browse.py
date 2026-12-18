#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""OPC UA browse integration tests.

Each test browses the simulator through ``client.opcua.servers.browse``, which runs a
browse command on the scan task of the Driver.
"""

from examples.opcua import OPCUASim

import synnax as sy
from tests.driver.simulator_case import SimulatorCase

TIMEOUT = 15 * sy.TimeSpan.SECOND


class OPCUABrowse(SimulatorCase):
    """Verify that the Python client browses the nodes of an OPC UA server.

    Tests (run sequentially):
        1. Root - the Objects folder holds MyObject.
        2. Children - MyObject holds the simulator variables with their data types.
        3. By key - a browse by server key gives the same nodes as by server.
        4. Bad node ID - the browse raises an error with the reason of the Driver.
        5. Variables - a search under MyObject finds the simulator variables with
           their paths.
    """

    sim_classes = [OPCUASim]

    def setup(self) -> None:
        super().setup()
        self.server = self.client.opcua.servers.retrieve(name=self.device_name)

    def run(self) -> None:
        my_object = self.test_root()
        self.test_children(my_object)
        self.test_by_key(my_object)
        self.test_bad_node_id()
        self.test_variables(my_object)

    def test_root(self) -> sy.opcua.server.Node:
        self.log("Testing: Browse the root")
        result = self.client.opcua.servers.browse(self.server, timeout=TIMEOUT)
        found = [n for n in result.nodes if n.name == "MyObject"]
        assert len(found) == 1, [n.name for n in result.nodes]
        assert found[0].node_class == "Object"
        assert found[0].data_type is None
        return found[0]

    def test_children(self, my_object: sy.opcua.server.Node) -> None:
        self.log("Testing: Browse the children of MyObject")
        result = self.client.opcua.servers.browse(
            self.server, node_id=my_object.node_id, timeout=TIMEOUT
        )
        nodes = {n.name: n for n in result.nodes}
        assert set(OPCUASim.channel_names) <= set(nodes), sorted(nodes)
        assert not result.truncated
        assert nodes["my_float_0"].data_type == sy.DataType.FLOAT32
        assert not nodes["my_float_0"].is_array
        assert nodes["my_bool_0"].data_type == sy.DataType.BOOLEAN
        assert nodes["my_array_0"].is_array

    def test_by_key(self, my_object: sy.opcua.server.Node) -> None:
        self.log("Testing: Browse by server key")
        by_server = self.client.opcua.servers.browse(
            self.server, node_id=my_object.node_id, timeout=TIMEOUT
        )
        by_key = self.client.opcua.servers.browse(
            self.server.key, node_id=my_object.node_id, timeout=TIMEOUT
        )
        assert by_key.nodes == by_server.nodes

    def test_bad_node_id(self) -> None:
        self.log("Testing: Browse a node ID the server does not have")
        try:
            self.client.opcua.servers.browse(
                self.server, node_id="ns=2;s=Missing", timeout=TIMEOUT
            )
        except RuntimeError as e:
            assert str(e).startswith("Failed to browse nodes"), e
            return
        raise AssertionError("browse of a missing node did not raise")

    def test_variables(self, my_object: sy.opcua.server.Node) -> None:
        self.log("Testing: Find the variables under MyObject")
        result = self.client.opcua.servers.browse_variables(
            self.server, node_id=my_object.node_id, timeout=TIMEOUT
        )
        variables = {v.name: v for v in result.variables}
        assert set(OPCUASim.channel_names) <= set(variables), sorted(variables)
        assert not result.truncated
        assert result.skipped == [], result.skipped
        assert all(v.node_class == "Variable" for v in result.variables)
        assert variables["my_float_0"].path == ["my_float_0"]
        assert variables["my_float_0"].data_type == sy.DataType.FLOAT32
        assert variables["my_array_0"].is_array
