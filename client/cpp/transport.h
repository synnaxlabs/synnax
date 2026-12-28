// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "client/cpp/arc/arc.h"
#include "client/cpp/auth/apikey/apikey.h"
#include "client/cpp/auth/auth.h"
#include "client/cpp/can/bus/bus.h"
#include "client/cpp/certificate/certificate.h"
#include "client/cpp/channel/channel.h"
#include "client/cpp/connection/checker.h"
#include "client/cpp/connection/versions.h"
#include "client/cpp/control/control.h"
#include "client/cpp/enumeration/enumeration.h"
#include "client/cpp/ethercat/master/master.h"
#include "client/cpp/ethercat/slave/slave.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/http/server/server.h"
#include "client/cpp/icd/icd.h"
#include "client/cpp/labjack/device/device.h"
#include "client/cpp/logix/controller/controller.h"
#include "client/cpp/modbus/server/server.h"
#include "client/cpp/ni/chassis/chassis.h"
#include "client/cpp/ni/device/device.h"
#include "client/cpp/opcua/server/server.h"
#include "client/cpp/rack/rack.h"
#include "client/cpp/ranger/ranger.h"
#include "client/cpp/scale/scale.h"
#include "client/cpp/secret/secret.h"
#include "client/cpp/serial/port/port.h"
#include "client/cpp/status/status.h"
#include "client/cpp/tcp/server/server.h"
#include "client/cpp/udp/socket/socket.h"
#include "client/cpp/websocket/server/server.h"
#include "freighter/cpp/freighter.h"

namespace freighter::grpc {
class Pool;
}

namespace synnax::details {
struct Transport {
    Transport(
        uint16_t port,
        const std::string &ip,
        const std::shared_ptr<freighter::grpc::Pool> &pool,
        const std::shared_ptr<connection::Versions> &versions
    );

    void use(const std::shared_ptr<freighter::Middleware> &) const;

