// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package api implements the client interfaces for interacting with the Synnax cluster.
// The package is transport agnostic, defining freighter-compatible interfaces (via the
// Transport struct) and service implementations (via the Layer struct) for all of its
// services.
package api

import (
	"context"
	"reflect"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/alamos"
	"github.com/synnaxlabs/freighter/recovery"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/access/policy"
	"github.com/synnaxlabs/synnax/pkg/api/access/role"
	"github.com/synnaxlabs/synnax/pkg/api/arc"
	arcfolder "github.com/synnaxlabs/synnax/pkg/api/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/api/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/api/auth/password"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/api/auth/throttle"
	"github.com/synnaxlabs/synnax/pkg/api/avatar"
	"github.com/synnaxlabs/synnax/pkg/api/batch"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/calculation"
	canbus "github.com/synnaxlabs/synnax/pkg/api/can/bus"
	"github.com/synnaxlabs/synnax/pkg/api/certificate"
	"github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/api/color"
	"github.com/synnaxlabs/synnax/pkg/api/config"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/synnax/pkg/api/control"
	"github.com/synnaxlabs/synnax/pkg/api/core"
	"github.com/synnaxlabs/synnax/pkg/api/enumeration"
	ethercatmaster "github.com/synnaxlabs/synnax/pkg/api/ethercat/master"
	ethercatslave "github.com/synnaxlabs/synnax/pkg/api/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/api/framer"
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
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/metrics/load"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	svcretention "github.com/synnaxlabs/synnax/pkg/service/retention"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
)

// LayerConfig is the configuration for opening the API layer.
type LayerConfig = config.LayerConfig

