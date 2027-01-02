// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api

import (
	"maps"

	"github.com/synnaxlabs/synnax/pkg/api/batch"
)

// Paths of the endpoints that a batch accepts. A transport serves each one under its
// API root, and a batch request names one as its endpoint.
const (
	PathGroupCreate               = "/group/create"
	PathGroupDelete               = "/group/delete"
	PathStatusSet                 = "/status/set"
	PathStatusDispatch            = "/status/dispatch"
	PathArcFolderCreate           = "/arc/folder/create"
	PathUserDispatch              = "/user/dispatch"
	PathChannelDispatch           = "/channel/dispatch"
	PathGroupDispatch             = "/group/dispatch"
	PathRangeDispatch             = "/range/dispatch"
	PathRangeMetadataCreate       = "/range/metadata/create"
	PathRangeMetadataDispatch     = "/range/metadata/dispatch"
	PathProjectDispatch           = "/project/dispatch"
	PathSchematicDispatch         = "/schematic/dispatch"
	PathSchematicSymbolDispatch   = "/schematic/symbol/dispatch"
	PathLinePlotDispatch          = "/lineplot/dispatch"
	PathPanelDispatch             = "/panel/dispatch"
	PathLogDispatch               = "/log/dispatch"
	PathVideoDispatch             = "/video/dispatch"
	PathTableDispatch             = "/table/dispatch"
	PathLabelDispatch             = "/label/dispatch"
	PathColorDelete               = "/color/delete"
	PathColorDispatch             = "/color/dispatch"
	PathRetentionRuleDispatch     = "/retention/rule/dispatch"
	PathEnumerationCreate         = "/enumeration/create"
	PathEnumerationDelete         = "/enumeration/delete"
	PathEnumerationDispatch       = "/enumeration/dispatch"
	PathScaleCreate               = "/scale/create"
	PathScaleDelete               = "/scale/delete"
	PathScaleDispatch             = "/scale/dispatch"
	PathTextStyleCreate           = "/text/style/create"
	PathTextStyleDelete           = "/text/style/delete"
	PathTextStyleDispatch         = "/text/style/dispatch"
	PathRackDispatch              = "/rack/dispatch"
	PathTaskDispatch              = "/task/dispatch"
	PathArcDispatch               = "/arc/dispatch"
	PathArcFolderDispatch         = "/arc/folder/dispatch"
	PathViewDispatch              = "/view/dispatch"
	PathSecretDispatch            = "/secret/dispatch"
	PathCertificateDispatch       = "/certificate/dispatch"
	PathICDCreate                 = "/icd/create"
	PathICDDispatch               = "/icd/dispatch"
	PathLabJackDeviceDispatch     = "/labjack/device/dispatch"
	PathNIDeviceDispatch          = "/ni/device/dispatch"
	PathNIChassisDispatch         = "/ni/chassis/dispatch"
	PathOPCUAServerDispatch       = "/opcua/server/dispatch"
	PathLogixControllerDispatch   = "/logix/controller/dispatch"
	PathModbusServerDispatch      = "/modbus/server/dispatch"
	PathHTTPServerDispatch        = "/http/server/dispatch"
	PathEtherCATMasterDispatch    = "/ethercat/master/dispatch"
	PathEtherCATSlaveDispatch     = "/ethercat/slave/dispatch"
	PathMQTTBrokerDispatch        = "/mqtt/broker/dispatch"
	PathKafkaClusterDispatch      = "/kafka/cluster/dispatch"
	PathLinkDispatch              = "/link/dispatch"
	PathReplicationPolicyDispatch = "/link/replication/policy/dispatch"
	PathGitRemoteDispatch         = "/git/remote/dispatch"
	PathSiftEnvironmentDispatch   = "/sift/environment/dispatch"
	PathTCPServerDispatch         = "/tcp/server/dispatch"
	PathSerialPortDispatch        = "/serial/port/dispatch"
	PathUDPSocketDispatch         = "/udp/socket/dispatch"
	PathWebSocketServerDispatch   = "/websocket/server/dispatch"
	PathRTSPCameraDispatch        = "/rtsp/camera/dispatch"
)

