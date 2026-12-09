// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>

#include "gtest/gtest.h"

#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/errors/errors.h"
#include "driver/opcua/device/device.h"
#include "driver/opcua/testutil/testutil.h"

namespace driver::opcua::device {
namespace {
Connector new_connector(const synnax::Config &cfg, const std::string &key) {
    auto client = std::make_shared<synnax::Synnax>(cfg);
    return Connector(
        client,
        std::make_shared<connection::Pool>(testutil::create_store()),
        std::make_shared<secret::Reader>(client, secret::Config{}),
        key,
        "[opcua.test] "
    );
}

/// @returns the key of a new server that never answers.
std::string create_server() {
    auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("opcua_device_test_rack"));
    auto server = ASSERT_NIL_P(
        testutil::create_server(client, rack.key, {.endpoint = "opc.tcp://localhost:1"})
    );
    return server.key.to_string();
}

/// @returns the key of a server that does not exist.
std::string missing_server() {
    return x::uuid::create().to_string();
}
}

/// @brief it should return the Core error when no retrieve has read settings yet.
TEST(ConnectorTest, ConnectReturnsCoreErrorBeforeSettingsLoad) {
    auto cfg = test_client_config();
    cfg.port = 1;
    auto connector = new_connector(cfg, missing_server());
    ASSERT_OCCURRED_AS_P(connector.connect(), freighter::UNREACHABLE);
}

/// @brief it should keep the last settings and connect with them when the Core is
/// unreachable, so the error comes from the device instead of the Core.
TEST(ConnectorTest, ConnectKeepsSettingsWhenCoreUnreachable) {
    const auto key = create_server();
    CorePipe pipe(test_client_config().port);
    auto cfg = test_client_config();
    cfg.host = "127.0.0.1";
    cfg.port = pipe.port;
    auto connector = new_connector(cfg, key);
    ASSERT_OCCURRED_AS_P(connector.start(), driver::errors::BASE_ERROR);
    pipe.pause();
    ASSERT_OCCURRED_AS_P(connector.connect(), driver::errors::BASE_ERROR);
}

/// @brief it should return the Core error when the Core rejects the read.
TEST(ConnectorTest, ConnectReturnsRejectedCoreError) {
    auto connector = new_connector(test_client_config(), missing_server());
    ASSERT_OCCURRED_AS_P(connector.connect(), x::errors::NOT_FOUND);
}

/// @brief it should return a rejected Core error even after a retrieve has loaded
/// settings, since only a transient error keeps the last settings.
TEST(ConnectorTest, ConnectReturnsRejectedErrorAfterSettingsLoad) {
    const auto key = create_server();
    auto connector = new_connector(test_client_config(), key);
    ASSERT_OCCURRED_AS_P(connector.start(), driver::errors::BASE_ERROR);
    const auto server_key = ASSERT_NIL_P(synnax::opcua::server::Key::parse(key));
    ASSERT_NIL(new_test_client().opcua.servers.del({server_key}));
    ASSERT_OCCURRED_AS_P(connector.connect(), x::errors::NOT_FOUND);
}
}
