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
#include "x/cpp/errors/errors.h"

#include "driver/modbus/device/device.h"

namespace driver::modbus::testutil {
/// @brief creates a Modbus TCP server on the rack that connects as conn does.
/// @returns the created server, and the error of the create.
inline std::pair<::synnax::modbus::server::Server, x::errors::Error> create_server(
    const ::synnax::Synnax &client,
    const ::synnax::rack::Key rack,
    const device::ConnectionConfig &conn,
    const ::synnax::modbus::server::RequestPolicy &policy = {},
    const std::string &name = "modbus_server"
) {
    ::synnax::modbus::server::TCPConnection tcp;
    tcp.address = {.host = conn.host, .port = conn.port};
    tcp.unit_id = conn.unit_id;
    tcp.bytes_swapped = conn.swap_bytes;
    tcp.words_swapped = conn.swap_words;
    tcp.timeout = conn.timeout;
    tcp.retries = static_cast<std::uint8_t>(conn.retries);
    ::synnax::modbus::server::Server server{
        .rack = rack,
        .name = name,
        .connection = tcp,
        .request_policy = policy,
    };
    auto err = client.modbus.servers.create(server);
    return {std::move(server), err};
}
}
