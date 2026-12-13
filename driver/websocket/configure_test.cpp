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
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/certificate/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/http/auth/types.gen.h"
#include "client/cpp/rack/types.gen.h"
#include "client/cpp/secret/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "client/cpp/tls/types.gen.h"
#include "client/cpp/websocket/json.gen.h"
#include "client/cpp/websocket/server/json.gen.h"
#include "client/cpp/websocket/server/types.gen.h"
#include "client/cpp/websocket/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/bus/testutil/testutil.h"
#include "driver/secret/secret.h"
#include "driver/task/status_cache.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"
#include "driver/websocket/testutil/testutil.h"
#include "driver/websocket/websocket.h"

namespace driver::websocket {
namespace http_auth = ::synnax::http::auth;
using bus::testutil::create_lines;
using bus::testutil::create_setpoints;

namespace {
/// @returns the key of a new secret in the Core. The C++ client writes secrets only as
/// the private keys of stored certificates.
synnax::secret::Key create_secret(synnax::Synnax &client) {
    synnax::certificate::Certificate c = synnax::certificate::StoredCertificate{};
    auto &stored = std::get<synnax::certificate::StoredCertificate>(c);
    stored.name = "websocket " + x::uuid::create().to_string();
    stored.pem = x::x509::testutil::CERTIFICATE;
    EXPECT_NIL(client.certificates.create(c, x::x509::testutil::KEY));
    return std::get<synnax::certificate::StoredCertificate>(c).private_key.value();
}

/// @returns a reader of the secrets that a new rack may read, which include secret.
/// Only a rack reads secrets, and only those that a server on the rack names.
secret::Reader rack_reader(synnax::Synnax &client, const synnax::secret::Key &secret) {
    auto rack = synnax::rack::Rack{
        .name = "websocket " + x::uuid::create().to_string()
    };
    EXPECT_NIL(client.racks.create(rack));
    synnax::websocket::server::Server server{
        .rack = rack.key,
        .name = "grant",
        .address = {.host = "example.com"},
        .auth = http_auth::BearerAuth{.token = secret},
    };
    EXPECT_NIL(client.websocket.servers.create(server));
    return secret::Reader(
        std::make_shared<synnax::Synnax>(rack_client_config(client, rack.key)),
        secret::Config{.rack = rack.key}
    );
}

/// @brief WebSocketConfigure configures WebSocket tasks on a WebSocket server of a live
/// Core, and reads the secrets of the server as its rack.
class WebSocketConfigure : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        this->client
    );
    std::shared_ptr<secret::Reader> reader;
    std::unique_ptr<task::Factory> factory;
    synnax::websocket::server::Server server;
    testutil::Server peer;

    void SetUp() override {
        const auto rack = ASSERT_NIL_P(
            this->client->racks.create("websocket_configure")
        );
        this->server = synnax::websocket::server::Server{
            .rack = rack.key,
            .name = "websocket server",
            .transport = synnax::tls::PlaintextTransport{},
            .address = {.host = "127.0.0.1", .port = 1},
        };
        ASSERT_NIL(this->client->websocket.servers.create(this->server));
        this->reader = std::make_shared<secret::Reader>(
            std::make_shared<synnax::Synnax>(
                rack_client_config(*this->client, rack.key)
            ),
            secret::Config{.rack = rack.key}
        );
        this->factory = create_factory(this->reader);
    }