type Transport struct {
	// AUTH
	AuthMethods         freighter.UnaryServer[struct{}, auth.MethodsResponse]
	AuthSessionCreate   freighter.UnaryServer[session.CreateRequest, session.CreateResponse]
	AuthSessionRenew    freighter.UnaryServer[struct{}, session.RenewResponse]
	AuthSessionRetrieve freighter.UnaryServer[session.RetrieveRequest, session.RetrieveResponse]
	AuthSessionDelete   freighter.UnaryServer[session.DeleteRequest, struct{}]
	AuthAPIKeyCreate    freighter.UnaryServer[apikey.CreateRequest, apikey.CreateResponse]
	AuthAPIKeyRetrieve  freighter.UnaryServer[apikey.RetrieveRequest, apikey.RetrieveResponse]
	AuthAPIKeyDelete    freighter.UnaryServer[apikey.DeleteRequest, struct{}]
	AuthAPIKeyRotate    freighter.UnaryServer[apikey.RotateRequest, apikey.CreateResponse]
	// AuthOIDCLink links a provider account to the caller.
	AuthOIDCLink freighter.UnaryServer[oidc.LinkRequest, oidc.LinkResponse]
	// AuthOIDCRetrieve lists provider links.
	AuthOIDCRetrieve freighter.UnaryServer[oidc.RetrieveRequest, oidc.RetrieveResponse]
	// AuthOIDCUnlink removes provider links and ends their sessions.
	AuthOIDCUnlink freighter.UnaryServer[oidc.UnlinkRequest, struct{}]
	// AuthOIDCInviteCreate replaces a user's invite and returns its token.
	AuthOIDCInviteCreate freighter.UnaryServer[oidc.CreateInviteRequest, oidc.CreateInviteResponse]
	// AuthOIDCInviteRetrieve lists live invites.
	AuthOIDCInviteRetrieve freighter.UnaryServer[oidc.RetrieveInvitesRequest, oidc.RetrieveInvitesResponse]
	// AuthOIDCInviteDelete revokes invites.
	AuthOIDCInviteDelete freighter.UnaryServer[oidc.DeleteInvitesRequest, struct{}]
	// AuthOIDCInviteRedeem links a provider account through an invite and opens a
	// session. It needs no session.
	AuthOIDCInviteRedeem freighter.UnaryServer[oidc.RedeemInviteRequest, session.CreateResponse]
	// AuthOIDCInviteRedeemWithPassword gives the invited user a password through an
	// invite and opens a session. It needs no session.
	AuthOIDCInviteRedeemWithPassword freighter.UnaryServer[
		oidc.RedeemInviteWithPasswordRequest,
		session.CreateResponse,
	]
	// AuthPasswordCreate gives the caller or another user its first password.
	AuthPasswordCreate freighter.UnaryServer[password.CreateRequest, struct{}]
	// AuthPasswordRetrieve lists passwords by subject or username, without hashes.
	AuthPasswordRetrieve freighter.UnaryServer[
		password.RetrieveRequest,
		password.RetrieveResponse,
	]
	// AuthPasswordDispatch applies actions to a password.
	AuthPasswordDispatch freighter.UnaryServer[password.DispatchRequest, password.DispatchResponse]
	// AuthPasswordSet sets the caller's password or another user's.
	AuthPasswordSet freighter.UnaryServer[password.SetRequest, password.SetResponse]
	// AvatarSet gives the caller or another user a picture.
	AvatarSet freighter.UnaryServer[avatar.SetRequest, struct{}]
	// AvatarRemove records that the caller or another user wants no picture.
	AvatarRemove freighter.UnaryServer[avatar.RemoveRequest, struct{}]
	// AvatarReset deletes the avatar of the caller or another user.
	AvatarReset freighter.UnaryServer[avatar.ResetRequest, struct{}]
	// AvatarRetrieve reads the avatars of users.
	AvatarRetrieve freighter.UnaryServer[
		avatar.RetrieveRequest,
		avatar.RetrieveResponse,
	]
	// USER
	UserCreate   freighter.UnaryServer[user.CreateRequest, user.CreateResponse]
	UserDelete   freighter.UnaryServer[user.DeleteRequest, struct{}]
	UserRetrieve freighter.UnaryServer[user.RetrieveRequest, user.RetrieveResponse]
	// UserDispatch applies actions to a user.
	UserDispatch freighter.UnaryServer[user.DispatchRequest, user.DispatchResponse]
	// CHANNEL
	ChannelCreate   freighter.UnaryServer[channel.CreateRequest, channel.CreateResponse]
	ChannelRetrieve freighter.UnaryServer[channel.RetrieveRequest, channel.RetrieveResponse]
	ChannelDelete   freighter.UnaryServer[channel.DeleteRequest, channel.DeleteResponse]
	// ImpactPlan returns what a change to records, such as a delete, a move, or a
	// rename, would do.
	ImpactPlan freighter.UnaryServer[apiimpact.PlanRequest, apiimpact.Response]
	// ImpactApply carries out a change to records with the caller's picks.
	ImpactApply freighter.UnaryServer[apiimpact.ApplyRequest, apiimpact.Response]
	// ImpactImportPlan returns what the import of the file of its body would do.
	ImpactImportPlan freighter.UnaryServer[apiimpact.ImportFile, apiimpact.Response]
	// ImpactImportApply imports the file of its body with the caller's picks.
	ImpactImportApply freighter.UnaryServer[apiimpact.ImportFile, apiimpact.Response]
	// ChannelCountLimited returns how many channels count against the license channel
	// limit.
	ChannelCountLimited freighter.UnaryServer[
		channel.CountLimitedRequest,
		channel.CountLimitedResponse,
	]
	// ChannelDispatch applies actions to a channel.
	ChannelDispatch freighter.UnaryServer[channel.DispatchRequest, channel.DispatchResponse]
	// CONNECTIVITY
	ConnectivityCheck freighter.UnaryServer[connectivity.CheckRequest, connectivity.CheckResponse]
	// CORE
	// CoreRename gives the Core a name.
	CoreRename freighter.UnaryServer[core.RenameRequest, struct{}]
	// CoreBackup answers with a new backup of the Core.
	CoreBackup freighter.UnaryServer[struct{}, core.BackupResponse]
	// LICENSE
	LicenseRetrieve   freighter.UnaryServer[license.RetrieveRequest, license.RetrieveResponse]
	LicenseActivate   freighter.UnaryServer[license.ActivateRequest, license.ActivateResponse]
	LicenseDeactivate freighter.UnaryServer[license.DeactivateRequest, license.DeactivateResponse]
	// INSTALLATION
	InstallationRetrieve     freighter.UnaryServer[installation.RetrieveRequest, installation.RetrieveResponse]
	InstallationRetrieveLog  freighter.UnaryServer[installation.RetrieveLogRequest, installation.RetrieveLogResponse]
	InstallationSupportFile  freighter.UnaryServer[installation.SupportFileRequest, installation.SupportFileResponse]
	InstallationRestart      freighter.UnaryServer[installation.RestartRequest, struct{}]
	InstallationUpdate       freighter.UnaryServer[installation.UpdateRequest, struct{}]
	InstallationResumeUpdate freighter.UnaryServer[installation.ResumeUpdateRequest, struct{}]
	InstallationCancelUpdate freighter.UnaryServer[installation.CancelUpdateRequest, struct{}]
	// FRAME
	FrameWriter              freighter.StreamServer[framer.WriterRequest, framer.WriterResponse]
	FrameIterator            freighter.StreamServer[framer.IteratorRequest, framer.IteratorResponse]
	FrameStreamer            freighter.StreamServer[framer.StreamerRequest, framer.StreamerResponse]
	FrameDelete              freighter.UnaryServer[framer.DeleteRequest, struct{}]
	FrameDeleteOutsideRanges freighter.UnaryServer[framer.DeleteRequest, struct{}]
	FrameDeletePreview       freighter.UnaryServer[framer.PreviewDeleteRequest, framer.DeletePreview]
	FrameDiskUsage           freighter.UnaryServer[framer.DiskUsageRequest, framer.DiskUsage]
	FrameRead                freighter.UnaryServer[framer.ReadRequest, framer.ReadResponse]
	FrameTimesWithData       freighter.UnaryServer[framer.TimesWithDataRequest, framer.TimesWithDataResponse]
	// METRICS
	MetricsLoadRetrieve freighter.UnaryServer[metrics.RetrieveLoadRequest, load.Load]
	// CONTROL
	ControlRetrieve freighter.UnaryServer[control.RetrieveRequest, control.RetrieveResponse]
	// RANGE
	RangeCreate   freighter.UnaryServer[ranger.CreateRequest, ranger.CreateResponse]
	RangeRetrieve freighter.UnaryServer[ranger.RetrieveRequest, ranger.RetrieveResponse]
	RangeDelete   freighter.UnaryServer[ranger.DeleteRequest, struct{}]
	// RangeDispatch applies path actions to a range.
	RangeDispatch freighter.UnaryServer[ranger.DispatchRequest, ranger.DispatchResponse]
	// RangeAttachConfiguration stores the commit of each unit of the Core on a range.
	RangeAttachConfiguration freighter.UnaryServer[
		ranger.AttachConfigurationRequest,
		ranger.AttachConfigurationResponse,
	]
	// RANGE METADATA
	RangeMetadataCreate   freighter.UnaryServer[metadata.CreateRequest, metadata.CreateResponse]
	RangeMetadataRetrieve freighter.UnaryServer[metadata.RetrieveRequest, metadata.RetrieveResponse]
	RangeMetadataDelete   freighter.UnaryServer[metadata.DeleteRequest, struct{}]
	// RangeMetadataDispatch applies path actions to a range key-value pair.
	RangeMetadataDispatch freighter.UnaryServer[metadata.DispatchRequest, metadata.DispatchResponse]
	// RESOURCE
	ResourceSearch   freighter.UnaryServer[apiresource.SearchRequest, apiresource.SearchResponse]
	ResourceRetrieve freighter.UnaryServer[apiresource.RetrieveRequest, apiresource.RetrieveResponse]
	// GROUP
	GroupCreate   freighter.UnaryServer[group.CreateRequest, group.CreateResponse]
	GroupDelete   freighter.UnaryServer[group.DeleteRequest, struct{}]
	GroupDispatch freighter.UnaryServer[group.DispatchRequest, group.DispatchResponse]
	GroupRetrieve freighter.UnaryServer[group.RetrieveRequest, group.RetrieveResponse]
	// PROJECT
	ProjectCreate   freighter.UnaryServer[project.CreateRequest, project.CreateResponse]
	ProjectRetrieve freighter.UnaryServer[project.RetrieveRequest, project.RetrieveResponse]
	ProjectDelete   freighter.UnaryServer[project.DeleteRequest, struct{}]
	ProjectDispatch freighter.UnaryServer[project.DispatchRequest, project.DispatchResponse]
	ProjectExport   freighter.UnaryServer[project.ExportRequest, project.ExportResponse]
	ProjectImport   freighter.UnaryServer[project.ImportRequest, project.ImportResponse]
	// SCHEMATIC
	SchematicCreate   freighter.UnaryServer[schematic.CreateRequest, schematic.CreateResponse]
	SchematicRetrieve freighter.UnaryServer[schematic.RetrieveRequest, schematic.RetrieveResponse]
	SchematicDelete   freighter.UnaryServer[schematic.DeleteRequest, struct{}]
	SchematicDispatch freighter.UnaryServer[schematic.DispatchRequest, schematic.DispatchResponse]
	// SCHEMATIC SYMBOL
	SchematicSymbolCreate      freighter.UnaryServer[symbol.CreateRequest, symbol.CreateResponse]
	SchematicSymbolRetrieve    freighter.UnaryServer[symbol.RetrieveRequest, symbol.RetrieveResponse]
	SchematicSymbolDelete      freighter.UnaryServer[symbol.DeleteRequest, struct{}]
	SchematicSymbolDispatch    freighter.UnaryServer[symbol.DispatchRequest, symbol.DispatchResponse]
	SchematicSymbolExportGroup freighter.UnaryServer[symbol.ExportGroupRequest, symbol.ExportGroupResponse]
	SchematicSymbolImportGroup freighter.UnaryServer[symbol.ImportGroupRequest, symbol.ImportGroupResponse]
	SchematicSymbolDeleteGroup freighter.UnaryServer[symbol.DeleteGroupRequest, struct{}]
	// SchematicSymbolRetrieveBuiltins returns the symbols that the Core ships.
	SchematicSymbolRetrieveBuiltins freighter.UnaryServer[
		struct{},
		symbol.RetrieveBuiltinsResponse,
	]
	// LOG
	LogCreate   freighter.UnaryServer[log.CreateRequest, log.CreateResponse]
	LogRetrieve freighter.UnaryServer[log.RetrieveRequest, log.RetrieveResponse]
	LogDelete   freighter.UnaryServer[log.DeleteRequest, struct{}]
	LogDispatch freighter.UnaryServer[log.DispatchRequest, log.DispatchResponse]
	// VIDEO
	VideoCreate   freighter.UnaryServer[video.CreateRequest, video.CreateResponse]
	VideoRetrieve freighter.UnaryServer[video.RetrieveRequest, video.RetrieveResponse]
	VideoDelete   freighter.UnaryServer[video.DeleteRequest, struct{}]
	VideoDispatch freighter.UnaryServer[video.DispatchRequest, video.DispatchResponse]
	// TABLE
	TableCreate   freighter.UnaryServer[table.CreateRequest, table.CreateResponse]
	TableRetrieve freighter.UnaryServer[table.RetrieveRequest, table.RetrieveResponse]
	TableDelete   freighter.UnaryServer[table.DeleteRequest, struct{}]
	TableDispatch freighter.UnaryServer[table.DispatchRequest, table.DispatchResponse]
	// LINE PLOT
	LinePlotCreate   freighter.UnaryServer[lineplot.CreateRequest, lineplot.CreateResponse]
	LinePlotRetrieve freighter.UnaryServer[lineplot.RetrieveRequest, lineplot.RetrieveResponse]
	LinePlotDelete   freighter.UnaryServer[lineplot.DeleteRequest, struct{}]
	LinePlotDispatch freighter.UnaryServer[lineplot.DispatchRequest, lineplot.DispatchResponse]
	// ICD
	ICDCreate   freighter.UnaryServer[icd.CreateRequest, icd.CreateResponse]
	ICDRetrieve freighter.UnaryServer[icd.RetrieveRequest, icd.RetrieveResponse]
	ICDCheck    freighter.UnaryServer[icd.CheckRequest, icd.CheckResponse]
	ICDShapes   freighter.UnaryServer[icd.ShapesRequest, icd.ShapesResponse]
	ICDDispatch freighter.UnaryServer[icd.DispatchRequest, icd.DispatchResponse]
	ICDImport   freighter.UnaryServer[icd.ImportRequest, icd.ImportResponse]
	ICDDelete   freighter.UnaryServer[icd.DeleteRequest, struct{}]
	// PANEL
	PanelCreate   freighter.UnaryServer[panel.CreateRequest, panel.CreateResponse]
	PanelRetrieve freighter.UnaryServer[panel.RetrieveRequest, panel.RetrieveResponse]
	PanelDelete   freighter.UnaryServer[panel.DeleteRequest, struct{}]
	PanelDispatch freighter.UnaryServer[panel.DispatchRequest, panel.DispatchResponse]
	// LABEL
	LabelCreate   freighter.UnaryServer[label.CreateRequest, label.CreateResponse]
	LabelRetrieve freighter.UnaryServer[label.RetrieveRequest, label.RetrieveResponse]
	LabelDelete   freighter.UnaryServer[label.DeleteRequest, struct{}]
	// LabelDispatch applies path actions to a label.
	LabelDispatch freighter.UnaryServer[label.DispatchRequest, label.DispatchResponse]
	// COLOR
	ColorCreate   freighter.UnaryServer[color.CreateRequest, color.CreateResponse]
	ColorRetrieve freighter.UnaryServer[color.RetrieveRequest, color.RetrieveResponse]
	ColorDelete   freighter.UnaryServer[color.DeleteRequest, struct{}]
	// ColorDispatch applies path actions to a named color.
	ColorDispatch freighter.UnaryServer[color.DispatchRequest, color.DispatchResponse]
	// ColorRetrieveBuiltins returns the shipped values of the built-in named colors.
	ColorRetrieveBuiltins freighter.UnaryServer[struct{}, color.RetrieveBuiltinsResponse]
	// RETENTION RULE
	RetentionRuleCreate   freighter.UnaryServer[retention.CreateRequest, retention.CreateResponse]
	RetentionRuleRetrieve freighter.UnaryServer[retention.RetrieveRequest, retention.RetrieveResponse]
	RetentionRuleDelete   freighter.UnaryServer[retention.DeleteRequest, struct{}]
	// RetentionRuleDispatch applies path actions to a retention rule.
	RetentionRuleDispatch freighter.UnaryServer[retention.DispatchRequest, struct{}]
	// RetentionRulePreview returns what a retention rule would delete.
	RetentionRulePreview freighter.UnaryServer[retention.PreviewRequest, svcretention.Preview]
	// RetentionRuleApplied returns the retention rules that apply to channels.
	RetentionRuleApplied freighter.UnaryServer[retention.AppliedRequest, retention.AppliedResponse]
	// CALCULATION
	CalculationCreate freighter.UnaryServer[
		calculation.CreateRequest,
		calculation.CreateResponse,
	]
	CalculationRetrieve freighter.UnaryServer[
		calculation.RetrieveRequest,
		calculation.RetrieveResponse,
	]
	CalculationDelete freighter.UnaryServer[calculation.DeleteRequest, struct{}]
	// CalculationDispatch applies path actions to a calculation.
	CalculationDispatch freighter.UnaryServer[
		calculation.DispatchRequest,
		calculation.DispatchResponse,
	]
	// ENUMERATION
	EnumerationCreate freighter.UnaryServer[
		enumeration.CreateRequest,
		enumeration.CreateResponse,
	]
	EnumerationRetrieve freighter.UnaryServer[
		enumeration.RetrieveRequest,
		enumeration.RetrieveResponse,
	]
	EnumerationDelete freighter.UnaryServer[enumeration.DeleteRequest, struct{}]
	// EnumerationReplace moves the users of an enumeration to another, then deletes it.
	EnumerationReplace freighter.UnaryServer[enumeration.ReplaceRequest, struct{}]
	// EnumerationDispatch applies path actions to an enumeration.
	EnumerationDispatch freighter.UnaryServer[enumeration.DispatchRequest, enumeration.DispatchResponse]
	// EnumerationRetrieveBuiltins returns the shipped values of the built-in
	// enumerations.
	EnumerationRetrieveBuiltins freighter.UnaryServer[
		struct{},
		enumeration.RetrieveBuiltinsResponse,
	]
	// SCALE
	ScaleCreate   freighter.UnaryServer[scale.CreateRequest, scale.CreateResponse]
	ScaleRetrieve freighter.UnaryServer[scale.RetrieveRequest, scale.RetrieveResponse]
	ScaleDelete   freighter.UnaryServer[scale.DeleteRequest, struct{}]
	// ScaleDispatch applies path actions to a scale.
	ScaleDispatch freighter.UnaryServer[scale.DispatchRequest, scale.DispatchResponse]
	// TEXT STYLE
	TextStyleCreate   freighter.UnaryServer[text.CreateRequest, text.CreateResponse]
	TextStyleRetrieve freighter.UnaryServer[text.RetrieveRequest, text.RetrieveResponse]
	TextStyleDelete   freighter.UnaryServer[text.DeleteRequest, struct{}]
	// TextStyleDispatch applies path actions to a text style.
	TextStyleDispatch freighter.UnaryServer[text.DispatchRequest, text.DispatchResponse]
	// TextStyleRetrieveBuiltins returns the shipped values of the built-in text styles.
	TextStyleRetrieveBuiltins freighter.UnaryServer[struct{}, text.RetrieveBuiltinsResponse]
	// RACK
	RackCreate   freighter.UnaryServer[rack.CreateRequest, rack.CreateResponse]
	RackRetrieve freighter.UnaryServer[rack.RetrieveRequest, rack.RetrieveResponse]
	RackDelete   freighter.UnaryServer[rack.DeleteRequest, struct{}]
	// RackDispatch applies actions to a rack.
	RackDispatch freighter.UnaryServer[rack.DispatchRequest, rack.DispatchResponse]
	// RackWriteLog adds entries to the log of the rack that calls it.
	RackWriteLog freighter.UnaryServer[rack.WriteLogRequest, struct{}]
	// RackRetrieveLog returns the end of the log of a rack.
	RackRetrieveLog freighter.UnaryServer[
		rack.RetrieveLogRequest,
		rack.RetrieveLogResponse,
	]
	// RackCheckUpdate records the update check of the rack that calls it.
	RackCheckUpdate freighter.UnaryServer[update.Check, update.Answer]
	// RackRequestUpdate asks the Driver of a rack to update or to restart.
	RackRequestUpdate freighter.UnaryServer[rack.RequestUpdateRequest, struct{}]
	// RackRetrieveUpdate returns the state of the update of a Driver.
	RackRetrieveUpdate freighter.UnaryServer[
		rack.RetrieveUpdateRequest,
		rack.RetrieveUpdateResponse,
	]
	// TASK
	TaskCreate   freighter.UnaryServer[task.CreateRequest, task.CreateResponse]
	TaskRetrieve freighter.UnaryServer[task.RetrieveRequest, task.RetrieveResponse]
	TaskDelete   freighter.UnaryServer[task.DeleteRequest, struct{}]
	// TaskDispatch applies path actions to a task.
	TaskDispatch freighter.UnaryServer[task.DispatchRequest, task.DispatchResponse]
	// TaskProvision creates or edits a task and makes the channels that it leaves out.
	TaskProvision freighter.UnaryServer[task.ProvisionRequest, task.ProvisionResponse]
	// TaskChangeSource changes the sources and outputs of channels.
	TaskChangeSource freighter.UnaryServer[
		task.ChangeSourceRequest,
		task.ChangeSourceResponse,
	]
	// TaskTare stores and removes the tares of a task.
	TaskTare freighter.UnaryServer[task.TareRequest, struct{}]
	// NI DEVICE
	NIDeviceCreate   freighter.UnaryServer[nidevice.CreateRequest, nidevice.CreateResponse]
	NIDeviceRetrieve freighter.UnaryServer[nidevice.RetrieveRequest, nidevice.RetrieveResponse]
	NIDeviceDispatch freighter.UnaryServer[nidevice.DispatchRequest, nidevice.DispatchResponse]
	NIDeviceDelete   freighter.UnaryServer[nidevice.DeleteRequest, struct{}]
	NIDeviceReplace  freighter.UnaryServer[nidevice.ReplaceRequest, nidevice.ReplaceResponse]

	// NI CHASSIS
	NIChassisCreate   freighter.UnaryServer[nichassis.CreateRequest, nichassis.CreateResponse]
	NIChassisRetrieve freighter.UnaryServer[nichassis.RetrieveRequest, nichassis.RetrieveResponse]
	NIChassisDispatch freighter.UnaryServer[nichassis.DispatchRequest, nichassis.DispatchResponse]
	NIChassisDelete   freighter.UnaryServer[nichassis.DeleteRequest, struct{}]

	// OPC UA SERVER
	OPCUAServerCreate   freighter.UnaryServer[server.CreateRequest, server.CreateResponse]
	OPCUAServerRetrieve freighter.UnaryServer[server.RetrieveRequest, server.RetrieveResponse]
	OPCUAServerDispatch freighter.UnaryServer[server.DispatchRequest, struct{}]
	OPCUAServerDelete   freighter.UnaryServer[server.DeleteRequest, struct{}]

	// HTTP SERVER
	HTTPServerCreate freighter.UnaryServer[
		httpserver.CreateRequest,
		httpserver.CreateResponse,
	]
	HTTPServerRetrieve freighter.UnaryServer[
		httpserver.RetrieveRequest,
		httpserver.RetrieveResponse,
	]
	HTTPServerDispatch freighter.UnaryServer[httpserver.DispatchRequest, struct{}]
	HTTPServerDelete   freighter.UnaryServer[httpserver.DeleteRequest, struct{}]

	// LABJACK DEVICE
	LabJackDeviceCreate   freighter.UnaryServer[labjackdevice.CreateRequest, labjackdevice.CreateResponse]
	LabJackDeviceRetrieve freighter.UnaryServer[labjackdevice.RetrieveRequest, labjackdevice.RetrieveResponse]
	LabJackDeviceDispatch freighter.UnaryServer[labjackdevice.DispatchRequest, labjackdevice.DispatchResponse]
	LabJackDeviceDelete   freighter.UnaryServer[labjackdevice.DeleteRequest, struct{}]
	LabJackDeviceReplace  freighter.UnaryServer[labjackdevice.ReplaceRequest, labjackdevice.ReplaceResponse]

	// ETHERCAT MASTER
	EtherCATMasterCreate   freighter.UnaryServer[ethercatmaster.CreateRequest, ethercatmaster.CreateResponse]
	EtherCATMasterRetrieve freighter.UnaryServer[ethercatmaster.RetrieveRequest, ethercatmaster.RetrieveResponse]
	EtherCATMasterDispatch freighter.UnaryServer[ethercatmaster.DispatchRequest, ethercatmaster.DispatchResponse]
	EtherCATMasterDelete   freighter.UnaryServer[ethercatmaster.DeleteRequest, struct{}]

	// ETHERCAT SLAVE
	EtherCATSlaveCreate   freighter.UnaryServer[ethercatslave.CreateRequest, ethercatslave.CreateResponse]
	EtherCATSlaveRetrieve freighter.UnaryServer[ethercatslave.RetrieveRequest, ethercatslave.RetrieveResponse]
	EtherCATSlaveDispatch freighter.UnaryServer[ethercatslave.DispatchRequest, ethercatslave.DispatchResponse]
	EtherCATSlaveDelete   freighter.UnaryServer[ethercatslave.DeleteRequest, struct{}]
	EtherCATSlaveReplace  freighter.UnaryServer[ethercatslave.ReplaceRequest, struct{}]

	// MQTT BROKER
	MQTTBrokerCreate freighter.UnaryServer[
		mqttbroker.CreateRequest,
		mqttbroker.CreateResponse,
	]
	MQTTBrokerRetrieve freighter.UnaryServer[
		mqttbroker.RetrieveRequest,
		mqttbroker.RetrieveResponse,
	]
	MQTTBrokerDispatch freighter.UnaryServer[mqttbroker.DispatchRequest, struct{}]
	MQTTBrokerDelete   freighter.UnaryServer[mqttbroker.DeleteRequest, struct{}]

	// LINK
	LinkCreate   freighter.UnaryServer[link.CreateRequest, link.CreateResponse]
	LinkRetrieve freighter.UnaryServer[link.RetrieveRequest, link.RetrieveResponse]
	// LinkTrafficRetrieve tells what goes over each connected link.
	LinkTrafficRetrieve freighter.UnaryServer[
		link.RetrieveTrafficRequest,
		link.RetrieveTrafficResponse,
	]
	LinkDispatch freighter.UnaryServer[link.DispatchRequest, struct{}]
	LinkDelete   freighter.UnaryServer[link.DeleteRequest, struct{}]
	// LinkBackupRetrieve lists the backups of linked Cores that the Core keeps.
	LinkBackupRetrieve freighter.UnaryServer[struct{}, linkbackup.RetrieveResponse]
	// LinkBackupDownload answers with one of those backups.
	LinkBackupDownload freighter.UnaryServer[
		linkbackup.DownloadRequest,
		linkbackup.DownloadResponse,
	]
	LinkBackupDelete        freighter.UnaryServer[linkbackup.DeleteRequest, struct{}]
	ReplicationRuleRetrieve freighter.UnaryServer[replication.RetrieveRequest, replication.RetrieveResponse]
	ReplicationRuleDelete   freighter.UnaryServer[replication.DeleteRequest, struct{}]
	// ReplicationTake does what the policies of a linked Core ask of this one.
	ReplicationTake           freighter.UnaryServer[replication.TakeRequest, replication.TakeResponse]
	ReplicationPolicyCreate   freighter.UnaryServer[replicationpolicy.CreateRequest, replicationpolicy.CreateResponse]
	ReplicationPolicyRetrieve freighter.UnaryServer[replicationpolicy.RetrieveRequest, replicationpolicy.RetrieveResponse]
	ReplicationPolicyDelete   freighter.UnaryServer[replicationpolicy.DeleteRequest, struct{}]
	// ReplicationPolicyDispatch applies path actions to a replication policy.
	ReplicationPolicyDispatch freighter.UnaryServer[replicationpolicy.DispatchRequest, struct{}]
	// ReplicationRulePreview returns what a replication rule would change.
	ReplicationRulePreview freighter.UnaryServer[replication.PreviewRequest, replication.PreviewResponse]
	// ReplicationRulePreviewProjects returns where the copies of a rule would go.
	ReplicationRulePreviewProjects freighter.UnaryServer[replication.PreviewProjectsRequest, replication.PreviewProjectsResponse]
	// ReplicationRulePreviewPaths returns the paths of the channels that a rule copies.
	ReplicationRulePreviewPaths freighter.UnaryServer[replication.PreviewPathsRequest, replication.PreviewPathsResponse]
	// ReplicationRuleApplied returns what the rules of each link do with channels.
	ReplicationRuleApplied freighter.UnaryServer[replication.AppliedRequest, replication.AppliedResponse]
	// ReplicationDestinationRetrieve returns what holds for other Cores as a whole.
	ReplicationDestinationRetrieve freighter.UnaryServer[replication.RetrieveDestinationsRequest, replication.RetrieveDestinationsResponse]
	// ReplicationDestinationSet sets what holds for another Core as a whole.
	ReplicationDestinationSet freighter.UnaryServer[replication.SetDestinationRequest, struct{}]
	// ReplicationCopyAgain copies everything to another Core again.
	ReplicationCopyAgain freighter.UnaryServer[replication.CopyAgainRequest, struct{}]
	// ReplicationReadBack brings back samples from their copies.
	ReplicationReadBack freighter.UnaryServer[replication.ReadBackRequest, struct{}]
	// ReplicationStopReadBack ends what ReplicationReadBack started.
	ReplicationStopReadBack freighter.UnaryServer[replication.StopReadBackRequest, struct{}]
	// LinkConnect is the route over which another Core opens a link. The transport
	// binds its handler, which needs the request itself.
	LinkConnect freighter.Transport
	// LinkPass is the route that passes calls on to the other Core of a link. The
	// transport binds its handler, which needs the request itself.
	LinkPass freighter.Transport

	// GIT REMOTE
	GitRemoteCreate freighter.UnaryServer[
		remote.CreateRequest,
		remote.CreateResponse,
	]
	GitRemoteRetrieve freighter.UnaryServer[
		remote.RetrieveRequest,
		remote.RetrieveResponse,
	]
	GitRemoteDispatch freighter.UnaryServer[remote.DispatchRequest, struct{}]
	GitRemoteDelete   freighter.UnaryServer[remote.DeleteRequest, struct{}]

	// GIT UNIT
	GitUnitRetrieve freighter.UnaryServer[unit.RetrieveRequest, unit.RetrieveResponse]
	GitPush         freighter.UnaryServer[unit.PushRequest, unit.PushResponse]

	// SIFT ENVIRONMENT
	SiftEnvironmentCreate freighter.UnaryServer[
		environment.CreateRequest,
		environment.CreateResponse,
	]
	SiftEnvironmentRetrieve freighter.UnaryServer[
		environment.RetrieveRequest,
		environment.RetrieveResponse,
	]
	SiftEnvironmentDispatch freighter.UnaryServer[environment.DispatchRequest, struct{}]
	SiftEnvironmentDelete   freighter.UnaryServer[environment.DeleteRequest, struct{}]

	// KAFKA CLUSTER
	KafkaClusterCreate freighter.UnaryServer[
		kafkacluster.CreateRequest,
		kafkacluster.CreateResponse,
	]
	KafkaClusterRetrieve freighter.UnaryServer[
		kafkacluster.RetrieveRequest,
		kafkacluster.RetrieveResponse,
	]
	KafkaClusterDispatch freighter.UnaryServer[kafkacluster.DispatchRequest, struct{}]
	KafkaClusterDelete   freighter.UnaryServer[kafkacluster.DeleteRequest, struct{}]

	// LOGIX CONTROLLER
	LogixControllerCreate freighter.UnaryServer[
		logixcontroller.CreateRequest,
		logixcontroller.CreateResponse,
	]
	LogixControllerRetrieve freighter.UnaryServer[
		logixcontroller.RetrieveRequest,
		logixcontroller.RetrieveResponse,
	]
	LogixControllerDispatch freighter.UnaryServer[logixcontroller.DispatchRequest, struct{}]
	LogixControllerDelete   freighter.UnaryServer[logixcontroller.DeleteRequest, struct{}]

	// MODBUS SERVER
	ModbusServerCreate freighter.UnaryServer[
		modbusserver.CreateRequest,
		modbusserver.CreateResponse,
	]
	ModbusServerRetrieve freighter.UnaryServer[
		modbusserver.RetrieveRequest,
		modbusserver.RetrieveResponse,
	]
	ModbusServerDispatch freighter.UnaryServer[modbusserver.DispatchRequest, struct{}]
	ModbusServerDelete   freighter.UnaryServer[modbusserver.DeleteRequest, struct{}]

	// TCP SERVER
	TCPServerCreate freighter.UnaryServer[
		tcpserver.CreateRequest,
		tcpserver.CreateResponse,
	]
	TCPServerRetrieve freighter.UnaryServer[
		tcpserver.RetrieveRequest,
		tcpserver.RetrieveResponse,
	]
	TCPServerDispatch freighter.UnaryServer[tcpserver.DispatchRequest, struct{}]
	TCPServerDelete   freighter.UnaryServer[tcpserver.DeleteRequest, struct{}]

	// UDP SOCKET
	UDPSocketCreate freighter.UnaryServer[
		udpsocket.CreateRequest,
		udpsocket.CreateResponse,
	]
	UDPSocketRetrieve freighter.UnaryServer[
		udpsocket.RetrieveRequest,
		udpsocket.RetrieveResponse,
	]
	UDPSocketDispatch freighter.UnaryServer[udpsocket.DispatchRequest, struct{}]
	UDPSocketDelete   freighter.UnaryServer[udpsocket.DeleteRequest, struct{}]

	// SERIAL PORT
	SerialPortCreate freighter.UnaryServer[
		serialport.CreateRequest,
		serialport.CreateResponse,
	]
	SerialPortRetrieve freighter.UnaryServer[
		serialport.RetrieveRequest,
		serialport.RetrieveResponse,
	]
	SerialPortDispatch freighter.UnaryServer[serialport.DispatchRequest, struct{}]
	SerialPortDelete   freighter.UnaryServer[serialport.DeleteRequest, struct{}]

	// CAN BUS
	CANBusCreate   freighter.UnaryServer[canbus.CreateRequest, canbus.CreateResponse]
	CANBusRetrieve freighter.UnaryServer[
		canbus.RetrieveRequest,
		canbus.RetrieveResponse,
	]
	CANBusDispatch freighter.UnaryServer[canbus.DispatchRequest, struct{}]
	CANBusDelete   freighter.UnaryServer[canbus.DeleteRequest, struct{}]

	// WEBSOCKET SERVER
	WebSocketServerCreate freighter.UnaryServer[
		websocketserver.CreateRequest,
		websocketserver.CreateResponse,
	]
	WebSocketServerRetrieve freighter.UnaryServer[
		websocketserver.RetrieveRequest,
		websocketserver.RetrieveResponse,
	]
	WebSocketServerDispatch freighter.UnaryServer[
		websocketserver.DispatchRequest,
		struct{},
	]
	WebSocketServerDelete freighter.UnaryServer[websocketserver.DeleteRequest, struct{}]

	// RTSP CAMERA
	RTSPCameraCreate freighter.UnaryServer[
		rtspcamera.CreateRequest,
		rtspcamera.CreateResponse,
	]
	RTSPCameraRetrieve freighter.UnaryServer[
		rtspcamera.RetrieveRequest,
		rtspcamera.RetrieveResponse,
	]
	RTSPCameraDispatch freighter.UnaryServer[rtspcamera.DispatchRequest, struct{}]
	RTSPCameraDelete   freighter.UnaryServer[rtspcamera.DeleteRequest, struct{}]

	// ACCESS
	AccessCreatePolicy   freighter.UnaryServer[policy.CreateRequest, policy.CreateResponse]
	AccessDeletePolicy   freighter.UnaryServer[policy.DeleteRequest, struct{}]
	AccessRetrievePolicy freighter.UnaryServer[policy.RetrieveRequest, policy.RetrieveResponse]
	AccessCreateRole     freighter.UnaryServer[role.CreateRequest, role.CreateResponse]
	AccessDeleteRole     freighter.UnaryServer[role.DeleteRequest, struct{}]
	AccessRetrieveRole   freighter.UnaryServer[role.RetrieveRequest, role.RetrieveResponse]
	// STATUS
	StatusSet      freighter.UnaryServer[status.SetRequest, status.SetResponse]
	StatusRetrieve freighter.UnaryServer[status.RetrieveRequest, status.RetrieveResponse]
	StatusDelete   freighter.UnaryServer[status.DeleteRequest, struct{}]
	// StatusDispatch applies path actions to a status.
	StatusDispatch       freighter.UnaryServer[status.DispatchRequest, status.DispatchResponse]
	StatusSetByKeyOrName freighter.UnaryServer[status.SetByKeyOrNameRequest, status.SetByKeyOrNameResponse]
	// ARC
	ArcCreate         freighter.UnaryServer[arc.CreateRequest, arc.CreateResponse]
	ArcDelete         freighter.UnaryServer[arc.DeleteRequest, struct{}]
	ArcRetrieve       freighter.UnaryServer[arc.RetrieveRequest, arc.RetrieveResponse]
	ArcCalculations   freighter.UnaryServer[arc.CalculationsRequest, arc.CalculationsResponse]
	ArcDispatch       freighter.UnaryServer[arc.DispatchRequest, arc.DispatchResponse]
	ArcUpdateTask     freighter.UnaryServer[arc.UpdateTaskRequest, arc.UpdateTaskResponse]
	ArcUnitChanges    freighter.UnaryServer[arc.UnitChangesRequest, arc.UnitChangesResponse]
	ArcRetrieveFolder freighter.UnaryServer[arcfolder.RetrieveRequest, arcfolder.RetrieveResponse]
	ArcCreateFolder   freighter.UnaryServer[arc.CreateFolderRequest, arc.CreateFolderResponse]
	ArcDispatchFolder freighter.UnaryServer[arc.DispatchFolderRequest, arc.DispatchFolderResponse]
	ArcDeleteFolder   freighter.UnaryServer[arc.DeleteFolderRequest, struct{}]
	ArcLSP            freighter.StreamServer[arc.LSPMessage, arc.LSPMessage]
	// VIEW
	ViewCreate   freighter.UnaryServer[view.CreateRequest, view.CreateResponse]
	ViewRetrieve freighter.UnaryServer[view.RetrieveRequest, view.RetrieveResponse]
	ViewDelete   freighter.UnaryServer[view.DeleteRequest, struct{}]
	// SECRET
	SecretCreate   freighter.UnaryServer[secret.CreateRequest, secret.CreateResponse]
	SecretRetrieve freighter.UnaryServer[secret.RetrieveRequest, secret.RetrieveResponse]
	SecretDelete   freighter.UnaryServer[secret.DeleteRequest, struct{}]
	// SecretDispatch applies path actions to a secret.
	SecretDispatch    freighter.UnaryServer[secret.DispatchRequest, secret.DispatchResponse]
	SecretGrantCreate freighter.UnaryServer[secret.GrantCreateRequest, secret.GrantCreateResponse]
	SecretResolve     freighter.UnaryServer[secret.ResolveRequest, secret.ResolveResponse]
	// CERTIFICATE
	CertificateCreate   freighter.UnaryServer[certificate.CreateRequest, certificate.CreateResponse]
	CertificateRetrieve freighter.UnaryServer[certificate.RetrieveRequest, certificate.RetrieveResponse]
	CertificateDelete   freighter.UnaryServer[certificate.DeleteRequest, struct{}]
	// CertificateDispatch applies path actions to a certificate.
	CertificateDispatch freighter.UnaryServer[certificate.DispatchRequest, certificate.DispatchResponse]
	// CertificateRefresh saves the details that a rack read from a certificate file.
	CertificateRefresh freighter.UnaryServer[certificate.RefreshRequest, struct{}]
	// ViewDispatch applies path actions to a view.
	ViewDispatch freighter.UnaryServer[view.DispatchRequest, view.DispatchResponse]
	// IMPORT/EXPORT
	ImExImport freighter.UnaryServer[imex.ImportRequest, imex.ImportResponse]
	ImExExport freighter.UnaryServer[imex.ExportRequest, imex.ExportResponse]
	// BATCH
	Batch freighter.UnaryServer[batch.ExecRequest, batch.ExecResponse]
}

