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

#include "client/cpp/synnax.h"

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
    cfg.bytes_swapped = base.bytes_swapped;
    cfg.words_swapped = base.words_swapped;
    cfg.timeout = base.timeout;
    cfg.retries = base.retries;
    return cfg;
}

RequestConfig from_server(const srv::RequestPolicy &policy) {
    RequestConfig cfg;
    cfg.max_registers = policy.max_read_registers;
    cfg.max_write_registers = policy.max_write_registers;
    cfg.max_read_bits = policy.max_read_bits;
    cfg.max_write_bits = policy.max_write_bits;
    cfg.max_gap = policy.max_gap;
    cfg.write_codes = policy.write_function == srv::WRITE_FUNCTION_SINGLE
                        ? WriteCodes::Single
                        : WriteCodes::Multiple;
    cfg.mask_write_supported = policy.mask_write_supported;
    cfg.delay = policy.delay;
    return cfg;
}

Properties from_server(const srv::Server &server) {
    Properties props;
    props.connection = from_server(server.connection);
    props.requests = from_server(server.request_policy);
    return props;
}

std::pair<srv::Server, x::errors::Error>
retrieve_server(const ::synnax::Synnax &client, const std::string &key) {
    auto [server_key, key_err] = x::uuid::UUID::parse(key);
    if (key_err) return {{}, key_err};
    return client.modbus.servers.retrieve(server_key);
}
}