    /// @returns the task of a commanded configure of a read task named name with entry,
    /// or nullptr when the configure fails.
    std::unique_ptr<task::Task> configure_task(
        const synnax::bus::ReadEntry &entry,
        const std::string &name = "websocket read"
    ) {
        synnax::websocket::ReadConfig cfg;
        cfg.device = this->server.key;
        cfg.entries = {entry};
        return bus::testutil::configure(
            *this->factory,
            this->ctx,
            this->cancel,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = name,
                .type = READ_TASK_TYPE,
                .config = cfg.to_json(),
            }
        );
    }

    /// @returns the task of a commanded configure of a write task with target, or
    /// nullptr when the configure fails.
    std::unique_ptr<task::Task>
    configure_write_task(const synnax::bus::WriteTarget &target) {
        synnax::websocket::WriteConfig cfg;
        cfg.device = this->server.key;
        cfg.targets = {target};
        return bus::testutil::configure(
            *this->factory,
            this->ctx,
            this->cancel,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = "websocket write",
                .type = WRITE_TASK_TYPE,
                .config = cfg.to_json(),
            }
        );
    }

    /// @brief starts the peer, which reads each message on its route /feed until the
    /// connection closes, and creates the WebSocket server again with its address.
    void serve() {
        this->peer.http().WebSocket(
            "/feed",
            [](const httplib::Request &, httplib::ws::WebSocket &ws) {
                std::string msg;
                while (ws.read(msg) != httplib::ws::ReadResult::Fail) {}
            }
        );
        this->peer.start();
        this->server.key = x::uuid::UUID{};
        this->server.address.port = this->peer.port();
        this->server.path = "/feed";
        ASSERT_NIL(this->client->websocket.servers.create(this->server));
    }

    /// @returns the status of a commanded configure of a read task with entry that
    /// fails.
    synnax::task::Status configure(const synnax::bus::ReadEntry &entry) {
        EXPECT_EQ(this->configure_task(entry), nullptr);
        const auto statuses = this->ctx->snapshot();
        EXPECT_FALSE(statuses.empty());
        return statuses.empty() ? synnax::task::Status{} : statuses.back();
    }

    /// @returns a virtual float64 channel that it creates.
    synnax::channel::Channel channel() {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name("websocket_value"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        return ch;
    }

    /// @returns the last status that the tasks set on the WebSocket server.
    synnax::websocket::server::Status status() {
        const auto statuses = this->ctx->device_snapshot();
        EXPECT_FALSE(statuses.empty());
        if (statuses.empty()) return synnax::websocket::server::Status{};
        EXPECT_EQ(
            statuses.back().owner,
            synnax::websocket::server::resource_id(this->server.key)
        );
        auto status = synnax::websocket::server::Status::parse(
            x::json::Parser(statuses.back().to_json())
        );
        EXPECT_EQ(status.details.server, this->server.key);
        return status;
    }
};
}

/// @brief it should put the login of a server in its headers or its query, after the
/// headers and the query of the server, and leave the query out of the address.
TEST(ReadConnection, AddsLoginToHeadersAndQuery) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto key = create_secret(*client);
    const auto reader = rack_reader(*client, key);
    const auto value = ASSERT_NIL_P(reader.read({key})).at(key);
    synnax::websocket::server::Server server{
        .name = "feed",
        .transport = synnax::tls::PlaintextTransport{},
        .address = {.host = "10.0.0.5", .port = 8080},
        .query = {{.parameter = "topic", .value = "temps"}},
        .auth = http_auth::BearerAuth{.token = key},
        .headers = {
            {.name = "Authorization", .value = "replaced"},
            {.name = "X-Feed", .value = "1"},
        },
    };
    const auto bearer = ASSERT_NIL_P(read_connection(server, reader));
    EXPECT_EQ(
        bearer.headers,
        (std::vector<std::string>{"Authorization: Bearer " + value, "X-Feed: 1"})
    );
    EXPECT_EQ(bearer.url, "ws://10.0.0.5:8080/?topic=temps");
    server.auth = http_auth::APIKeyQueryParamAuth{.key = key, .parameter = "api_key"};
    const auto query = ASSERT_NIL_P(read_connection(server, reader));
    EXPECT_TRUE(query.url.starts_with("ws://10.0.0.5:8080/?topic=temps&api_key="));
    EXPECT_FALSE(query.url.contains('\n'));
    EXPECT_EQ(query.address, "ws://10.0.0.5:8080/");
}

/// @brief it should return the error of a login secret that does not exist.
TEST(ReadConnection, ReturnsErrorOfMissingSecret) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::websocket::server::Server server{
        .address = {.host = "feed.local"},
        .auth = http_auth::BearerAuth{.token = x::uuid::create()},
    };
    ASSERT_OCCURRED_AS_P(
        read_connection(server, rack_reader(*client, create_secret(*client))),
        x::errors::NOT_FOUND
    );
}

/// @brief it should mark the WebSocket server connected while its read task reads, and
/// not connected once the task stops.
TEST_F(WebSocketConfigure, MarksServerConnectedWhileReadTaskReads) {
    this->serve();
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    auto status = this->status();
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Device connected");
    tsk->stop(false);
    status = this->status();
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}

