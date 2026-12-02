// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <string>
#include <unordered_map>
#include <variant>

#include "driver/modbus/device/server.h"

namespace driver::modbus::device {
namespace srv = ::synnax::modbus::server;

namespace {
const std::unordered_map<std::string, char> PARITIES = {
    {srv::PARITY_NONE_, 'N'},
    {srv::PARITY_EVEN_, 'E'},
    {srv::PARITY_ODD_, 'O'},
};
}

ConnectionConfig from_server(const srv::Connection &conn) {
    ConnectionConfig cfg;
    if (const auto *tcp = std::get_if<srv::TCPConnection>(&conn)) {
        cfg.host = tcp->address.host;
        cfg.port = tcp->address.port.value_or(DEFAULT_TCP_PORT);
        cfg.unit_id = tcp->unit_id;
    } else {
        const auto &rtu = std::get<srv::RtuConnection>(conn);
        cfg.transport = Transport::RTU;
        cfg.serial.port = rtu.serial_port;
        cfg.serial.baud_rate = static_cast<std::uint32_t>(rtu.baud_rate);
        cfg.serial.stop_bits = static_cast<std::uint8_t>(rtu.stop_bits);
        cfg.serial.parity = PARITIES.at(rtu.parity);
        cfg.unit_id = rtu.unit_id;
    }
    const auto &base = srv::base(conn);
    cfg.swap_bytes = base.bytes_swapped;
    cfg.swap_words = base.words_swapped;
    cfg.timeout = base.timeout;
    cfg.retries = base.retries;
    return cfg;
}
}