// Layer wraps all implemented API services into a single container. Protocol-specific
// Layer implementations should use this struct during instantiation.
type Layer struct {
	Project       *project.Service
	LinePlot      *lineplot.Service
	ICD           *icd.Service
	User          *user.Service
	Framer        *framer.Service
	Channel       *channel.Service
	Impact        *apiimpact.Service
	Control       *control.Service
	Connectivity  *connectivity.Service
	Core          *core.Service
	License       *license.Service
	Installation  *installation.Service
	Metrics       *metrics.Service
	Resource      *apiresource.Service
	Range         *ranger.Service
	RangeMetadata *metadata.Service
	Group         *group.Service
	Log           *log.Service
	Video         *video.Service
	Auth          *auth.Service
	// Session logs in and lists, renews, and ends sessions.
	Session *session.Service
	// APIKey creates, lists, rotates, and deletes API keys.
	APIKey *apikey.Service
	// Password creates, sets, renames, and lists passwords.
	Password *password.Service
	// Avatar sets, removes, resets, and reads the pictures of users.
	Avatar *avatar.Service
	// OIDC links, lists, and unlinks OpenID Connect provider accounts.
	OIDC            *oidc.Service
	Schematic       *schematic.Service
	Symbol          *symbol.Service
	View            *view.Service
	Secret          *secret.Service
	Certificate     *certificate.Service
	Table           *table.Service
	Panel           *panel.Service
	Label           *label.Service
	Retention       *retention.Service
	Color           *color.Service
	Enumeration     *enumeration.Service
	Scale           *scale.Service
	Text            *text.Service
	Calculation     *calculation.Service
	Rack            *rack.Service
	Task            *task.Service
	NIDevice        *nidevice.Service
	NIChassis       *nichassis.Service
	LogixController *logixcontroller.Service
	ModbusServer    *modbusserver.Service
	OPCUAServer     *server.Service
	HTTPServer      *httpserver.Service
	LabJackDevice   *labjackdevice.Service
	EtherCATMaster  *ethercatmaster.Service
	EtherCATSlave   *ethercatslave.Service
	MQTTBroker      *mqttbroker.Service
	KafkaCluster    *kafkacluster.Service
	Policy          *policy.Service
	Role            *role.Service
	Arc             *arc.Service
	Status          *status.Service
	ImEx            *imex.Service
	Batch           *batch.Service
	binder          *bind.Service
	// large holds the routes that take larger requests, from each BindTo.
	large  []bind.LargeRoute
	namer  *channel.Namer
	config config.LayerConfig

	Link              *link.Service
	LinkBackup        *linkbackup.Service
	Replication       *replication.Service
	ReplicationPolicy *replicationpolicy.Service
	SiftEnvironment   *environment.Service
	GitRemote         *remote.Service
	GitUnit           *unit.Service
	TCPServer         *tcpserver.Service
	UDPSocket         *udpsocket.Service
	SerialPort        *serialport.Service
	CANBus            *canbus.Service
	WebSocketServer   *websocketserver.Service
	RTSPCamera        *rtspcamera.Service
}