/// @brief it should mark the WebSocket server connected while its write task writes,
/// and not connected once the task stops.
TEST_F(WebSocketConfigure, MarksServerConnectedWhileWriteTaskWrites) {
    this->serve();
    const auto tsk = this->configure_write_task(
        create_setpoints(*this->client, this->channel().key)
    );
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    auto status = this->status();
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Device connected");
    tsk->stop(false);
    status = this->status();
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}

/// @brief it should warn that the device cannot be reached, with the error, while its
/// read task cannot connect.
TEST_F(WebSocketConfigure, WarnsDeviceUnreachableWhileReadTaskCannotConnect) {
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    const auto status = this->status();
    tsk->stop(false);
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to reach device");
    EXPECT_FALSE(status.description.empty());
}

/// @brief it should refuse a second read task on a WebSocket server and name the first,
/// and configure the second once the first is gone.
TEST_F(WebSocketConfigure, RefusesSecondReadTaskOnDevice) {
    const auto entry = create_lines(*this->client, this->channel().key);
    auto first = this->configure_task(entry, "oven");
    ASSERT_NE(first, nullptr);
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "A WebSocket device runs one read task at a time, and the task 'oven' reads "
        "from this device. Add these entries to that task."
    );
    first.reset();
    EXPECT_NE(this->configure_task(entry), nullptr);
}

/// @brief it should fail to configure a task on a WebSocket server that the Core does
/// not hold.
TEST_F(WebSocketConfigure, FailsOnMissingServer) {
    this->server.key = x::uuid::create();
    const auto status = this->configure(
        create_lines(*this->client, this->channel().key)
    );
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_NE(status.description.find("WebSocket server"), std::string::npos)
        << status.description;
}

/// @brief it should read the name, rack, and connection of a WebSocket server, with
/// the secret of its login.
TEST_F(WebSocketConfigure, RetrievesServer) {
    const auto key = create_secret(*this->client);
    this->server.key = x::uuid::UUID{};
    this->server.auth = http_auth::BearerAuth{.token = key};
    ASSERT_NIL(this->client->websocket.servers.create(this->server));
    const auto value = ASSERT_NIL_P(this->reader->read({key})).at(key);
    const auto dev = ASSERT_NIL_P(
        retrieve(*this->client, *this->reader, this->server.key.to_string())
    );
    EXPECT_EQ(dev.key, this->server.key.to_string());
    EXPECT_EQ(dev.name, "websocket server");
    EXPECT_EQ(dev.rack, this->server.rack);
    EXPECT_EQ(dev.props.url, "ws://127.0.0.1:1/");
    EXPECT_EQ(
        dev.props.headers,
        (std::vector<std::string>{"Authorization: Bearer " + value})
    );
}

/// @brief it should fail to read a WebSocket server that the Core does not hold.
TEST_F(WebSocketConfigure, RetrieveFailsOnMissingServer) {
    ASSERT_OCCURRED_AS_P(
        retrieve(*this->client, *this->reader, x::uuid::create().to_string()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should fail to read a WebSocket server with a key that is not a UUID.
TEST_F(WebSocketConfigure, RetrieveFailsOnInvalidKey) {
    const auto [dev, err] = retrieve(*this->client, *this->reader, "oven");
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "the WebSocket server key 'oven' is not a valid UUID");
}

/// @brief it should write the status that a task reports on a WebSocket server to the
/// Core, with the name and rack of the server.
TEST_F(WebSocketConfigure, WritesServerStatusToCore) {
    const auto report = report_status(
        this->ctx,
        ASSERT_NIL_P(
            retrieve(*this->client, *this->reader, this->server.key.to_string())
        )
    );
    report(transport::Reach::REACHED, x::errors::NIL);
    const auto reported = this->ctx->device_snapshot();
    ASSERT_EQ(reported.size(), 1);
    task::DeviceStatusCache cache(this->client, this->server.rack);
    cache.set(reported[0]);
    ASSERT_NIL(cache.flush());
    const auto stored = ASSERT_NIL_P(this->client->websocket.servers.retrieve(
        this->server.key,
        synnax::websocket::server::RetrieveOptions{.include_status = true}
    ));
    ASSERT_TRUE(stored.status.has_value());
    EXPECT_EQ(stored.status.value().name, "websocket server");
    EXPECT_EQ(stored.status.value().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stored.status.value().message, "Device connected");
    EXPECT_EQ(stored.status.value().details.server, this->server.key);
    EXPECT_EQ(stored.status.value().details.rack, this->server.rack);
    EXPECT_TRUE(stored.status.value().details.connected);
}
}
