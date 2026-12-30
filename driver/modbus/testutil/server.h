// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <string>
#include <utility>

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/modbus/device/device.h"

namespace driver::modbus::testutil {
/// @returns the parity of a serial line as a stored server names it.
inline std::string parity_name(const device::Serial &serial) {
    namespace srv = ::synnax::modbus::server;
    if (serial.parity == 'N') return srv::PARITY_NONE_;
    if (serial.parity == 'O') return srv::PARITY_ODD_;
    return srv::PARITY_EVEN_;
}

/// @returns the stored connection of a server that connects as conn does.
inline ::synnax::modbus::server::Connection
to_server(const device::ConnectionConfig &conn) {
    namespace srv = ::synnax::modbus::server;
    const auto base = [&conn](srv::BaseConnection &b) {
        b.bytes_swapped = conn.bytes_swapped;
        b.words_swapped = conn.words_swapped;
        b.timeout = conn.timeout;
        b.retries = static_cast<std::uint8_t>(conn.retries);
    };
    if (conn.transport == device::Transport::RTU) {
        srv::RtuConnection rtu;
        base(rtu);
        rtu.serial_port = conn.serial.port;
        rtu.baud_rate = static_cast<srv::BaudRate>(conn.serial.baud_rate);
        rtu.parity = parity_name(conn.serial);
        rtu.stop_bits = static_cast<srv::StopBits>(conn.serial.stop_bits);
        rtu.unit_id = conn.unit_id;
        return rtu;
    }
    srv::TCPConnection tcp;
    base(tcp);
    tcp.address = {.host = conn.host, .port = conn.port};
    tcp.unit_id = conn.unit_id;
    return tcp;
}

/// @returns a server on the rack with a new key that connects as conn does.
inline ::synnax::modbus::server::Server to_server(
    const device::ConnectionConfig &conn,
    const ::synnax::rack::Key rack,
    const std::string &name = "modbus_server",
    const ::synnax::modbus::server::RequestPolicy &policy = {}
) {
    return ::synnax::modbus::server::Server{
        .key = x::uuid::create(),
        .rack = rack,
        .name = name,
        .connection = to_server(conn),
        .request_policy = policy,
    };
}

/// @brief creates a Modbus server on the rack that connects as conn does.
/// @returns the created server, whose name starts with name, and the error of the
/// create.
inline std::pair<::synnax::modbus::server::Server, x::errors::Error> create_server(
    const ::synnax::Synnax &client,
    const ::synnax::rack::Key rack,
    const device::ConnectionConfig &conn,
    const ::synnax::modbus::server::RequestPolicy &policy = {},
    const std::string &name = "modbus_server"
) {
    auto server = to_server(conn, rack, make_unique_name(name), policy);
    auto err = client.modbus.servers.create(server);
    return {std::move(server), err};
}
}
