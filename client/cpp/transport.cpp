// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "google/protobuf/empty.pb.h"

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
#include "core/pkg/transport/grpc/device/device.grpc.pb.h"
#include "core/pkg/transport/grpc/device/device.pb.h"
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
#include "core/pkg/transport/grpc/secret/secret.grpc.pb.h"
#include "core/pkg/transport/grpc/secret/secret.pb.h"
#include "core/pkg/transport/grpc/serial/port/port.grpc.pb.h"
#include "core/pkg/transport/grpc/status/status.grpc.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"
#include "core/pkg/transport/grpc/task/task.grpc.pb.h"
#include "core/pkg/transport/grpc/task/task.pb.h"
#include "core/pkg/transport/grpc/tcp/server/server.grpc.pb.h"
#include "core/pkg/transport/grpc/udp/socket/socket.grpc.pb.h"

namespace synnax::details {
Transport::Transport(
    const uint16_t port,
    const std::string &ip,
    const std::shared_ptr<freighter::grpc::Pool> &pool
) {
    auto base_target = x::url::URL(ip, port, "").to_string();
    this->auth_session_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::auth::SessionCreateRequest,
        grpc::auth::SessionCreateResponse,
        grpc::auth::AuthSessionCreateService>>(pool, base_target);
    this->auth_session_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::auth::SessionDeleteRequest,
        google::protobuf::Empty,
        grpc::auth::AuthSessionDeleteService>>(pool, base_target);
    this->auth_api_key_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::auth::APIKeyCreateRequest,
        grpc::auth::APIKeyCreateResponse,
        grpc::auth::AuthAPIKeyCreateService>>(pool, base_target);
    this->auth_api_key_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        grpc::auth::APIKeyRetrieveRequest,
        grpc::auth::APIKeyRetrieveResponse,
        grpc::auth::AuthAPIKeyRetrieveService>>(pool, base_target);
    this->auth_api_key_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::auth::APIKeyDeleteRequest,
        google::protobuf::Empty,
        grpc::auth::AuthAPIKeyDeleteService>>(pool, base_target);
    this->frame_stream = std::make_unique<freighter::grpc::StreamClient<
        grpc::framer::StreamerRequest,
        grpc::framer::StreamerResponse,
        grpc::framer::FrameStreamerService>>(pool, base_target);
    this->frame_write = std::make_unique<freighter::grpc::StreamClient<
        grpc::framer::WriterRequest,
        grpc::framer::WriterResponse,
        grpc::framer::FrameWriterService>>(pool, base_target);
    this->chan_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::channel::CreateRequest,
        grpc::channel::CreateResponse,
        grpc::channel::ChannelCreateService>>(pool, base_target);
    this->chan_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        grpc::channel::RetrieveRequest,
        ::api::channel::pb::RetrieveResponse,
        grpc::channel::ChannelRetrieveService>>(pool, base_target);
    this->range_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ranger::RetrieveRequest,
        ::api::ranger::pb::RetrieveResponse,
        grpc::ranger::RangeRetrieveService>>(pool, base_target);
    this->range_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ranger::CreateRequest,
        grpc::ranger::CreateResponse,
        grpc::ranger::RangeCreateService>>(pool, base_target);
    this->range_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ranger::DispatchRequest,
        google::protobuf::Empty,
        grpc::ranger::RangeDispatchService>>(pool, base_target);
    this->rack_create_client = std::make_unique<freighter::grpc::UnaryClient<
        grpc::rack::CreateRequest,
        grpc::rack::CreateResponse,
        grpc::rack::RackCreateService>>(pool, base_target);
    this->rack_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        grpc::rack::RetrieveRequest,
        ::api::rack::pb::RetrieveResponse,
        grpc::rack::RackRetrieveService>>(pool, base_target);
    this->rack_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::rack::DeleteRequest,
        google::protobuf::Empty,
        grpc::rack::RackDeleteService>>(pool, base_target);
    this->rack_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::rack::DispatchRequest,
        google::protobuf::Empty,
        grpc::rack::RackDispatchService>>(pool, base_target);
    this->task_create = std::make_shared<freighter::grpc::UnaryClient<
        grpc::task::CreateRequest,
        grpc::task::CreateResponse,
        grpc::task::TaskCreateService>>(pool, base_target);
    this->task_retrieve = std::make_shared<freighter::grpc::UnaryClient<
        grpc::task::RetrieveRequest,
        ::api::task::pb::RetrieveResponse,
        grpc::task::TaskRetrieveService>>(pool, base_target);
    this->task_delete = std::make_shared<freighter::grpc::UnaryClient<
        grpc::task::DeleteRequest,
        google::protobuf::Empty,
        grpc::task::TaskDeleteService>>(pool, base_target);
    this->task_dispatch = std::make_shared<freighter::grpc::UnaryClient<
        grpc::task::DispatchRequest,
        google::protobuf::Empty,
        grpc::task::TaskDispatchService>>(pool, base_target);
    this->device_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::device::CreateRequest,
        grpc::device::CreateResponse,
        grpc::device::DeviceCreateService>>(pool, base_target);
    this->device_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        grpc::device::RetrieveRequest,
        ::api::device::pb::RetrieveResponse,
        grpc::device::DeviceRetrieveService>>(pool, base_target);
    this->device_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::device::DeleteRequest,
        google::protobuf::Empty,
        grpc::device::DeviceDeleteService>>(pool, base_target);
    this->device_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::device::DispatchRequest,
        google::protobuf::Empty,
        grpc::device::DeviceDispatchService>>(pool, base_target);
    this->labjack_device_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::labjack_device::CreateRequest,
        grpc::labjack_device::CreateResponse,
        grpc::labjack_device::LabJackDeviceCreateService>>(pool, base_target);
    this->labjack_device_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::labjack_device::pb::RetrieveRequest,
        ::api::labjack_device::pb::RetrieveResponse,
        grpc::labjack_device::LabJackDeviceRetrieveService>>(pool, base_target);
    this->labjack_device_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::labjack_device::DispatchRequest,
        google::protobuf::Empty,
        grpc::labjack_device::LabJackDeviceDispatchService>>(pool, base_target);
    this->labjack_device_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::labjack_device::DeleteRequest,
        google::protobuf::Empty,
        grpc::labjack_device::LabJackDeviceDeleteService>>(pool, base_target);
    this->ni_device_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ni_device::CreateRequest,
        grpc::ni_device::CreateResponse,
        grpc::ni_device::NIDeviceCreateService>>(pool, base_target);
    this->ni_device_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::ni_device::pb::RetrieveRequest,
        ::api::ni_device::pb::RetrieveResponse,
        grpc::ni_device::NIDeviceRetrieveService>>(pool, base_target);
    this->ni_device_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ni_device::DispatchRequest,
        google::protobuf::Empty,
        grpc::ni_device::NIDeviceDispatchService>>(pool, base_target);
    this->ni_device_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ni_device::DeleteRequest,
        google::protobuf::Empty,
        grpc::ni_device::NIDeviceDeleteService>>(pool, base_target);
    this->ni_chassis_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ni_chassis::CreateRequest,
        grpc::ni_chassis::CreateResponse,
        grpc::ni_chassis::NIChassisCreateService>>(pool, base_target);
    this->ni_chassis_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::ni_chassis::pb::RetrieveRequest,
        ::api::ni_chassis::pb::RetrieveResponse,
        grpc::ni_chassis::NIChassisRetrieveService>>(pool, base_target);
    this->ni_chassis_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ni_chassis::DispatchRequest,
        google::protobuf::Empty,
        grpc::ni_chassis::NIChassisDispatchService>>(pool, base_target);
    this->ni_chassis_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ni_chassis::DeleteRequest,
        google::protobuf::Empty,
        grpc::ni_chassis::NIChassisDeleteService>>(pool, base_target);
    this->ethercat_master_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ethercat_master::CreateRequest,
        grpc::ethercat_master::CreateResponse,
        grpc::ethercat_master::EtherCATMasterCreateService>>(pool, base_target);
    this->ethercat_master_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::ethercat_master::pb::RetrieveRequest,
        ::api::ethercat_master::pb::RetrieveResponse,
        grpc::ethercat_master::EtherCATMasterRetrieveService>>(pool, base_target);
    this->ethercat_master_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ethercat_master::DispatchRequest,
        google::protobuf::Empty,
        grpc::ethercat_master::EtherCATMasterDispatchService>>(pool, base_target);
    this->ethercat_master_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ethercat_master::DeleteRequest,
        google::protobuf::Empty,
        grpc::ethercat_master::EtherCATMasterDeleteService>>(pool, base_target);
    this->ethercat_slave_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ethercat_slave::CreateRequest,
        grpc::ethercat_slave::CreateResponse,
        grpc::ethercat_slave::EtherCATSlaveCreateService>>(pool, base_target);
    this->ethercat_slave_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::ethercat_slave::pb::RetrieveRequest,
        ::api::ethercat_slave::pb::RetrieveResponse,
        grpc::ethercat_slave::EtherCATSlaveRetrieveService>>(pool, base_target);
    this->ethercat_slave_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ethercat_slave::DispatchRequest,
        google::protobuf::Empty,
        grpc::ethercat_slave::EtherCATSlaveDispatchService>>(pool, base_target);
    this->ethercat_slave_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::ethercat_slave::DeleteRequest,
        google::protobuf::Empty,
        grpc::ethercat_slave::EtherCATSlaveDeleteService>>(pool, base_target);
    this->opcua_server_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::opcua_server::CreateRequest,
        grpc::opcua_server::CreateResponse,
        grpc::opcua_server::OPCUAServerCreateService>>(pool, base_target);
    this->http_server_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::http_server::CreateRequest,
        grpc::http_server::CreateResponse,
        grpc::http_server::HTTPServerCreateService>>(pool, base_target);
    this->http_server_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::http_server::pb::RetrieveRequest,
        ::api::http_server::pb::RetrieveResponse,
        grpc::http_server::HTTPServerRetrieveService>>(pool, base_target);
    this->opcua_server_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::opcua_server::pb::RetrieveRequest,
        ::api::opcua_server::pb::RetrieveResponse,
        grpc::opcua_server::OPCUAServerRetrieveService>>(pool, base_target);
    this->opcua_server_dispatch = std::make_unique<freighter::grpc::UnaryClient<
        grpc::opcua_server::DispatchRequest,
        grpc::opcua_server::DispatchResponse,
        grpc::opcua_server::OPCUAServerDispatchService>>(pool, base_target);
    this->opcua_server_delete = std::make_unique<freighter::grpc::UnaryClient<
        grpc::opcua_server::DeleteRequest,
        google::protobuf::Empty,
        grpc::opcua_server::OPCUAServerDeleteService>>(pool, base_target);
    this->modbus_server_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::modbus_server::CreateRequest,
        grpc::modbus_server::CreateResponse,
        grpc::modbus_server::ModbusServerCreateService>>(pool, base_target);
    this->modbus_server_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::modbus_server::pb::RetrieveRequest,
        ::api::modbus_server::pb::RetrieveResponse,
        grpc::modbus_server::ModbusServerRetrieveService>>(pool, base_target);
    this->tcp_server_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::tcp_server::CreateRequest,
        grpc::tcp_server::CreateResponse,
        grpc::tcp_server::TCPServerCreateService>>(pool, base_target);
    this->tcp_server_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::tcp_server::pb::RetrieveRequest,
        ::api::tcp_server::pb::RetrieveResponse,
        grpc::tcp_server::TCPServerRetrieveService>>(pool, base_target);
    this->serial_port_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::serial_port::CreateRequest,
        grpc::serial_port::CreateResponse,
        grpc::serial_port::SerialPortCreateService>>(pool, base_target);
    this->serial_port_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::serial_port::pb::RetrieveRequest,
        ::api::serial_port::pb::RetrieveResponse,
        grpc::serial_port::SerialPortRetrieveService>>(pool, base_target);
    this->can_bus_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::can_bus::CreateRequest,
        grpc::can_bus::CreateResponse,
        grpc::can_bus::CANBusCreateService>>(pool, base_target);
    this->can_bus_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::can_bus::pb::RetrieveRequest,
        ::api::can_bus::pb::RetrieveResponse,
        grpc::can_bus::CANBusRetrieveService>>(pool, base_target);
    this->udp_socket_create = std::make_unique<freighter::grpc::UnaryClient<
        grpc::udp_socket::CreateRequest,
        grpc::udp_socket::CreateResponse,
        grpc::udp_socket::UDPSocketCreateService>>(pool, base_target);
    this->udp_socket_retrieve = std::make_unique<freighter::grpc::UnaryClient<
        ::api::udp_socket::pb::RetrieveRequest,
        ::api::udp_socket::pb::RetrieveResponse,
        grpc::udp_socket::UDPSocketRetrieveService>>(pool, base_target);
    this->control_retrieve = std::make_shared<freighter::grpc::UnaryClient<
        grpc::control::RetrieveRequest,
        grpc::control::RetrieveResponse,
        grpc::control::ControlRetrieveService>>(pool, base_target);
    this->status_retrieve = std::make_shared<freighter::grpc::UnaryClient<
        grpc::status::RetrieveRequest,
        ::api::status::pb::RetrieveResponse,
        grpc::status::StatusRetrieveService>>(pool, base_target);
    this->status_set = std::make_shared<freighter::grpc::UnaryClient<
        grpc::status::SetRequest,
        grpc::status::SetResponse,
        grpc::status::StatusSetService>>(pool, base_target);
    this->status_delete = std::make_shared<freighter::grpc::UnaryClient<
        grpc::status::DeleteRequest,
        google::protobuf::Empty,
        grpc::status::StatusDeleteService>>(pool, base_target);
    this->status_set_by_key_or_name = std::make_shared<freighter::grpc::UnaryClient<
        grpc::status::SetByKeyOrNameRequest,
        grpc::status::SetByKeyOrNameResponse,
        grpc::status::StatusSetByKeyOrNameService>>(pool, base_target);
    this->secret_retrieve = std::make_shared<freighter::grpc::UnaryClient<
        ::api::secret::pb::RetrieveRequest,
        ::api::secret::pb::RetrieveResponse,
        grpc::secret::SecretRetrieveService>>(pool, base_target);
    this->secret_resolve = std::make_shared<freighter::grpc::UnaryClient<
        grpc::secret::ResolveRequest,
        grpc::secret::ResolveResponse,
        grpc::secret::SecretResolveService>>(pool, base_target);
    this->certificate_retrieve = std::make_shared<freighter::grpc::UnaryClient<
        ::api::certificate::pb::RetrieveRequest,
        ::api::certificate::pb::RetrieveResponse,
        grpc::certificate::CertificateRetrieveService>>(pool, base_target);
    this->certificate_create = std::make_shared<freighter::grpc::UnaryClient<
        grpc::certificate::CreateRequest,
        grpc::certificate::CreateResponse,
        grpc::certificate::CertificateCreateService>>(pool, base_target);
    this->certificate_refresh = std::make_shared<freighter::grpc::UnaryClient<
        grpc::certificate::RefreshRequest,
        google::protobuf::Empty,
        grpc::certificate::CertificateRefreshService>>(pool, base_target);
    this->certificate_dispatch = std::make_shared<freighter::grpc::UnaryClient<
        grpc::certificate::DispatchRequest,
        google::protobuf::Empty,
        grpc::certificate::CertificateDispatchService>>(pool, base_target);
    this->certificate_delete = std::make_shared<freighter::grpc::UnaryClient<
        grpc::certificate::DeleteRequest,
        google::protobuf::Empty,
        grpc::certificate::CertificateDeleteService>>(pool, base_target);
    this->arc_create = std::make_shared<freighter::grpc::UnaryClient<
        grpc::arc::CreateRequest,
        grpc::arc::CreateResponse,
        grpc::arc::ArcCreateService>>(pool, base_target);
    this->arc_retrieve = std::make_shared<freighter::grpc::UnaryClient<
        grpc::arc::RetrieveRequest,
        ::api::arc::pb::RetrieveResponse,
        grpc::arc::ArcRetrieveService>>(pool, base_target);
    this->arc_calculations = std::make_shared<freighter::grpc::UnaryClient<
        grpc::arc::CalculationsRequest,
        grpc::arc::CalculationsResponse,
        grpc::arc::ArcCalculationsService>>(pool, base_target);
    this->icd_create = std::make_shared<freighter::grpc::UnaryClient<
        grpc::icd::CreateRequest,
        grpc::icd::CreateResponse,
        grpc::icd::ICDCreateService>>(pool, base_target);
    this->icd_retrieve = std::make_shared<freighter::grpc::UnaryClient<
        ::api::icd::pb::RetrieveRequest,
        ::api::icd::pb::RetrieveResponse,
        grpc::icd::ICDRetrieveService>>(pool, base_target);
    this->icd_shapes = std::make_shared<freighter::grpc::UnaryClient<
        ::api::icd::pb::ShapesRequest,
        ::api::icd::pb::ShapesResponse,
        grpc::icd::ICDShapesService>>(pool, base_target);
    this->enumeration_retrieve = std::make_shared<freighter::grpc::UnaryClient<
        ::api::enumeration::pb::RetrieveRequest,
        ::api::enumeration::pb::RetrieveResponse,
        grpc::enumeration::EnumerationRetrieveService>>(pool, base_target);
    this->connectivity_check = std::make_unique<freighter::grpc::UnaryClient<
        google::protobuf::Empty,
        grpc::connectivity::CheckResponse,
        grpc::connectivity::ConnectivityService>>(pool, base_target);
};

void Transport::use(const std::shared_ptr<freighter::Middleware> &mw) const {
    auth_api_key_create->use(mw);
    auth_api_key_retrieve->use(mw);
    auth_api_key_delete->use(mw);
    frame_stream->use(mw);
    frame_write->use(mw);
    chan_create->use(mw);
    chan_retrieve->use(mw);
    range_retrieve->use(mw);
    range_create->use(mw);
    range_dispatch->use(mw);
    rack_create_client->use(mw);
    rack_retrieve->use(mw);
    rack_delete->use(mw);
    rack_dispatch->use(mw);
    task_create->use(mw);
    task_retrieve->use(mw);
    task_delete->use(mw);
    task_dispatch->use(mw);
    device_create->use(mw);
    device_retrieve->use(mw);
    device_delete->use(mw);
    device_dispatch->use(mw);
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
}
}
