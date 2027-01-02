// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package http binds the API layer of the Core to HTTP and WebSocket endpoints. The
// Console and the TypeScript and Python clients reach the Core through it.
package http

import (
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/noop"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/access/policy"
	"github.com/synnaxlabs/synnax/pkg/api/access/role"
	"github.com/synnaxlabs/synnax/pkg/api/arc"
	arcfolder "github.com/synnaxlabs/synnax/pkg/api/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/api/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/api/auth/password"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/api/avatar"
	"github.com/synnaxlabs/synnax/pkg/api/batch"
	"github.com/synnaxlabs/synnax/pkg/api/calculation"
	canbus "github.com/synnaxlabs/synnax/pkg/api/can/bus"
	"github.com/synnaxlabs/synnax/pkg/api/certificate"
	"github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/api/color"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/synnax/pkg/api/control"
	"github.com/synnaxlabs/synnax/pkg/api/core"
	"github.com/synnaxlabs/synnax/pkg/api/enumeration"
	ethercatmaster "github.com/synnaxlabs/synnax/pkg/api/ethercat/master"
	ethercatslave "github.com/synnaxlabs/synnax/pkg/api/ethercat/slave"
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
	labjackdevice "github.com/synnaxlabs/synnax/pkg/api/labjack/device"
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
	nichassis "github.com/synnaxlabs/synnax/pkg/api/ni/chassis"
	nidevice "github.com/synnaxlabs/synnax/pkg/api/ni/device"
	"github.com/synnaxlabs/synnax/pkg/api/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/api/panel"
	"github.com/synnaxlabs/synnax/pkg/api/project"
	"github.com/synnaxlabs/synnax/pkg/api/rack"
	"github.com/synnaxlabs/synnax/pkg/api/ranger"
	"github.com/synnaxlabs/synnax/pkg/api/ranger/metadata"
	apiresource "github.com/synnaxlabs/synnax/pkg/api/resource"
	"github.com/synnaxlabs/synnax/pkg/api/retention"
	rtspcamera "github.com/synnaxlabs/synnax/pkg/api/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/api/scale"
	"github.com/synnaxlabs/synnax/pkg/api/schematic"
	"github.com/synnaxlabs/synnax/pkg/api/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/api/secret"
	serialport "github.com/synnaxlabs/synnax/pkg/api/serial/port"
	"github.com/synnaxlabs/synnax/pkg/api/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/api/status"
	"github.com/synnaxlabs/synnax/pkg/api/table"
	"github.com/synnaxlabs/synnax/pkg/api/task"
	tcpserver "github.com/synnaxlabs/synnax/pkg/api/tcp/server"
	"github.com/synnaxlabs/synnax/pkg/api/text"
	udpsocket "github.com/synnaxlabs/synnax/pkg/api/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/api/user"
	"github.com/synnaxlabs/synnax/pkg/api/video"
	"github.com/synnaxlabs/synnax/pkg/api/view"
	websocketserver "github.com/synnaxlabs/synnax/pkg/api/websocket/server"
	"github.com/synnaxlabs/synnax/pkg/service/metrics/load"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	svcretention "github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/encoding/zip"
)

// documentSizeLimit is the size in bytes of the largest dispatch to a document that a
// person edits. The undo of a large delete sends every deleted part back. The Core
// needs several times this in memory while it applies one.
const documentSizeLimit = 32 << 20

