// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package grpc binds the API layer of the Core to gRPC. It returns the transports that
// the gRPC branch of the server registers.
package grpc

import (
	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/freighter/noop"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/access/policy"
	"github.com/synnaxlabs/synnax/pkg/api/access/role"
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	apiarcfolder "github.com/synnaxlabs/synnax/pkg/api/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	apioidc "github.com/synnaxlabs/synnax/pkg/api/auth/oidc"
	apipassword "github.com/synnaxlabs/synnax/pkg/api/auth/password"
	apisession "github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/api/avatar"
	"github.com/synnaxlabs/synnax/pkg/api/batch"
	"github.com/synnaxlabs/synnax/pkg/api/calculation"
	apicanbus "github.com/synnaxlabs/synnax/pkg/api/can/bus"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/api/color"
	"github.com/synnaxlabs/synnax/pkg/api/core"
	"github.com/synnaxlabs/synnax/pkg/api/enumeration"
	apiethercatslave "github.com/synnaxlabs/synnax/pkg/api/ethercat/slave"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/api/git/remote"
	"github.com/synnaxlabs/synnax/pkg/api/git/unit"
	"github.com/synnaxlabs/synnax/pkg/api/group"
	httpserver "github.com/synnaxlabs/synnax/pkg/api/http/server"
	"github.com/synnaxlabs/synnax/pkg/api/icd"
	"github.com/synnaxlabs/synnax/pkg/api/imex"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	"github.com/synnaxlabs/synnax/pkg/api/installation"
	kafkacluster "github.com/synnaxlabs/synnax/pkg/api/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/api/label"
	apilabjackdevice "github.com/synnaxlabs/synnax/pkg/api/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/api/license"
	"github.com/synnaxlabs/synnax/pkg/api/lineplot"
	"github.com/synnaxlabs/synnax/pkg/api/link"
	linkbackup "github.com/synnaxlabs/synnax/pkg/api/link/backup"
	"github.com/synnaxlabs/synnax/pkg/api/link/replication"
	replicationpolicy "github.com/synnaxlabs/synnax/pkg/api/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/api/log"
	logixcontroller "github.com/synnaxlabs/synnax/pkg/api/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/api/metrics"
	modbusserver "github.com/synnaxlabs/synnax/pkg/api/modbus/server"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/api/mqtt/broker"
	apinidevice "github.com/synnaxlabs/synnax/pkg/api/ni/device"
	"github.com/synnaxlabs/synnax/pkg/api/panel"
	"github.com/synnaxlabs/synnax/pkg/api/project"
	apirack "github.com/synnaxlabs/synnax/pkg/api/rack"
	apiranger "github.com/synnaxlabs/synnax/pkg/api/ranger"
	apimetadata "github.com/synnaxlabs/synnax/pkg/api/ranger/metadata"
	apiresource "github.com/synnaxlabs/synnax/pkg/api/resource"
	"github.com/synnaxlabs/synnax/pkg/api/retention"
	apirtspcamera "github.com/synnaxlabs/synnax/pkg/api/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/api/scale"
	"github.com/synnaxlabs/synnax/pkg/api/schematic"
	"github.com/synnaxlabs/synnax/pkg/api/schematic/symbol"
	apisecret "github.com/synnaxlabs/synnax/pkg/api/secret"
	apiserialport "github.com/synnaxlabs/synnax/pkg/api/serial/port"
	"github.com/synnaxlabs/synnax/pkg/api/sift/environment"
	apistatus "github.com/synnaxlabs/synnax/pkg/api/status"
	"github.com/synnaxlabs/synnax/pkg/api/table"
	apitask "github.com/synnaxlabs/synnax/pkg/api/task"
	apitcpserver "github.com/synnaxlabs/synnax/pkg/api/tcp/server"
	"github.com/synnaxlabs/synnax/pkg/api/text"
	apiudpsocket "github.com/synnaxlabs/synnax/pkg/api/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/api/user"
	"github.com/synnaxlabs/synnax/pkg/api/video"
	"github.com/synnaxlabs/synnax/pkg/api/view"
	apiwebsocketserver "github.com/synnaxlabs/synnax/pkg/api/websocket/server"
	"github.com/synnaxlabs/synnax/pkg/service/metrics/load"
	svcretention "github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/arc"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/auth/session"
	grpccanbus "github.com/synnaxlabs/synnax/pkg/transport/grpc/can/bus"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/certificate"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/channel"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/connectivity"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/control"
	grpcenumeration "github.com/synnaxlabs/synnax/pkg/transport/grpc/enumeration"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/framer"
	grpchttpserver "github.com/synnaxlabs/synnax/pkg/transport/grpc/http/server"
	grpcicd "github.com/synnaxlabs/synnax/pkg/transport/grpc/icd"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/transport/grpc/labjack/device"
	grpclogixcontroller "github.com/synnaxlabs/synnax/pkg/transport/grpc/logix/controller"
	grpcmodbusserver "github.com/synnaxlabs/synnax/pkg/transport/grpc/modbus/server"
	nichassis "github.com/synnaxlabs/synnax/pkg/transport/grpc/ni/chassis"
	nidevice "github.com/synnaxlabs/synnax/pkg/transport/grpc/ni/device"
	opcuaserver "github.com/synnaxlabs/synnax/pkg/transport/grpc/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/rack"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/ranger"
	grpcscale "github.com/synnaxlabs/synnax/pkg/transport/grpc/scale"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/secret"
	grpcserialport "github.com/synnaxlabs/synnax/pkg/transport/grpc/serial/port"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/status"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/task"
	grpctcpserver "github.com/synnaxlabs/synnax/pkg/transport/grpc/tcp/server"
	grpcudpsocket "github.com/synnaxlabs/synnax/pkg/transport/grpc/udp/socket"
	grpcwebsocketserver "github.com/synnaxlabs/synnax/pkg/transport/grpc/websocket/server"
)

