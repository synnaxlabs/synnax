// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <string>

#include "gtest/gtest.h"

#include "driver/opcua/testutil/server.h"

namespace driver::opcua::testutil {
/// @brief it should stop without waiting for an event loop pass to time out.
TEST(Server, StopsPromptly) {
    Server server(ServerConfig::create_default());
    server.start();
    ASSERT_TRUE(server.wait_until_ready());
    const auto start = std::chrono::steady_clock::now();
    server.stop();
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(400));
}

/// @brief it should start again after a stop on the port it bound first.
TEST(Server, RestartsAfterStop) {
    Server server(ServerConfig::create_default());
    server.start();
    ASSERT_TRUE(server.wait_until_ready());
    const auto port = server.port();
    EXPECT_NE(port, 0);
    server.stop();
    server.start();
    ASSERT_TRUE(server.wait_until_ready());
    EXPECT_EQ(server.port(), port);
    server.stop();
}

/// @brief it should bind a different free port for each server.
TEST(Server, BindsFreePort) {
    Server first(ServerConfig::create_default());
    Server second(ServerConfig::create_default());
    first.start();
    second.start();
    ASSERT_TRUE(first.wait_until_ready());
    ASSERT_TRUE(second.wait_until_ready());
    EXPECT_NE(first.port(), second.port());
    EXPECT_EQ(first.endpoint(), "opc.tcp://127.0.0.1:" + std::to_string(first.port()));
    first.stop();
    second.stop();
}
}
