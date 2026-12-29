// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "google/protobuf/empty.pb.h"

#include "client/cpp/connection/checked.h"
#include "client/cpp/transport.h"
#include "freighter/cpp/grpc/grpc.h"

#include "core/pkg/transport/grpc/arc/arc.grpc.pb.h"
#include "core/pkg/transport/grpc/arc/arc.pb.h"
#include "core/pkg/transport/grpc/auth/auth.grpc.pb.h"
#include "core/pkg/transport/grpc/auth/auth.pb.h"
#include "core/pkg/transport/grpc/can/bus/bus.grpc.pb.h"
#include "core/pkg/transport/grpc/certificate/certificate.grpc.pb.h"
#include "core/pkg/transport/grpc/certificate/certificate.pb.h"
#include "core/pkg/transport/grpc/channel/channel.grpc.pb.h"
#include "core/pkg/transport/grpc/channel/channel.pb.h"
#include "core/pkg/transport/grpc/connectivity/connectivity.grpc.pb.h"
#include "core/pkg/transport/grpc/connectivity/connectivity.pb.h"
#include "core/pkg/transport/grpc/control/control.grpc.pb.h"
#include "core/pkg/transport/grpc/control/control.pb.h"
#include "core/pkg/transport/grpc/enumeration/enumeration.grpc.pb.h"
#include "core/pkg/transport/grpc/ethercat/master/master.grpc.pb.h"
#include "core/pkg/transport/grpc/ethercat/master/master.pb.h"
#include "core/pkg/transport/grpc/ethercat/slave/slave.grpc.pb.h"
#include "core/pkg/transport/grpc/ethercat/slave/slave.pb.h"
#include "core/pkg/transport/grpc/framer/framer.grpc.pb.h"
#include "core/pkg/transport/grpc/framer/framer.pb.h"
#include "core/pkg/transport/grpc/http/server/server.grpc.pb.h"
#include "core/pkg/transport/grpc/icd/icd.grpc.pb.h"
#include "core/pkg/transport/grpc/icd/icd.pb.h"
#include "core/pkg/transport/grpc/labjack/device/device.grpc.pb.h"
#include "core/pkg/transport/grpc/labjack/device/device.pb.h"
#include "core/pkg/transport/grpc/logix/controller/controller.grpc.pb.h"
#include "core/pkg/transport/grpc/modbus/server/server.grpc.pb.h"
#include "core/pkg/transport/grpc/ni/chassis/chassis.grpc.pb.h"
#include "core/pkg/transport/grpc/ni/chassis/chassis.pb.h"
#include "core/pkg/transport/grpc/ni/device/device.grpc.pb.h"
#include "core/pkg/transport/grpc/ni/device/device.pb.h"
#include "core/pkg/transport/grpc/opcua/server/server.grpc.pb.h"
#include "core/pkg/transport/grpc/rack/rack.grpc.pb.h"
#include "core/pkg/transport/grpc/rack/rack.pb.h"
#include "core/pkg/transport/grpc/ranger/ranger.grpc.pb.h"
#include "core/pkg/transport/grpc/ranger/ranger.pb.h"
#include "core/pkg/transport/grpc/scale/scale.grpc.pb.h"
#include "core/pkg/transport/grpc/secret/secret.grpc.pb.h"
#include "core/pkg/transport/grpc/secret/secret.pb.h"
#include "core/pkg/transport/grpc/serial/port/port.grpc.pb.h"
#include "core/pkg/transport/grpc/status/status.grpc.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"
#include "core/pkg/transport/grpc/task/task.grpc.pb.h"
#include "core/pkg/transport/grpc/task/task.pb.h"
#include "core/pkg/transport/grpc/tcp/server/server.grpc.pb.h"
#include "core/pkg/transport/grpc/udp/socket/socket.grpc.pb.h"
#include "core/pkg/transport/grpc/websocket/server/server.grpc.pb.h"

