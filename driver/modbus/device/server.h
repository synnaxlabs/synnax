// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>
#include <utility>

#include "client/cpp/modbus/server/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/modbus/device/device.h"

namespace synnax {
class Synnax;
}

namespace driver::modbus::device {
/// @brief the port of a Modbus TCP server whose address has none.
constexpr std::uint16_t DEFAULT_TCP_PORT = 502;

/// @brief returns the configuration that connects to a stored Modbus server.
/// @throws std::out_of_range if an RTU connection has a parity with no libmodbus
/// character.
ConnectionConfig from_server(const ::synnax::modbus::server::Connection &conn);

/// @brief returns how to plan and pace the requests to a stored Modbus server.
RequestConfig from_server(const ::synnax::modbus::server::RequestPolicy &policy);

/// @brief returns the properties that connect to and pace a stored Modbus server.
/// @throws std::out_of_range under the same condition as the connection overload.
Properties from_server(const ::synnax::modbus::server::Server &server);

/// @brief retrieves the Modbus server that a task's device field names.
/// @param key the key of the server, as a UUID string.
/// @returns the server, and an error that matches x::uuid::INVALID when the key is
/// not a UUID, or NOT_FOUND when no server has the key.
std::pair<::synnax::modbus::server::Server, x::errors::Error>
retrieve_server(const ::synnax::Synnax &client, const std::string &key);
}
