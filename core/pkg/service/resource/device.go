// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package resource identifies each Core record by type and key. Its Service searches
// and retrieves records of every type.
package resource

import "slices"

// deviceTypes are the types that DeviceTypes returns.
var deviceTypes = []Type{
	TypeNIChassis,
	TypeNIDevice,
	TypeOPCUAServer,
	TypeModbusServer,
	TypeLabjackDevice,
	TypeHTTPServer,
	TypeEtherCATMaster,
	TypeEtherCATSlave,
	TypeMqttBroker,
	TypeKafkaCluster,
	TypeSiftEnvironment,
	TypeTCPServer,
	TypeUDPSocket,
	TypeSerialPort,
	TypeCANBus,
	TypeWebsocketServer,
	TypeLogixController,
	TypeRTSPCamera,
}

// DeviceTypes returns the types of the records that the Driver of a rack connects to,
// such as an NI device or an MQTT broker.
func DeviceTypes() []Type { return slices.Clone(deviceTypes) }

// IsDevice reports whether t is one of DeviceTypes.
func IsDevice(t Type) bool { return slices.Contains(deviceTypes, t) }
