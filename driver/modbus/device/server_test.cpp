// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <stdexcept>

#include "gtest/gtest.h"

#include "driver/modbus/device/server.h"

namespace driver::modbus::device {
namespace srv = ::synnax::modbus::server;

/// @brief it should connect to the host and port of a TCP server.
TEST(FromServer, TCP) {
    srv::TCPConnection tcp;
    tcp.address = {.host = "plc", .port = 1502};
    tcp.unit_id = 3;
    tcp.bytes_swapped = true;
    tcp.timeout = x::telem::SECOND * 2;
    tcp.retries = 4;
    const auto cfg = from_server(tcp);
    ASSERT_EQ(cfg.transport, Transport::TCP);
    ASSERT_EQ(cfg.host, "plc");
    ASSERT_EQ(cfg.port, 1502);
    ASSERT_EQ(cfg.unit_id, 3);
    ASSERT_TRUE(cfg.bytes_swapped);
    ASSERT_FALSE(cfg.words_swapped);
    ASSERT_EQ(cfg.timeout, x::telem::SECOND * 2);
    ASSERT_EQ(cfg.retries, 4U);
}

/// @brief it should connect to port 502 when the address has no port.
TEST(FromServer, DefaultTCPPort) {
    srv::TCPConnection tcp;
    tcp.address = {.host = "plc"};
    ASSERT_EQ(from_server(tcp).port, DEFAULT_TCP_PORT);
}

/// @brief it should open the serial line of an RTU server with its settings.
TEST(FromServer, RTU) {
    srv::RtuConnection rtu;
    rtu.serial_port = "/dev/ttyUSB0";
    rtu.baud_rate = srv::BaudRate::B115200_;
    rtu.parity = srv::PARITY_NONE_;
    rtu.stop_bits = srv::StopBits::Two;
    rtu.unit_id = 17;
    rtu.words_swapped = true;
    const auto cfg = from_server(rtu);
    ASSERT_EQ(cfg.transport, Transport::RTU);
    ASSERT_EQ(cfg.serial.port, "/dev/ttyUSB0");
    ASSERT_EQ(cfg.serial.baud_rate, 115200U);
    ASSERT_EQ(cfg.serial.parity, 'N');
    ASSERT_EQ(cfg.serial.stop_bits, 2);
    ASSERT_EQ(cfg.unit_id, 17);
    ASSERT_TRUE(cfg.words_swapped);
}

/// @brief it should map each parity to its libmodbus character.
TEST(FromServer, Parity) {
    srv::RtuConnection rtu;
    rtu.serial_port = "COM3";
    ASSERT_EQ(from_server(rtu).serial.parity, 'E');
    rtu.parity = srv::PARITY_ODD_;
    ASSERT_EQ(from_server(rtu).serial.parity, 'O');
    rtu.parity = srv::PARITY_NONE_;
    ASSERT_EQ(from_server(rtu).serial.parity, 'N');
}

/// @brief it should throw on a parity that has no libmodbus character.
TEST(FromServer, UnknownParity) {
    srv::RtuConnection rtu;
    rtu.serial_port = "COM3";
    rtu.parity = "mark";
    ASSERT_THROW(from_server(rtu), std::out_of_range);
}

/// @brief it should plan and pace requests by the request policy of a server.
TEST(FromServer, RequestPolicy) {
    srv::RequestPolicy policy;
    policy.max_read_registers = 60;
    policy.max_write_registers = 30;
    policy.max_read_bits = 100;
    policy.max_write_bits = 50;
    policy.max_gap = 4;
    policy.write_function = srv::WRITE_FUNCTION_SINGLE;
    policy.mask_write_supported = true;
    policy.delay = x::telem::MILLISECOND * 20;
    const auto cfg = from_server(policy);
    ASSERT_EQ(cfg.max_registers, 60U);
    ASSERT_EQ(cfg.max_write_registers, 30U);
    ASSERT_EQ(cfg.max_read_bits, 100U);
    ASSERT_EQ(cfg.max_write_bits, 50U);
    ASSERT_EQ(cfg.max_gap, 4U);
    ASSERT_EQ(cfg.write_codes, WriteCodes::Single);
    ASSERT_TRUE(cfg.mask_write_supported);
    ASSERT_EQ(cfg.delay, x::telem::MILLISECOND * 20);
}

/// @brief it should write with multiple-register function codes by default.
TEST(FromServer, DefaultRequestPolicy) {
    const auto cfg = from_server(srv::RequestPolicy{});
    ASSERT_EQ(cfg.max_registers, 125U);
    ASSERT_EQ(cfg.write_codes, WriteCodes::Multiple);
    ASSERT_FALSE(cfg.mask_write_supported);
}

/// @brief it should build the connection and requests of a server.
TEST(FromServer, Server) {
    srv::TCPConnection tcp;
    tcp.address = {.host = "plc"};
    srv::Server server{.name = "PLC", .connection = tcp};
    server.request_policy.max_gap = 9;
    const auto props = from_server(server);
    ASSERT_EQ(props.connection.host, "plc");
    ASSERT_EQ(props.requests.max_gap, 9U);
}
}
