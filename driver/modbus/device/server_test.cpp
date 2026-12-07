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
    ASSERT_TRUE(cfg.swap_bytes);
    ASSERT_FALSE(cfg.swap_words);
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
    ASSERT_TRUE(cfg.swap_words);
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
}