// Errors returns the codec that encodes the errors the API sends to clients.
func (l *Layer) Errors() *errors.Codec { return l.config.Errors }

// BindTo binds the API layer to the provided Transport implementation.
func (l *Layer) BindTo(t Transport) {
	l.large = append(l.large, bind.LargeRoutes(
		t.ArcDispatch,
		t.LinePlotDispatch,
		t.LogDispatch,
		t.PanelDispatch,
		t.SchematicDispatch,
		t.TableDispatch,
		t.VideoDispatch,
	)...)
	var (
		tk              = auth.Middleware(l.config.Service.Auth)
		instrumentation = lo.Must(
			alamos.Middleware(alamos.Config{Instrumentation: l.config.Instrumentation}),
		)
		rec   = recovery.Middleware(l.config.Instrumentation, fault.Guard{})
		gate  = license.Middleware(l.config.Service.License)
		links = linkMiddleware(
			l.config.Distribution.DB,
			l.config.Service.Resource,
			l.config.Service.RBAC,
			l.config.Service.TaskHolders,
		)
		clash = clashMiddleware(
			l.config.Distribution.DB,
			l.config.Service.Resource,
			l.config.Service.RBAC,
			l.config.Instrumentation,
		)
		names              = channelNamesMiddleware(l.namer)
		insecureMiddleware = []freighter.Middleware{rec, instrumentation}
		secureMiddleware   = append(slices.Clone(insecureMiddleware), tk)
		gatedMiddleware    = append(
			slices.Clone(secureMiddleware),
			gate,
			links,
			clash,
			names,
		)
	)

	freighter.UseOnAll(
		insecureMiddleware,
		t.AuthMethods,
		t.AuthSessionCreate,
		t.AuthOIDCInviteRedeem,
		t.AuthOIDCInviteRedeemWithPassword,
		t.ConnectivityCheck,
	)

	// Session, key, and password upkeep skip the gate so a client can renew its session
	// or key and log out of an unlicensed Core. A person sets their password there
	// before they add the license.
	freighter.UseOnAll(
		secureMiddleware,
		t.AuthSessionRenew,
		t.AuthSessionRetrieve,
		t.AuthSessionDelete,
		t.AuthAPIKeyRotate,
		t.AuthPasswordSet,
	)

	// The license endpoints skip the gate so an unlicensed Core can be activated, and
	// the installation endpoints so an administrator can find out why it has none.
	freighter.UseOnAll(
		secureMiddleware,
		t.LicenseRetrieve,
		t.LicenseActivate,
		t.LicenseDeactivate,
		t.InstallationRetrieve,
		t.InstallationRetrieveLog,
		t.InstallationSupportFile,
		t.InstallationRestart,
		t.InstallationUpdate,
		t.InstallationResumeUpdate,
		t.InstallationCancelUpdate,
	)

	freighter.UseOnAll(
		gatedMiddleware,

		// AUTH
		t.AuthAPIKeyCreate,
		t.AuthAPIKeyRetrieve,
		t.AuthAPIKeyDelete,
		t.AuthOIDCLink,
		t.AuthOIDCRetrieve,
		t.AuthOIDCUnlink,
		t.AuthOIDCInviteCreate,
		t.AuthOIDCInviteRetrieve,
		t.AuthOIDCInviteDelete,
		t.AuthPasswordCreate,
		t.AuthPasswordRetrieve,
		t.AuthPasswordDispatch,

		// CORE
		t.CoreRename,
		t.CoreBackup,

		// AVATAR
		t.AvatarSet,
		t.AvatarRemove,
		t.AvatarReset,
		t.AvatarRetrieve,

		// USER
		t.UserCreate,
		t.UserDelete,
		t.UserRetrieve,
		t.UserDispatch,

		// CHANNEL
		t.ChannelCreate,
		t.ChannelRetrieve,
		t.ChannelDelete,
		t.ImpactPlan,
		t.ImpactApply,
		t.ImpactImportPlan,
		t.ImpactImportApply,
		t.ChannelCountLimited,
		t.ChannelDispatch,

		// FRAME
		t.FrameWriter,
		t.FrameIterator,
		t.FrameStreamer,
		t.FrameDelete,
		t.FrameDeleteOutsideRanges,
		t.FrameDeletePreview,
		t.FrameDiskUsage,
		t.FrameRead,
		t.FrameTimesWithData,

		// METRICS
		t.MetricsLoadRetrieve,

		// CONTROL
		t.ControlRetrieve,

		// RESOURCE
		t.ResourceSearch,
		t.ResourceRetrieve,

		// GROUP
		t.GroupCreate,
		t.GroupDelete,
		t.GroupDispatch,
		t.GroupRetrieve,

		// RANGE
		t.RangeCreate,
		t.RangeRetrieve,
		t.RangeDelete,
		t.RangeDispatch,
		t.RangeAttachConfiguration,

		// RANGE METADATA
		t.RangeMetadataCreate,
		t.RangeMetadataRetrieve,
		t.RangeMetadataDelete,
		t.RangeMetadataDispatch,

		// PROJECT
		t.ProjectDelete,
		t.ProjectCreate,
		t.ProjectRetrieve,
		t.ProjectDispatch,
		t.ProjectExport,
		t.ProjectImport,

		// SCHEMATIC
		t.SchematicCreate,
		t.SchematicRetrieve,
		t.SchematicDelete,
		t.SchematicDispatch,

		// SCHEMATIC SYMBOL
		t.SchematicSymbolCreate,
		t.SchematicSymbolRetrieve,
		t.SchematicSymbolDelete,
		t.SchematicSymbolDispatch,
		t.SchematicSymbolExportGroup,
		t.SchematicSymbolImportGroup,
		t.SchematicSymbolDeleteGroup,
		t.SchematicSymbolRetrieveBuiltins,

		// LINE PLOT
		t.LinePlotCreate,
		t.LinePlotDispatch,
		t.LinePlotRetrieve,
		t.LinePlotDelete,

		// ICD
		t.ICDCreate,
		t.ICDRetrieve,
		t.ICDCheck,
		t.ICDShapes,
		t.ICDDispatch,
		t.ICDImport,
		t.ICDDelete,

		// PANEL
		t.PanelCreate,
		t.PanelRetrieve,
		t.PanelDelete,
		t.PanelDispatch,

		// LOG
		t.LogCreate,
		t.LogRetrieve,
		t.LogDelete,
		t.LogDispatch,

		// VIDEO
		t.VideoCreate,
		t.VideoRetrieve,
		t.VideoDelete,
		t.VideoDispatch,

		// TABLE
		t.TableCreate,
		t.TableRetrieve,
		t.TableDelete,
		t.TableDispatch,

		// LABEL
		t.LabelCreate,
		t.LabelRetrieve,
		t.LabelDelete,
		t.LabelDispatch,

		// COLOR
		t.ColorCreate,
		t.ColorRetrieve,
		t.ColorDelete,
		t.ColorDispatch,
		t.ColorRetrieveBuiltins,

		// RETENTION RULE
		t.RetentionRuleCreate,
		t.RetentionRuleRetrieve,
		t.RetentionRuleDelete,
		t.RetentionRuleDispatch,
		t.RetentionRulePreview,
		t.RetentionRuleApplied,

		// CALCULATION
		t.CalculationCreate,
		t.CalculationRetrieve,
		t.CalculationDelete,
		t.CalculationDispatch,

		// ENUMERATION
		t.EnumerationCreate,
		t.EnumerationRetrieve,
		t.EnumerationDelete,
		t.EnumerationReplace,
		t.EnumerationDispatch,
		t.EnumerationRetrieveBuiltins,

		// SCALE
		t.ScaleCreate,
		t.ScaleRetrieve,
		t.ScaleDelete,
		t.ScaleDispatch,

		// TEXT STYLE
		t.TextStyleCreate,
		t.TextStyleRetrieve,
		t.TextStyleDelete,
		t.TextStyleDispatch,
		t.TextStyleRetrieveBuiltins,

		// RACK
		t.RackCreate,
		t.RackRetrieve,
		t.RackDelete,
		t.RackDispatch,
		t.RackWriteLog,
		t.RackRetrieveLog,
		t.RackCheckUpdate,
		t.RackRequestUpdate,
		t.RackRetrieveUpdate,

		// TASK
		t.TaskCreate,
		t.TaskRetrieve,
		t.TaskDelete,
		t.TaskDispatch,
		t.TaskProvision,
		t.TaskChangeSource,
		t.TaskTare,

		// NI DEVICE
		t.NIDeviceCreate,
		t.NIDeviceRetrieve,
		t.NIDeviceDispatch,
		t.NIDeviceDelete,
		t.NIDeviceReplace,

		// NI CHASSIS
		t.NIChassisCreate,
		t.NIChassisRetrieve,
		t.NIChassisDispatch,
		t.NIChassisDelete,

		// OPC UA SERVER
		t.OPCUAServerCreate,
		t.OPCUAServerRetrieve,
		t.OPCUAServerDispatch,
		t.OPCUAServerDelete,
		// KAFKA CLUSTER
		t.KafkaClusterCreate,
		t.KafkaClusterRetrieve,
		t.KafkaClusterDispatch,
		t.KafkaClusterDelete,

		// LOGIX CONTROLLER
		t.LogixControllerCreate,
		t.LogixControllerRetrieve,
		t.LogixControllerDispatch,
		t.LogixControllerDelete,

		// MODBUS SERVER
		t.ModbusServerCreate,
		t.ModbusServerRetrieve,
		t.ModbusServerDispatch,
		t.ModbusServerDelete,

		// HTTP SERVER
		t.HTTPServerCreate,
		t.HTTPServerRetrieve,
		t.HTTPServerDispatch,
		t.HTTPServerDelete,

		// LABJACK DEVICE
		t.LabJackDeviceCreate,
		t.LabJackDeviceRetrieve,
		t.LabJackDeviceDispatch,
		t.LabJackDeviceDelete,
		t.LabJackDeviceReplace,
		// MQTT BROKER
		t.MQTTBrokerCreate,
		t.MQTTBrokerRetrieve,
		t.MQTTBrokerDispatch,
		t.MQTTBrokerDelete,

		// ETHERCAT MASTER
		t.EtherCATMasterCreate,
		t.EtherCATMasterRetrieve,
		t.EtherCATMasterDispatch,
		t.EtherCATMasterDelete,
		// ETHERCAT SLAVE
		t.EtherCATSlaveCreate,
		t.EtherCATSlaveRetrieve,
		t.EtherCATSlaveDispatch,
		t.EtherCATSlaveDelete,
		t.EtherCATSlaveReplace,

		// LINK
		t.LinkCreate,
		t.LinkRetrieve,
		t.LinkTrafficRetrieve,
		t.LinkDispatch,
		t.LinkDelete,
		t.LinkBackupRetrieve,
		t.LinkBackupDownload,
		t.LinkBackupDelete,
		t.ReplicationRuleRetrieve,
		t.ReplicationRuleDelete,
		t.ReplicationTake,
		t.ReplicationPolicyCreate,
		t.ReplicationPolicyRetrieve,
		t.ReplicationPolicyDelete,
		t.ReplicationPolicyDispatch,
		t.ReplicationRulePreview,
		t.ReplicationRulePreviewProjects,
		t.ReplicationRulePreviewPaths,
		t.ReplicationRuleApplied,
		t.ReplicationDestinationRetrieve,
		t.ReplicationDestinationSet,
		t.ReplicationCopyAgain,
		t.ReplicationReadBack,
		t.ReplicationStopReadBack,
		t.LinkConnect,
		t.LinkPass,

		// GIT REMOTE
		t.GitRemoteCreate,
		t.GitRemoteRetrieve,
		t.GitRemoteDispatch,
		t.GitRemoteDelete,
		t.GitUnitRetrieve,
		t.GitPush,

		// SIFT ENVIRONMENT
		t.SiftEnvironmentCreate,
		t.SiftEnvironmentRetrieve,
		t.SiftEnvironmentDispatch,
		t.SiftEnvironmentDelete,

		// TCP SERVER
		t.TCPServerCreate,
		t.TCPServerRetrieve,
		t.TCPServerDispatch,
		t.TCPServerDelete,

		// UDP SOCKET
		t.UDPSocketCreate,
		t.UDPSocketRetrieve,
		t.UDPSocketDispatch,
		t.UDPSocketDelete,

		// SERIAL PORT
		t.SerialPortCreate,
		t.SerialPortRetrieve,
		t.SerialPortDispatch,
		t.SerialPortDelete,

		// CAN BUS
		t.CANBusCreate,
		t.CANBusRetrieve,
		t.CANBusDispatch,
		t.CANBusDelete,

		// WEBSOCKET SERVER
		t.WebSocketServerCreate,
		t.WebSocketServerRetrieve,
		t.WebSocketServerDispatch,
		t.WebSocketServerDelete,

		// RTSP CAMERA
		t.RTSPCameraCreate,
		t.RTSPCameraRetrieve,
		t.RTSPCameraDispatch,
		t.RTSPCameraDelete,

		// ACCESS
		t.AccessCreatePolicy,
		t.AccessDeletePolicy,
		t.AccessRetrievePolicy,
		t.AccessCreateRole,
		t.AccessDeleteRole,
		t.AccessRetrieveRole,

		// STATUS
		t.StatusSet,
		t.StatusRetrieve,
		t.StatusDelete,
		t.StatusDispatch,
		t.StatusSetByKeyOrName,

		// VIEW
		t.ViewCreate,
		t.ViewRetrieve,
		t.ViewDelete,
		t.ViewDispatch,

		// SECRET
		t.SecretCreate,
		t.SecretRetrieve,
		t.SecretDelete,
		t.SecretDispatch,
		t.SecretGrantCreate,
		t.SecretResolve,

		// CERTIFICATE
		t.CertificateCreate,
		t.CertificateRetrieve,
		t.CertificateDelete,
		t.CertificateDispatch,
		t.CertificateRefresh,

		// ARC
		t.ArcCreate,
		t.ArcDelete,
		t.ArcRetrieve,
		t.ArcCalculations,
		t.ArcDispatch,
		t.ArcUpdateTask,
		t.ArcUnitChanges,
		t.ArcRetrieveFolder,
		t.ArcCreateFolder,
		t.ArcDispatchFolder,
		t.ArcDeleteFolder,
		t.ArcLSP,

		// IMPORT/EXPORT
		t.ImExImport,
		t.ImExExport,

		// BATCH
		t.Batch,
	)

	db := l.config.Distribution.DB

	// AUTH
	t.AuthMethods.BindHandler(l.Auth.Methods)
	t.AuthSessionCreate.BindHandler(l.Session.Create)
	t.AuthSessionRenew.BindHandler(l.Session.Renew)
	bind.Retrieve(l.binder, t.AuthSessionRetrieve, func(
		ctx context.Context,
		snap bind.Snapshot,
		req session.RetrieveRequest,
	) (session.RetrieveResponse, error) {
		return l.Session.Retrieve(ctx, snap, req)
	})
	t.AuthSessionDelete.BindHandler(bind.Write(l.binder, l.Session.Delete))
	bind.Create(l.binder, t.AuthAPIKeyCreate, l.APIKey.Create, l.APIKey.Replay())
	bind.Retrieve(l.binder, t.AuthAPIKeyRetrieve, func(
		ctx context.Context,
		snap bind.Snapshot,
		req apikey.RetrieveRequest,
	) (apikey.RetrieveResponse, error) {
		return l.APIKey.Retrieve(ctx, snap, req)
	})
	t.AuthAPIKeyDelete.BindHandler(bind.Write(l.binder, l.APIKey.Delete))
	t.AuthAPIKeyRotate.BindHandler(bind.Write(l.binder, l.APIKey.Rotate))
	t.AuthOIDCLink.BindHandler(bind.WritePrepared(
		l.binder,
		l.OIDC.PrepareLink,
		l.OIDC.Link,
	))
	bind.Retrieve(l.binder, t.AuthOIDCRetrieve, func(
		ctx context.Context,
		snap bind.Snapshot,
		req oidc.RetrieveRequest,
	) (oidc.RetrieveResponse, error) {
		return l.OIDC.Retrieve(ctx, snap, req)
	})
	t.AuthOIDCUnlink.BindHandler(bind.Write(l.binder, l.OIDC.Unlink))
	t.AuthOIDCInviteCreate.BindHandler(bind.Write(l.binder, l.OIDC.CreateInvite))
	bind.Retrieve(l.binder, t.AuthOIDCInviteRetrieve, func(
		ctx context.Context,
		snap bind.Snapshot,
		req oidc.RetrieveInvitesRequest,
	) (oidc.RetrieveInvitesResponse, error) {
		return l.OIDC.RetrieveInvites(ctx, snap, req)
	})
	t.AuthOIDCInviteDelete.BindHandler(bind.Write(l.binder, l.OIDC.DeleteInvites))
	t.AuthOIDCInviteRedeem.BindHandler(l.OIDC.RedeemInvite)
	t.AuthOIDCInviteRedeemWithPassword.BindHandler(l.OIDC.RedeemInviteWithPassword)
	t.AuthPasswordCreate.BindHandler(bind.WritePrepared(
		l.binder,
		l.Password.PrepareCreate,
		l.Password.Create,
	))
	bind.Retrieve(l.binder, t.AuthPasswordRetrieve, func(
		ctx context.Context,
		snap bind.Snapshot,
		req password.RetrieveRequest,
	) (password.RetrieveResponse, error) {
		return l.Password.Retrieve(ctx, snap, snap.Allowed, req)
	})
	t.AuthPasswordDispatch.BindHandler(bind.Write(l.binder, l.Password.Dispatch))
	t.AuthPasswordSet.BindHandler(bind.WritePrepared(
		l.binder,
		l.Password.PrepareSet,
		l.Password.Set,
	))

	// AVATAR
	t.AvatarSet.BindHandler(bind.WritePrepared(
		l.binder,
		l.Avatar.PrepareSet,
		l.Avatar.Set,
	))
	t.AvatarRemove.BindHandler(bind.Write(l.binder, l.Avatar.Remove))
	t.AvatarReset.BindHandler(bind.Write(l.binder, l.Avatar.Reset))
	bind.Retrieve(l.binder, t.AvatarRetrieve, l.Avatar.Retrieve)

	// CORE
	t.CoreRename.BindHandler(bind.WriteUnchecked(db, l.Core.Rename))
	t.CoreBackup.BindHandler(l.Core.Backup)

	// LICENSE
	bind.Retrieve(l.binder, t.LicenseRetrieve, l.License.Retrieve)
	t.LicenseActivate.BindHandler(l.License.Activate)
	t.LicenseDeactivate.BindHandler(l.License.Deactivate)

	// INSTALLATION
	t.InstallationRetrieve.BindHandler(l.Installation.Retrieve)
	t.InstallationRetrieveLog.BindHandler(l.Installation.RetrieveLog)
	t.InstallationSupportFile.BindHandler(l.Installation.SupportFile)
	t.InstallationRestart.BindHandler(l.Installation.Restart)
	t.InstallationUpdate.BindHandler(l.Installation.Update)
	t.InstallationResumeUpdate.BindHandler(l.Installation.ResumeUpdate)
	t.InstallationCancelUpdate.BindHandler(l.Installation.CancelUpdate)

	// USER
	bind.Create(l.binder, t.UserCreate, l.User.Create, l.User.Replay())
	t.UserDelete.BindHandler(bind.Write(l.binder, l.User.Delete))
	bind.Retrieve(l.binder, t.UserRetrieve, l.User.Retrieve)
	t.UserDispatch.BindHandler(bind.Write(l.binder, l.User.Dispatch))

	// CHANNEL
	bind.Create(
		l.binder,
		t.ChannelCreate,
		l.Channel.Create,
		l.Channel.Replay(),
	)
	bind.Retrieve(l.binder, t.ChannelRetrieve, l.Channel.Retrieve)
	t.ConnectivityCheck.BindHandler(l.Connectivity.Check)
	t.ChannelDelete.BindHandler(bind.Write(l.binder, l.Channel.Delete))
	bind.RetrieveHandler(l.binder, t.ImpactPlan, l.Impact.PlanHandler(l.binder))
	t.ImpactApply.BindHandler(l.Impact.ApplyHandler(l.binder))
	bind.RetrieveHandler(
		l.binder,
		t.ImpactImportPlan,
		l.Impact.ImportPlanHandler(l.binder),
	)
	t.ImpactImportApply.BindHandler(l.Impact.ImportApplyHandler(l.binder))
	bind.Retrieve(l.binder, t.ChannelCountLimited, l.Channel.CountLimited)
	t.ChannelDispatch.BindHandler(bind.WritePrepared(
		l.binder,
		l.Channel.PrepareDispatch,
		l.Channel.DispatchPrepared,
	))

	// FRAME
	t.FrameWriter.BindHandler(l.Framer.Write)
	t.FrameIterator.BindHandler(l.Framer.Iterate)
	t.FrameStreamer.BindHandler(l.Framer.Stream)
	t.FrameDelete.BindHandler(l.Framer.Delete)
	t.FrameDeleteOutsideRanges.BindHandler(l.Framer.DeleteOutsideRanges)
	t.FrameDeletePreview.BindHandler(l.Framer.PreviewDelete)
	t.FrameDiskUsage.BindHandler(l.Framer.DiskUsage)
	t.FrameRead.BindHandler(l.Framer.Read)
	t.FrameTimesWithData.BindHandler(l.Framer.TimesWithData)

	// METRICS
	bind.Retrieve(l.binder, t.MetricsLoadRetrieve, l.Metrics.RetrieveLoad)

	// CONTROL
	bind.Retrieve(l.binder, t.ControlRetrieve, l.Control.Retrieve)

	// RESOURCE
	bind.Retrieve(l.binder, t.ResourceSearch, l.Resource.Search)
	bind.Retrieve(l.binder, t.ResourceRetrieve, l.Resource.Retrieve)

	// GROUP
	bind.Create(l.binder, t.GroupCreate, l.Group.Create, l.Group.Replay())
	t.GroupDelete.BindHandler(bind.Write(l.binder, l.Group.Delete))
	t.GroupDispatch.BindHandler(
		bind.WritePrepared(l.binder, l.Group.PrepareDispatch, l.Group.DispatchPrepared),
	)
	bind.Retrieve(l.binder, t.GroupRetrieve, l.Group.Retrieve)

	// BATCH
	// A group dispatch in a batch runs the text pass with no prepared pass, so every
	// batch first brings the text index up to date, outside the transaction.
	t.Batch.BindHandler(bind.WritePrepared(
		l.binder,
		func(ctx context.Context, _ batch.ExecRequest) (struct{}, error) {
			return struct{}{}, l.config.Service.Tree.Refresh(ctx)
		},
		func(
			ctx context.Context,
			tx gorp.Tx,
			req batch.ExecRequest,
			_ struct{},
		) (batch.ExecResponse, error) {
			return l.Batch.Exec(ctx, tx, req)
		},
	))

	// RANGE
	bind.Retrieve(l.binder, t.RangeRetrieve, l.Range.Retrieve)
	bind.Create(l.binder, t.RangeCreate, l.Range.Create, l.Range.Replay())
	t.RangeDelete.BindHandler(bind.Write(l.binder, l.Range.Delete))
	t.RangeDispatch.BindHandler(bind.Write(l.binder, l.Range.Dispatch))
	t.RangeAttachConfiguration.BindHandler(
		bind.WriteUncheckedPrepared(
			db, l.Range.PrepareAttachConfiguration, l.Range.AttachConfiguration,
		),
	)

	// RANGE METADATA
	t.RangeMetadataCreate.BindHandler(bind.Write(l.binder, l.RangeMetadata.Create))
	bind.Retrieve(l.binder, t.RangeMetadataRetrieve, l.RangeMetadata.Retrieve)
	t.RangeMetadataDelete.BindHandler(bind.Write(l.binder, l.RangeMetadata.Delete))
	t.RangeMetadataDispatch.BindHandler(bind.Write(l.binder, l.RangeMetadata.Dispatch))

	// PROJECT
	bind.Create(l.binder, t.ProjectCreate, l.Project.Create, l.Project.Replay())
	t.ProjectDelete.BindHandler(
		l.Impact.DeleteHandler(l.binder, project.DeleteRequest.Records),
	)
	bind.Retrieve(l.binder, t.ProjectRetrieve, l.Project.Retrieve)
	t.ProjectDispatch.BindHandler(bind.Write(l.binder, l.Project.Dispatch))
	bind.Retrieve(l.binder, t.ProjectExport, l.Project.Export)
	t.ProjectImport.BindHandler(
		bind.WritePrepared(l.binder, l.Project.PrepareImport, l.Project.Import),
	)

	// SCHEMATIC
	bind.Create(l.binder, t.SchematicCreate, l.Schematic.Create, l.Schematic.Replay())
	bind.Retrieve(l.binder, t.SchematicRetrieve, l.Schematic.Retrieve)
	t.SchematicDelete.BindHandler(bind.Write(l.binder, l.Schematic.Delete))
	t.SchematicDispatch.BindHandler(bind.Write(l.binder, l.Schematic.Dispatch))

	// SCHEMATIC SYMBOL
	t.SchematicSymbolCreate.BindHandler(bind.Write(l.binder, l.Symbol.Create))
	bind.Retrieve(l.binder, t.SchematicSymbolRetrieve, l.Symbol.Retrieve)
	t.SchematicSymbolDelete.BindHandler(bind.Write(l.binder, l.Symbol.Delete))
	t.SchematicSymbolDispatch.BindHandler(bind.Write(l.binder, l.Symbol.Dispatch))
	bind.Retrieve(l.binder, t.SchematicSymbolExportGroup, l.Symbol.ExportGroup)
	t.SchematicSymbolImportGroup.BindHandler(
		bind.Write(l.binder, l.Symbol.ImportGroup),
	)
	t.SchematicSymbolDeleteGroup.BindHandler(
		bind.Write(l.binder, l.Symbol.DeleteGroup),
	)
	t.SchematicSymbolRetrieveBuiltins.BindHandler(l.Symbol.RetrieveBuiltins)

	// LINE PLOT
	bind.Create(l.binder, t.LinePlotCreate, l.LinePlot.Create, l.LinePlot.Replay())
	t.LinePlotDispatch.BindHandler(bind.Write(l.binder, l.LinePlot.Dispatch))
	bind.Retrieve(l.binder, t.LinePlotRetrieve, l.LinePlot.Retrieve)
	t.LinePlotDelete.BindHandler(bind.Write(l.binder, l.LinePlot.Delete))

	// ICD
	bind.Create(l.binder, t.ICDCreate, l.ICD.Create, l.ICD.Replay())
	bind.Retrieve(l.binder, t.ICDRetrieve, l.ICD.Retrieve)
	bind.Retrieve(l.binder, t.ICDCheck, l.ICD.Check)
	t.ICDShapes.BindHandler(l.ICD.Shapes)
	t.ICDDispatch.BindHandler(bind.Write(l.binder, l.ICD.Dispatch))
	t.ICDImport.BindHandler(bind.Write(l.binder, l.ICD.Import))
	t.ICDDelete.BindHandler(bind.Write(l.binder, l.ICD.Delete))

	// PANEL
	bind.Create(l.binder, t.PanelCreate, l.Panel.Create, l.Panel.Replay())
	bind.Retrieve(l.binder, t.PanelRetrieve, l.Panel.Retrieve)
	t.PanelDelete.BindHandler(bind.Write(l.binder, l.Panel.Delete))
	t.PanelDispatch.BindHandler(bind.Write(l.binder, l.Panel.Dispatch))

	// LOG
	bind.Create(l.binder, t.LogCreate, l.Log.Create, l.Log.Replay())
	bind.Retrieve(l.binder, t.LogRetrieve, l.Log.Retrieve)
	t.LogDelete.BindHandler(bind.Write(l.binder, l.Log.Delete))
	t.LogDispatch.BindHandler(bind.Write(l.binder, l.Log.Dispatch))

	// VIDEO
	bind.Create(l.binder, t.VideoCreate, l.Video.Create, l.Video.Replay())
	bind.Retrieve(l.binder, t.VideoRetrieve, l.Video.Retrieve)
	t.VideoDelete.BindHandler(bind.Write(l.binder, l.Video.Delete))
	t.VideoDispatch.BindHandler(bind.Write(l.binder, l.Video.Dispatch))

	// TABLE
	bind.Create(l.binder, t.TableCreate, l.Table.Create, l.Table.Replay())
	bind.Retrieve(l.binder, t.TableRetrieve, l.Table.Retrieve)
	t.TableDelete.BindHandler(bind.Write(l.binder, l.Table.Delete))
	t.TableDispatch.BindHandler(bind.Write(l.binder, l.Table.Dispatch))

	// LABEL
	bind.Create(l.binder, t.LabelCreate, l.Label.Create, l.Label.Replay())
	bind.Retrieve(l.binder, t.LabelRetrieve, l.Label.Retrieve)
	t.LabelDelete.BindHandler(bind.Write(l.binder, l.Label.Delete))
	t.LabelDispatch.BindHandler(bind.Write(l.binder, l.Label.Dispatch))

	// COLOR
	bind.Create(l.binder, t.ColorCreate, l.Color.Create, l.Color.Replay())
	bind.Retrieve(l.binder, t.ColorRetrieve, l.Color.Retrieve)
	t.ColorDelete.BindHandler(bind.Write(l.binder, l.Color.Delete))
	t.ColorDispatch.BindHandler(bind.Write(l.binder, l.Color.Dispatch))
	t.ColorRetrieveBuiltins.BindHandler(l.Color.RetrieveBuiltins)

	// RETENTION RULE
	bind.Create(
		l.binder,
		t.RetentionRuleCreate,
		l.Retention.Create,
		l.Retention.Replay(),
	)
	bind.Retrieve(l.binder, t.RetentionRuleRetrieve, l.Retention.Retrieve)
	t.RetentionRuleDelete.BindHandler(bind.Write(l.binder, l.Retention.Delete))
	t.RetentionRuleDispatch.BindHandler(bind.Write(l.binder, l.Retention.Dispatch))
	t.RetentionRulePreview.BindHandler(l.Retention.Preview)
	bind.Retrieve(l.binder, t.RetentionRuleApplied, l.Retention.Applied)

	// CALCULATION
	t.CalculationCreate.BindHandler(
		bind.WriteRetrievable(l.binder, l.Calculation.Create),
	)
	bind.Retrieve(l.binder, t.CalculationRetrieve, l.Calculation.Retrieve)
	t.CalculationDelete.BindHandler(bind.Write(l.binder, l.Calculation.Delete))
	t.CalculationDispatch.BindHandler(
		bind.WriteRetrievable(l.binder, l.Calculation.Dispatch),
	)

	// ENUMERATION
	bind.Create(
		l.binder,
		t.EnumerationCreate,
		l.Enumeration.Create,
		l.Enumeration.Replay(),
	)
	bind.Retrieve(l.binder, t.EnumerationRetrieve, l.Enumeration.Retrieve)
	t.EnumerationDelete.BindHandler(bind.Write(l.binder, l.Enumeration.Delete))
	t.EnumerationReplace.BindHandler(bind.Write(l.binder, l.Enumeration.Replace))
	t.EnumerationDispatch.BindHandler(bind.Write(l.binder, l.Enumeration.Dispatch))
	t.EnumerationRetrieveBuiltins.BindHandler(l.Enumeration.RetrieveBuiltins)

	// SCALE
	bind.Create(l.binder, t.ScaleCreate, l.Scale.Create, l.Scale.Replay())
	bind.Retrieve(l.binder, t.ScaleRetrieve, l.Scale.Retrieve)
	t.ScaleDelete.BindHandler(bind.Write(l.binder, l.Scale.Delete))
	t.ScaleDispatch.BindHandler(bind.Write(l.binder, l.Scale.Dispatch))

	// TEXT STYLE
	bind.Create(l.binder, t.TextStyleCreate, l.Text.Create, l.Text.Replay())
	bind.Retrieve(l.binder, t.TextStyleRetrieve, l.Text.Retrieve)
	t.TextStyleDelete.BindHandler(bind.Write(l.binder, l.Text.Delete))
	t.TextStyleDispatch.BindHandler(bind.Write(l.binder, l.Text.Dispatch))
	t.TextStyleRetrieveBuiltins.BindHandler(l.Text.RetrieveBuiltins)

	// RACK
	bind.Create(l.binder, t.RackCreate, l.Rack.Create, l.Rack.Replay())
	bind.Retrieve(l.binder, t.RackRetrieve, l.Rack.Retrieve)
	t.RackDelete.BindHandler(bind.Write(l.binder, l.Rack.Delete))
	t.RackDispatch.BindHandler(bind.Write(l.binder, l.Rack.Dispatch))
	// WriteLog changes only memory, so it needs no transaction.
	t.RackWriteLog.BindHandler(bind.Read(l.binder, l.Rack.WriteLog))
	bind.Retrieve(l.binder, t.RackRetrieveLog, l.Rack.RetrieveLog)
	// The updates of the Drivers are in memory only, so they need no transaction.
	t.RackCheckUpdate.BindHandler(bind.Read(l.binder, l.Rack.CheckUpdate))
	t.RackRequestUpdate.BindHandler(bind.Read(l.binder, l.Rack.RequestUpdate))
	bind.Retrieve(l.binder, t.RackRetrieveUpdate, l.Rack.RetrieveUpdate)

	// TASK
	bind.Create(l.binder, t.TaskCreate, l.Task.Create, l.Task.Replay())
	bind.Retrieve(l.binder, t.TaskRetrieve, l.Task.Retrieve)
	t.TaskDelete.BindHandler(
		bind.WritePrepared(l.binder, l.Task.PrepareDelete, l.Task.Delete),
	)
	t.TaskDispatch.BindHandler(bind.Write(l.binder, l.Task.Dispatch))
	t.TaskProvision.BindHandler(bind.Write(l.binder, l.Task.Provision))
	t.TaskChangeSource.BindHandler(bind.WriteRetrievable(l.binder, l.Task.ChangeSource))
	t.TaskTare.BindHandler(bind.Write(l.binder, l.Task.Tare))

	// NI DEVICE
	bind.Create(l.binder, t.NIDeviceCreate, l.NIDevice.Create, l.NIDevice.Replay())
	bind.Retrieve(l.binder, t.NIDeviceRetrieve, l.NIDevice.Retrieve)
	t.NIDeviceDispatch.BindHandler(bind.Write(l.binder, l.NIDevice.Dispatch))
	t.NIDeviceDelete.BindHandler(bind.Write(l.binder, l.NIDevice.Delete))
	t.NIDeviceReplace.BindHandler(bind.WriteRetrievable(l.binder, l.NIDevice.Replace))

	// NI CHASSIS
	bind.Create(l.binder, t.NIChassisCreate, l.NIChassis.Create, l.NIChassis.Replay())
	bind.Retrieve(l.binder, t.NIChassisRetrieve, l.NIChassis.Retrieve)
	t.NIChassisDispatch.BindHandler(bind.Write(l.binder, l.NIChassis.Dispatch))
	t.NIChassisDelete.BindHandler(bind.Write(l.binder, l.NIChassis.Delete))

	// OPC UA SERVER
	bind.Create(
		l.binder,
		t.OPCUAServerCreate,
		l.OPCUAServer.Create,
		l.OPCUAServer.Replay(),
	)
	bind.Retrieve(l.binder, t.OPCUAServerRetrieve, l.OPCUAServer.Retrieve)
	t.OPCUAServerDispatch.BindHandler(bind.Write(l.binder, l.OPCUAServer.Dispatch))
	t.OPCUAServerDelete.BindHandler(bind.Write(l.binder, l.OPCUAServer.Delete))
	// KAFKA CLUSTER
	bind.Create(
		l.binder,
		t.KafkaClusterCreate,
		l.KafkaCluster.Create,
		l.KafkaCluster.Replay(),
	)
	bind.Retrieve(l.binder, t.KafkaClusterRetrieve, l.KafkaCluster.Retrieve)
	t.KafkaClusterDispatch.BindHandler(bind.Write(l.binder, l.KafkaCluster.Dispatch))
	t.KafkaClusterDelete.BindHandler(bind.Write(l.binder, l.KafkaCluster.Delete))

	// LOGIX CONTROLLER
	bind.Create(
		l.binder,
		t.LogixControllerCreate,
		l.LogixController.Create,
		l.LogixController.Replay(),
	)
	bind.Retrieve(l.binder, t.LogixControllerRetrieve, l.LogixController.Retrieve)
	t.LogixControllerDispatch.BindHandler(
		bind.Write(l.binder, l.LogixController.Dispatch),
	)
	t.LogixControllerDelete.BindHandler(bind.Write(l.binder, l.LogixController.Delete))

	// MODBUS SERVER
	bind.Create(
		l.binder,
		t.ModbusServerCreate,
		l.ModbusServer.Create,
		l.ModbusServer.Replay(),
	)
	bind.Retrieve(l.binder, t.ModbusServerRetrieve, l.ModbusServer.Retrieve)
	t.ModbusServerDispatch.BindHandler(bind.Write(l.binder, l.ModbusServer.Dispatch))
	t.ModbusServerDelete.BindHandler(bind.Write(l.binder, l.ModbusServer.Delete))

	// HTTP SERVER
	bind.Create(
		l.binder,
		t.HTTPServerCreate,
		l.HTTPServer.Create,
		l.HTTPServer.Replay(),
	)
	bind.Retrieve(l.binder, t.HTTPServerRetrieve, l.HTTPServer.Retrieve)
	t.HTTPServerDispatch.BindHandler(bind.Write(l.binder, l.HTTPServer.Dispatch))
	t.HTTPServerDelete.BindHandler(bind.Write(l.binder, l.HTTPServer.Delete))

	// LABJACK DEVICE
	bind.Create(
		l.binder,
		t.LabJackDeviceCreate,
		l.LabJackDevice.Create,
		l.LabJackDevice.Replay(),
	)
	bind.Retrieve(l.binder, t.LabJackDeviceRetrieve, l.LabJackDevice.Retrieve)
	t.LabJackDeviceDispatch.BindHandler(
		bind.Write(l.binder, l.LabJackDevice.Dispatch),
	)
	t.LabJackDeviceDelete.BindHandler(bind.Write(l.binder, l.LabJackDevice.Delete))
	t.LabJackDeviceReplace.BindHandler(
		bind.WriteRetrievable(l.binder, l.LabJackDevice.Replace),
	)
	// MQTT BROKER
	bind.Create(
		l.binder,
		t.MQTTBrokerCreate,
		l.MQTTBroker.Create,
		l.MQTTBroker.Replay(),
	)
	bind.Retrieve(l.binder, t.MQTTBrokerRetrieve, l.MQTTBroker.Retrieve)
	t.MQTTBrokerDispatch.BindHandler(bind.Write(l.binder, l.MQTTBroker.Dispatch))
	t.MQTTBrokerDelete.BindHandler(bind.Write(l.binder, l.MQTTBroker.Delete))

	// ETHERCAT MASTER
	bind.Create(
		l.binder,
		t.EtherCATMasterCreate,
		l.EtherCATMaster.Create,
		l.EtherCATMaster.Replay(),
	)
	bind.Retrieve(l.binder, t.EtherCATMasterRetrieve, l.EtherCATMaster.Retrieve)
	t.EtherCATMasterDispatch.BindHandler(
		bind.Write(l.binder, l.EtherCATMaster.Dispatch),
	)
	t.EtherCATMasterDelete.BindHandler(bind.Write(l.binder, l.EtherCATMaster.Delete))
	// ETHERCAT SLAVE
	bind.Create(
		l.binder,
		t.EtherCATSlaveCreate,
		l.EtherCATSlave.Create,
		l.EtherCATSlave.Replay(),
	)
	bind.Retrieve(l.binder, t.EtherCATSlaveRetrieve, l.EtherCATSlave.Retrieve)
	t.EtherCATSlaveDispatch.BindHandler(bind.Write(l.binder, l.EtherCATSlave.Dispatch))
	t.EtherCATSlaveDelete.BindHandler(bind.Write(l.binder, l.EtherCATSlave.Delete))
	t.EtherCATSlaveReplace.BindHandler(l.EtherCATSlave.ReplaceHandler(l.binder))

	// LINK
	bind.Create(l.binder, t.LinkCreate, l.Link.Create, l.Link.Replay())
	bind.Retrieve(l.binder, t.LinkRetrieve, l.Link.Retrieve)
	bind.Retrieve(l.binder, t.LinkTrafficRetrieve, l.Link.RetrieveTraffic)
	t.LinkDispatch.BindHandler(bind.Write(l.binder, l.Link.Dispatch))
	t.LinkDelete.BindHandler(bind.Write(l.binder, l.Link.Delete))
	t.LinkBackupRetrieve.BindHandler(l.LinkBackup.Retrieve)
	t.LinkBackupDownload.BindHandler(l.LinkBackup.Download)
	t.LinkBackupDelete.BindHandler(l.LinkBackup.Delete)

	// REPLICATION
	bind.Create(
		l.binder,
		t.ReplicationPolicyCreate,
		l.ReplicationPolicy.Create,
		l.ReplicationPolicy.Replay(),
	)
	bind.Retrieve(l.binder, t.ReplicationPolicyRetrieve, l.ReplicationPolicy.Retrieve)
	t.ReplicationPolicyDelete.BindHandler(
		bind.Write(l.binder, l.ReplicationPolicy.Delete),
	)
	t.ReplicationPolicyDispatch.BindHandler(
		bind.Write(l.binder, l.ReplicationPolicy.Dispatch),
	)
	t.ReplicationTake.BindHandler(l.Replication.Take)
	bind.Retrieve(l.binder, t.ReplicationRuleRetrieve, l.Replication.Retrieve)
	t.ReplicationRuleDelete.BindHandler(bind.Write(l.binder, l.Replication.Delete))
	t.ReplicationRulePreview.BindHandler(l.Replication.Preview)
	t.ReplicationRulePreviewProjects.BindHandler(l.Replication.PreviewProjects)
	t.ReplicationRulePreviewPaths.BindHandler(l.Replication.PreviewPaths)
	bind.Retrieve(l.binder, t.ReplicationRuleApplied, l.Replication.Applied)
	bind.Retrieve(
		l.binder,
		t.ReplicationDestinationRetrieve,
		l.Replication.RetrieveDestinations,
	)
	t.ReplicationDestinationSet.BindHandler(
		bind.Write(l.binder, l.Replication.SetDestination),
	)
	t.ReplicationCopyAgain.BindHandler(l.Replication.CopyAgain)
	t.ReplicationReadBack.BindHandler(l.Replication.ReadBack)
	t.ReplicationStopReadBack.BindHandler(l.Replication.StopReadBack)

	// GIT REMOTE
	bind.Create(l.binder, t.GitRemoteCreate, l.GitRemote.Create, l.GitRemote.Replay())
	bind.Retrieve(l.binder, t.GitRemoteRetrieve, l.GitRemote.Retrieve)
	t.GitRemoteDispatch.BindHandler(bind.Write(l.binder, l.GitRemote.Dispatch))
	t.GitRemoteDelete.BindHandler(bind.Write(l.binder, l.GitRemote.Delete))

	// GIT UNIT
	bind.RetrieveHandler(
		l.binder,
		t.GitUnitRetrieve,
		l.GitUnit.RetrieveHandler(l.binder),
	)
	t.GitPush.BindHandler(l.GitUnit.PushHandler(l.binder))

	// SIFT ENVIRONMENT
	bind.Create(
		l.binder,
		t.SiftEnvironmentCreate,
		l.SiftEnvironment.Create,
		l.SiftEnvironment.Replay(),
	)
	bind.Retrieve(l.binder, t.SiftEnvironmentRetrieve, l.SiftEnvironment.Retrieve)
	t.SiftEnvironmentDispatch.BindHandler(
		bind.Write(l.binder, l.SiftEnvironment.Dispatch),
	)
	t.SiftEnvironmentDelete.BindHandler(
		bind.Write(l.binder, l.SiftEnvironment.Delete),
	)

	// TCP SERVER
	bind.Create(l.binder, t.TCPServerCreate, l.TCPServer.Create, l.TCPServer.Replay())
	bind.Retrieve(l.binder, t.TCPServerRetrieve, l.TCPServer.Retrieve)
	t.TCPServerDispatch.BindHandler(bind.Write(l.binder, l.TCPServer.Dispatch))
	t.TCPServerDelete.BindHandler(bind.Write(l.binder, l.TCPServer.Delete))

	// UDP SOCKET
	bind.Create(l.binder, t.UDPSocketCreate, l.UDPSocket.Create, l.UDPSocket.Replay())
	bind.Retrieve(l.binder, t.UDPSocketRetrieve, l.UDPSocket.Retrieve)
	t.UDPSocketDispatch.BindHandler(bind.Write(l.binder, l.UDPSocket.Dispatch))
	t.UDPSocketDelete.BindHandler(bind.Write(l.binder, l.UDPSocket.Delete))

	// SERIAL PORT
	bind.Create(
		l.binder,
		t.SerialPortCreate,
		l.SerialPort.Create,
		l.SerialPort.Replay(),
	)
	bind.Retrieve(l.binder, t.SerialPortRetrieve, l.SerialPort.Retrieve)
	t.SerialPortDispatch.BindHandler(bind.Write(l.binder, l.SerialPort.Dispatch))
	t.SerialPortDelete.BindHandler(bind.Write(l.binder, l.SerialPort.Delete))

	// CAN BUS
	t.CANBusCreate.BindHandler(bind.Write(l.binder, l.CANBus.Create))
	bind.Retrieve(l.binder, t.CANBusRetrieve, l.CANBus.Retrieve)
	t.CANBusDispatch.BindHandler(bind.Write(l.binder, l.CANBus.Dispatch))
	t.CANBusDelete.BindHandler(bind.Write(l.binder, l.CANBus.Delete))

	// WEBSOCKET SERVER
	bind.Create(
		l.binder,
		t.WebSocketServerCreate,
		l.WebSocketServer.Create,
		l.WebSocketServer.Replay(),
	)
	bind.Retrieve(l.binder, t.WebSocketServerRetrieve, l.WebSocketServer.Retrieve)
	t.WebSocketServerDispatch.BindHandler(
		bind.Write(l.binder, l.WebSocketServer.Dispatch),
	)
	t.WebSocketServerDelete.BindHandler(bind.Write(l.binder, l.WebSocketServer.Delete))

	// RTSP CAMERA
	bind.Create(
		l.binder,
		t.RTSPCameraCreate,
		l.RTSPCamera.Create,
		l.RTSPCamera.Replay(),
	)
	bind.Retrieve(l.binder, t.RTSPCameraRetrieve, l.RTSPCamera.Retrieve)
	t.RTSPCameraDispatch.BindHandler(bind.Write(l.binder, l.RTSPCamera.Dispatch))
	t.RTSPCameraDelete.BindHandler(bind.Write(l.binder, l.RTSPCamera.Delete))

	// ACCESS
	t.AccessCreatePolicy.BindHandler(bind.Write(l.binder, l.Policy.Create))
	t.AccessDeletePolicy.BindHandler(bind.Write(l.binder, l.Policy.Delete))
	bind.Retrieve(l.binder, t.AccessRetrievePolicy, l.Policy.Retrieve)
	bind.Create(l.binder, t.AccessCreateRole, l.Role.Create, l.Role.Replay())
	t.AccessDeleteRole.BindHandler(bind.Write(l.binder, l.Role.Delete))
	bind.Retrieve(l.binder, t.AccessRetrieveRole, l.Role.Retrieve)

	// STATUS
	t.StatusSet.BindHandler(bind.Write(l.binder, l.Status.Set))
	bind.Retrieve(l.binder, t.StatusRetrieve, l.Status.Retrieve)
	t.StatusDelete.BindHandler(bind.Write(l.binder, l.Status.Delete))
	t.StatusDispatch.BindHandler(bind.Write(l.binder, l.Status.Dispatch))
	t.StatusSetByKeyOrName.BindHandler(
		bind.WriteRights(l.binder, l.Status.SetByKeyOrName),
	)

	// VIEW
	bind.Create(l.binder, t.ViewCreate, l.View.Create, l.View.Replay())
	bind.Retrieve(l.binder, t.ViewRetrieve, l.View.Retrieve)
	t.ViewDelete.BindHandler(bind.Write(l.binder, l.View.Delete))
	t.ViewDispatch.BindHandler(bind.Write(l.binder, l.View.Dispatch))

	// SECRET
	bind.Create(l.binder, t.SecretCreate, l.Secret.Create, l.Secret.Replay())
	bind.Retrieve(l.binder, t.SecretRetrieve, l.Secret.Retrieve)
	t.SecretDelete.BindHandler(bind.Write(l.binder, l.Secret.Delete))
	t.SecretDispatch.BindHandler(bind.Write(l.binder, l.Secret.Dispatch))
	t.SecretGrantCreate.BindHandler(
		bind.WriteUnchecked(db, l.Secret.CreateGrant),
	)
	t.SecretResolve.BindHandler(l.Secret.Resolve)

	// CERTIFICATE
	bind.Create(
		l.binder,
		t.CertificateCreate,
		l.Certificate.Create,
		l.Certificate.Replay(),
	)
	bind.Retrieve(l.binder, t.CertificateRetrieve, l.Certificate.Retrieve)
	t.CertificateDelete.BindHandler(bind.Write(l.binder, l.Certificate.Delete))
	t.CertificateDispatch.BindHandler(bind.Write(l.binder, l.Certificate.Dispatch))
	t.CertificateRefresh.BindHandler(
		bind.WriteUnchecked(db, l.Certificate.Refresh),
	)

	// ARC
	bind.Create(l.binder, t.ArcCreate, l.Arc.Create, l.Arc.Replay())
	t.ArcDelete.BindHandler(
		bind.WritePrepared(l.binder, l.Arc.PrepareDelete, l.Arc.Delete),
	)
	t.ArcRetrieve.BindHandler(l.Arc.Compiled(bind.Read(l.binder, l.Arc.Retrieve)))
	t.ArcCalculations.BindHandler(
		l.Arc.Calculations(bind.Read(l.binder, l.Arc.CheckCalculations)),
	)
	t.ArcDispatch.BindHandler(bind.Write(l.binder, l.Arc.Dispatch))
	t.ArcUpdateTask.BindHandler(
		bind.WritePrepared(l.binder, l.Arc.PrepareUpdateTask, l.Arc.UpdateTask),
	)
	t.ArcUnitChanges.BindHandler(l.Arc.UnitChanges)
	bind.Retrieve(l.binder, t.ArcRetrieveFolder, l.Arc.RetrieveFolders)
	t.ArcCreateFolder.BindHandler(bind.Write(l.binder, l.Arc.CreateFolder))
	t.ArcDispatchFolder.BindHandler(bind.Write(l.binder, l.Arc.DispatchFolder))
	t.ArcDeleteFolder.BindHandler(bind.Write(l.binder, l.Arc.DeleteFolder))
	t.ArcLSP.BindHandler(l.Arc.LSP)

	// IMPORT/EXPORT
	t.ImExImport.BindHandler(bind.WriteRights(l.binder, l.ImEx.Import))
	bind.Retrieve(l.binder, t.ImExExport, l.ImEx.Export)
	// Only the Core that owns a route knows whether it takes a key, so a call that a
	// link passes on keeps its key.
	keyless := t
	keyless.LinkPass = nil
	l.binder.RejectKeys(keyless.all()...)
}