// Bind registers an HTTP endpoint for every API service onto router and binds the API
// layer's handlers and middleware to them. Every route of router reads the session
// cookie, also one that router held before the call. The frame codec resolves channel
// keys through the API layer's channel service.
func Bind(layer *api.Layer, router *http.Router) {
	framerServerOption := framer.WithCodec(
		layer.Channel,
		router.StreamMessageSizeLimit(),
	)
	csvEncoder := framer.NewCSVEncoder()
	documents := http.NewLargeRequests(documentSizeLimit)
	linkConnect := router.NewRawServer("GET /api/v1/link/connect")
	linkConnect.BindHandler(layer.Link.Connect)
	linkPass := router.NewRawServer("/api/v1/link/{key}/{path...}")
	linkPass.BindHandler(layer.Link.Pass)
	t := api.Transport{
		// AUTH
		AuthMethods: unary[struct{}, auth.MethodsResponse](
			router,
			"/api/v1/auth/methods",
		),
		AuthSessionCreate: unary[session.CreateRequest, session.CreateResponse](
			router,
			"/api/v1/auth/session/create",
		),
		AuthSessionRenew: unary[struct{}, session.RenewResponse](
			router,
			"/api/v1/auth/session/renew",
		),
		AuthSessionRetrieve: unary[session.RetrieveRequest, session.RetrieveResponse](
			router,
			"/api/v1/auth/session/retrieve",
		),
		AuthSessionDelete: unary[session.DeleteRequest, struct{}](
			router,
			"/api/v1/auth/session/delete",
		),
		AuthAPIKeyCreate: unary[apikey.CreateRequest, apikey.CreateResponse](
			router,
			"/api/v1/auth/api-key/create",
		),
		AuthAPIKeyRetrieve: unary[apikey.RetrieveRequest, apikey.RetrieveResponse](
			router,
			"/api/v1/auth/api-key/retrieve",
		),
		AuthAPIKeyDelete: unary[apikey.DeleteRequest, struct{}](
			router,
			"/api/v1/auth/api-key/delete",
		),
		AuthAPIKeyRotate: unary[apikey.RotateRequest, apikey.CreateResponse](
			router,
			"/api/v1/auth/api-key/rotate",
		),
		AuthOIDCLink: unary[oidc.LinkRequest, oidc.LinkResponse](
			router,
			"/api/v1/auth/oidc/link",
		),
		AuthOIDCRetrieve: unary[oidc.RetrieveRequest, oidc.RetrieveResponse](
			router,
			"/api/v1/auth/oidc/retrieve",
		),
		AuthOIDCUnlink: unary[oidc.UnlinkRequest, struct{}](
			router,
			"/api/v1/auth/oidc/unlink",
		),
		AuthOIDCInviteCreate: unary[oidc.CreateInviteRequest, oidc.CreateInviteResponse](
			router,
			"/api/v1/auth/oidc/invite/create",
		),
		AuthOIDCInviteRetrieve: unary[
			oidc.RetrieveInvitesRequest,
			oidc.RetrieveInvitesResponse,
		](router, "/api/v1/auth/oidc/invite/retrieve"),
		AuthOIDCInviteDelete: unary[oidc.DeleteInvitesRequest, struct{}](
			router,
			"/api/v1/auth/oidc/invite/delete",
		),
		AuthOIDCInviteRedeem: unary[oidc.RedeemInviteRequest, session.CreateResponse](
			router,
			"/api/v1/auth/oidc/invite/redeem",
		),
		AuthOIDCInviteRedeemWithPassword: unary[
			oidc.RedeemInviteWithPasswordRequest,
			session.CreateResponse,
		](router, "/api/v1/auth/oidc/invite/redeem-password"),
		AuthPasswordCreate: unary[password.CreateRequest, struct{}](
			router,
			"/api/v1/auth/password/create",
		),
		AuthPasswordRetrieve: unary[
			password.RetrieveRequest,
			password.RetrieveResponse,
		](router, "/api/v1/auth/password/retrieve"),
		AuthPasswordDispatch: unary[password.DispatchRequest, password.DispatchResponse](
			router,
			"/api/v1/auth/password/dispatch",
		),
		AuthPasswordSet: unary[password.SetRequest, password.SetResponse](
			router,
			"/api/v1/auth/password/set",
		),

		// AVATAR
		AvatarSet: unary[avatar.SetRequest, struct{}](
			router,
			"/api/v1/avatar/set",
		),
		AvatarRemove: unary[avatar.RemoveRequest, struct{}](
			router,
			"/api/v1/avatar/remove",
		),
		AvatarReset: unary[avatar.ResetRequest, struct{}](
			router,
			"/api/v1/avatar/reset",
		),
		AvatarRetrieve: unary[avatar.RetrieveRequest, avatar.RetrieveResponse](
			router,
			"/api/v1/avatar/retrieve",
		),

		// USER
		UserCreate: unary[user.CreateRequest, user.CreateResponse](
			router,
			"/api/v1/user/create",
		),
		UserDelete: unary[user.DeleteRequest, struct{}](
			router,
			"/api/v1/user/delete",
		),
		UserRetrieve: unary[user.RetrieveRequest, user.RetrieveResponse](
			router,
			"/api/v1/user/retrieve",
		),
		UserDispatch: unary[user.DispatchRequest, user.DispatchResponse](
			router,
			"/api/v1"+api.PathUserDispatch,
		),

		// CHANNEL
		ChannelCreate: unary[channel.CreateRequest, channel.CreateResponse](
			router,
			"/api/v1/channel/create",
		),
		ChannelRetrieve: unary[channel.RetrieveRequest, channel.RetrieveResponse](
			router,
			"/api/v1/channel/retrieve",
		),
		ChannelDelete: unary[channel.DeleteRequest, channel.DeleteResponse](
			router,
			"/api/v1/channel/delete",
		),
		ImpactPlan: unary[apiimpact.PlanRequest, apiimpact.Response](
			router,
			"/api/v1/impact/plan",
		),
		ImpactApply: unary[apiimpact.ApplyRequest, apiimpact.Response](
			router,
			"/api/v1/impact/apply",
		),
		ImpactImportPlan: unary[apiimpact.ImportFile, apiimpact.Response](
			router,
			"/api/v1/impact/import/plan",
			http.WithRequestDecoders(apiimpact.FileDecoder),
		),
		ImpactImportApply: unary[apiimpact.ImportFile, apiimpact.Response](
			router,
			"/api/v1/impact/import/apply",
			http.WithRequestDecoders(apiimpact.FileDecoder),
		),
		ChannelCountLimited: unary[
			channel.CountLimitedRequest,
			channel.CountLimitedResponse,
		](router, "/api/v1/channel/count-limited"),
		ChannelDispatch: unary[channel.DispatchRequest, channel.DispatchResponse](
			router,
			"/api/v1"+api.PathChannelDispatch,
		),

		// CONNECTIVITY
		ConnectivityCheck: unary[connectivity.CheckRequest, connectivity.CheckResponse](
			router,
			"/api/v1/connectivity/check",
		),

		// CORE
		CoreRename: unary[core.RenameRequest, struct{}](
			router,
			"/api/v1/core/rename",
		),
		CoreBackup: unary[struct{}, core.BackupResponse](
			router,
			"/api/v1/core/backup",
			http.WithResponseEncoders(backupEncoder{}),
			// The files of the store are compressed already.
			http.WithStreamingResponse(),
		),

		// LICENSE
		LicenseRetrieve: unary[license.RetrieveRequest, license.RetrieveResponse](
			router,
			"/api/v1/license/retrieve",
		),
		LicenseActivate: unary[license.ActivateRequest, license.ActivateResponse](
			router,
			"/api/v1/license/activate",
		),
		LicenseDeactivate: unary[license.DeactivateRequest, license.DeactivateResponse](
			router,
			"/api/v1/license/deactivate",
		),
		// INSTALLATION
		InstallationRetrieve: unary[installation.RetrieveRequest, installation.RetrieveResponse](
			router,
			"/api/v1/installation/retrieve",
		),
		InstallationRetrieveLog: unary[installation.RetrieveLogRequest, installation.RetrieveLogResponse](
			router,
			"/api/v1/installation/log/retrieve",
		),
		InstallationSupportFile: unary[installation.SupportFileRequest, installation.SupportFileResponse](
			router,
			"/api/v1/installation/support-file",
			http.WithResponseEncoders(http.NewEncoder(zip.Codec)),
		),
		InstallationRestart: unary[installation.RestartRequest, struct{}](
			router,
			"/api/v1/installation/restart",
		),
		InstallationUpdate: unary[installation.UpdateRequest, struct{}](
			router,
			"/api/v1/installation/update",
		),
		InstallationResumeUpdate: unary[installation.ResumeUpdateRequest, struct{}](
			router,
			"/api/v1/installation/update/resume",
		),
		InstallationCancelUpdate: unary[installation.CancelUpdateRequest, struct{}](
			router,
			"/api/v1/installation/update/cancel",
		),

		// FRAME
		FrameWriter: stream[framer.WriterRequest, framer.WriterResponse](
			router,
			"/api/v1/frame/write",
			framerServerOption,
		),
		FrameIterator: stream[framer.IteratorRequest, framer.IteratorResponse](
			router,
			"/api/v1/frame/iterate",
			framerServerOption,
		),
		FrameStreamer: stream[framer.StreamerRequest, framer.StreamerResponse](
			router,
			"/api/v1/frame/stream",
			framerServerOption,
		),
		FrameDelete: unary[framer.DeleteRequest, struct{}](
			router,
			"/api/v1/frame/delete",
		),
		// This is no field of a delete request: an older Core ignores a field that it
		// does not know, and would delete the samples in the ranges.
		FrameDeleteOutsideRanges: unary[framer.DeleteRequest, struct{}](
			router,
			"/api/v1/frame/delete/outside-ranges",
		),
		FrameDeletePreview: unary[framer.PreviewDeleteRequest, framer.DeletePreview](
			router,
			"/api/v1/frame/delete/preview",
		),
		MetricsLoadRetrieve: unary[metrics.RetrieveLoadRequest, load.Load](
			router,
			"/api/v1/metrics/load/retrieve",
		),
		FrameDiskUsage: unary[framer.DiskUsageRequest, framer.DiskUsage](
			router,
			"/api/v1/frame/disk-usage",
		),
		FrameTimesWithData: unary[framer.TimesWithDataRequest, framer.TimesWithDataResponse](
			router,
			"/api/v1/frame/times-with-data",
		),
		FrameRead: unary[framer.ReadRequest, framer.ReadResponse](
			router,
			"/api/v1/frame/read",
			http.WithResponseEncoders(
				framer.NewFrameEncoder(layer.Errors()),
				csvEncoder,
				framer.NewTDMSEncoder(),
			),
			// CSV is decimal text and compresses by 70% or more. Frame and TDMS
			// bodies are binary samples: gzip shrinks them by under 10% and costs more
			// time than the smaller body saves on all but a slow link.
			http.WithStreamingResponse(csvEncoder),
		),

		// CONTROL
		ControlRetrieve: unary[control.RetrieveRequest, control.RetrieveResponse](
			router,
			"/api/v1/control/retrieve",
		),

		// RESOURCE
		ResourceSearch: unary[apiresource.SearchRequest, apiresource.SearchResponse](
			router,
			"/api/v1/resource/search",
		),
		ResourceRetrieve: unary[apiresource.RetrieveRequest, apiresource.RetrieveResponse](
			router,
			"/api/v1/resource/retrieve",
		),

		// GROUP
		GroupCreate: unary[group.CreateRequest, group.CreateResponse](
			router,
			"/api/v1"+api.PathGroupCreate,
		),
		GroupDelete: unary[group.DeleteRequest, struct{}](
			router,
			"/api/v1"+api.PathGroupDelete,
		),
		GroupDispatch: unary[group.DispatchRequest, group.DispatchResponse](
			router,
			"/api/v1"+api.PathGroupDispatch,
		),
		GroupRetrieve: unary[group.RetrieveRequest, group.RetrieveResponse](
			router,
			"/api/v1/group/retrieve",
		),
		Batch: unary[batch.ExecRequest, batch.ExecResponse](
			router,
			"/api/v1/batch",
		),

		// RANGE
		RangeRetrieve: unary[ranger.RetrieveRequest, ranger.RetrieveResponse](
			router,
			"/api/v1/range/retrieve",
		),
		RangeCreate: unary[ranger.CreateRequest, ranger.CreateResponse](
			router,
			"/api/v1/range/create",
		),
		RangeDelete: unary[ranger.DeleteRequest, struct{}](
			router,
			"/api/v1/range/delete",
		),
		RangeDispatch: unary[ranger.DispatchRequest, ranger.DispatchResponse](
			router,
			"/api/v1"+api.PathRangeDispatch,
		),
		RangeAttachConfiguration: unary[
			ranger.AttachConfigurationRequest,
			ranger.AttachConfigurationResponse,
		](router, "/api/v1/range/attach-configuration"),

		// RANGE METADATA
		RangeMetadataCreate: unary[metadata.CreateRequest, metadata.CreateResponse](
			router,
			"/api/v1"+api.PathRangeMetadataCreate,
		),
		RangeMetadataRetrieve: unary[metadata.RetrieveRequest, metadata.RetrieveResponse](
			router,
			"/api/v1/range/metadata/retrieve",
		),
		RangeMetadataDelete: unary[metadata.DeleteRequest, struct{}](
			router,
			"/api/v1/range/metadata/delete",
		),
		RangeMetadataDispatch: unary[metadata.DispatchRequest, metadata.DispatchResponse](
			router,
			"/api/v1"+api.PathRangeMetadataDispatch,
		),

		// PROJECT
		ProjectCreate: unary[project.CreateRequest, project.CreateResponse](
			router,
			"/api/v1/project/create",
		),
		ProjectRetrieve: unary[project.RetrieveRequest, project.RetrieveResponse](
			router,
			"/api/v1/project/retrieve",
		),
		ProjectDelete: unary[project.DeleteRequest, struct{}](
			router,
			"/api/v1/project/delete",
		),
		ProjectDispatch: unary[project.DispatchRequest, project.DispatchResponse](
			router,
			"/api/v1"+api.PathProjectDispatch,
		),
		ProjectExport: unary[project.ExportRequest, project.ExportResponse](
			router,
			"/api/v1/project/export",
			http.WithResponseEncoders(http.NewEncoder(zip.Codec)),
		),
		ProjectImport: unary[project.ImportRequest, project.ImportResponse](
			router,
			"/api/v1/project/import",
			http.WithRequestDecoders(zip.Codec),
		),

		// SCHEMATIC
		SchematicCreate: unary[schematic.CreateRequest, schematic.CreateResponse](
			router,
			"/api/v1/schematic/create",
		),
		SchematicRetrieve: unary[schematic.RetrieveRequest, schematic.RetrieveResponse](
			router,
			"/api/v1/schematic/retrieve",
		),
		SchematicDelete: unary[schematic.DeleteRequest, struct{}](
			router,
			"/api/v1/schematic/delete",
		),
		SchematicDispatch: largeUnary[schematic.DispatchRequest, schematic.DispatchResponse](
			router,
			"/api/v1"+api.PathSchematicDispatch,
			documents,
		),

		// SCHEMATIC SYMBOL
		SchematicSymbolCreate: unary[symbol.CreateRequest, symbol.CreateResponse](
			router,
			"/api/v1/schematic/symbol/create",
		),
		SchematicSymbolRetrieve: unary[symbol.RetrieveRequest, symbol.RetrieveResponse](
			router,
			"/api/v1/schematic/symbol/retrieve",
		),
		SchematicSymbolDelete: unary[symbol.DeleteRequest, struct{}](
			router,
			"/api/v1/schematic/symbol/delete",
		),
		SchematicSymbolDispatch: unary[symbol.DispatchRequest, symbol.DispatchResponse](
			router,
			"/api/v1"+api.PathSchematicSymbolDispatch,
		),
		SchematicSymbolExportGroup: unary[symbol.ExportGroupRequest, symbol.ExportGroupResponse](
			router,
			"/api/v1/schematic/symbol/group/export",
			http.WithResponseEncoders(http.NewEncoder(zip.Codec)),
		),
		SchematicSymbolImportGroup: unary[symbol.ImportGroupRequest, symbol.ImportGroupResponse](
			router,
			"/api/v1/schematic/symbol/group/import",
			http.WithRequestDecoders(zip.Codec),
		),
		SchematicSymbolDeleteGroup: unary[symbol.DeleteGroupRequest, struct{}](
			router,
			"/api/v1/schematic/symbol/group/delete",
		),
		SchematicSymbolRetrieveBuiltins: unary[
			struct{},
			symbol.RetrieveBuiltinsResponse,
		](router, "/api/v1/schematic/symbol/retrieve-builtins"),

		// LINE PLOT
		LinePlotCreate: unary[lineplot.CreateRequest, lineplot.CreateResponse](
			router,
			"/api/v1/lineplot/create",
		),
		LinePlotRetrieve: unary[lineplot.RetrieveRequest, lineplot.RetrieveResponse](
			router,
			"/api/v1/lineplot/retrieve",
		),
		LinePlotDelete: unary[lineplot.DeleteRequest, struct{}](
			router,
			"/api/v1/lineplot/delete",
		),
		LinePlotDispatch: largeUnary[lineplot.DispatchRequest, lineplot.DispatchResponse](
			router,
			"/api/v1"+api.PathLinePlotDispatch,
			documents,
		),

		// ICD
		ICDCreate: unary[icd.CreateRequest, icd.CreateResponse](
			router,
			"/api/v1"+api.PathICDCreate,
		),
		ICDRetrieve: unary[icd.RetrieveRequest, icd.RetrieveResponse](
			router,
			"/api/v1/icd/retrieve",
		),
		ICDCheck: unary[icd.CheckRequest, icd.CheckResponse](
			router,
			"/api/v1/icd/check",
		),
		ICDShapes: unary[icd.ShapesRequest, icd.ShapesResponse](
			router,
			"/api/v1/icd/shapes",
		),
		ICDDispatch: unary[icd.DispatchRequest, icd.DispatchResponse](
			router,
			"/api/v1"+api.PathICDDispatch,
		),
		ICDImport: unary[icd.ImportRequest, icd.ImportResponse](
			router,
			"/api/v1/icd/import",
		),
		ICDDelete: unary[icd.DeleteRequest, struct{}](router, "/api/v1/icd/delete"),

		// PANEL
		PanelCreate: unary[panel.CreateRequest, panel.CreateResponse](
			router,
			"/api/v1/panel/create",
		),
		PanelRetrieve: unary[panel.RetrieveRequest, panel.RetrieveResponse](
			router,
			"/api/v1/panel/retrieve",
		),
		PanelDelete: unary[panel.DeleteRequest, struct{}](
			router,
			"/api/v1/panel/delete",
		),
		PanelDispatch: largeUnary[panel.DispatchRequest, panel.DispatchResponse](
			router,
			"/api/v1"+api.PathPanelDispatch,
			documents,
		),

		// LOG
		LogCreate: unary[log.CreateRequest, log.CreateResponse](
			router,
			"/api/v1/log/create",
		),
		LogRetrieve: unary[log.RetrieveRequest, log.RetrieveResponse](
			router,
			"/api/v1/log/retrieve",
		),
		LogDelete: unary[log.DeleteRequest, struct{}](router, "/api/v1/log/delete"),
		LogDispatch: largeUnary[log.DispatchRequest, log.DispatchResponse](
			router,
			"/api/v1"+api.PathLogDispatch,
			documents,
		),

		// VIDEO
		VideoCreate: unary[video.CreateRequest, video.CreateResponse](
			router,
			"/api/v1/video/create",
		),
		VideoRetrieve: unary[video.RetrieveRequest, video.RetrieveResponse](
			router,
			"/api/v1/video/retrieve",
		),
		VideoDelete: unary[video.DeleteRequest, struct{}](
			router,
			"/api/v1/video/delete",
		),
		VideoDispatch: largeUnary[video.DispatchRequest, video.DispatchResponse](
			router,
			"/api/v1"+api.PathVideoDispatch,
			documents,
		),

		// TABLE
		TableCreate: unary[table.CreateRequest, table.CreateResponse](
			router,
			"/api/v1/table/create",
		),
		TableRetrieve: unary[table.RetrieveRequest, table.RetrieveResponse](
			router,
			"/api/v1/table/retrieve",
		),
		TableDelete: unary[table.DeleteRequest, struct{}](
			router,
			"/api/v1/table/delete",
		),
		TableDispatch: largeUnary[table.DispatchRequest, table.DispatchResponse](
			router,
			"/api/v1"+api.PathTableDispatch,
			documents,
		),

		// LABEL
		LabelCreate: unary[label.CreateRequest, label.CreateResponse](
			router,
			"/api/v1/label/create",
		),
		LabelRetrieve: unary[label.RetrieveRequest, label.RetrieveResponse](
			router,
			"/api/v1/label/retrieve",
		),
		LabelDelete: unary[label.DeleteRequest, struct{}](
			router,
			"/api/v1/label/delete",
		),
		LabelDispatch: unary[label.DispatchRequest, label.DispatchResponse](
			router,
			"/api/v1"+api.PathLabelDispatch,
		),

		// COLOR
		ColorCreate: unary[color.CreateRequest, color.CreateResponse](
			router,
			"/api/v1/color/create",
		),
		ColorRetrieve: unary[color.RetrieveRequest, color.RetrieveResponse](
			router,
			"/api/v1/color/retrieve",
		),
		ColorDelete: unary[color.DeleteRequest, struct{}](
			router,
			"/api/v1"+api.PathColorDelete,
		),
		ColorDispatch: unary[color.DispatchRequest, color.DispatchResponse](
			router,
			"/api/v1"+api.PathColorDispatch,
		),
		ColorRetrieveBuiltins: unary[struct{}, color.RetrieveBuiltinsResponse](
			router,
			"/api/v1/color/retrieve-builtins",
		),

		// RETENTION RULE
		RetentionRuleCreate: unary[retention.CreateRequest, retention.CreateResponse](
			router,
			"/api/v1/retention/rule/create",
		),
		RetentionRuleRetrieve: unary[retention.RetrieveRequest, retention.RetrieveResponse](
			router,
			"/api/v1/retention/rule/retrieve",
		),
		RetentionRuleDelete: unary[retention.DeleteRequest, struct{}](
			router,
			"/api/v1/retention/rule/delete",
		),
		RetentionRuleDispatch: unary[retention.DispatchRequest, struct{}](
			router,
			"/api/v1"+api.PathRetentionRuleDispatch,
		),
		RetentionRulePreview: unary[retention.PreviewRequest, svcretention.Preview](
			router,
			"/api/v1/retention/rule/preview",
		),
		RetentionRuleApplied: unary[retention.AppliedRequest, retention.AppliedResponse](
			router,
			"/api/v1/retention/rule/applied",
		),

		// CALCULATION
		CalculationCreate: unary[
			calculation.CreateRequest,
			calculation.CreateResponse,
		](router, "/api/v1/calculation/create"),
		CalculationRetrieve: unary[
			calculation.RetrieveRequest,
			calculation.RetrieveResponse,
		](router, "/api/v1/calculation/retrieve"),
		CalculationDelete: unary[calculation.DeleteRequest, struct{}](
			router,
			"/api/v1/calculation/delete",
		),
		CalculationDispatch: unary[calculation.DispatchRequest, calculation.DispatchResponse](
			router,
			"/api/v1/calculation/dispatch",
		),

		// ENUMERATION
		EnumerationCreate: unary[
			enumeration.CreateRequest,
			enumeration.CreateResponse,
		](router, "/api/v1"+api.PathEnumerationCreate),
		EnumerationRetrieve: unary[
			enumeration.RetrieveRequest,
			enumeration.RetrieveResponse,
		](router, "/api/v1/enumeration/retrieve"),
		EnumerationDelete: unary[enumeration.DeleteRequest, struct{}](
			router,
			"/api/v1"+api.PathEnumerationDelete,
		),
		EnumerationDispatch: unary[enumeration.DispatchRequest, enumeration.DispatchResponse](
			router,
			"/api/v1"+api.PathEnumerationDispatch,
		),
		EnumerationReplace: unary[enumeration.ReplaceRequest, struct{}](
			router,
			"/api/v1/enumeration/replace",
		),
		EnumerationRetrieveBuiltins: unary[
			struct{},
			enumeration.RetrieveBuiltinsResponse,
		](router, "/api/v1/enumeration/retrieve-builtins"),

		// SCALE
		ScaleCreate: unary[scale.CreateRequest, scale.CreateResponse](
			router,
			"/api/v1"+api.PathScaleCreate,
		),
		ScaleRetrieve: unary[scale.RetrieveRequest, scale.RetrieveResponse](
			router,
			"/api/v1/scale/retrieve",
		),
		ScaleDelete: unary[scale.DeleteRequest, struct{}](
			router,
			"/api/v1"+api.PathScaleDelete,
		),
		ScaleDispatch: unary[scale.DispatchRequest, scale.DispatchResponse](
			router,
			"/api/v1"+api.PathScaleDispatch,
		),
		// TEXT STYLE
		TextStyleCreate: unary[text.CreateRequest, text.CreateResponse](
			router,
			"/api/v1"+api.PathTextStyleCreate,
		),
		TextStyleRetrieve: unary[text.RetrieveRequest, text.RetrieveResponse](
			router,
			"/api/v1/text/style/retrieve",
		),
		TextStyleDelete: unary[text.DeleteRequest, struct{}](
			router,
			"/api/v1"+api.PathTextStyleDelete,
		),
		TextStyleDispatch: unary[text.DispatchRequest, text.DispatchResponse](
			router,
			"/api/v1"+api.PathTextStyleDispatch,
		),
		TextStyleRetrieveBuiltins: unary[struct{}, text.RetrieveBuiltinsResponse](
			router,
			"/api/v1/text/style/retrieve-builtins",
		),

		// RACK
		RackCreate: unary[rack.CreateRequest, rack.CreateResponse](
			router,
			"/api/v1/rack/create",
		),
		RackRetrieve: unary[rack.RetrieveRequest, rack.RetrieveResponse](
			router,
			"/api/v1/rack/retrieve",
		),
		RackDelete: unary[rack.DeleteRequest, struct{}](
			router,
			"/api/v1/rack/delete",
		),
		RackDispatch: unary[rack.DispatchRequest, rack.DispatchResponse](
			router,
			"/api/v1"+api.PathRackDispatch,
		),
		// Racks alone write their logs, through gRPC.
		RackWriteLog: noop.UnaryServer[rack.WriteLogRequest, struct{}]{},
		RackRetrieveLog: unary[rack.RetrieveLogRequest, rack.RetrieveLogResponse](
			router,
			"/api/v1/rack/log/retrieve",
		),
		// Racks alone check for updates, through gRPC.
		RackCheckUpdate: noop.UnaryServer[update.Check, update.Answer]{},
		RackRequestUpdate: unary[rack.RequestUpdateRequest, struct{}](
			router,
			"/api/v1/rack/update/request",
		),
		RackRetrieveUpdate: unary[
			rack.RetrieveUpdateRequest,
			rack.RetrieveUpdateResponse,
		](router, "/api/v1/rack/update/retrieve"),

		// TASK
		TaskCreate: unary[task.CreateRequest, task.CreateResponse](
			router,
			"/api/v1/task/create",
		),
		TaskRetrieve: unary[task.RetrieveRequest, task.RetrieveResponse](
			router,
			"/api/v1/task/retrieve",
		),
		TaskDelete: unary[task.DeleteRequest, struct{}](
			router,
			"/api/v1/task/delete",
		),
		TaskDispatch: unary[task.DispatchRequest, task.DispatchResponse](
			router,
			"/api/v1"+api.PathTaskDispatch,
		),
		TaskProvision: unary[task.ProvisionRequest, task.ProvisionResponse](
			router,
			"/api/v1/task/provision",
		),
		TaskChangeSource: unary[task.ChangeSourceRequest, task.ChangeSourceResponse](
			router,
			"/api/v1/task/change-source",
		),
		// The Driver alone stores tares, through gRPC.
		TaskTare: noop.UnaryServer[task.TareRequest, struct{}]{},

		// NI DEVICE
		NIDeviceCreate: unary[nidevice.CreateRequest, nidevice.CreateResponse](
			router,
			"/api/v1/ni/device/create",
		),
		NIDeviceRetrieve: unary[nidevice.RetrieveRequest, nidevice.RetrieveResponse](
			router,
			"/api/v1/ni/device/retrieve",
		),
		NIDeviceDispatch: unary[nidevice.DispatchRequest, nidevice.DispatchResponse](
			router,
			"/api/v1"+api.PathNIDeviceDispatch,
		),
		NIDeviceDelete: unary[nidevice.DeleteRequest, struct{}](
			router,
			"/api/v1/ni/device/delete",
		),
		NIDeviceReplace: unary[nidevice.ReplaceRequest, nidevice.ReplaceResponse](
			router,
			"/api/v1/ni/device/replace",
		),

		// NI CHASSIS
		NIChassisCreate: unary[nichassis.CreateRequest, nichassis.CreateResponse](
			router,
			"/api/v1/ni/chassis/create",
		),
		NIChassisRetrieve: unary[nichassis.RetrieveRequest, nichassis.RetrieveResponse](
			router,
			"/api/v1/ni/chassis/retrieve",
		),
		NIChassisDispatch: unary[nichassis.DispatchRequest, nichassis.DispatchResponse](
			router,
			"/api/v1"+api.PathNIChassisDispatch,
		),
		NIChassisDelete: unary[nichassis.DeleteRequest, struct{}](
			router,
			"/api/v1/ni/chassis/delete",
		),

		// OPC UA SERVER
		OPCUAServerCreate: unary[server.CreateRequest, server.CreateResponse](
			router,
			"/api/v1/opcua/server/create",
		),
		OPCUAServerRetrieve: unary[server.RetrieveRequest, server.RetrieveResponse](
			router,
			"/api/v1/opcua/server/retrieve",
		),
		OPCUAServerDispatch: unary[server.DispatchRequest, struct{}](
			router,
			"/api/v1"+api.PathOPCUAServerDispatch,
		),
		OPCUAServerDelete: unary[server.DeleteRequest, struct{}](
			router,
			"/api/v1/opcua/server/delete",
		),
		// HTTP SERVER
		HTTPServerCreate: unary[
			httpserver.CreateRequest,
			httpserver.CreateResponse,
		](router, "/api/v1/http/server/create"),
		HTTPServerRetrieve: unary[
			httpserver.RetrieveRequest,
			httpserver.RetrieveResponse,
		](router, "/api/v1/http/server/retrieve"),
		HTTPServerDispatch: unary[httpserver.DispatchRequest, struct{}](
			router,
			"/api/v1/http/server/dispatch",
		),
		HTTPServerDelete: unary[httpserver.DeleteRequest, struct{}](
			router,
			"/api/v1/http/server/delete",
		),
		// KAFKA CLUSTER
		KafkaClusterCreate: unary[
			kafkacluster.CreateRequest,
			kafkacluster.CreateResponse,
		](router, "/api/v1/kafka/cluster/create"),
		KafkaClusterRetrieve: unary[
			kafkacluster.RetrieveRequest,
			kafkacluster.RetrieveResponse,
		](router, "/api/v1/kafka/cluster/retrieve"),
		KafkaClusterDispatch: unary[kafkacluster.DispatchRequest, struct{}](
			router,
			"/api/v1/kafka/cluster/dispatch",
		),
		KafkaClusterDelete: unary[kafkacluster.DeleteRequest, struct{}](
			router,
			"/api/v1/kafka/cluster/delete",
		),

		// LOGIX CONTROLLER
		LogixControllerCreate: unary[
			logixcontroller.CreateRequest,
			logixcontroller.CreateResponse,
		](router, "/api/v1/logix/controller/create"),
		LogixControllerRetrieve: unary[
			logixcontroller.RetrieveRequest,
			logixcontroller.RetrieveResponse,
		](router, "/api/v1/logix/controller/retrieve"),
		LogixControllerDispatch: unary[logixcontroller.DispatchRequest, struct{}](
			router,
			"/api/v1/logix/controller/dispatch",
		),
		LogixControllerDelete: unary[logixcontroller.DeleteRequest, struct{}](
			router,
			"/api/v1/logix/controller/delete",
		),

		// MODBUS SERVER
		ModbusServerCreate: unary[
			modbusserver.CreateRequest,
			modbusserver.CreateResponse,
		](router, "/api/v1/modbus/server/create"),
		ModbusServerRetrieve: unary[
			modbusserver.RetrieveRequest,
			modbusserver.RetrieveResponse,
		](router, "/api/v1/modbus/server/retrieve"),
		ModbusServerDispatch: unary[modbusserver.DispatchRequest, struct{}](
			router,
			"/api/v1/modbus/server/dispatch",
		),
		ModbusServerDelete: unary[modbusserver.DeleteRequest, struct{}](
			router,
			"/api/v1/modbus/server/delete",
		),

		// LABJACK DEVICE
		LabJackDeviceCreate: unary[labjackdevice.CreateRequest, labjackdevice.CreateResponse](
			router,
			"/api/v1/labjack/device/create",
		),
		LabJackDeviceRetrieve: unary[labjackdevice.RetrieveRequest, labjackdevice.RetrieveResponse](
			router,
			"/api/v1/labjack/device/retrieve",
		),
		LabJackDeviceDispatch: unary[labjackdevice.DispatchRequest, labjackdevice.DispatchResponse](
			router,
			"/api/v1"+api.PathLabJackDeviceDispatch,
		),
		LabJackDeviceDelete: unary[labjackdevice.DeleteRequest, struct{}](
			router,
			"/api/v1/labjack/device/delete",
		),
		LabJackDeviceReplace: unary[labjackdevice.ReplaceRequest, labjackdevice.ReplaceResponse](
			router,
			"/api/v1/labjack/device/replace",
		),
		// MQTT BROKER
		MQTTBrokerCreate: unary[
			mqttbroker.CreateRequest,
			mqttbroker.CreateResponse,
		](router, "/api/v1/mqtt/broker/create"),
		MQTTBrokerRetrieve: unary[
			mqttbroker.RetrieveRequest,
			mqttbroker.RetrieveResponse,
		](router, "/api/v1/mqtt/broker/retrieve"),
		MQTTBrokerDispatch: unary[mqttbroker.DispatchRequest, struct{}](
			router,
			"/api/v1/mqtt/broker/dispatch",
		),
		MQTTBrokerDelete: unary[mqttbroker.DeleteRequest, struct{}](
			router,
			"/api/v1/mqtt/broker/delete",
		),

		// ETHERCAT MASTER
		EtherCATMasterCreate: unary[ethercatmaster.CreateRequest, ethercatmaster.CreateResponse](
			router,
			"/api/v1/ethercat/master/create",
		),
		EtherCATMasterRetrieve: unary[ethercatmaster.RetrieveRequest, ethercatmaster.RetrieveResponse](
			router,
			"/api/v1/ethercat/master/retrieve",
		),
		EtherCATMasterDispatch: unary[ethercatmaster.DispatchRequest, ethercatmaster.DispatchResponse](
			router,
			"/api/v1/ethercat/master/dispatch",
		),
		EtherCATMasterDelete: unary[ethercatmaster.DeleteRequest, struct{}](
			router,
			"/api/v1/ethercat/master/delete",
		),

		// ETHERCAT SLAVE
		EtherCATSlaveCreate: unary[ethercatslave.CreateRequest, ethercatslave.CreateResponse](
			router,
			"/api/v1/ethercat/slave/create",
		),
		EtherCATSlaveRetrieve: unary[ethercatslave.RetrieveRequest, ethercatslave.RetrieveResponse](
			router,
			"/api/v1/ethercat/slave/retrieve",
		),
		EtherCATSlaveDispatch: unary[ethercatslave.DispatchRequest, ethercatslave.DispatchResponse](
			router,
			"/api/v1/ethercat/slave/dispatch",
		),
		EtherCATSlaveDelete: unary[ethercatslave.DeleteRequest, struct{}](
			router,
			"/api/v1/ethercat/slave/delete",
		),
		// LINK
		LinkCreate: unary[link.CreateRequest, link.CreateResponse](
			router,
			"/api/v1/link/create",
		),
		LinkRetrieve: unary[link.RetrieveRequest, link.RetrieveResponse](
			router,
			"/api/v1/link/retrieve",
		),
		LinkTrafficRetrieve: unary[link.RetrieveTrafficRequest, link.RetrieveTrafficResponse](
			router,
			"/api/v1/link/traffic/retrieve",
		),
		LinkDispatch: unary[link.DispatchRequest, struct{}](
			router,
			"/api/v1/link/dispatch",
		),
		LinkDelete: unary[link.DeleteRequest, struct{}](
			router,
			"/api/v1/link/delete",
		),
		LinkBackupRetrieve: unary[struct{}, linkbackup.RetrieveResponse](
			router,
			"/api/v1/link/backup/retrieve",
		),
		LinkBackupDownload: unary[
			linkbackup.DownloadRequest,
			linkbackup.DownloadResponse,
		](
			router,
			"/api/v1/link/backup/download",
			http.WithResponseEncoders(backupEncoder{}),
			// The files of the store are compressed already.
			http.WithStreamingResponse(),
		),
		LinkBackupDelete: unary[linkbackup.DeleteRequest, struct{}](
			router,
			"/api/v1/link/backup/delete",
		),
		ReplicationTake: unary[replication.TakeRequest, replication.TakeResponse](
			router,
			"/api/v1/link/replication/take",
		),
		ReplicationPolicyCreate: unary[replicationpolicy.CreateRequest, replicationpolicy.CreateResponse](
			router,
			"/api/v1/link/replication/policy/create",
		),
		ReplicationPolicyRetrieve: unary[replicationpolicy.RetrieveRequest, replicationpolicy.RetrieveResponse](
			router,
			"/api/v1/link/replication/policy/retrieve",
		),
		ReplicationPolicyDelete: unary[replicationpolicy.DeleteRequest, struct{}](
			router,
			"/api/v1/link/replication/policy/delete",
		),
		ReplicationPolicyDispatch: unary[replicationpolicy.DispatchRequest, struct{}](
			router,
			"/api/v1"+api.PathReplicationPolicyDispatch,
		),
		ReplicationRuleRetrieve: unary[replication.RetrieveRequest, replication.RetrieveResponse](
			router,
			"/api/v1/link/replication/rule/retrieve",
		),
		ReplicationRuleDelete: unary[replication.DeleteRequest, struct{}](
			router,
			"/api/v1/link/replication/rule/delete",
		),
		ReplicationRulePreview: unary[replication.PreviewRequest, replication.PreviewResponse](
			router,
			"/api/v1/link/replication/rule/preview",
		),
		ReplicationRulePreviewProjects: unary[replication.PreviewProjectsRequest, replication.PreviewProjectsResponse](
			router,
			"/api/v1/link/replication/rule/preview_projects",
		),
		ReplicationRulePreviewPaths: unary[replication.PreviewPathsRequest, replication.PreviewPathsResponse](
			router,
			"/api/v1/link/replication/rule/preview_paths",
		),
		ReplicationRuleApplied: unary[replication.AppliedRequest, replication.AppliedResponse](
			router,
			"/api/v1/link/replication/rule/applied",
		),
		ReplicationDestinationRetrieve: unary[replication.RetrieveDestinationsRequest, replication.RetrieveDestinationsResponse](
			router,
			"/api/v1/link/replication/destination/retrieve",
		),
		ReplicationDestinationSet: unary[replication.SetDestinationRequest, struct{}](
			router,
			"/api/v1/link/replication/destination/set",
		),
		ReplicationCopyAgain: unary[replication.CopyAgainRequest, struct{}](
			router,
			"/api/v1/link/replication/copy_again",
		),
		ReplicationReadBack: unary[replication.ReadBackRequest, struct{}](
			router,
			"/api/v1/link/replication/read_back",
		),
		ReplicationStopReadBack: unary[replication.StopReadBackRequest, struct{}](
			router,
			"/api/v1/link/replication/stop_read_back",
		),
		LinkConnect: linkConnect,
		LinkPass:    linkPass,

		EtherCATSlaveReplace: unary[ethercatslave.ReplaceRequest, struct{}](
			router,
			"/api/v1/ethercat/slave/replace",
		),
		// GIT REMOTE
		GitRemoteCreate: unary[
			remote.CreateRequest,
			remote.CreateResponse,
		](router, "/api/v1/git/remote/create"),
		GitRemoteRetrieve: unary[
			remote.RetrieveRequest,
			remote.RetrieveResponse,
		](router, "/api/v1/git/remote/retrieve"),
		GitRemoteDispatch: unary[remote.DispatchRequest, struct{}](
			router,
			"/api/v1/git/remote/dispatch",
		),
		GitRemoteDelete: unary[remote.DeleteRequest, struct{}](
			router,
			"/api/v1/git/remote/delete",
		),

		// GIT UNIT
		GitUnitRetrieve: unary[unit.RetrieveRequest, unit.RetrieveResponse](
			router,
			"/api/v1/git/unit/retrieve",
		),
		GitPush: unary[unit.PushRequest, unit.PushResponse](
			router,
			"/api/v1/git/push",
		),

		// SIFT ENVIRONMENT
		SiftEnvironmentCreate: unary[
			environment.CreateRequest,
			environment.CreateResponse,
		](router, "/api/v1/sift/environment/create"),
		SiftEnvironmentRetrieve: unary[
			environment.RetrieveRequest,
			environment.RetrieveResponse,
		](router, "/api/v1/sift/environment/retrieve"),
		SiftEnvironmentDispatch: unary[environment.DispatchRequest, struct{}](
			router,
			"/api/v1/sift/environment/dispatch",
		),
		SiftEnvironmentDelete: unary[environment.DeleteRequest, struct{}](
			router,
			"/api/v1/sift/environment/delete",
		),

		// TCP SERVER
		TCPServerCreate: unary[tcpserver.CreateRequest, tcpserver.CreateResponse](
			router,
			"/api/v1/tcp/server/create",
		),
		TCPServerRetrieve: unary[
			tcpserver.RetrieveRequest,
			tcpserver.RetrieveResponse,
		](router, "/api/v1/tcp/server/retrieve"),
		TCPServerDispatch: unary[tcpserver.DispatchRequest, struct{}](
			router,
			"/api/v1/tcp/server/dispatch",
		),
		TCPServerDelete: unary[tcpserver.DeleteRequest, struct{}](
			router,
			"/api/v1/tcp/server/delete",
		),

		// UDP SOCKET
		UDPSocketCreate: unary[udpsocket.CreateRequest, udpsocket.CreateResponse](
			router,
			"/api/v1/udp/socket/create",
		),
		UDPSocketRetrieve: unary[
			udpsocket.RetrieveRequest,
			udpsocket.RetrieveResponse,
		](router, "/api/v1/udp/socket/retrieve"),
		UDPSocketDispatch: unary[udpsocket.DispatchRequest, struct{}](
			router,
			"/api/v1/udp/socket/dispatch",
		),
		UDPSocketDelete: unary[udpsocket.DeleteRequest, struct{}](
			router,
			"/api/v1/udp/socket/delete",
		),

		// SERIAL PORT
		SerialPortCreate: unary[serialport.CreateRequest, serialport.CreateResponse](
			router,
			"/api/v1/serial/port/create",
		),
		SerialPortRetrieve: unary[
			serialport.RetrieveRequest,
			serialport.RetrieveResponse,
		](router, "/api/v1/serial/port/retrieve"),
		SerialPortDispatch: unary[serialport.DispatchRequest, struct{}](
			router,
			"/api/v1/serial/port/dispatch",
		),
		SerialPortDelete: unary[serialport.DeleteRequest, struct{}](
			router,
			"/api/v1/serial/port/delete",
		),

		// CAN BUS
		CANBusCreate: unary[canbus.CreateRequest, canbus.CreateResponse](
			router,
			"/api/v1/can/bus/create",
		),
		CANBusRetrieve: unary[canbus.RetrieveRequest, canbus.RetrieveResponse](
			router,
			"/api/v1/can/bus/retrieve",
		),
		CANBusDispatch: unary[canbus.DispatchRequest, struct{}](
			router,
			"/api/v1/can/bus/dispatch",
		),
		CANBusDelete: unary[canbus.DeleteRequest, struct{}](
			router,
			"/api/v1/can/bus/delete",
		),

		// WEBSOCKET SERVER
		WebSocketServerCreate: unary[
			websocketserver.CreateRequest,
			websocketserver.CreateResponse,
		](router, "/api/v1/websocket/server/create"),
		WebSocketServerRetrieve: unary[
			websocketserver.RetrieveRequest,
			websocketserver.RetrieveResponse,
		](router, "/api/v1/websocket/server/retrieve"),
		WebSocketServerDispatch: unary[websocketserver.DispatchRequest, struct{}](
			router,
			"/api/v1/websocket/server/dispatch",
		),
		WebSocketServerDelete: unary[websocketserver.DeleteRequest, struct{}](
			router,
			"/api/v1/websocket/server/delete",
		),

		// RTSP CAMERA
		RTSPCameraCreate: unary[rtspcamera.CreateRequest, rtspcamera.CreateResponse](
			router,
			"/api/v1/rtsp/camera/create",
		),
		RTSPCameraRetrieve: unary[
			rtspcamera.RetrieveRequest,
			rtspcamera.RetrieveResponse,
		](router, "/api/v1/rtsp/camera/retrieve"),
		RTSPCameraDispatch: unary[rtspcamera.DispatchRequest, struct{}](
			router,
			"/api/v1/rtsp/camera/dispatch",
		),
		RTSPCameraDelete: unary[rtspcamera.DeleteRequest, struct{}](
			router,
			"/api/v1/rtsp/camera/delete",
		),

		// ACCESS
		AccessCreatePolicy: unary[policy.CreateRequest, policy.CreateResponse](
			router,
			"/api/v1/access/policy/create",
		),
		AccessDeletePolicy: unary[policy.DeleteRequest, struct{}](
			router,
			"/api/v1/access/policy/delete",
		),
		AccessRetrievePolicy: unary[policy.RetrieveRequest, policy.RetrieveResponse](
			router,
			"/api/v1/access/policy/retrieve",
		),
		AccessCreateRole: unary[role.CreateRequest, role.CreateResponse](
			router,
			"/api/v1/access/role/create",
		),
		AccessDeleteRole: unary[role.DeleteRequest, struct{}](
			router,
			"/api/v1/access/role/delete",
		),
		AccessRetrieveRole: unary[role.RetrieveRequest, role.RetrieveResponse](
			router,
			"/api/v1/access/role/retrieve",
		),

		// ARC
		ArcCreate: unary[arc.CreateRequest, arc.CreateResponse](
			router,
			"/api/v1/arc/create",
		),
		ArcDelete: unary[arc.DeleteRequest, struct{}](router, "/api/v1/arc/delete"),
		ArcRetrieve: unary[arc.RetrieveRequest, arc.RetrieveResponse](
			router,
			"/api/v1/arc/retrieve",
		),
		ArcCalculations: unary[arc.CalculationsRequest, arc.CalculationsResponse](
			router,
			"/api/v1/arc/calculations",
		),
		ArcDispatch: largeUnary[arc.DispatchRequest, arc.DispatchResponse](
			router,
			"/api/v1"+api.PathArcDispatch,
			documents,
		),
		ArcUpdateTask: unary[arc.UpdateTaskRequest, arc.UpdateTaskResponse](
			router,
			"/api/v1/arc/update-task",
		),
		ArcUnitChanges: unary[arc.UnitChangesRequest, arc.UnitChangesResponse](
			router,
			"/api/v1/arc/unit-changes",
		),
		ArcRetrieveFolder: unary[
			arcfolder.RetrieveRequest,
			arcfolder.RetrieveResponse,
		](router, "/api/v1/arc/folder/retrieve"),
		ArcCreateFolder: unary[arc.CreateFolderRequest, arc.CreateFolderResponse](
			router,
			"/api/v1/arc/folder/create",
		),
		ArcDispatchFolder: unary[arc.DispatchFolderRequest, arc.DispatchFolderResponse](
			router,
			"/api/v1"+api.PathArcFolderDispatch,
		),
		ArcDeleteFolder: unary[arc.DeleteFolderRequest, struct{}](
			router,
			"/api/v1/arc/folder/delete",
		),
		ArcLSP: stream[arc.LSPMessage, arc.LSPMessage](
			router,
			"/api/v1/arc/lsp",
		),

		// STATUS
		StatusSet: unary[status.SetRequest, status.SetResponse](
			router,
			"/api/v1"+api.PathStatusSet,
		),
		StatusRetrieve: unary[status.RetrieveRequest, status.RetrieveResponse](
			router,
			"/api/v1/status/retrieve",
		),
		StatusDelete: unary[status.DeleteRequest, struct{}](
			router,
			"/api/v1/status/delete",
		),
		// The Driver alone sets statuses by key or name, through gRPC.
		StatusSetByKeyOrName: noop.UnaryServer[
			status.SetByKeyOrNameRequest,
			status.SetByKeyOrNameResponse,
		]{},
		StatusDispatch: unary[status.DispatchRequest, status.DispatchResponse](
			router,
			"/api/v1"+api.PathStatusDispatch,
		),

		// VIEW
		ViewCreate: unary[view.CreateRequest, view.CreateResponse](
			router,
			"/api/v1/view/create",
		),
		ViewRetrieve: unary[view.RetrieveRequest, view.RetrieveResponse](
			router,
			"/api/v1/view/retrieve",
		),
		ViewDelete: unary[view.DeleteRequest, struct{}](
			router,
			"/api/v1/view/delete",
		),
		ViewDispatch: unary[view.DispatchRequest, view.DispatchResponse](
			router,
			"/api/v1"+api.PathViewDispatch,
		),

		// SECRET
		SecretCreate: unary[secret.CreateRequest, secret.CreateResponse](
			router,
			"/api/v1/secret/create",
		),
		SecretRetrieve: unary[secret.RetrieveRequest, secret.RetrieveResponse](
			router,
			"/api/v1/secret/retrieve",
		),
		SecretDelete: unary[secret.DeleteRequest, struct{}](
			router,
			"/api/v1/secret/delete",
		),
		SecretDispatch: unary[secret.DispatchRequest, secret.DispatchResponse](
			router,
			"/api/v1"+api.PathSecretDispatch,
		),
		SecretGrantCreate: unary[secret.GrantCreateRequest, secret.GrantCreateResponse](
			router,
			"/api/v1/secret/grant/create",
		),
		// Racks alone resolve secrets, through gRPC.
		SecretResolve: noop.UnaryServer[secret.ResolveRequest, secret.ResolveResponse]{},

		// CERTIFICATE
		CertificateCreate: unary[certificate.CreateRequest, certificate.CreateResponse](
			router,
			"/api/v1/certificate/create",
		),
		CertificateRetrieve: unary[certificate.RetrieveRequest, certificate.RetrieveResponse](
			router,
			"/api/v1/certificate/retrieve",
		),
		CertificateDelete: unary[certificate.DeleteRequest, struct{}](
			router,
			"/api/v1/certificate/delete",
		),
		CertificateDispatch: unary[certificate.DispatchRequest, certificate.DispatchResponse](
			router,
			"/api/v1"+api.PathCertificateDispatch,
		),
		// Racks alone refresh certificates, through gRPC.
		CertificateRefresh: noop.UnaryServer[certificate.RefreshRequest, struct{}]{},

		// IMPORT/EXPORT
		ImExImport: unary[imex.ImportRequest, imex.ImportResponse](
			router,
			"/api/v1/imex/import",
			http.WithRequestDecoders(imex.ImportCodec),
		),
		ImExExport: unary[imex.ExportRequest, imex.ExportResponse](
			router,
			"/api/v1/imex/export",
			http.WithResponseEncoders(http.NewEncoder(imex.JSONCodec)),
		),
	}
	// The router puts it on each route that it holds, before the login that reads it.
	router.Use(sessionCookieMiddleware())
	layer.BindTo(t)
}
