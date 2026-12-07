// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "client/cpp/modbus/server/types.gen.h"

#include "driver/modbus/device/device.h"

namespace driver::modbus::device {
/// @brief the port of a Modbus TCP server whose address has none.
constexpr std::uint16_t DEFAULT_TCP_PORT = 502;

/// @brief returns the configuration that connects to a stored Modbus server.
/// @throws std::out_of_range if an RTU connection has a parity with no libmodbus
/// character.
ConnectionConfig from_server(const ::synnax::modbus::server::Connection &conn);
}