// batchRoutes returns the handler of each endpoint a batch accepts. Every handler does
// all of its work in the transaction it receives, and runs the same checks it runs on
// its own route. Channel create and delete stay out: they write Cesium, outside the
// transaction.
func (l *Layer) batchRoutes() batch.Routes {
	routes := batch.Routes{
		PathGroupCreate:               batch.Route(l.Group.Create),
		PathGroupDelete:               batch.Route(l.Group.Delete),
		PathStatusSet:                 batch.Route(l.Status.Set),
		PathStatusDispatch:            batch.Route(l.Status.Dispatch),
		PathArcFolderCreate:           batch.Route(l.Arc.CreateFolder),
		PathUserDispatch:              batch.Route(l.User.Dispatch),
		PathChannelDispatch:           batch.Route(l.Channel.Dispatch),
		PathGroupDispatch:             batch.Route(l.Group.Dispatch),
		PathRangeDispatch:             batch.Route(l.Range.Dispatch),
		PathRangeMetadataCreate:       batch.Route(l.RangeMetadata.Create),
		PathRangeMetadataDispatch:     batch.Route(l.RangeMetadata.Dispatch),
		PathProjectDispatch:           batch.Route(l.Project.Dispatch),
		PathSchematicDispatch:         batch.Route(l.Schematic.Dispatch),
		PathSchematicSymbolDispatch:   batch.Route(l.Symbol.Dispatch),
		PathLinePlotDispatch:          batch.Route(l.LinePlot.Dispatch),
		PathPanelDispatch:             batch.Route(l.Panel.Dispatch),
		PathLogDispatch:               batch.Route(l.Log.Dispatch),
		PathVideoDispatch:             batch.Route(l.Video.Dispatch),
		PathTableDispatch:             batch.Route(l.Table.Dispatch),
		PathLabelDispatch:             batch.Route(l.Label.Dispatch),
		PathColorDelete:               batch.Route(l.Color.Delete),
		PathColorDispatch:             batch.Route(l.Color.Dispatch),
		PathRetentionRuleDispatch:     batch.Route(l.Retention.Dispatch),
		PathEnumerationCreate:         batch.Route(l.Enumeration.Create),
		PathEnumerationDelete:         batch.Route(l.Enumeration.Delete),
		PathEnumerationDispatch:       batch.Route(l.Enumeration.Dispatch),
		PathScaleCreate:               batch.Route(l.Scale.Create),
		PathScaleDelete:               batch.Route(l.Scale.Delete),
		PathScaleDispatch:             batch.Route(l.Scale.Dispatch),
		PathTextStyleCreate:           batch.Route(l.Text.Create),
		PathTextStyleDelete:           batch.Route(l.Text.Delete),
		PathTextStyleDispatch:         batch.Route(l.Text.Dispatch),
		PathRackDispatch:              batch.Route(l.Rack.Dispatch),
		PathTaskDispatch:              batch.Route(l.Task.Dispatch),
		PathArcDispatch:               batch.Route(l.Arc.Dispatch),
		PathArcFolderDispatch:         batch.Route(l.Arc.DispatchFolder),
		PathViewDispatch:              batch.Route(l.View.Dispatch),
		PathSecretDispatch:            batch.Route(l.Secret.Dispatch),
		PathCertificateDispatch:       batch.Route(l.Certificate.Dispatch),
		PathICDCreate:                 batch.Route(l.ICD.Create),
		PathICDDispatch:               batch.Route(l.ICD.Dispatch),
		PathGitRemoteDispatch:         batch.Route(l.GitRemote.Dispatch),
		PathLinkDispatch:              batch.Route(l.Link.Dispatch),
		PathReplicationPolicyDispatch: batch.Route(l.ReplicationPolicy.Dispatch),
	}
	maps.Copy(routes, l.deviceRoutes())
	return routes
}

// deviceRoutes returns the part of batchRoutes for the records that tasks connect to.
func (l *Layer) deviceRoutes() batch.Routes {
	return batch.Routes{
		PathLabJackDeviceDispatch:   batch.Route(l.LabJackDevice.Dispatch),
		PathNIDeviceDispatch:        batch.Route(l.NIDevice.Dispatch),
		PathNIChassisDispatch:       batch.Route(l.NIChassis.Dispatch),
		PathOPCUAServerDispatch:     batch.Route(l.OPCUAServer.Dispatch),
		PathLogixControllerDispatch: batch.Route(l.LogixController.Dispatch),
		PathModbusServerDispatch:    batch.Route(l.ModbusServer.Dispatch),
		PathHTTPServerDispatch:      batch.Route(l.HTTPServer.Dispatch),
		PathEtherCATMasterDispatch:  batch.Route(l.EtherCATMaster.Dispatch),
		PathEtherCATSlaveDispatch:   batch.Route(l.EtherCATSlave.Dispatch),
		PathMQTTBrokerDispatch:      batch.Route(l.MQTTBroker.Dispatch),
		PathKafkaClusterDispatch:    batch.Route(l.KafkaCluster.Dispatch),
		PathSiftEnvironmentDispatch: batch.Route(l.SiftEnvironment.Dispatch),
		PathTCPServerDispatch:       batch.Route(l.TCPServer.Dispatch),
		PathSerialPortDispatch:      batch.Route(l.SerialPort.Dispatch),
		PathUDPSocketDispatch:       batch.Route(l.UDPSocket.Dispatch),
		PathWebSocketServerDispatch: batch.Route(l.WebSocketServer.Dispatch),
		PathRTSPCameraDispatch:      batch.Route(l.RTSPCamera.Dispatch),
	}
}