// frameDecodeLimit is the most bytes that a frame of a client can decode to. It is the
// default limit of the frame streams of the HTTP router.
const frameDecodeLimit = 256 << 20

// Bind constructs the gRPC transport for every API service, binds the API layer's
// handlers and middleware to it, and returns the bindable transports for registration
// with the server's gRPC branch. The framer codec resolves channel data types through
// the API layer's channel service, and the services encode errors with the API layer's
// codec.
func Bind(layer *api.Layer) []grpc.BindableTransport {
	var (
		t    api.Transport
		errs = layer.Errors()
	)
	transports := grpc.CompoundBindableTransport{
		channel.New(&t, errs),
		framer.New(&t, layer.Channel, frameDecodeLimit, errs),
		connectivity.New(&t, errs),
		session.New(&t, errs),
		apikey.New(&t, errs),
		ranger.New(&t, errs),
		rack.New(&t, errs),
		task.New(&t, errs),
		status.New(&t, errs),
		arc.New(&t, errs),
		control.New(&t, errs),
		nidevice.New(&t, errs),
		labjackdevice.New(&t, errs),
		nichassis.New(&t, errs),
		master.New(&t, errs),
		slave.New(&t, errs),
		opcuaserver.New(&t, errs),
		grpchttpserver.New(&t, errs),
		grpclogixcontroller.New(&t, errs),
		grpcmodbusserver.New(&t, errs),
		grpctcpserver.New(&t, errs),
		grpcserialport.New(&t, errs),
		grpccanbus.New(&t, errs),
		grpcudpsocket.New(&t, errs),
		grpcwebsocketserver.New(&t, errs),
		secret.New(&t, errs),
		certificate.New(&t, errs),
		grpcicd.New(&t, errs),
		grpcenumeration.New(&t, errs),
		grpcscale.New(&t, errs),
	}

	// TASK
	t.TaskProvision = noop.UnaryServer[
		apitask.ProvisionRequest,
		apitask.ProvisionResponse,
	]{}
	t.TaskChangeSource = noop.UnaryServer[
		apitask.ChangeSourceRequest,
		apitask.ChangeSourceResponse,
	]{}

	// DEVICE REPLACE
	t.NIDeviceReplace = noop.UnaryServer[
		apinidevice.ReplaceRequest,
		apinidevice.ReplaceResponse,
	]{}
	t.LabJackDeviceReplace = noop.UnaryServer[
		apilabjackdevice.ReplaceRequest,
		apilabjackdevice.ReplaceResponse,
	]{}
	t.EtherCATSlaveReplace = noop.UnaryServer[
		apiethercatslave.ReplaceRequest,
		struct{},
	]{}

	// AUTH
	t.AuthSessionRenew = noop.UnaryServer[struct{}, apisession.RenewResponse]{}
	t.AuthSessionRetrieve = noop.UnaryServer[
		apisession.RetrieveRequest,
		apisession.RetrieveResponse,
	]{}
	t.AuthMethods = noop.UnaryServer[struct{}, auth.MethodsResponse]{}
	t.AuthOIDCLink = noop.UnaryServer[apioidc.LinkRequest, apioidc.LinkResponse]{}
	t.AuthOIDCRetrieve = noop.UnaryServer[
		apioidc.RetrieveRequest,
		apioidc.RetrieveResponse,
	]{}
	t.AuthOIDCUnlink = noop.UnaryServer[apioidc.UnlinkRequest, struct{}]{}
	t.AuthOIDCInviteCreate = noop.UnaryServer[
		apioidc.CreateInviteRequest,
		apioidc.CreateInviteResponse,
	]{}
	t.AuthOIDCInviteRetrieve = noop.UnaryServer[
		apioidc.RetrieveInvitesRequest,
		apioidc.RetrieveInvitesResponse,
	]{}
	t.AuthOIDCInviteDelete = noop.UnaryServer[
		apioidc.DeleteInvitesRequest,
		struct{},
	]{}
	t.AuthOIDCInviteRedeem = noop.UnaryServer[
		apioidc.RedeemInviteRequest,
		apisession.CreateResponse,
	]{}
	t.AuthOIDCInviteRedeemWithPassword = noop.UnaryServer[
		apioidc.RedeemInviteWithPasswordRequest,
		apisession.CreateResponse,
	]{}
	t.AuthPasswordCreate = noop.UnaryServer[apipassword.CreateRequest, struct{}]{}
	t.AuthPasswordRetrieve = noop.UnaryServer[
		apipassword.RetrieveRequest,
		apipassword.RetrieveResponse,
	]{}
	t.AuthPasswordDispatch = noop.UnaryServer[
		apipassword.DispatchRequest,
		apipassword.DispatchResponse,
	]{}
	t.AuthPasswordSet = noop.UnaryServer[
		apipassword.SetRequest,
		apipassword.SetResponse,
	]{}

	// AVATAR
	t.AvatarSet = noop.UnaryServer[avatar.SetRequest, struct{}]{}
	t.AvatarRemove = noop.UnaryServer[avatar.RemoveRequest, struct{}]{}
	t.AvatarReset = noop.UnaryServer[avatar.ResetRequest, struct{}]{}
	t.AvatarRetrieve = noop.UnaryServer[
		avatar.RetrieveRequest,
		avatar.RetrieveResponse,
	]{}

	// CORE
	t.CoreRename = noop.UnaryServer[core.RenameRequest, struct{}]{}
	t.CoreBackup = noop.UnaryServer[struct{}, core.BackupResponse]{}

	// LICENSE
	t.LicenseRetrieve = noop.UnaryServer[license.RetrieveRequest, license.RetrieveResponse]{}
	t.LicenseActivate = noop.UnaryServer[license.ActivateRequest, license.ActivateResponse]{}
	t.LicenseDeactivate = noop.UnaryServer[license.DeactivateRequest, license.DeactivateResponse]{}

	// INSTALLATION
	t.InstallationRetrieve = noop.UnaryServer[installation.RetrieveRequest, installation.RetrieveResponse]{}
	t.InstallationRetrieveLog = noop.UnaryServer[installation.RetrieveLogRequest, installation.RetrieveLogResponse]{}
	t.InstallationSupportFile = noop.UnaryServer[installation.SupportFileRequest, installation.SupportFileResponse]{}
	t.InstallationRestart = noop.UnaryServer[installation.RestartRequest, struct{}]{}
	t.InstallationUpdate = noop.UnaryServer[installation.UpdateRequest, struct{}]{}
	t.InstallationResumeUpdate = noop.UnaryServer[installation.ResumeUpdateRequest, struct{}]{}
	t.InstallationCancelUpdate = noop.UnaryServer[installation.CancelUpdateRequest, struct{}]{}

	// RACK
	t.RackRetrieveLog = noop.UnaryServer[apirack.RetrieveLogRequest, apirack.RetrieveLogResponse]{}
	t.RackRequestUpdate = noop.UnaryServer[apirack.RequestUpdateRequest, struct{}]{}
	t.RackRetrieveUpdate = noop.UnaryServer[apirack.RetrieveUpdateRequest, apirack.RetrieveUpdateResponse]{}

	// IMPACT
	t.ImpactPlan = noop.UnaryServer[apiimpact.PlanRequest, apiimpact.Response]{}
	t.ImpactApply = noop.UnaryServer[apiimpact.ApplyRequest, apiimpact.Response]{}
	t.ImpactImportPlan = noop.UnaryServer[apiimpact.ImportFile, apiimpact.Response]{}
	t.ImpactImportApply = noop.UnaryServer[apiimpact.ImportFile, apiimpact.Response]{}

	// CHANNEL
	t.ChannelCountLimited = noop.UnaryServer[
		apichannel.CountLimitedRequest,
		apichannel.CountLimitedResponse,
	]{}
	t.ChannelDispatch = noop.UnaryServer[
		apichannel.DispatchRequest,
		apichannel.DispatchResponse,
	]{}
	t.ChannelDelete = noop.UnaryServer[apichannel.DeleteRequest, apichannel.DeleteResponse]{}

	// FRAME
	t.FrameRead = noop.UnaryServer[apiframer.ReadRequest, apiframer.ReadResponse]{}
	t.FrameDelete = noop.UnaryServer[apiframer.DeleteRequest, struct{}]{}
	t.FrameDeleteOutsideRanges = noop.UnaryServer[apiframer.DeleteRequest, struct{}]{}
	t.FrameDeletePreview = noop.UnaryServer[
		apiframer.PreviewDeleteRequest,
		apiframer.DeletePreview,
	]{}
	t.MetricsLoadRetrieve = noop.UnaryServer[metrics.RetrieveLoadRequest, load.Load]{}
	t.FrameDiskUsage = noop.UnaryServer[
		apiframer.DiskUsageRequest,
		apiframer.DiskUsage,
	]{}
	t.FrameTimesWithData = noop.UnaryServer[
		apiframer.TimesWithDataRequest,
		apiframer.TimesWithDataResponse,
	]{}

	// USER
	t.UserCreate = noop.UnaryServer[user.CreateRequest, user.CreateResponse]{}
	t.UserDelete = noop.UnaryServer[user.DeleteRequest, struct{}]{}
	t.UserRetrieve = noop.UnaryServer[user.RetrieveRequest, user.RetrieveResponse]{}
	t.UserDispatch = noop.UnaryServer[user.DispatchRequest, user.DispatchResponse]{}

	// RESOURCE
	t.ResourceSearch = noop.UnaryServer[apiresource.SearchRequest, apiresource.SearchResponse]{}
	t.ResourceRetrieve = noop.UnaryServer[apiresource.RetrieveRequest, apiresource.RetrieveResponse]{}

	// GROUP
	t.GroupCreate = noop.UnaryServer[group.CreateRequest, group.CreateResponse]{}
	t.GroupDelete = noop.UnaryServer[group.DeleteRequest, struct{}]{}
	t.GroupDispatch = noop.UnaryServer[group.DispatchRequest, group.DispatchResponse]{}
	t.GroupRetrieve = noop.UnaryServer[group.RetrieveRequest, group.RetrieveResponse]{}

	// BATCH
	t.Batch = noop.UnaryServer[batch.ExecRequest, batch.ExecResponse]{}

	// PROJECT
	t.ProjectCreate = noop.UnaryServer[project.CreateRequest, project.CreateResponse]{}
	t.ProjectRetrieve = noop.UnaryServer[project.RetrieveRequest, project.RetrieveResponse]{}
	t.ProjectDelete = noop.UnaryServer[project.DeleteRequest, struct{}]{}
	t.ProjectDispatch = noop.UnaryServer[project.DispatchRequest, project.DispatchResponse]{}
	t.ProjectExport = noop.UnaryServer[project.ExportRequest, project.ExportResponse]{}
	t.ProjectImport = noop.UnaryServer[project.ImportRequest, project.ImportResponse]{}

	// HTTP SERVER
	t.HTTPServerDispatch = noop.UnaryServer[httpserver.DispatchRequest, struct{}]{}
	t.HTTPServerDelete = noop.UnaryServer[httpserver.DeleteRequest, struct{}]{}
	// KAFKA CLUSTER
	t.KafkaClusterCreate = noop.UnaryServer[
		kafkacluster.CreateRequest,
		kafkacluster.CreateResponse,
	]{}
	t.KafkaClusterRetrieve = noop.UnaryServer[
		kafkacluster.RetrieveRequest,
		kafkacluster.RetrieveResponse,
	]{}
	t.KafkaClusterDispatch = noop.UnaryServer[kafkacluster.DispatchRequest, struct{}]{}
	t.KafkaClusterDelete = noop.UnaryServer[kafkacluster.DeleteRequest, struct{}]{}

	// LOGIX CONTROLLER
	t.LogixControllerDispatch = noop.UnaryServer[logixcontroller.DispatchRequest, struct{}]{}
	t.LogixControllerDelete = noop.UnaryServer[logixcontroller.DeleteRequest, struct{}]{}

	// MODBUS SERVER
	t.ModbusServerDispatch = noop.UnaryServer[modbusserver.DispatchRequest, struct{}]{}
	t.ModbusServerDelete = noop.UnaryServer[modbusserver.DeleteRequest, struct{}]{}

	// MQTT BROKER
	t.MQTTBrokerCreate = noop.UnaryServer[
		mqttbroker.CreateRequest,
		mqttbroker.CreateResponse,
	]{}
	t.MQTTBrokerRetrieve = noop.UnaryServer[
		mqttbroker.RetrieveRequest,
		mqttbroker.RetrieveResponse,
	]{}
	t.MQTTBrokerDispatch = noop.UnaryServer[mqttbroker.DispatchRequest, struct{}]{}
	t.MQTTBrokerDelete = noop.UnaryServer[mqttbroker.DeleteRequest, struct{}]{}

	// TCP SERVER
	t.TCPServerDispatch = noop.UnaryServer[apitcpserver.DispatchRequest, struct{}]{}
	t.TCPServerDelete = noop.UnaryServer[apitcpserver.DeleteRequest, struct{}]{}

	// UDP SOCKET
	t.UDPSocketDispatch = noop.UnaryServer[apiudpsocket.DispatchRequest, struct{}]{}
	t.UDPSocketDelete = noop.UnaryServer[apiudpsocket.DeleteRequest, struct{}]{}

	// SERIAL PORT
	t.SerialPortDispatch = noop.UnaryServer[apiserialport.DispatchRequest, struct{}]{}
	t.SerialPortDelete = noop.UnaryServer[apiserialport.DeleteRequest, struct{}]{}

	// CAN BUS
	t.CANBusDispatch = noop.UnaryServer[apicanbus.DispatchRequest, struct{}]{}
	t.CANBusDelete = noop.UnaryServer[apicanbus.DeleteRequest, struct{}]{}

	// WEBSOCKET SERVER
	t.WebSocketServerDispatch = noop.UnaryServer[
		apiwebsocketserver.DispatchRequest,
		struct{},
	]{}
	t.WebSocketServerDelete = noop.UnaryServer[
		apiwebsocketserver.DeleteRequest,
		struct{},
	]{}

	// RTSP CAMERA
	t.RTSPCameraCreate = noop.UnaryServer[
		apirtspcamera.CreateRequest,
		apirtspcamera.CreateResponse,
	]{}
	t.RTSPCameraRetrieve = noop.UnaryServer[
		apirtspcamera.RetrieveRequest,
		apirtspcamera.RetrieveResponse,
	]{}
	t.RTSPCameraDispatch = noop.UnaryServer[apirtspcamera.DispatchRequest, struct{}]{}
	t.RTSPCameraDelete = noop.UnaryServer[apirtspcamera.DeleteRequest, struct{}]{}

	// STATUS
	t.StatusDispatch = noop.UnaryServer[
		apistatus.DispatchRequest,
		apistatus.DispatchResponse,
	]{}

	// LINK
	t.LinkCreate = noop.UnaryServer[link.CreateRequest, link.CreateResponse]{}
	t.LinkTrafficRetrieve = noop.UnaryServer[link.RetrieveTrafficRequest, link.RetrieveTrafficResponse]{}
	t.LinkRetrieve = noop.UnaryServer[link.RetrieveRequest, link.RetrieveResponse]{}
	t.LinkDispatch = noop.UnaryServer[link.DispatchRequest, struct{}]{}
	t.LinkDelete = noop.UnaryServer[link.DeleteRequest, struct{}]{}
	t.LinkBackupRetrieve = noop.UnaryServer[struct{}, linkbackup.RetrieveResponse]{}
	t.LinkBackupDownload = noop.UnaryServer[
		linkbackup.DownloadRequest,
		linkbackup.DownloadResponse,
	]{}
	t.LinkBackupDelete = noop.UnaryServer[linkbackup.DeleteRequest, struct{}]{}
	t.ReplicationTake = noop.UnaryServer[replication.TakeRequest, replication.TakeResponse]{}
	t.ReplicationPolicyCreate = noop.UnaryServer[replicationpolicy.CreateRequest, replicationpolicy.CreateResponse]{}
	t.ReplicationPolicyRetrieve = noop.UnaryServer[replicationpolicy.RetrieveRequest, replicationpolicy.RetrieveResponse]{}
	t.ReplicationPolicyDelete = noop.UnaryServer[replicationpolicy.DeleteRequest, struct{}]{}
	t.ReplicationPolicyDispatch = noop.UnaryServer[replicationpolicy.DispatchRequest, struct{}]{}
	t.ReplicationRuleRetrieve = noop.UnaryServer[replication.RetrieveRequest, replication.RetrieveResponse]{}
	t.ReplicationRuleDelete = noop.UnaryServer[replication.DeleteRequest, struct{}]{}
	t.ReplicationRulePreview = noop.UnaryServer[replication.PreviewRequest, replication.PreviewResponse]{}
	t.ReplicationRulePreviewProjects = noop.UnaryServer[replication.PreviewProjectsRequest, replication.PreviewProjectsResponse]{}
	t.ReplicationRulePreviewPaths = noop.UnaryServer[replication.PreviewPathsRequest, replication.PreviewPathsResponse]{}
	t.ReplicationRuleApplied = noop.UnaryServer[replication.AppliedRequest, replication.AppliedResponse]{}
	t.ReplicationDestinationRetrieve = noop.UnaryServer[replication.RetrieveDestinationsRequest, replication.RetrieveDestinationsResponse]{}
	t.ReplicationDestinationSet = noop.UnaryServer[replication.SetDestinationRequest, struct{}]{}
	t.ReplicationCopyAgain = noop.UnaryServer[replication.CopyAgainRequest, struct{}]{}
	t.ReplicationReadBack = noop.UnaryServer[replication.ReadBackRequest, struct{}]{}
	t.ReplicationStopReadBack = noop.UnaryServer[replication.StopReadBackRequest, struct{}]{}
	t.LinkConnect = noop.UnaryServer[struct{}, struct{}]{}
	t.LinkPass = noop.UnaryServer[struct{}, struct{}]{}

	// GIT REMOTE
	t.GitRemoteCreate = noop.UnaryServer[
		remote.CreateRequest,
		remote.CreateResponse,
	]{}
	t.GitRemoteRetrieve = noop.UnaryServer[
		remote.RetrieveRequest,
		remote.RetrieveResponse,
	]{}
	t.GitRemoteDispatch = noop.UnaryServer[remote.DispatchRequest, struct{}]{}
	t.GitRemoteDelete = noop.UnaryServer[remote.DeleteRequest, struct{}]{}

	// GIT UNIT
	t.GitUnitRetrieve = noop.UnaryServer[unit.RetrieveRequest, unit.RetrieveResponse]{}
	t.GitPush = noop.UnaryServer[unit.PushRequest, unit.PushResponse]{}

	// SIFT ENVIRONMENT
	t.SiftEnvironmentCreate = noop.UnaryServer[
		environment.CreateRequest,
		environment.CreateResponse,
	]{}
	t.SiftEnvironmentRetrieve = noop.UnaryServer[
		environment.RetrieveRequest,
		environment.RetrieveResponse,
	]{}
	t.SiftEnvironmentDispatch = noop.UnaryServer[environment.DispatchRequest, struct{}]{}
	t.SiftEnvironmentDelete = noop.UnaryServer[environment.DeleteRequest, struct{}]{}

	// RANGE
	t.RangeDelete = noop.UnaryServer[apiranger.DeleteRequest, struct{}]{}
	t.RangeAttachConfiguration = noop.UnaryServer[
		apiranger.AttachConfigurationRequest,
		apiranger.AttachConfigurationResponse,
	]{}
	t.RangeMetadataCreate = noop.UnaryServer[apimetadata.CreateRequest, apimetadata.CreateResponse]{}
	t.RangeMetadataRetrieve = noop.UnaryServer[apimetadata.RetrieveRequest, apimetadata.RetrieveResponse]{}
	t.RangeMetadataDelete = noop.UnaryServer[apimetadata.DeleteRequest, struct{}]{}
	t.RangeMetadataDispatch = noop.UnaryServer[apimetadata.DispatchRequest, apimetadata.DispatchResponse]{}

	// SCHEMATIC
	t.SchematicCreate = noop.UnaryServer[schematic.CreateRequest, schematic.CreateResponse]{}
	t.SchematicDelete = noop.UnaryServer[schematic.DeleteRequest, struct{}]{}
	t.SchematicRetrieve = noop.UnaryServer[schematic.RetrieveRequest, schematic.RetrieveResponse]{}
	t.SchematicDispatch = noop.UnaryServer[schematic.DispatchRequest, schematic.DispatchResponse]{}

	// SCHEMATIC SYMBOL
	t.SchematicSymbolCreate = noop.UnaryServer[symbol.CreateRequest, symbol.CreateResponse]{}
	t.SchematicSymbolRetrieve = noop.UnaryServer[symbol.RetrieveRequest, symbol.RetrieveResponse]{}
	t.SchematicSymbolDelete = noop.UnaryServer[symbol.DeleteRequest, struct{}]{}
	t.SchematicSymbolDispatch = noop.UnaryServer[symbol.DispatchRequest, symbol.DispatchResponse]{}
	t.SchematicSymbolExportGroup = noop.UnaryServer[symbol.ExportGroupRequest, symbol.ExportGroupResponse]{}
	t.SchematicSymbolImportGroup = noop.UnaryServer[symbol.ImportGroupRequest, symbol.ImportGroupResponse]{}
	t.SchematicSymbolDeleteGroup = noop.UnaryServer[symbol.DeleteGroupRequest, struct{}]{}
	t.SchematicSymbolRetrieveBuiltins = noop.UnaryServer[
		struct{},
		symbol.RetrieveBuiltinsResponse,
	]{}

	// LINE PLOT
	t.LinePlotCreate = noop.UnaryServer[lineplot.CreateRequest, lineplot.CreateResponse]{}
	t.LinePlotRetrieve = noop.UnaryServer[lineplot.RetrieveRequest, lineplot.RetrieveResponse]{}
	t.LinePlotDelete = noop.UnaryServer[lineplot.DeleteRequest, struct{}]{}
	t.LinePlotDispatch = noop.UnaryServer[lineplot.DispatchRequest, lineplot.DispatchResponse]{}

	// ICD
	t.ICDCheck = noop.UnaryServer[icd.CheckRequest, icd.CheckResponse]{}
	t.ICDDispatch = noop.UnaryServer[icd.DispatchRequest, icd.DispatchResponse]{}
	t.ICDImport = noop.UnaryServer[icd.ImportRequest, icd.ImportResponse]{}
	t.ICDDelete = noop.UnaryServer[icd.DeleteRequest, struct{}]{}

	// PANEL
	t.PanelCreate = noop.UnaryServer[panel.CreateRequest, panel.CreateResponse]{}
	t.PanelRetrieve = noop.UnaryServer[panel.RetrieveRequest, panel.RetrieveResponse]{}
	t.PanelDelete = noop.UnaryServer[panel.DeleteRequest, struct{}]{}
	t.PanelDispatch = noop.UnaryServer[panel.DispatchRequest, panel.DispatchResponse]{}

	// LOG
	t.LogCreate = noop.UnaryServer[log.CreateRequest, log.CreateResponse]{}
	t.LogRetrieve = noop.UnaryServer[log.RetrieveRequest, log.RetrieveResponse]{}
	t.LogDelete = noop.UnaryServer[log.DeleteRequest, struct{}]{}
	t.LogDispatch = noop.UnaryServer[log.DispatchRequest, log.DispatchResponse]{}

	// VIDEO
	t.VideoCreate = noop.UnaryServer[video.CreateRequest, video.CreateResponse]{}
	t.VideoRetrieve = noop.UnaryServer[video.RetrieveRequest, video.RetrieveResponse]{}
	t.VideoDelete = noop.UnaryServer[video.DeleteRequest, struct{}]{}
	t.VideoDispatch = noop.UnaryServer[video.DispatchRequest, video.DispatchResponse]{}

	// VIEW
	t.ViewCreate = noop.UnaryServer[view.CreateRequest, view.CreateResponse]{}
	t.ViewRetrieve = noop.UnaryServer[view.RetrieveRequest, view.RetrieveResponse]{}
	t.ViewDelete = noop.UnaryServer[view.DeleteRequest, struct{}]{}
	t.ViewDispatch = noop.UnaryServer[view.DispatchRequest, view.DispatchResponse]{}

	// TABLE
	t.TableCreate = noop.UnaryServer[table.CreateRequest, table.CreateResponse]{}
	t.TableRetrieve = noop.UnaryServer[table.RetrieveRequest, table.RetrieveResponse]{}
	t.TableDelete = noop.UnaryServer[table.DeleteRequest, struct{}]{}
	t.TableDispatch = noop.UnaryServer[table.DispatchRequest, table.DispatchResponse]{}

	// LABEL
	t.LabelCreate = noop.UnaryServer[label.CreateRequest, label.CreateResponse]{}
	t.LabelRetrieve = noop.UnaryServer[label.RetrieveRequest, label.RetrieveResponse]{}
	t.LabelDelete = noop.UnaryServer[label.DeleteRequest, struct{}]{}
	t.LabelDispatch = noop.UnaryServer[label.DispatchRequest, label.DispatchResponse]{}

	// COLOR
	t.ColorCreate = noop.UnaryServer[color.CreateRequest, color.CreateResponse]{}
	t.ColorRetrieve = noop.UnaryServer[color.RetrieveRequest, color.RetrieveResponse]{}
	t.ColorDelete = noop.UnaryServer[color.DeleteRequest, struct{}]{}
	t.ColorDispatch = noop.UnaryServer[color.DispatchRequest, color.DispatchResponse]{}
	t.ColorRetrieveBuiltins = noop.UnaryServer[
		struct{},
		color.RetrieveBuiltinsResponse,
	]{}

	// RETENTION RULE
	t.RetentionRuleCreate = noop.UnaryServer[
		retention.CreateRequest,
		retention.CreateResponse,
	]{}
	t.RetentionRuleRetrieve = noop.UnaryServer[
		retention.RetrieveRequest,
		retention.RetrieveResponse,
	]{}
	t.RetentionRuleDelete = noop.UnaryServer[retention.DeleteRequest, struct{}]{}
	t.RetentionRuleDispatch = noop.UnaryServer[
		retention.DispatchRequest,
		struct{},
	]{}
	t.RetentionRulePreview = noop.UnaryServer[
		retention.PreviewRequest,
		svcretention.Preview,
	]{}
	t.RetentionRuleApplied = noop.UnaryServer[
		retention.AppliedRequest,
		retention.AppliedResponse,
	]{}

	// CALCULATION
	t.CalculationCreate = noop.UnaryServer[
		calculation.CreateRequest,
		calculation.CreateResponse,
	]{}
	t.CalculationRetrieve = noop.UnaryServer[
		calculation.RetrieveRequest,
		calculation.RetrieveResponse,
	]{}
	t.CalculationDelete = noop.UnaryServer[calculation.DeleteRequest, struct{}]{}
	t.CalculationDispatch = noop.UnaryServer[
		calculation.DispatchRequest,
		calculation.DispatchResponse,
	]{}

	// ENUMERATION
	t.EnumerationCreate = noop.UnaryServer[
		enumeration.CreateRequest,
		enumeration.CreateResponse,
	]{}
	t.EnumerationDelete = noop.UnaryServer[enumeration.DeleteRequest, struct{}]{}
	t.EnumerationDispatch = noop.UnaryServer[enumeration.DispatchRequest, enumeration.DispatchResponse]{}
	t.EnumerationReplace = noop.UnaryServer[enumeration.ReplaceRequest, struct{}]{}
	t.EnumerationRetrieveBuiltins = noop.UnaryServer[
		struct{},
		enumeration.RetrieveBuiltinsResponse,
	]{}

	// SCALE
	t.ScaleCreate = noop.UnaryServer[scale.CreateRequest, scale.CreateResponse]{}
	t.ScaleDelete = noop.UnaryServer[scale.DeleteRequest, struct{}]{}
	t.ScaleDispatch = noop.UnaryServer[scale.DispatchRequest, scale.DispatchResponse]{}

	// TEXT STYLE
	t.TextStyleCreate = noop.UnaryServer[text.CreateRequest, text.CreateResponse]{}
	t.TextStyleRetrieve = noop.UnaryServer[text.RetrieveRequest, text.RetrieveResponse]{}
	t.TextStyleDelete = noop.UnaryServer[text.DeleteRequest, struct{}]{}
	t.TextStyleDispatch = noop.UnaryServer[text.DispatchRequest, text.DispatchResponse]{}
	t.TextStyleRetrieveBuiltins = noop.UnaryServer[
		struct{},
		text.RetrieveBuiltinsResponse,
	]{}

	// ACCESS
	t.AccessCreatePolicy = noop.UnaryServer[policy.CreateRequest, policy.CreateResponse]{}
	t.AccessDeletePolicy = noop.UnaryServer[policy.DeleteRequest, struct{}]{}
	t.AccessRetrievePolicy = noop.UnaryServer[policy.RetrieveRequest, policy.RetrieveResponse]{}
	t.AccessCreateRole = noop.UnaryServer[role.CreateRequest, role.CreateResponse]{}
	t.AccessDeleteRole = noop.UnaryServer[role.DeleteRequest, struct{}]{}
	t.AccessRetrieveRole = noop.UnaryServer[role.RetrieveRequest, role.RetrieveResponse]{}

	// SECRET
	t.SecretCreate = noop.UnaryServer[apisecret.CreateRequest, apisecret.CreateResponse]{}
	t.SecretDelete = noop.UnaryServer[apisecret.DeleteRequest, struct{}]{}
	t.SecretDispatch = noop.UnaryServer[apisecret.DispatchRequest, apisecret.DispatchResponse]{}
	t.SecretGrantCreate = noop.UnaryServer[apisecret.GrantCreateRequest, apisecret.GrantCreateResponse]{}

	// IMPORT/EXPORT
	t.ImExImport = noop.UnaryServer[imex.ImportRequest, imex.ImportResponse]{}
	t.ImExExport = noop.UnaryServer[imex.ExportRequest, imex.ExportResponse]{}

	// ARC
	t.ArcDelete = noop.UnaryServer[apiarc.DeleteRequest, struct{}]{}
	t.ArcDispatch = noop.UnaryServer[apiarc.DispatchRequest, apiarc.DispatchResponse]{}
	t.ArcUpdateTask = noop.UnaryServer[apiarc.UpdateTaskRequest, apiarc.UpdateTaskResponse]{}
	t.ArcUnitChanges = noop.UnaryServer[apiarc.UnitChangesRequest, apiarc.UnitChangesResponse]{}
	t.ArcRetrieveFolder = noop.UnaryServer[
		apiarcfolder.RetrieveRequest,
		apiarcfolder.RetrieveResponse,
	]{}
	t.ArcCreateFolder = noop.UnaryServer[
		apiarc.CreateFolderRequest,
		apiarc.CreateFolderResponse,
	]{}
	t.ArcDispatchFolder = noop.UnaryServer[apiarc.DispatchFolderRequest, apiarc.DispatchFolderResponse]{}
	t.ArcDeleteFolder = noop.UnaryServer[apiarc.DeleteFolderRequest, struct{}]{}
	t.ArcLSP = noop.StreamServer[apiarc.LSPMessage, apiarc.LSPMessage]{}

	layer.BindTo(t)
	return transports
}
