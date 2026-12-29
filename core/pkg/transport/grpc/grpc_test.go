// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc_test

import (
	"maps"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc"
	ggrpc "google.golang.org/grpc"
)

func serviceNames(transports []fgrpc.BindableTransport) []string {
	server := ggrpc.NewServer()
	defer server.Stop()
	fgrpc.CompoundBindableTransport(transports).BindTo(server)
	return slices.Sorted(maps.Keys(server.GetServiceInfo()))
}

// Keep this list sorted, one name per line.
var expectedServiceNames = []string{
	"grpc.arc.ArcCalculationsService",
	"grpc.arc.ArcCreateService",
	"grpc.arc.ArcRetrieveService",
	"grpc.auth.AuthAPIKeyCreateService",
	"grpc.auth.AuthAPIKeyDeleteService",
	"grpc.auth.AuthAPIKeyRetrieveService",
	"grpc.auth.AuthAPIKeyRotateService",
	"grpc.auth.AuthSessionCreateService",
	"grpc.auth.AuthSessionDeleteService",
	"grpc.can_bus.CANBusCreateService",
	"grpc.can_bus.CANBusRetrieveService",
	"grpc.certificate.CertificateCreateService",
	"grpc.certificate.CertificateDeleteService",
	"grpc.certificate.CertificateDispatchService",
	"grpc.certificate.CertificateRefreshService",
	"grpc.certificate.CertificateRetrieveService",
	"grpc.channel.ChannelCreateService",
	"grpc.channel.ChannelRetrieveService",
	"grpc.connectivity.ConnectivityService",
	"grpc.control.ControlRetrieveService",
	"grpc.enumeration.EnumerationRetrieveService",
	"grpc.ethercat_master.EtherCATMasterCreateService",
	"grpc.ethercat_master.EtherCATMasterDeleteService",
	"grpc.ethercat_master.EtherCATMasterDispatchService",
	"grpc.ethercat_master.EtherCATMasterRetrieveService",
	"grpc.ethercat_slave.EtherCATSlaveCreateService",
	"grpc.ethercat_slave.EtherCATSlaveDeleteService",
	"grpc.ethercat_slave.EtherCATSlaveDispatchService",
	"grpc.ethercat_slave.EtherCATSlaveRetrieveService",
	"grpc.framer.FrameIteratorService",
	"grpc.framer.FrameStreamerService",
	"grpc.framer.FrameWriterService",
	"grpc.http_server.HTTPServerCreateService",
	"grpc.http_server.HTTPServerRetrieveService",
	"grpc.icd.ICDCreateService",
	"grpc.icd.ICDRetrieveService",
	"grpc.icd.ICDShapesService",
	"grpc.labjack_device.LabJackDeviceCreateService",
	"grpc.labjack_device.LabJackDeviceDeleteService",
	"grpc.labjack_device.LabJackDeviceDispatchService",
	"grpc.labjack_device.LabJackDeviceRetrieveService",
	"grpc.logix_controller.LogixControllerCreateService",
	"grpc.logix_controller.LogixControllerRetrieveService",
	"grpc.modbus_server.ModbusServerCreateService",
	"grpc.modbus_server.ModbusServerRetrieveService",
	"grpc.ni_chassis.NIChassisCreateService",
	"grpc.ni_chassis.NIChassisDeleteService",
	"grpc.ni_chassis.NIChassisDispatchService",
	"grpc.ni_chassis.NIChassisRetrieveService",
	"grpc.ni_device.NIDeviceCreateService",
	"grpc.ni_device.NIDeviceDeleteService",
	"grpc.ni_device.NIDeviceDispatchService",
	"grpc.ni_device.NIDeviceRetrieveService",
	"grpc.opcua_server.OPCUAServerCreateService",
	"grpc.opcua_server.OPCUAServerDeleteService",
	"grpc.opcua_server.OPCUAServerDispatchService",
	"grpc.opcua_server.OPCUAServerRetrieveService",
	"grpc.rack.RackCheckUpdateService",
	"grpc.rack.RackCreateService",
	"grpc.rack.RackDeleteService",
	"grpc.rack.RackDispatchService",
	"grpc.rack.RackRetrieveService",
	"grpc.rack.RackWriteLogService",
	"grpc.ranger.RangeCreateService",
	"grpc.ranger.RangeDispatchService",
	"grpc.ranger.RangeRetrieveService",
	"grpc.scale.ScaleRetrieveService",
	"grpc.secret.SecretResolveService",
	"grpc.secret.SecretRetrieveService",
	"grpc.serial_port.SerialPortCreateService",
	"grpc.serial_port.SerialPortRetrieveService",
	"grpc.status.StatusDeleteService",
	"grpc.status.StatusRetrieveService",
	"grpc.status.StatusSetByKeyOrNameService",
	"grpc.status.StatusSetService",
	"grpc.task.TaskCreateService",
	"grpc.task.TaskDeleteService",
	"grpc.task.TaskDispatchService",
	"grpc.task.TaskRetrieveService",
	"grpc.task.TaskTareService",
	"grpc.tcp_server.TCPServerCreateService",
	"grpc.tcp_server.TCPServerRetrieveService",
	"grpc.udp_socket.UDPSocketCreateService",
	"grpc.udp_socket.UDPSocketRetrieveService",
	"grpc.websocket_server.WebSocketServerCreateService",
	"grpc.websocket_server.WebSocketServerRetrieveService",
}

var _ = Describe("GRPC", func() {
	Describe("Bind", func() {
		It("Should register every gRPC service", func() {
			Expect(serviceNames(grpc.Bind(apiLayer))).To(Equal(expectedServiceNames))
		})

		It("Should register the same services when bound repeatedly", func() {
			Expect(serviceNames(grpc.Bind(apiLayer))).To(Equal(expectedServiceNames))
			Expect(serviceNames(grpc.Bind(apiLayer))).To(Equal(expectedServiceNames))
		})
	})
})