// all returns every server of t.
func (t Transport) all() []freighter.Transport {
	v := reflect.ValueOf(t)
	servers := make([]freighter.Transport, 0, v.NumField())
	for _, field := range v.Fields() {
		if s, ok := reflect.TypeAssert[freighter.Transport](field); ok && s != nil {
			servers = append(servers, s)
		}
	}
	return servers
}

// NewLayer instantiates the server API layer using the provided Configs. This should
// only be called once.
func NewLayer(cfgs ...LayerConfig) (*Layer, error) {
	cfg, err := xconfig.New(LayerConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	l := &Layer{config: cfg}
	redirects, err := cfg.Service.SecretRedirects(cfg.Distribution.DB)
	if err != nil {
		return nil, err
	}
	if l.binder, err = bind.NewService(bind.ServiceConfig{
		IdempotencySecret: cfg.Service.IdempotencySecret,
		DB:                cfg.Distribution.DB,
		RBAC:              cfg.Service.RBAC,
		Held:              auth.HeldTables(),
		Credentials:       auth.CredentialTables(),
		Owned:             append(panel.OwnedTables(), certificate.OwnedTables()...),
		OwnedPlaces:       panel.OwnedPlaces(),
		Carriers:          project.Carriers(),
		Mirrors: slices.Concat(
			svcchannel.MirrorTables(),
			git.MirrorTables(),
			auth.MirrorTables(),
			replication.MirrorTables(),
		),
		Compound:  calculation.CompoundTables(),
		Vouched:   secret.Vouched(cfg.Service.Certificate),
		Redirects: redirects,
		Holders:   cfg.Service.TaskHolders,
	}); err != nil {
		return nil, err
	}
	if l.Auth, err = auth.NewService(auth.ServiceConfig{
		Auth:   cfg.Service.Auth,
		OIDC:   cfg.Service.OIDC,
		APIKey: cfg.Service.APIKey,
	}); err != nil {
		return nil, err
	}
	passwordThrottle, err := throttle.New()
	if err != nil {
		return nil, err
	}
	if l.Session, err = session.NewService(session.ServiceConfig{
		DB:       cfg.Distribution.DB,
		Auth:     cfg.Service.Auth,
		Password: cfg.Service.Password,
		User:     cfg.Service.User,
		Throttle: passwordThrottle,
	}); err != nil {
		return nil, err
	}
	if l.APIKey, err = apikey.NewService(apikey.ServiceConfig{
		Auth:   cfg.Service.Auth,
		APIKey: cfg.Service.APIKey,
		Seal:   cfg.Service.IdempotencySeal,
	}); err != nil {
		return nil, err
	}
	if l.Password, err = password.NewService(password.ServiceConfig{
		DB:           cfg.Distribution.DB,
		Auth:         cfg.Service.Auth,
		Password:     cfg.Service.Password,
		User:         cfg.Service.User,
		RBAC:         cfg.Service.RBAC,
		Throttle:     passwordThrottle,
		RootUsername: cfg.RootUsername,
	}); err != nil {
		return nil, err
	}
	if l.Avatar, err = avatar.NewService(avatar.ServiceConfig{
		DB:     cfg.Distribution.DB,
		Avatar: cfg.Service.Avatar,
		RBAC:   cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.OIDC, err = oidc.NewService(oidc.ServiceConfig{
		Auth:         cfg.Service.Auth,
		OIDC:         cfg.Service.OIDC,
		Invite:       cfg.Service.Invite,
		Session:      l.Session,
		Password:     cfg.Service.Password,
		RootUsername: cfg.RootUsername,
	}); err != nil {
		return nil, err
	}
	if l.User, err = user.NewService(user.ServiceConfig{
		DB:   cfg.Distribution.DB,
		RBAC: cfg.Service.RBAC,
		User: cfg.Service.User,
		Auth: cfg.Service.Auth,
	}); err != nil {
		return nil, err
	}
	if l.Policy, err = policy.NewService(policy.ServiceConfig{
		RBAC: cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.Role, err = role.NewService(role.ServiceConfig{
		RBAC: cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.namer, err = channel.NewNamer(channel.NamerConfig{
		Instrumentation: cfg.Instrumentation,
		DB:              cfg.Distribution.DB,
		Channel:         cfg.Service.Channel,
		RBAC:            cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.Framer, err = framer.NewService(framer.ServiceConfig{
		Instrumentation: cfg.Instrumentation,
		DB:              cfg.Distribution.DB,
		Framer:          cfg.Service.Framer,
		Channel:         cfg.Service.Channel,
		Calculation:     cfg.Service.Calculation,
		RBAC:            cfg.Service.RBAC,
		Records:         cfg.Service.Signals.Records(),
		Errors:          cfg.Errors,
		User:            cfg.Service.User,
		APIKey:          cfg.Service.APIKey,
		Password:        cfg.Service.Password,
		Rack:            cfg.Service.Rack,
		Namer:           l.namer,
		Task:            cfg.Service.Task,
		Activity:        cfg.Service.Activity,
		Ranger:          cfg.Service.Ranger,
	}); err != nil {
		return nil, err
	}
	if l.Channel, err = channel.NewService(channel.ServiceConfig{
		DB:          cfg.Distribution.DB,
		RBAC:        cfg.Service.RBAC,
		Channel:     cfg.Service.Channel,
		Calculation: cfg.Service.Calculation,
		Holders:     cfg.Service.TaskHolders,
		TaskPoints:  cfg.Service.TaskPoints,
		Impact:      cfg.Service.Impact,
		Tree:        cfg.Service.Tree,
	}); err != nil {
		return nil, err
	}
	if l.Impact, err = apiimpact.NewService(apiimpact.ServiceConfig{
		RBAC:     cfg.Service.RBAC,
		Impact:   cfg.Service.Impact,
		Tree:     cfg.Service.Tree,
		Channel:  cfg.Service.Channel,
		Resource: cfg.Service.Resource,
		ImEx:     cfg.Service.ImEx,
	}); err != nil {
		return nil, err
	}
	if l.Control, err = control.NewService(control.ServiceConfig{
		Control: cfg.Service.Control,
	}); err != nil {
		return nil, err
	}
	if l.Connectivity, err = connectivity.NewService(connectivity.ServiceConfig{
		DB:              cfg.Distribution.DB,
		Identity:        cfg.Distribution.Identity,
		Core:            cfg.Service.Core,
		License:         cfg.Service.License,
		Replayable:      l.binder.Replayable,
		Large:           func() []bind.LargeRoute { return l.large },
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	if l.Core, err = core.NewService(core.ServiceConfig{
		Instrumentation: cfg.Child("core"),
		DB:              cfg.Distribution.DB,
		Core:            cfg.Service.Core,
		RBAC:            cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.License, err = license.NewService(license.ServiceConfig{
		DB:      cfg.Distribution.DB,
		RBAC:    cfg.Service.RBAC,
		License: cfg.Service.License,
	}); err != nil {
		return nil, err
	}
	if l.Installation, err = installation.NewService(installation.ServiceConfig{
		Instrumentation: cfg.Child("installation"),
		DB:              cfg.Distribution.DB,
		RBAC:            cfg.Service.RBAC,
		Installation:    cfg.Installation,
	}); err != nil {
		return nil, err
	}
	if l.Metrics, err = metrics.NewService(metrics.ServiceConfig{
		Metrics: cfg.Service.Metrics,
	}); err != nil {
		return nil, err
	}
	if l.Resource, err = apiresource.NewService(apiresource.ServiceConfig{
		Resource: cfg.Service.Resource,
	}); err != nil {
		return nil, err
	}
	if l.Range, err = ranger.NewService(ranger.ServiceConfig{
		DB:            cfg.Distribution.DB,
		Ranger:        cfg.Service.Ranger,
		Configuration: cfg.Service.RangeConfiguration,
		RBAC:          cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.RangeMetadata, err = metadata.NewService(metadata.ServiceConfig{
		Metadata: cfg.Service.RangeMetadata,
	}); err != nil {
		return nil, err
	}
	if l.Group, err = group.NewService(group.ServiceConfig{
		DB:    cfg.Distribution.DB,
		RBAC:  cfg.Service.RBAC,
		Group: cfg.Service.Group,
		Tree:  cfg.Service.Tree,
	}); err != nil {
		return nil, err
	}
	if l.Project, err = project.NewService(project.ServiceConfig{
		Project: cfg.Service.Project,
		Bundle:  cfg.Service.Bundle,
		DB:      cfg.Distribution.DB,
		RBAC:    cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.Schematic, err = schematic.NewService(schematic.ServiceConfig{
		Schematic: cfg.Service.Schematic,
	}); err != nil {
		return nil, err
	}
	if l.Symbol, err = symbol.NewService(symbol.ServiceConfig{
		Symbol: cfg.Service.Schematic.Symbol,
	}); err != nil {
		return nil, err
	}
	if l.LinePlot, err = lineplot.NewService(lineplot.ServiceConfig{
		LinePlot: cfg.Service.LinePlot,
	}); err != nil {
		return nil, err
	}
	if l.ICD, err = icd.NewService(icd.ServiceConfig{
		ICD:    cfg.Service.ICD,
		Errors: cfg.Errors,
	}); err != nil {
		return nil, err
	}
	if l.Panel, err = panel.NewService(panel.ServiceConfig{
		Panel: cfg.Service.Panel,
	}); err != nil {
		return nil, err
	}
	if l.Label, err = label.NewService(label.ServiceConfig{
		Label: cfg.Service.Label,
	}); err != nil {
		return nil, err
	}
	if l.Color, err = color.NewService(color.ServiceConfig{
		Color: cfg.Service.Color,
	}); err != nil {
		return nil, err
	}
	if l.Retention, err = retention.NewService(retention.ServiceConfig{
		Retention: cfg.Service.Retention,
		Runtime:   cfg.Service.RetentionRuntime,
		DB:        cfg.Distribution.DB,
		RBAC:      cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.Enumeration, err = enumeration.NewService(enumeration.ServiceConfig{
		Enumeration: cfg.Service.Enumeration,
	}); err != nil {
		return nil, err
	}
	if l.Scale, err = scale.NewService(scale.ServiceConfig{
		Scale: cfg.Service.Scale,
	}); err != nil {
		return nil, err
	}
	if l.Text, err = text.NewService(text.ServiceConfig{
		Text: cfg.Service.Text,
	}); err != nil {
		return nil, err
	}
	if l.Calculation, err = calculation.NewService(calculation.ServiceConfig{
		Calculation: cfg.Service.Calculation,
		Status:      cfg.Service.Status,
		RBAC:        cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.Rack, err = rack.NewService(rack.ServiceConfig{
		Rack:   cfg.Service.Rack,
		Update: cfg.Service.RackUpdate,
		Task:   cfg.Service.Task,
		Status: cfg.Service.Status,
		RBAC:   cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.Task, err = task.NewService(task.ServiceConfig{
		DB:        cfg.Distribution.DB,
		Task:      cfg.Service.Task,
		Status:    cfg.Service.Status,
		RBAC:      cfg.Service.RBAC,
		Stopper:   cfg.Service.TaskStopper,
		Provision: cfg.Service.TaskProvision,
		Move:      cfg.Service.TaskMove,
	}); err != nil {
		return nil, err
	}
	if l.LabJackDevice, err = labjackdevice.NewService(labjackdevice.ServiceConfig{
		LabJack: cfg.Service.LabJack,
		Status:  cfg.Service.Status,
		Move:    cfg.Service.TaskMove,
	}); err != nil {
		return nil, err
	}
	if l.EtherCATMaster, err = ethercatmaster.NewService(ethercatmaster.ServiceConfig{
		Master: cfg.Service.EtherCAT.Masters,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.EtherCATSlave, err = ethercatslave.NewService(ethercatslave.ServiceConfig{
		EtherCAT: cfg.Service.EtherCAT,
		Task:     cfg.Service.Task,
		Status:   cfg.Service.Status,
		Stopper:  cfg.Service.TaskStopper,
	}); err != nil {
		return nil, err
	}
	if l.TCPServer, err = tcpserver.NewService(tcpserver.ServiceConfig{
		Server: cfg.Service.TCP.Servers,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.UDPSocket, err = udpsocket.NewService(udpsocket.ServiceConfig{
		Socket: cfg.Service.UDP.Sockets,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.SerialPort, err = serialport.NewService(serialport.ServiceConfig{
		Port:   cfg.Service.Serial.Ports,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.CANBus, err = canbus.NewService(canbus.ServiceConfig{
		Bus:    cfg.Service.CAN.Buses,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.WebSocketServer, err = websocketserver.NewService(
		websocketserver.ServiceConfig{
			Server: cfg.Service.WebSocket.Servers,
			Status: cfg.Service.Status,
		},
	); err != nil {
		return nil, err
	}
	if l.RTSPCamera, err = rtspcamera.NewService(rtspcamera.ServiceConfig{
		Camera: cfg.Service.RTSP.Cameras,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.NIChassis, err = nichassis.NewService(nichassis.ServiceConfig{
		Chassis: cfg.Service.NI.Chassis,
		Status:  cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.MQTTBroker, err = mqttbroker.NewService(mqttbroker.ServiceConfig{
		Broker: cfg.Service.MQTT.Brokers,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.KafkaCluster, err = kafkacluster.NewService(kafkacluster.ServiceConfig{
		Cluster: cfg.Service.Kafka.Clusters,
		Status:  cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.NIDevice, err = nidevice.NewService(nidevice.ServiceConfig{
		NI:     cfg.Service.NI,
		Status: cfg.Service.Status,
		Move:   cfg.Service.TaskMove,
	}); err != nil {
		return nil, err
	}
	if l.OPCUAServer, err = server.NewService(server.ServiceConfig{
		Server: cfg.Service.OPCUA.Servers,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.HTTPServer, err = httpserver.NewService(httpserver.ServiceConfig{
		Server: cfg.Service.HTTP.Servers,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.Link, err = link.NewService(link.ServiceConfig{
		DB:     cfg.Distribution.DB,
		Access: cfg.Service.RBAC,
		Link:   cfg.Service.Link,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.LinkBackup, err = linkbackup.NewService(linkbackup.ServiceConfig{
		Instrumentation: cfg.Child("link_backup"),
		DB:              cfg.Distribution.DB,
		Backup:          cfg.Service.LinkBackup,
		RBAC:            cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.Replication, err = replication.NewService(replication.ServiceConfig{
		Replication: cfg.Service.Replication,
		Runtime:     cfg.Service.ReplicationRuntime,
		ClusterKey:  cfg.Distribution.Identity.Key,
		Link:        cfg.Service.Link,
		Status:      cfg.Service.Status,
		DB:          cfg.Distribution.DB,
		RBAC:        cfg.Service.RBAC,
	}); err != nil {
		return nil, err
	}
	if l.ReplicationPolicy, err = replicationpolicy.NewService(
		replicationpolicy.ServiceConfig{
			Policy: cfg.Service.ReplicationPolicy,
			RBAC:   cfg.Service.RBAC,
		},
	); err != nil {
		return nil, err
	}
	if l.GitRemote, err = remote.NewService(remote.ServiceConfig{
		Remote: cfg.Service.GitRemote,
	}); err != nil {
		return nil, err
	}
	if l.GitUnit, err = unit.NewService(unit.ServiceConfig{
		Unit:   cfg.Service.GitUnit,
		Remote: cfg.Service.GitRemote,
	}); err != nil {
		return nil, err
	}
	if l.SiftEnvironment, err = environment.NewService(environment.ServiceConfig{
		Environment: cfg.Service.Sift.Environments,
		Status:      cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.LogixController, err = logixcontroller.NewService(
		logixcontroller.ServiceConfig{
			Controller: cfg.Service.Logix.Controllers,
			Status:     cfg.Service.Status,
		},
	); err != nil {
		return nil, err
	}
	if l.ModbusServer, err = modbusserver.NewService(modbusserver.ServiceConfig{
		Server: cfg.Service.Modbus.Servers,
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.Log, err = log.NewService(log.ServiceConfig{
		Log: cfg.Service.Log,
	}); err != nil {
		return nil, err
	}
	if l.Video, err = video.NewService(video.ServiceConfig{
		Video: cfg.Service.Video,
	}); err != nil {
		return nil, err
	}
	if l.Table, err = table.NewService(table.ServiceConfig{
		Table: cfg.Service.Table,
	}); err != nil {
		return nil, err
	}
	if l.Status, err = status.NewService(status.ServiceConfig{
		Status: cfg.Service.Status,
	}); err != nil {
		return nil, err
	}
	if l.Arc, err = arc.NewService(arc.ServiceConfig{
		DB:              cfg.Distribution.DB,
		Instrumentation: cfg.Instrumentation,
		Arc:             cfg.Service.Arc,
		Status:          cfg.Service.Status,
		Channel:         cfg.Service.Channel,
		Calculation:     cfg.Service.Calculation,
		RBAC:            cfg.Service.RBAC,
		DispatchChannel: bind.WritePrepared(
			l.binder,
			l.Channel.PrepareDispatch,
			l.Channel.DispatchPrepared,
		),
		Stopper: cfg.Service.TaskStopper,
	}); err != nil {
		return nil, err
	}
	if l.View, err = view.NewService(view.ServiceConfig{
		View: cfg.Service.View,
	}); err != nil {
		return nil, err
	}
	if l.Secret, err = secret.NewService(secret.ServiceConfig{
		Holders:     cfg.Service.TaskHolders,
		Secret:      cfg.Service.Secret,
		RBAC:        cfg.Service.RBAC,
		Task:        cfg.Service.Task,
		Rack:        cfg.Service.Rack,
		Certificate: cfg.Service.Certificate,
		DB:          cfg.Distribution.DB,
	}); err != nil {
		return nil, err
	}
	if l.Certificate, err = certificate.NewService(certificate.ServiceConfig{
		Certificate: cfg.Service.Certificate,
	}); err != nil {
		return nil, err
	}
	if l.ImEx, err = imex.NewService(imex.ServiceConfig{
		ImEx:    cfg.Service.ImEx,
		Channel: cfg.Service.Channel,
	}); err != nil {
		return nil, err
	}
	l.Batch = batch.NewService(l.batchRoutes())
	return l, nil
}
