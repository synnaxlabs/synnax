// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	modbusserver "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	opcuaserver "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	tcpserver "github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	websocketserver "github.com/synnaxlabs/synnax/pkg/service/websocket/server"
)

type validated interface{ Validate() error }

var _ = DescribeTable("Should refuse a device name with a space at an end", func(
	device func(name string) validated,
) {
	refusal := ContainSubstring("name: Name must contain text")
	Expect(device("Tank ").Validate()).To(MatchError(refusal))
	Expect(device(" Tank").Validate()).To(MatchError(refusal))
	// Other required fields are empty, so only the text of the error counts.
	Expect(fmt.Sprint(device("Tank  1").Validate())).ToNot(refusal)
},
	Entry("a CAN bus", func(name string) validated {
		return bus.Bus{Name: name}
	}),
	Entry("an EtherCAT master", func(name string) validated {
		return master.Master{Name: name}
	}),
	Entry("an EtherCAT slave", func(name string) validated {
		return slave.Slave{Name: name}
	}),
	Entry("an HTTP server", func(name string) validated {
		return httpserver.Server{Name: name}
	}),
	Entry("a Kafka cluster", func(name string) validated {
		return cluster.Cluster{Name: name}
	}),
	Entry("a LabJack device", func(name string) validated {
		return labjackdevice.Device{Name: name}
	}),
	Entry("a Logix controller", func(name string) validated {
		return controller.Controller{Name: name}
	}),
	Entry("a Modbus server", func(name string) validated {
		return modbusserver.Server{Name: name}
	}),
	Entry("an MQTT broker", func(name string) validated {
		return broker.Broker{Name: name}
	}),
	Entry("an OPC UA server", func(name string) validated {
		return opcuaserver.Server{Name: name}
	}),
	Entry("an RTSP camera", func(name string) validated {
		return camera.Camera{Name: name}
	}),
	Entry("a serial port", func(name string) validated {
		return port.Port{Name: name}
	}),
	Entry("a Sift environment", func(name string) validated {
		return environment.Environment{Name: name}
	}),
	Entry("a TCP server", func(name string) validated {
		return tcpserver.Server{Name: name}
	}),
	Entry("a UDP socket", func(name string) validated {
		return socket.Socket{Name: name}
	}),
	Entry("a WebSocket server", func(name string) validated {
		return websocketserver.Server{Name: name}
	}),
)
