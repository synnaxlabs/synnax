// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstddef>
#include <memory>
#include <mutex>
#include <string>
#include <variant>
#include <vector>

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/certificate/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/http/auth/types.gen.h"
#include "client/cpp/rack/types.gen.h"
#include "client/cpp/secret/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "client/cpp/tls/types.gen.h"
#include "client/cpp/websocket/json.gen.h"
#include "client/cpp/websocket/server/json.gen.h"
#include "client/cpp/websocket/server/types.gen.h"
#include "client/cpp/websocket/types.gen.h"
#include "x/cpp/base64/base64.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/bus/scan_task.h"
#include "driver/bus/testutil/configure.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/secret/secret.h"
#include "driver/secret/testutil/testutil.h"
#include "driver/task/status_cache.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"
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
        .name = make_unique_name("grant"),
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
class WebSocketConfigure : public bus::testutil::ServerConfigureFixture<
                               synnax::websocket::ReadConfig,
                               synnax::websocket::WriteConfig,
                               synnax::websocket::server::Status,
                               synnax::websocket::server::resource_id> {
protected:
    std::shared_ptr<secret::Reader> reader;
    synnax::websocket::server::Server server;
    std::mutex mu;
    /// @brief logins holds the Authorization header of each connection to peer, in
    /// order. Requires mu.
    std::vector<std::string> logins;
    /// @brief conn is the open connection to peer, or null. Requires mu.
    httplib::ws::WebSocket *conn = nullptr;
    testutil::Server peer;

    WebSocketConfigure():
        ServerConfigureFixture("websocket", READ_TASK_TYPE, WRITE_TASK_TYPE) {}

    void SetUp() override {
        const auto rack = ASSERT_NIL_P(
            this->client->racks.create("websocket_configure")
        );
        this->server = synnax::websocket::server::Server{
            .rack = rack.key,
            .name = make_unique_name("websocket server"),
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

    [[nodiscard]] x::uuid::UUID device() const override { return this->server.key; }

    /// @brief starts the peer, which reads each message on its route /feed until the
    /// connection closes, and creates the WebSocket server again with its address.
    void serve() {
        this->peer.http().WebSocket(
            "/feed",
            [this](const httplib::Request &req, httplib::ws::WebSocket &ws) {
                {
                    std::lock_guard lock(this->mu);
                    this->logins.push_back(req.get_header_value("Authorization"));
                    this->conn = &ws;
                }
                std::string msg;
                while (ws.read(msg) != httplib::ws::ReadResult::Fail) {}
                std::lock_guard lock(this->mu);
                this->conn = nullptr;
            }
        );
        this->peer.start();
        this->server.key = x::uuid::UUID{};
        this->server.handle.clear();
        this->server.name = make_unique_name("websocket server");
        this->server.address.port = this->peer.port();
        this->server.path = "/feed";
        ASSERT_NIL(this->client->websocket.servers.create(this->server));
    }

    /// @brief serves the peer, and makes the tasks log in to it with the bearer token
    /// in the file of token.
    void serve(const secret::testutil::FileSecret &token) {
        this->server.auth = http_auth::BearerAuth{.token = token.key};
        this->serve();
        this->reader = std::make_shared<secret::Reader>(token.reader(*this->client));
        this->factory = create_factory(this->reader);
    }

    /// @returns the logins so far, once there are at least n. The peer adds a login
    /// after it accepts the upgrade, so a task can start before the login is here.
    std::vector<std::string> sent(const std::size_t n) {
        const auto current = [this] {
            std::lock_guard lock(this->mu);
            return this->logins;
        };
        EXPECT_EVENTUALLY_GE_WITH_TIMEOUT(
            current().size(),
            n,
            std::chrono::seconds(10),
            std::chrono::milliseconds(10)
        );
        return current();
    }

    /// @brief starts tsk, and expects no error.
    void start(const std::unique_ptr<task::Task> &tsk) {
        ASSERT_NE(tsk, nullptr);
        this->ctx->clear();
        synnax::task::Command cmd{
            .type = synnax::task::START_CMD_TYPE,
            .key = "start",
        };
        tsk->exec(cmd, this->cancel);
        ASSERT_EVENTUALLY_EQ(
            this->ctx->last_status().variant,
            synnax::status::VARIANT_SUCCESS
        );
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

/// @brief it should refuse a Digest login.
TEST(ReadConnection, RefusesDigestLogin) {
    const synnax::websocket::server::Server server{
        .address = {.host = "feed.local"},
        .auth = http_auth::DigestAuth{.username = "user"},
    };
    const secret::Reader reader(nullptr, secret::Config{});
    const auto err = read_connection(server, reader).second;
    ASSERT_MATCHES(err, transport::CONFIG_ERROR);
    EXPECT_EQ(err.data(), "a WebSocket server cannot use a Digest login");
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
    this->expect_connected_while_running(tsk);
}

/// @brief it should mark the WebSocket server connected while its write task writes,
/// and not connected once the task stops.
TEST_F(WebSocketConfigure, MarksServerConnectedWhileWriteTaskWrites) {
    this->serve();
    const auto tsk = this->configure_write_task(
        create_setpoints(*this->client, this->channel().key)
    );
    this->expect_connected_while_running(tsk);
}

/// @brief it should warn that the device cannot be reached, with the error, while its
/// read task cannot connect.
TEST_F(WebSocketConfigure, WarnsDeviceUnreachableWhileReadTaskCannotConnect) {
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    this->expect_unreachable_while_running(
        tsk,
        "failed to connect to ws://127.0.0.1:1/: "
    );
}

/// @brief it should send the login in a file that changed while the task was stopped.
TEST_F(WebSocketConfigure, StartReadsLoginFileAgain) {
    const secret::testutil::FileSecret token(this->server.rack, "old");
    this->serve(token);
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    this->start(tsk);
    tsk->stop(false);
    token.write("new");
    this->start(tsk);
    tsk->stop(false);
    EXPECT_EQ(this->sent(2), (std::vector<std::string>{"Bearer old", "Bearer new"}));
}

/// @brief it should fail to start while the login file is missing.
TEST_F(WebSocketConfigure, StartFailsOnMissingLoginFile) {
    const secret::testutil::FileSecret token(this->server.rack, "old");
    this->serve(token);
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    ASSERT_NE(tsk, nullptr);
    token.remove();
    synnax::task::Command cmd{.type = synnax::task::START_CMD_TYPE, .key = "start"};
    tsk->exec(cmd, this->cancel);
    const auto status = this->ctx->last_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to start task");
    EXPECT_THAT(status.description, ::testing::StartsWith("Failed to read secret \""));
    EXPECT_EQ(this->sent(0), std::vector<std::string>{});
}

/// @brief it should restart a task on the connection that another task holds after the
/// login file changed.
TEST_F(WebSocketConfigure, RestartSharesConnectionAfterLoginFileChanged) {
    const secret::testutil::FileSecret token(this->server.rack, "old");
    this->serve(token);
    const auto read = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    const auto write = this->configure_write_task(
        create_setpoints(*this->client, this->channel().key)
    );
    this->start(read);
    this->start(write);
    write->stop(false);
    token.write("new");
    this->start(write);
    write->stop(false);
    read->stop(false);
    EXPECT_EQ(this->sent(1), (std::vector<std::string>{"Bearer old"}));
}

/// @brief it should open a lost connection again with the login that the start read, so
/// a reopen does not need the Core.
TEST_F(WebSocketConfigure, ReopenKeepsLoginOfStart) {
    const secret::testutil::FileSecret token(this->server.rack, "old");
    this->serve(token);
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    this->start(tsk);
    token.write("new");
    ASSERT_EQ(this->sent(1), (std::vector<std::string>{"Bearer old"}));
    {
        std::lock_guard lock(this->mu);
        ASSERT_NE(this->conn, nullptr);
        this->conn->close();
    }
    const auto logins = this->sent(2);
    tsk->stop(false);
    EXPECT_EQ(logins, (std::vector<std::string>{"Bearer old", "Bearer old"}));
}

/// @brief it should open a lost connection again with the login that the last start
/// read, when the tasks that share it restart one at a time.
TEST_F(WebSocketConfigure, ReopenSendsLoginOfLastStart) {
    const secret::testutil::FileSecret token(this->server.rack, "old");
    this->serve(token);
    const auto read = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    const auto write = this->configure_write_task(
        create_setpoints(*this->client, this->channel().key)
    );
    this->start(read);
    this->start(write);
    ASSERT_EQ(this->sent(1), (std::vector<std::string>{"Bearer old"}));
    token.write("new");
    write->stop(false);
    this->start(write);
    read->stop(false);
    this->start(read);
    {
        std::lock_guard lock(this->mu);
        ASSERT_NE(this->conn, nullptr);
        this->conn->close();
    }
    const auto logins = this->sent(2);
    read->stop(false);
    write->stop(false);
    EXPECT_EQ(logins, (std::vector<std::string>{"Bearer old", "Bearer new"}));
}

/// @brief it should log in with the secret of the grant that a connection test spends.
TEST_F(WebSocketConfigure, TestSpendsGrant) {
    const auto password = secret::testutil::create_secret(*this->client);
    this->server.auth = http_auth::BasicAuth{.username = "user", .password = password};
    this->serve();
    synnax::task::Task task{
        .name = make_unique_name("WebSocket Scanner"),
        .type = SCAN_TASK_TYPE,
    };
    const auto rack = ASSERT_NIL_P(this->client->racks.retrieve(this->server.rack));
    ASSERT_NIL(rack.tasks.create(task));
    const auto grant = secret::testutil::create_grant(
        rack.key,
        synnax::task::Command{
            .task = task.key,
            .type = bus::TEST_CONNECTION_CMD_TYPE,
            .key = "granted",
            .args = {{"device", this->server.to_json()}},
        },
        {password}
    );
    const auto
        scan = bus::testutil::configure(*this->factory, this->ctx, this->cancel, task);
    ASSERT_NE(scan, nullptr);
    synnax::task::Command carrier{
        .task = task.key,
        .type = bus::TEST_CONNECTION_CMD_TYPE,
        .key = "carrier",
        .args = {{"grant", grant.to_string()}},
    };
    scan->exec(carrier, this->cancel);
    const auto reply = this->ctx->last_status();
    bus::testutil::expect_passed(reply);
    EXPECT_EQ(reply.details.cmd, "carrier");
    const auto login = "user:" + std::string(x::x509::testutil::KEY);
    EXPECT_EQ(
        this->sent(1),
        std::vector<std::string>{"Basic " + x::base64::encode(login)}
    );
}

/// @brief it should test the connection of a server that a task has open with no second
/// connection, and connect again for another path.
TEST_F(WebSocketConfigure, TestsOpenServerWithoutSecondConnection) {
    this->serve();
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    this->start(tsk);
    ASSERT_EQ(this->sent(1).size(), 1);
    const auto test = [this] {
        return bus::testutil::test_connection(
            *this->factory,
            SCAN_TASK_TYPE,
            this->server.to_json()
        );
    };
    bus::testutil::expect_passed(test());
    EXPECT_EQ(this->sent(1).size(), 1);
    this->server.path = "/other";
    bus::testutil::expect_failed(test(), "failed to connect to ws://127.0.0.1:");
    tsk->stop(false);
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
    this->server.handle.clear();
    this->server.name = make_unique_name("websocket server");
    this->server.auth = http_auth::BearerAuth{.token = key};
    ASSERT_NIL(this->client->websocket.servers.create(this->server));
    const auto dev = ASSERT_NIL_P(
        retrieve(*this->client, *this->reader, this->server.key.to_string())
    );
    EXPECT_EQ(dev.key, this->server.key.to_string());
    EXPECT_EQ(dev.name, this->server.name);
    EXPECT_EQ(dev.rack, this->server.rack);
    EXPECT_EQ(dev.props.address.port, 1);
    EXPECT_EQ(std::get<http_auth::BearerAuth>(dev.props.auth).token, key);
}

/// @brief it should fail to read a WebSocket server whose login file is missing, so a
/// deploy fails before it replaces a running task.
TEST_F(WebSocketConfigure, RetrieveFailsOnMissingLoginFile) {
    const secret::testutil::FileSecret token(this->server.rack, "old");
    this->server.key = x::uuid::UUID{};
    this->server.handle.clear();
    this->server.name = make_unique_name("websocket server");
    this->server.auth = http_auth::BearerAuth{.token = token.key};
    ASSERT_NIL(this->client->websocket.servers.create(this->server));
    token.remove();
    ASSERT_OCCURRED_AS_P(
        retrieve(
            *this->client,
            token.reader(*this->client),
            this->server.key.to_string()
        ),
        x::fs::NOT_FOUND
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
    EXPECT_EQ(stored.status.value().name, this->server.name);
    EXPECT_EQ(stored.status.value().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stored.status.value().message, "Device connected");
    EXPECT_EQ(stored.status.value().details.server, this->server.key);
    EXPECT_EQ(stored.status.value().details.rack, this->server.rack);
    EXPECT_TRUE(stored.status.value().details.connected);
}
}