    std::unique_ptr<auth::SessionCreateClient> auth_session_create;
    std::unique_ptr<auth::SessionDeleteClient> auth_session_delete;
    std::unique_ptr<auth::SessionDeleteClient> auth_sessions_delete;
    std::unique_ptr<auth::apikey::CreateClient> auth_api_key_create;
    std::unique_ptr<auth::apikey::RetrieveClient> auth_api_key_retrieve;
    std::unique_ptr<auth::apikey::DeleteClient> auth_api_key_delete;
    std::unique_ptr<auth::apikey::RotateClient> auth_api_key_rotate;
    std::unique_ptr<framer::StreamerClient> frame_stream;
    std::unique_ptr<framer::WriterClient> frame_write;
    std::unique_ptr<framer::IteratorClient> frame_iterate;
    std::shared_ptr<channel::CreateClient> chan_create;
    std::shared_ptr<channel::RetrieveClient> chan_retrieve;
    std::unique_ptr<ranger::RetrieveClient> range_retrieve;
    std::unique_ptr<ranger::CreateClient> range_create;
    std::unique_ptr<ranger::DispatchClient> range_dispatch;
    std::unique_ptr<rack::CreateClient> rack_create_client;
    std::unique_ptr<rack::RetrieveClient> rack_retrieve;
    std::unique_ptr<rack::DeleteClient> rack_delete;
    std::unique_ptr<rack::DispatchClient> rack_dispatch;
    std::unique_ptr<rack::WriteLogClient> rack_write_log;
    std::unique_ptr<rack::CheckUpdateClient> rack_check_update;
    std::shared_ptr<task::CreateClient> task_create;
    std::shared_ptr<task::RetrieveClient> task_retrieve;
    std::shared_ptr<task::DeleteClient> task_delete;
    std::shared_ptr<task::DispatchClient> task_dispatch;
    std::shared_ptr<task::TareClient> task_tare;
    std::unique_ptr<labjack::device::CreateClient> labjack_device_create;
    std::unique_ptr<labjack::device::RetrieveClient> labjack_device_retrieve;
    std::unique_ptr<labjack::device::DispatchClient> labjack_device_dispatch;
    std::unique_ptr<labjack::device::DeleteClient> labjack_device_delete;
    std::unique_ptr<ni::device::CreateClient> ni_device_create;
    std::unique_ptr<ni::device::RetrieveClient> ni_device_retrieve;
    std::unique_ptr<ni::device::DispatchClient> ni_device_dispatch;
    std::unique_ptr<ni::device::DeleteClient> ni_device_delete;
    std::unique_ptr<ni::chassis::CreateClient> ni_chassis_create;
    std::unique_ptr<ni::chassis::RetrieveClient> ni_chassis_retrieve;
    std::unique_ptr<ni::chassis::DispatchClient> ni_chassis_dispatch;
    std::unique_ptr<ni::chassis::DeleteClient> ni_chassis_delete;
    std::unique_ptr<ethercat::master::CreateClient> ethercat_master_create;
    std::unique_ptr<ethercat::master::RetrieveClient> ethercat_master_retrieve;
    std::unique_ptr<ethercat::master::DispatchClient> ethercat_master_dispatch;
    std::unique_ptr<ethercat::master::DeleteClient> ethercat_master_delete;
    std::unique_ptr<ethercat::slave::CreateClient> ethercat_slave_create;
    std::unique_ptr<ethercat::slave::RetrieveClient> ethercat_slave_retrieve;
    std::unique_ptr<ethercat::slave::DispatchClient> ethercat_slave_dispatch;
    std::unique_ptr<ethercat::slave::DeleteClient> ethercat_slave_delete;
    std::unique_ptr<opcua::server::CreateClient> opcua_server_create;
    std::unique_ptr<http::server::CreateClient> http_server_create;
    std::unique_ptr<http::server::RetrieveClient> http_server_retrieve;
    std::unique_ptr<opcua::server::RetrieveClient> opcua_server_retrieve;
    std::unique_ptr<opcua::server::DispatchClient> opcua_server_dispatch;
    std::unique_ptr<opcua::server::DeleteClient> opcua_server_delete;
    std::unique_ptr<logix::controller::CreateClient> logix_controller_create;
    std::unique_ptr<logix::controller::RetrieveClient> logix_controller_retrieve;
    std::unique_ptr<modbus::server::CreateClient> modbus_server_create;
    std::unique_ptr<modbus::server::RetrieveClient> modbus_server_retrieve;
    std::unique_ptr<tcp::server::CreateClient> tcp_server_create;
    std::unique_ptr<tcp::server::RetrieveClient> tcp_server_retrieve;
    std::unique_ptr<serial::port::CreateClient> serial_port_create;
    std::unique_ptr<serial::port::RetrieveClient> serial_port_retrieve;
    std::unique_ptr<can::bus::CreateClient> can_bus_create;
    std::unique_ptr<can::bus::RetrieveClient> can_bus_retrieve;
    std::unique_ptr<udp::socket::CreateClient> udp_socket_create;
    std::unique_ptr<udp::socket::RetrieveClient> udp_socket_retrieve;
    std::unique_ptr<websocket::server::CreateClient> websocket_server_create;
    std::unique_ptr<websocket::server::RetrieveClient> websocket_server_retrieve;
    std::shared_ptr<status::RetrieveClient> status_retrieve;
    std::shared_ptr<status::SetClient> status_set;
    std::shared_ptr<status::DeleteClient> status_delete;
    std::shared_ptr<status::SetByKeyOrNameClient> status_set_by_key_or_name;
    std::shared_ptr<secret::RetrieveClient> secret_retrieve;
    std::shared_ptr<secret::ResolveClient> secret_resolve;
    std::shared_ptr<certificate::RetrieveClient> certificate_retrieve;
    std::shared_ptr<certificate::CreateClient> certificate_create;
    std::shared_ptr<certificate::RefreshClient> certificate_refresh;
    std::shared_ptr<certificate::DispatchClient> certificate_dispatch;
    std::shared_ptr<certificate::DeleteClient> certificate_delete;
    std::shared_ptr<arc::CreateClient> arc_create;
    std::shared_ptr<arc::RetrieveClient> arc_retrieve;
    std::shared_ptr<arc::CalculationsClient> arc_calculations;
    std::shared_ptr<icd::CreateClient> icd_create;
    std::shared_ptr<icd::RetrieveClient> icd_retrieve;
    std::shared_ptr<icd::ShapesClient> icd_shapes;
    std::shared_ptr<enumeration::RetrieveClient> enumeration_retrieve;
    std::shared_ptr<scale::RetrieveClient> scale_retrieve;
    std::unique_ptr<connection::CheckClient> connectivity_check;
    std::shared_ptr<control::RetrieveClient> control_retrieve;
};
}