namespace synnax::details {
namespace {
template<typename RQ, typename RS, typename Service>
std::unique_ptr<freighter::UnaryClient<RQ, RS>> unary(
    const std::shared_ptr<freighter::grpc::Pool> &pool,
    const x::url::URL &target,
    const std::shared_ptr<connection::Versions> &versions
) {
    return std::make_unique<connection::Checked<RQ, RS>>(
        std::make_unique<freighter::grpc::UnaryClient<RQ, RS, Service>>(pool, target),
        versions
    );
}
}

Transport::Transport(
    const uint16_t port,
    const std::string &ip,
    const std::shared_ptr<freighter::grpc::Pool> &pool,
    const std::shared_ptr<connection::Versions> &versions
) {
    const auto base_target = x::url::URL(ip, port, "");
    this->auth_session_create = unary<
        grpc::auth::SessionCreateRequest,
        grpc::auth::SessionCreateResponse,
        grpc::auth::AuthSessionCreateService>(pool, base_target, versions);
    this->auth_session_delete = unary<
        grpc::auth::SessionDeleteRequest,
        google::protobuf::Empty,
        grpc::auth::AuthSessionDeleteService>(pool, base_target, versions);
    this->auth_sessions_delete = unary<
        grpc::auth::SessionDeleteRequest,
        google::protobuf::Empty,
        grpc::auth::AuthSessionDeleteService>(pool, base_target, versions);
    this->auth_api_key_create = unary<
        grpc::auth::APIKeyCreateRequest,
        grpc::auth::APIKeyCreateResponse,
        grpc::auth::AuthAPIKeyCreateService>(pool, base_target, versions);
    this->auth_api_key_retrieve = unary<
        grpc::auth::APIKeyRetrieveRequest,
        grpc::auth::APIKeyRetrieveResponse,
        grpc::auth::AuthAPIKeyRetrieveService>(pool, base_target, versions);
    this->auth_api_key_delete = unary<
        grpc::auth::APIKeyDeleteRequest,
        google::protobuf::Empty,
        grpc::auth::AuthAPIKeyDeleteService>(pool, base_target, versions);
    this->auth_api_key_rotate = unary<
        grpc::auth::APIKeyRotateRequest,
        grpc::auth::APIKeyCreateResponse,
        grpc::auth::AuthAPIKeyRotateService>(pool, base_target, versions);
    this->frame_stream = std::make_unique<freighter::grpc::StreamClient<
        grpc::framer::StreamerRequest,
        grpc::framer::StreamerResponse,
        grpc::framer::FrameStreamerService>>(pool, base_target);
    this->frame_write = std::make_unique<freighter::grpc::StreamClient<
        grpc::framer::WriterRequest,
        grpc::framer::WriterResponse,
        grpc::framer::FrameWriterService>>(pool, base_target);
    this->frame_iterate = std::make_unique<freighter::grpc::StreamClient<
        grpc::framer::IteratorRequest,
        grpc::framer::IteratorResponse,
        grpc::framer::FrameIteratorService>>(pool, base_target);
    this->chan_create = unary<
        grpc::channel::CreateRequest,
        grpc::channel::CreateResponse,
        grpc::channel::ChannelCreateService>(pool, base_target, versions);
    this->chan_retrieve = unary<
        grpc::channel::RetrieveRequest,
        ::api::channel::pb::RetrieveResponse,
        grpc::channel::ChannelRetrieveService>(pool, base_target, versions);
    this->range_retrieve = unary<
        grpc::ranger::RetrieveRequest,
        ::api::ranger::pb::RetrieveResponse,
        grpc::ranger::RangeRetrieveService>(pool, base_target, versions);
    this->range_create = unary<
        grpc::ranger::CreateRequest,
        grpc::ranger::CreateResponse,
        grpc::ranger::RangeCreateService>(pool, base_target, versions);
    this->range_dispatch = unary<
        grpc::ranger::DispatchRequest,
        google::protobuf::Empty,
        grpc::ranger::RangeDispatchService>(pool, base_target, versions);
    this->rack_create_client = unary<
        grpc::rack::CreateRequest,
        grpc::rack::CreateResponse,
        grpc::rack::RackCreateService>(pool, base_target, versions);
    this->rack_retrieve = unary<
        grpc::rack::RetrieveRequest,
        ::api::rack::pb::RetrieveResponse,
        grpc::rack::RackRetrieveService>(pool, base_target, versions);
    this->rack_delete = unary<
        grpc::rack::DeleteRequest,
        google::protobuf::Empty,
        grpc::rack::RackDeleteService>(pool, base_target, versions);
    this->rack_dispatch = unary<
        grpc::rack::DispatchRequest,
        google::protobuf::Empty,
        grpc::rack::RackDispatchService>(pool, base_target, versions);
    this->rack_write_log = unary<
        grpc::rack::WriteLogRequest,
        google::protobuf::Empty,
        grpc::rack::RackWriteLogService>(pool, base_target, versions);
    this->rack_check_update = unary<
        ::service::rack_update::pb::Check,
        ::service::rack_update::pb::Answer,
        grpc::rack::RackCheckUpdateService>(pool, base_target, versions);
    this->task_create = unary<
        grpc::task::CreateRequest,
        grpc::task::CreateResponse,
        grpc::task::TaskCreateService>(pool, base_target, versions);
    this->task_retrieve = unary<
        grpc::task::RetrieveRequest,
        ::api::task::pb::RetrieveResponse,
        grpc::task::TaskRetrieveService>(pool, base_target, versions);
    this->task_delete = unary<
        grpc::task::DeleteRequest,
        google::protobuf::Empty,
        grpc::task::TaskDeleteService>(pool, base_target, versions);
    this->task_dispatch = unary<
        grpc::task::DispatchRequest,
        google::protobuf::Empty,
        grpc::task::TaskDispatchService>(pool, base_target, versions);
    this->task_tare = unary<
        grpc::task::TareRequest,
        google::protobuf::Empty,
        grpc::task::TaskTareService>(pool, base_target, versions);
    this->labjack_device_create = unary<
        grpc::labjack_device::CreateRequest,
        grpc::labjack_device::CreateResponse,
        grpc::labjack_device::LabJackDeviceCreateService>(pool, base_target, versions);
    this->labjack_device_retrieve = unary<
        ::api::labjack_device::pb::RetrieveRequest,
        ::api::labjack_device::pb::RetrieveResponse,
        grpc::labjack_device::LabJackDeviceRetrieveService>(
        pool,
        base_target,
        versions
    );
    this->labjack_device_dispatch = unary<
        grpc::labjack_device::DispatchRequest,
        google::protobuf::Empty,
        grpc::labjack_device::LabJackDeviceDispatchService>(
        pool,
        base_target,
        versions
    );
    this->labjack_device_delete = unary<
        grpc::labjack_device::DeleteRequest,
        google::protobuf::Empty,
        grpc::labjack_device::LabJackDeviceDeleteService>(pool, base_target, versions);
    this->ni_device_create = unary<
        grpc::ni_device::CreateRequest,
        grpc::ni_device::CreateResponse,
        grpc::ni_device::NIDeviceCreateService>(pool, base_target, versions);
    this->ni_device_retrieve = unary<
        ::api::ni_device::pb::RetrieveRequest,
        ::api::ni_device::pb::RetrieveResponse,
        grpc::ni_device::NIDeviceRetrieveService>(pool, base_target, versions);
    this->ni_device_dispatch = unary<
        grpc::ni_device::DispatchRequest,
        google::protobuf::Empty,
        grpc::ni_device::NIDeviceDispatchService>(pool, base_target, versions);
    this->ni_device_delete = unary<
        grpc::ni_device::DeleteRequest,
        google::protobuf::Empty,
        grpc::ni_device::NIDeviceDeleteService>(pool, base_target, versions);
    this->ni_chassis_create = unary<
        grpc::ni_chassis::CreateRequest,
        grpc::ni_chassis::CreateResponse,
        grpc::ni_chassis::NIChassisCreateService>(pool, base_target, versions);
    this->ni_chassis_retrieve = unary<
        ::api::ni_chassis::pb::RetrieveRequest,
        ::api::ni_chassis::pb::RetrieveResponse,
        grpc::ni_chassis::NIChassisRetrieveService>(pool, base_target, versions);
    this->ni_chassis_dispatch = unary<
        grpc::ni_chassis::DispatchRequest,
        google::protobuf::Empty,
        grpc::ni_chassis::NIChassisDispatchService>(pool, base_target, versions);
    this->ni_chassis_delete = unary<
        grpc::ni_chassis::DeleteRequest,
        google::protobuf::Empty,
        grpc::ni_chassis::NIChassisDeleteService>(pool, base_target, versions);
    this->ethercat_master_create = unary<
        grpc::ethercat_master::CreateRequest,
        grpc::ethercat_master::CreateResponse,
        grpc::ethercat_master::EtherCATMasterCreateService>(
        pool,
        base_target,
        versions
    );
    this->ethercat_master_retrieve = unary<
        ::api::ethercat_master::pb::RetrieveRequest,
        ::api::ethercat_master::pb::RetrieveResponse,
        grpc::ethercat_master::EtherCATMasterRetrieveService>(
        pool,
        base_target,
        versions
    );
    this->ethercat_master_dispatch = unary<
        grpc::ethercat_master::DispatchRequest,
        google::protobuf::Empty,
        grpc::ethercat_master::EtherCATMasterDispatchService>(
        pool,
        base_target,
        versions
    );
    this->ethercat_master_delete = unary<
        grpc::ethercat_master::DeleteRequest,
        google::protobuf::Empty,
        grpc::ethercat_master::EtherCATMasterDeleteService>(
        pool,
        base_target,
        versions
    );
    this->ethercat_slave_create = unary<
        grpc::ethercat_slave::CreateRequest,
        grpc::ethercat_slave::CreateResponse,
        grpc::ethercat_slave::EtherCATSlaveCreateService>(pool, base_target, versions);
    this->ethercat_slave_retrieve = unary<
        ::api::ethercat_slave::pb::RetrieveRequest,
        ::api::ethercat_slave::pb::RetrieveResponse,
        grpc::ethercat_slave::EtherCATSlaveRetrieveService>(
        pool,
        base_target,
        versions
    );
    this->ethercat_slave_dispatch = unary<
        grpc::ethercat_slave::DispatchRequest,
        google::protobuf::Empty,
        grpc::ethercat_slave::EtherCATSlaveDispatchService>(
        pool,
        base_target,
        versions
    );
    this->ethercat_slave_delete = unary<
        grpc::ethercat_slave::DeleteRequest,
        google::protobuf::Empty,
        grpc::ethercat_slave::EtherCATSlaveDeleteService>(pool, base_target, versions);
    this->opcua_server_create = unary<
        grpc::opcua_server::CreateRequest,
        grpc::opcua_server::CreateResponse,
        grpc::opcua_server::OPCUAServerCreateService>(pool, base_target, versions);
    this->http_server_create = unary<
        grpc::http_server::CreateRequest,
        grpc::http_server::CreateResponse,
        grpc::http_server::HTTPServerCreateService>(pool, base_target, versions);
    this->http_server_retrieve = unary<
        ::api::http_server::pb::RetrieveRequest,
        ::api::http_server::pb::RetrieveResponse,
        grpc::http_server::HTTPServerRetrieveService>(pool, base_target, versions);
    this->opcua_server_retrieve = unary<
        ::api::opcua_server::pb::RetrieveRequest,
        ::api::opcua_server::pb::RetrieveResponse,
        grpc::opcua_server::OPCUAServerRetrieveService>(pool, base_target, versions);
    this->opcua_server_dispatch = unary<
        grpc::opcua_server::DispatchRequest,
        grpc::opcua_server::DispatchResponse,
        grpc::opcua_server::OPCUAServerDispatchService>(pool, base_target, versions);
    this->opcua_server_delete = unary<
        grpc::opcua_server::DeleteRequest,
        google::protobuf::Empty,
        grpc::opcua_server::OPCUAServerDeleteService>(pool, base_target, versions);
    this->logix_controller_create = unary<
        grpc::logix_controller::CreateRequest,
        grpc::logix_controller::CreateResponse,
        grpc::logix_controller::LogixControllerCreateService>(
        pool,
        base_target,
        versions
    );
    this->logix_controller_retrieve = unary<
        ::api::logix_controller::pb::RetrieveRequest,
        ::api::logix_controller::pb::RetrieveResponse,
        grpc::logix_controller::LogixControllerRetrieveService>(
        pool,
        base_target,
        versions
    );
    this->modbus_server_create = unary<
        grpc::modbus_server::CreateRequest,
        grpc::modbus_server::CreateResponse,
        grpc::modbus_server::ModbusServerCreateService>(pool, base_target, versions);
    this->modbus_server_retrieve = unary<
        ::api::modbus_server::pb::RetrieveRequest,
        ::api::modbus_server::pb::RetrieveResponse,
        grpc::modbus_server::ModbusServerRetrieveService>(pool, base_target, versions);
    this->tcp_server_create = unary<
        grpc::tcp_server::CreateRequest,
        grpc::tcp_server::CreateResponse,
        grpc::tcp_server::TCPServerCreateService>(pool, base_target, versions);
    this->tcp_server_retrieve = unary<
        ::api::tcp_server::pb::RetrieveRequest,
        ::api::tcp_server::pb::RetrieveResponse,
        grpc::tcp_server::TCPServerRetrieveService>(pool, base_target, versions);
    this->serial_port_create = unary<
        grpc::serial_port::CreateRequest,
        grpc::serial_port::CreateResponse,
        grpc::serial_port::SerialPortCreateService>(pool, base_target, versions);
    this->serial_port_retrieve = unary<
        ::api::serial_port::pb::RetrieveRequest,
        ::api::serial_port::pb::RetrieveResponse,
        grpc::serial_port::SerialPortRetrieveService>(pool, base_target, versions);
    this->can_bus_create = unary<
        grpc::can_bus::CreateRequest,
        grpc::can_bus::CreateResponse,
        grpc::can_bus::CANBusCreateService>(pool, base_target, versions);
    this->can_bus_retrieve = unary<
        ::api::can_bus::pb::RetrieveRequest,
        ::api::can_bus::pb::RetrieveResponse,
        grpc::can_bus::CANBusRetrieveService>(pool, base_target, versions);
    this->udp_socket_create = unary<
        grpc::udp_socket::CreateRequest,
        grpc::udp_socket::CreateResponse,
        grpc::udp_socket::UDPSocketCreateService>(pool, base_target, versions);
    this->udp_socket_retrieve = unary<
        ::api::udp_socket::pb::RetrieveRequest,
        ::api::udp_socket::pb::RetrieveResponse,
        grpc::udp_socket::UDPSocketRetrieveService>(pool, base_target, versions);
    this->websocket_server_create = unary<
        grpc::websocket_server::CreateRequest,
        grpc::websocket_server::CreateResponse,
        grpc::websocket_server::WebSocketServerCreateService>(
        pool,
        base_target,
        versions
    );
    this->websocket_server_retrieve = unary<
        ::api::websocket_server::pb::RetrieveRequest,
        ::api::websocket_server::pb::RetrieveResponse,
        grpc::websocket_server::WebSocketServerRetrieveService>(
        pool,
        base_target,
        versions
    );
    this->control_retrieve = unary<
        grpc::control::RetrieveRequest,
        grpc::control::RetrieveResponse,
        grpc::control::ControlRetrieveService>(pool, base_target, versions);
    this->status_retrieve = unary<
        grpc::status::RetrieveRequest,
        ::api::status::pb::RetrieveResponse,
        grpc::status::StatusRetrieveService>(pool, base_target, versions);
    this->status_set = unary<
        grpc::status::SetRequest,
        grpc::status::SetResponse,
        grpc::status::StatusSetService>(pool, base_target, versions);
    this->status_delete = unary<
        grpc::status::DeleteRequest,
        google::protobuf::Empty,
        grpc::status::StatusDeleteService>(pool, base_target, versions);
    this->status_set_by_key_or_name = unary<
        grpc::status::SetByKeyOrNameRequest,
        grpc::status::SetByKeyOrNameResponse,
        grpc::status::StatusSetByKeyOrNameService>(pool, base_target, versions);
    this->secret_retrieve = unary<
        ::api::secret::pb::RetrieveRequest,
        ::api::secret::pb::RetrieveResponse,
        grpc::secret::SecretRetrieveService>(pool, base_target, versions);
    this->secret_resolve = unary<
        grpc::secret::ResolveRequest,
        grpc::secret::ResolveResponse,
        grpc::secret::SecretResolveService>(pool, base_target, versions);
    this->certificate_retrieve = unary<
        ::api::certificate::pb::RetrieveRequest,
        ::api::certificate::pb::RetrieveResponse,
        grpc::certificate::CertificateRetrieveService>(pool, base_target, versions);
    this->certificate_create = unary<
        grpc::certificate::CreateRequest,
        grpc::certificate::CreateResponse,
        grpc::certificate::CertificateCreateService>(pool, base_target, versions);
    this->certificate_refresh = unary<
        grpc::certificate::RefreshRequest,
        google::protobuf::Empty,
        grpc::certificate::CertificateRefreshService>(pool, base_target, versions);
    this->certificate_dispatch = unary<
        grpc::certificate::DispatchRequest,
        google::protobuf::Empty,
        grpc::certificate::CertificateDispatchService>(pool, base_target, versions);
    this->certificate_delete = unary<
        grpc::certificate::DeleteRequest,
        google::protobuf::Empty,
        grpc::certificate::CertificateDeleteService>(pool, base_target, versions);
    this->arc_create = unary<
        grpc::arc::CreateRequest,
        grpc::arc::CreateResponse,
        grpc::arc::ArcCreateService>(pool, base_target, versions);
    this->arc_retrieve = unary<
        grpc::arc::RetrieveRequest,
        ::api::arc::pb::RetrieveResponse,
        grpc::arc::ArcRetrieveService>(pool, base_target, versions);
    this->arc_calculations = unary<
        grpc::arc::CalculationsRequest,
        grpc::arc::CalculationsResponse,
        grpc::arc::ArcCalculationsService>(pool, base_target, versions);
    this->icd_create = unary<
        grpc::icd::CreateRequest,
        grpc::icd::CreateResponse,
        grpc::icd::ICDCreateService>(pool, base_target, versions);
    this->icd_retrieve = unary<
        ::api::icd::pb::RetrieveRequest,
        ::api::icd::pb::RetrieveResponse,
        grpc::icd::ICDRetrieveService>(pool, base_target, versions);
    this->icd_shapes = unary<
        ::api::icd::pb::ShapesRequest,
        ::api::icd::pb::ShapesResponse,
        grpc::icd::ICDShapesService>(pool, base_target, versions);
    this->enumeration_retrieve = unary<
        ::api::enumeration::pb::RetrieveRequest,
        ::api::enumeration::pb::RetrieveResponse,
        grpc::enumeration::EnumerationRetrieveService>(pool, base_target, versions);
    this->scale_retrieve = unary<
        ::api::scale::pb::RetrieveRequest,
        ::api::scale::pb::RetrieveResponse,
        grpc::scale::ScaleRetrieveService>(pool, base_target, versions);
    this->connectivity_check = unary<
        grpc::connectivity::CheckRequest,
        grpc::connectivity::CheckResponse,
        grpc::connectivity::ConnectivityService>(pool, base_target, versions);
};

void Transport::use(const std::shared_ptr<freighter::Middleware> &mw) const {
    auth_sessions_delete->use(mw);
    auth_api_key_create->use(mw);
    auth_api_key_retrieve->use(mw);
    auth_api_key_delete->use(mw);
    frame_stream->use(mw);
    frame_write->use(mw);
    frame_iterate->use(mw);
    chan_create->use(mw);
    chan_retrieve->use(mw);
    range_retrieve->use(mw);
    range_create->use(mw);
    range_dispatch->use(mw);
    rack_create_client->use(mw);
    rack_retrieve->use(mw);
    rack_delete->use(mw);
    rack_dispatch->use(mw);
    rack_write_log->use(mw);
    rack_check_update->use(mw);
    task_create->use(mw);
    task_retrieve->use(mw);
    task_delete->use(mw);
    task_dispatch->use(mw);
    task_tare->use(mw);
    labjack_device_create->use(mw);
    labjack_device_retrieve->use(mw);
    labjack_device_dispatch->use(mw);
    labjack_device_delete->use(mw);
    ni_device_create->use(mw);
    ni_device_retrieve->use(mw);
    ni_device_dispatch->use(mw);
    ni_device_delete->use(mw);
    ni_chassis_create->use(mw);
    ni_chassis_retrieve->use(mw);
    ni_chassis_dispatch->use(mw);
    ni_chassis_delete->use(mw);
    ethercat_master_create->use(mw);
    ethercat_master_retrieve->use(mw);
    ethercat_master_dispatch->use(mw);
    ethercat_master_delete->use(mw);
    ethercat_slave_create->use(mw);
    ethercat_slave_retrieve->use(mw);
    ethercat_slave_dispatch->use(mw);
    ethercat_slave_delete->use(mw);
    opcua_server_create->use(mw);
    http_server_create->use(mw);
    http_server_retrieve->use(mw);
    opcua_server_retrieve->use(mw);
    opcua_server_dispatch->use(mw);
    opcua_server_delete->use(mw);
    logix_controller_create->use(mw);
    logix_controller_retrieve->use(mw);
    modbus_server_create->use(mw);
    modbus_server_retrieve->use(mw);
    tcp_server_create->use(mw);
    tcp_server_retrieve->use(mw);
    serial_port_create->use(mw);
    serial_port_retrieve->use(mw);
    can_bus_create->use(mw);
    can_bus_retrieve->use(mw);
    udp_socket_create->use(mw);
    udp_socket_retrieve->use(mw);
    websocket_server_create->use(mw);
    websocket_server_retrieve->use(mw);
    control_retrieve->use(mw);
    status_retrieve->use(mw);
    status_set->use(mw);
    status_delete->use(mw);
    status_set_by_key_or_name->use(mw);
    secret_retrieve->use(mw);
    secret_resolve->use(mw);
    certificate_retrieve->use(mw);
    certificate_create->use(mw);
    certificate_refresh->use(mw);
    certificate_dispatch->use(mw);
    certificate_delete->use(mw);
    arc_create->use(mw);
    arc_retrieve->use(mw);
    arc_calculations->use(mw);
    icd_create->use(mw);
    icd_retrieve->use(mw);
    icd_shapes->use(mw);
    enumeration_retrieve->use(mw);
    scale_retrieve->use(mw);
}
}
