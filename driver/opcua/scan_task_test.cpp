// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <filesystem>
#include <fstream>
#include <functional>
#include <memory>
#include <set>
#include <string>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/common/scan_task.h"
#include "driver/opcua/certificate/store.h"
#include "driver/opcua/errors/errors.h"
#include "driver/opcua/opcua.h"
#include "driver/opcua/scan_task.h"
#include "driver/opcua/testutil/server.h"
#include "driver/opcua/testutil/testutil.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/secret/testutil/testutil.h"

namespace driver::opcua {
namespace srv = ::synnax::opcua::server;

/// @returns a command of type for the server at endpoint.
synnax::task::Command
command(const std::string &type, const std::string &endpoint, x::json::json args = {}) {
    connection::Config conn_cfg;
    conn_cfg.endpoint = endpoint;
    args["connection"] = testutil::connection_json(conn_cfg);
    return {.type = type, .key = type + "_cmd", .args = args};
}

/// @brief handles a request in place of the client, which sends it only when the
/// handler calls next.
using Handler = std::function<std::pair<freighter::Context, x::errors::Error>(
    const freighter::Context &,
    freighter::Next &
)>;

/// @brief gives each request to route to handler.
class Interceptor final : public freighter::Middleware {
    std::string route;
    Handler handler;

public:
    Interceptor(std::string route, Handler handler):
        route(std::move(route)), handler(std::move(handler)) {}

    std::pair<freighter::Context, x::errors::Error>
    operator()(const freighter::Context context, freighter::Next &next) override {
        if (!context.target.path.contains(this->route)) return next(context);
        return this->handler(context, next);
    }
};

/// @returns a handler that gives the first request to handler and sends the others.
Handler first(Handler handler) {
    return [handler = std::move(handler), done = false](
               const freighter::Context &context,
               freighter::Next &next
           ) mutable {
        if (done) return next(context);
        done = true;
        return handler(context, next);
    };
}

const std::string CREATE_CERTIFICATE_ROUTE = "certificate/create";
const std::string RETRIEVE_CERTIFICATE_ROUTE = "certificate/retrieve";
const std::string DISPATCH_SERVER_ROUTE = "opcua/server/dispatch";

const std::string TRUSTED_AUTOMATICALLY = "Server certificate trusted automatically";

/// @brief lets the Core handle the request, then loses its reply.
std::pair<freighter::Context, x::errors::Error>
lose_reply(const freighter::Context &context, freighter::Next &next) {
    auto [res, err] = next(context);
    EXPECT_NIL(err);
    return {std::move(res), freighter::TIMEOUT};
}

/// @brief loses the request before the Core receives it.
std::pair<freighter::Context, x::errors::Error>
lose_request(const freighter::Context &context, freighter::Next &) {
    return {context, freighter::TIMEOUT};
}

class TestScanTask : public ::testing::Test {
protected:
    /// @brief the cancel token given to configure_task and exec.
    x::breaker::Breaker cancel;

    /// @brief the certificate that the secured server presents.
    static inline certificate::Identity server_id;
    /// @brief a certificate that no server presents.
    static inline certificate::Identity other_id;
    /// @brief a Store directory with one Driver identity. Each test copies it, since
    /// making a key takes seconds.
    static inline std::filesystem::path store_dir;

    std::shared_ptr<synnax::Synnax> client;
    std::shared_ptr<task::MockContext> ctx;
    std::filesystem::path dir;
    std::shared_ptr<certificate::Store> store;
    std::shared_ptr<connection::Pool> conn_pool;
    std::shared_ptr<secret::Reader> reader;
    std::unique_ptr<testutil::Server> server;
    std::unique_ptr<testutil::Server> secured_server;
    /// @brief the endpoint of secured_server, which no server listens on until
    /// start_secured_server.
    std::string secured_endpoint = "opc.tcp://localhost:9999";
    synnax::task::Task task;
    synnax::rack::Rack rack;

    static void SetUpTestSuite() {
        store_dir = std::filesystem::temp_directory_path() /
                    ("opcua-scan-store-" + x::uuid::create().to_string());
        ASSERT_NIL_P(
            certificate::Store(certificate::StoreConfig{.dir = store_dir}).current()
        );
        server_id = ASSERT_NIL_P(testutil::create_server_identity());
        other_id = ASSERT_NIL_P(testutil::create_server_identity());
    }

    static void TearDownTestSuite() { std::filesystem::remove_all(store_dir); }

    void SetUp() override {
        this->cancel.start();
        client = std::make_shared<synnax::Synnax>(new_test_client());
        ctx = std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        dir = std::filesystem::temp_directory_path() /
              ("opcua-scan-" + x::uuid::create().to_string());
        std::filesystem::copy(store_dir, dir, std::filesystem::copy_options::recursive);
        store = std::make_shared<certificate::Store>(
            certificate::StoreConfig{.dir = dir}
        );
        conn_pool = std::make_shared<connection::Pool>(store);

        rack = ASSERT_NIL_P(client->racks.create(
            "opc_scan_task_test_rack_" + x::uuid::create().to_string()
        ));
        reader = std::make_shared<secret::Reader>(
            std::make_shared<synnax::Synnax>(rack_client_config(*client, rack.key)),
            secret::Config{.rack = rack.key}
        );

        task = synnax::task::Task{
            .rack = rack.key,
            .name = make_unique_channel_name("OPC UA Scan Task Test"),
            .type = "opc_scan",
        };

        auto server_cfg = testutil::ServerConfig::create_default();
        server = std::make_unique<testutil::Server>(server_cfg);
        server->start();
        ASSERT_TRUE(server->wait_until_ready());
    }

    void TearDown() override {
        this->cancel.stop();
        if (secured_server) secured_server->stop();
        std::filesystem::remove_all(dir);
    }

    void start_secured_server(
        const certificate::Identity &id,
        std::vector<x::x509::Certificate> trusted_clients = {},
        std::vector<std::pair<std::string, std::string>> users = {},
        const std::uint32_t generated_variables = 0
    ) {
        auto cfg = testutil::ServerConfig::create_default();
        cfg.identity = id;
        cfg.trusted_clients = std::move(trusted_clients);
        cfg.users = std::move(users);
        cfg.generated_variables = generated_variables;
        secured_server = std::make_unique<testutil::Server>(cfg);
        secured_server->start();
        ASSERT_TRUE(secured_server->wait_until_ready());
        secured_endpoint = secured_server->endpoint();
    }

    /// @brief replaces the Store with an empty one that issues certificates inside the
    /// renewal window, so that renewal starts at once.
    void use_short_lived_store() {
        std::filesystem::remove_all(dir);
        store = std::make_shared<certificate::Store>(certificate::StoreConfig{
            .dir = dir,
            .validity = 30 * x::telem::DAY,
        });
        conn_pool = std::make_shared<connection::Pool>(store);
    }

    [[nodiscard]] connection::Config secured_config() const {
        connection::Config cfg;
        cfg.endpoint = this->secured_endpoint;
        cfg.security_mode = "SignAndEncrypt";
        cfg.security_policy = "Basic256Sha256";
        return cfg;
    }

    /// @returns the secured connection that logs in as "user" with the password in the
    /// secret with key.
    [[nodiscard]] connection::Config
    password_config(const synnax::secret::Key &key) const {
        auto cfg = secured_config();
        cfg.username = "user";
        cfg.password_secret = key;
        return cfg;
    }

    /// @returns the connection to the secured server with the given trust.
    [[nodiscard]] srv::Connection
    secured_connection(srv::Trust trust = srv::FirstUseTrust{}) const {
        srv::SignAndEncryptSecurity security;
        security.policy = srv::SECURITY_POLICY_BASIC_256_SHA_256;
        security.server_trust = std::move(trust);
        return {.endpoint = this->secured_endpoint, .security = security};
    }

    /// @returns the connection to the secured server that pins its certificate.
    [[nodiscard]] srv::Connection pinned_connection() const {
        return secured_connection(
            srv::PinnedTrust{
                .certificate = secret::testutil::create_certificate(
                    *this->client,
                    server_id.certificate.pem()
                ),
            }
        );
    }

    /// @brief creates a server on the rack that connects with conn.
    [[nodiscard]] srv::Server create_server(srv::Connection conn) const {
        srv::Server server{
            .rack = this->rack.key,
            .name = "Server " + x::uuid::create().to_string(),
            .connection = std::move(conn),
        };
        EXPECT_NIL(this->client->opcua.servers.create(server));
        return server;
    }

    /// @brief creates a secured server on the rack that logs in as "user" with the
    /// password in a new secret.
    [[nodiscard]] srv::Server create_password_server() const {
        auto conn = secured_connection();
        conn.auth = srv::UsernameAuth{
            .username = "user",
            .password = secret::testutil::create_secret(*this->client),
        };
        return create_server(conn);
    }

    /// @returns the status that the Core holds for server.
    [[nodiscard]] srv::Status stored_status(const srv::Server &server) const {
        const auto stored = ASSERT_NIL_P(
            this->client->opcua.servers.retrieve(server.key, {.include_status = true})
        );
        EXPECT_TRUE(stored.status.has_value());
        return stored.status.value_or(srv::Status{});
    }

    /// @returns the status of a command of type with args to the server at endpoint.
    [[nodiscard]] synnax::task::Status run_command(
        const std::string &type,
        const std::string &endpoint,
        x::json::json args,
        const x::telem::TimeSpan read_node_timeout =
            connection::Config{}.read_node_timeout
    ) const {
        Scanner scanner(
            ctx,
            task,
            conn_pool,
            store,
            std::make_shared<secret::Reader>(ctx->client, secret::Config{})
        );
        auto cmd = command(type, endpoint, std::move(args));
        cmd.args["connection"]["read_node_timeout"] = read_node_timeout.nanoseconds();
        const auto before = ctx->statuses.size();
        EXPECT_TRUE(scanner.exec(cmd, task, ctx));
        EXPECT_EQ(ctx->statuses.size(), before + 1);
        return ctx->statuses.back();
    }

    /// @brief starts a server that takes one node in each Read, and waits delay before
    /// it handles each request once conn_pool holds a connection to it.
    [[nodiscard]] std::unique_ptr<testutil::Server>
    start_one_node_server(const x::telem::TimeSpan delay) const {
        auto cfg = testutil::ServerConfig::create_default();
        cfg.max_nodes_per_read = 1;
        auto server = std::make_unique<testutil::Server>(cfg);
        server->start();
        EXPECT_TRUE(server->wait_until_ready());
        const auto status = this->run_command(
            READ_NODE_CMD_TYPE,
            server->endpoint(),
            {{"node_id", "NS=1;S=TestDouble"}}
        );
        EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS)
            << status.description;
        server->probe_delay = delay;
        return server;
    }

    /// @returns a scan task of task that scans with the fixture's pool, store, and
    /// reader.
    [[nodiscard]] std::unique_ptr<common::ScanTask> create_scan_task() const {
        return std::make_unique<common::ScanTask>(
            std::make_unique<Scanner>(ctx, task, conn_pool, store, reader),
            ctx,
            task,
            x::breaker::default_config(task.name),
            ScanTaskConfig{}
        );
    }

    /// @returns a context whose client logs in as the rack, as the Driver does, and
    /// gives each request to route to handler.
    [[nodiscard]] std::shared_ptr<task::MockContext>
    intercept(const std::string &route, Handler handler) const {
        return std::make_shared<task::MockContext>(
            std::make_shared<synnax::Synnax>(
                rack_client_config(*this->client, this->rack.key),
                std::vector<std::shared_ptr<freighter::Middleware>>{
                    std::make_shared<Interceptor>(route, std::move(handler))
                }
            ),
            ::driver::outbox::testutil::open(this->client->statuses)
        );
    }

    /// @returns the keys of the certificates in the Core with the PEM of id.
    [[nodiscard]] std::vector<synnax::certificate::Key>
    saved_keys(const certificate::Identity &id) const {
        std::vector<synnax::certificate::Key> keys;
        const auto all = ASSERT_NIL_P(
            this->client->certificates.retrieve(synnax::certificate::Where{})
        );
        for (const auto &c: all) {
            const auto *stored = std::get_if<synnax::certificate::StoredCertificate>(
                &c
            );
            if (stored != nullptr && stored->pem == id.certificate.pem())
                keys.push_back(stored->key);
        }
        return keys;
    }

    /// @returns the key of the certificate that server pins, or nil for none.
    [[nodiscard]] synnax::certificate::Key pinned_key(const srv::Server &server) const {
        const auto stored = ASSERT_NIL_P(
            this->client->opcua.servers.retrieve(server.key)
        );
        const auto *trust = std::get_if<srv::PinnedTrust>(
            &std::get<srv::SignAndEncryptSecurity>(stored.connection.security)
                 .server_trust
        );
        return trust == nullptr ? synnax::certificate::Key{} : trust->certificate;
    }

    /// @brief starts the secured server with a certificate that the Core does not hold,
    /// since a scan pins one that it holds.
    /// @returns the identity of the server.
    certificate::Identity start_new_secured_server() {
        auto id = ASSERT_NIL_P(testutil::create_server_identity());
        this->start_secured_server(id);
        return id;
    }

    /// @brief saves the record of the Driver certificate, so that the next certificate
    /// that a scan creates is one of a server.
    void save_driver_certificate() const {
        Scanner scanner(ctx, task, conn_pool, store, reader);
        ASSERT_NIL(scanner.scan({}));
    }

    /// @brief scans twice, and expects the first scan to fail to pin server and the
    /// second one to pin the only certificate that the Core holds with the PEM of id.
    void expect_second_scan_pins(
        const std::shared_ptr<task::MockContext> &scan_ctx,
        const srv::Server &server,
        const certificate::Identity &id
    ) const {
        Scanner scanner(scan_ctx, task, conn_pool, store, reader);
        EXPECT_EQ(scan(scanner, server).message, "Failed to save server certificate");
        const auto saved = saved_keys(id);
        ASSERT_EQ(saved.size(), 1);
        const auto status = scan(scanner, server);
        EXPECT_EQ(status.message, TRUSTED_AUTOMATICALLY) << status.description;
        EXPECT_EQ(saved_keys(id), saved);
        EXPECT_EQ(pinned_key(server), saved[0]);
    }

    /// @brief runs one scan and returns the status that it saved for server.
    [[nodiscard]] srv::Status scan(Scanner &scanner, const srv::Server &server) const {
        EXPECT_NIL(scanner.scan({}));
        return stored_status(server);
    }
};

/// @brief it should browse and return OPC UA server nodes.
TEST_F(TestScanTask, testBasicScan) {
    const auto scan_task = this->create_scan_task();

    auto cmd = command(BROWSE_CMD_TYPE, server->endpoint());
    cmd.task = task.key;
    cmd.key = "scan_cmd";

    scan_task->exec(cmd, this->cancel);

    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(state.details.cmd, "scan_cmd");
    EXPECT_EQ(state.variant, synnax::status::VARIANT_SUCCESS);

    ASSERT_TRUE(state.details.data.has_value());
    const auto &data = state.details.data.value();
    ASSERT_TRUE(data.contains("channels"));
    auto channels = data.at("channels");
    ASSERT_TRUE(channels.is_array());
    EXPECT_GE(channels.size(), 11);

    bool found_boolean = false;
    bool found_uint16 = false;
    bool found_float = false;
    bool found_double = false;
    bool found_double_array = false;

    for (const auto &ch: channels) {
        ASSERT_TRUE(ch.contains("name"));
        ASSERT_TRUE(ch.contains("node_id"));
        ASSERT_TRUE(ch.contains("data_type"));
        ASSERT_TRUE(ch.contains("node_class"));

        const auto name = ch["name"].get<std::string>();
        if (name == "TestBoolean") {
            found_boolean = true;
            EXPECT_EQ(ch["data_type"], "boolean");
            EXPECT_EQ(ch["node_class"], "Variable");
        } else if (name == "TestUInt16") {
            found_uint16 = true;
            EXPECT_EQ(ch["data_type"], "uint16");
            EXPECT_EQ(ch["node_class"], "Variable");
        } else if (name == "TestFloat") {
            found_float = true;
            EXPECT_EQ(ch["data_type"], "float32");
            EXPECT_EQ(ch["node_class"], "Variable");
        } else if (name == "TestDouble") {
            found_double = true;
            EXPECT_EQ(ch["data_type"], "float64");
            EXPECT_EQ(ch["node_class"], "Variable");
            EXPECT_FALSE(ch["is_array"].get<bool>());
        } else if (name == "TestDoubleArray") {
            found_double_array = true;
            EXPECT_EQ(ch["data_type"], "float64");
            EXPECT_TRUE(ch["is_array"].get<bool>());
        }
    }

    EXPECT_TRUE(found_boolean);
    EXPECT_TRUE(found_uint16);
    EXPECT_TRUE(found_float);
    EXPECT_TRUE(found_double);
    EXPECT_TRUE(found_double_array);
}

/// @brief it should reuse pooled connections for multiple scans.
TEST_F(TestScanTask, testConnectionPooling) {
    const auto scan_task = this->create_scan_task();

    auto cmd1 = command(BROWSE_CMD_TYPE, server->endpoint());
    cmd1.task = task.key;
    cmd1.key = "scan_cmd_1";

    scan_task->exec(cmd1, this->cancel);
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_SUCCESS);

    auto cmd2 = cmd1;
    cmd2.key = "scan_cmd_2";

    scan_task->exec(cmd2, this->cancel);
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 2);
    EXPECT_EQ(ctx->statuses[1].variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should successfully test connection to OPC UA server.
TEST_F(TestScanTask, testTestConnection) {
    const auto scan_task = this->create_scan_task();

    auto cmd = command(TEST_CONNECTION_CMD_TYPE, server->endpoint());
    cmd.task = task.key;
    cmd.key = "test_conn_cmd";

    scan_task->exec(cmd, this->cancel);

    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(state.details.cmd, "test_conn_cmd");
    EXPECT_EQ(state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(state.message, "Connected to server");
}

/// @brief it should test the connection of a stored server sent as server_connection.
TEST_F(TestScanTask, testTestServerConnection) {
    const auto scan_task = this->create_scan_task();
    synnax::task::Command cmd{
        .task = task.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "test_server_conn_cmd",
        .args = {{"server_connection", {{"endpoint", server->endpoint()}}}},
    };
    scan_task->exec(cmd, this->cancel);
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.details.cmd, "test_server_conn_cmd");
    EXPECT_EQ(state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(state.message, "Connected to server");
}

/// @brief it should reject a server_connection with a node read timeout of zero.
TEST_F(TestScanTask, testTestServerConnectionZeroReadNodeTimeout) {
    const auto scan_task = this->create_scan_task();
    synnax::task::Command cmd{
        .task = task.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "test_zero_timeout_cmd",
        .args = {
            {"server_connection",
             {{"endpoint", server->endpoint()}, {"read_node_timeout", 0}}}
        },
    };
    scan_task->exec(cmd, this->cancel);
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->statuses[0].message, "Failed to parse test command");
}

/// @brief it should return error for invalid connection endpoint.
TEST_F(TestScanTask, testInvalidConnection) {
    const auto scan_task = this->create_scan_task();

    auto cmd = command(BROWSE_CMD_TYPE, "opc.tcp://localhost:9999");
    cmd.task = task.key;
    cmd.key = "invalid_scan_cmd";

    scan_task->exec(cmd, this->cancel);

    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(state.details.cmd, "invalid_scan_cmd");
    EXPECT_EQ(state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(state.message, "Failed to connect to server");
}

/// @brief it should browse from a node ID with no namespace, and print node IDs with
/// the URI of their namespace.
TEST_F(TestScanTask, testBrowsePrintsNamespaceURIs) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto cmd = command(BROWSE_CMD_TYPE, server->endpoint(), {{"node_id", "i=85"}});
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    ASSERT_EQ(state.variant, synnax::status::VARIANT_SUCCESS) << state.description;
    const x::json::json data = state.details.data.value();
    EXPECT_FALSE(data.at("truncated").get<bool>());
    const auto &channels = data.at("channels");
    const auto it = std::ranges::find_if(channels, [](const auto &ch) {
        return ch["name"] == "TestBoolean";
    });
    ASSERT_NE(it, channels.end());
    EXPECT_EQ((*it)["node_id"], "nsu=urn:open62541.server.application;s=TestBoolean");
}

/// @brief it should print the URI of a namespace that the server added after the
/// connection opened.
TEST_F(TestScanTask, testBrowsePrintsNamespaceAddedAfterConnect) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto cmd = command(BROWSE_CMD_TYPE, server->endpoint(), {{"node_id", "i=85"}});
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    UA_Float value = 5.0f;
    UA_Variant variant;
    UA_Variant_setScalar(&variant, &value, &UA_TYPES[UA_TYPES_FLOAT]);
    server->add_namespace(
        "urn:late",
        {{0, "Late", &UA_TYPES[UA_TYPES_FLOAT], variant, "Late"}}
    );
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 2);
    const auto &state = ctx->statuses[1];
    ASSERT_EQ(state.variant, synnax::status::VARIANT_SUCCESS) << state.description;
    const auto channels = x::json::json(state.details.data.value()).at("channels");
    const auto it = std::ranges::find_if(channels, [](const auto &ch) {
        return ch["name"] == "Late";
    });
    ASSERT_NE(it, channels.end());
    EXPECT_EQ((*it)["node_id"], "nsu=urn:late;s=Late");
    EXPECT_EQ(conn_pool->size(), 1);
}

/// @brief it should fail to browse from a node in a namespace that the server lacks.
TEST_F(TestScanTask, testBrowseUnknownNamespace) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto cmd = command(
        BROWSE_CMD_TYPE,
        server->endpoint(),
        {{"node_id", "nsu=urn:missing;i=85"}}
    );
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(state.message, "Failed to browse nodes");
    EXPECT_EQ(state.description, "The server has no namespace urn:missing.");
}

/// @brief it should list the endpoints of a server without opening a Session, and close
/// its channel.
TEST_F(TestScanTask, testGetEndpoints) {
    start_secured_server(server_id);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto cmd = command(GET_ENDPOINTS_CMD_TYPE, secured_server->endpoint());
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    ASSERT_EQ(state.variant, synnax::status::VARIANT_SUCCESS) << state.description;
    EXPECT_EQ(state.message, "Received endpoints");
    const auto endpoints = x::json::json(state.details.data.value()).at("endpoints");
    const auto find = [&](const std::string &mode, const std::string &policy) {
        return std::ranges::find_if(endpoints, [&](const auto &e) {
            return e["security_mode"] == mode && e["security_policy"] == policy;
        });
    };
    const auto none = find("None", "None");
    ASSERT_NE(none, endpoints.end());
    EXPECT_FALSE((*none)["url"].get<std::string>().empty());
    const auto tokens = (*none)["user_token_types"].get<std::vector<std::string>>();
    EXPECT_NE(std::ranges::find(tokens, "anonymous"), tokens.end());
    const auto secured = find("SignAndEncrypt", "Basic256Sha256");
    ASSERT_NE(secured, endpoints.end());
    EXPECT_GT(
        (*secured)["security_level"].get<int>(),
        (*none)["security_level"].get<int>()
    );
    EXPECT_NE(find("Sign", "Basic256Sha256"), endpoints.end());
    EXPECT_EQ(conn_pool->size(), 0);
    EXPECT_EQ(secured_server->sessions_created.load(), 0);
    ASSERT_EVENTUALLY_EQ(secured_server->channels.load(), 0);
}

/// @brief it should fail to list the endpoints of a server that does not answer.
TEST_F(TestScanTask, testGetEndpointsUnreachable) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto cmd = command(GET_ENDPOINTS_CMD_TYPE, "opc.tcp://localhost:9999");
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->statuses[0].message, "Failed to get endpoints");
}

/// @brief Tests that exec() returns false for unknown commands.
TEST_F(TestScanTask, testExecReturnsFalseForUnknownCommand) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    synnax::task::Command cmd{.task = task.key, .type = "unknown_command"};
    bool handled = scanner.exec(cmd, task, ctx);
    EXPECT_FALSE(handled);
}

/// @brief it should check the health of each server on the rack and save its status.
TEST_F(TestScanTask, testScanChecksServerHealth) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server({.endpoint = this->server->endpoint()});
    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Server connected");
    EXPECT_EQ(status.name, server.name);
    EXPECT_EQ(status.details.rack, rack.key);
    EXPECT_EQ(status.details.server, server.key);
    EXPECT_TRUE(status.details.connected);
}

/// @brief it should leave the servers on other racks alone.
TEST_F(TestScanTask, testScanSkipsOtherRacks) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto other = ASSERT_NIL_P(client->racks.create("opc_scan_task_other_rack"));
    srv::Server server{
        .rack = other.key,
        .name = make_unique_name("Other Rack Server"),
        .connection = {.endpoint = this->server->endpoint()},
    };
    ASSERT_NIL(client->opcua.servers.create(server));
    EXPECT_EQ(scan(scanner, server).message, "Waiting for the Driver");
}

/// @brief it should not open a session of its own when a task received a reply from the
/// server since the last check, and open one when no task did.
TEST_F(TestScanTask, testHealthCheckRidesTaskSession) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server({.endpoint = this->server->endpoint()});
    const auto task_conn = ASSERT_NIL_P(
        conn_pool->acquire(connection::from_server(server.connection), "[test] ")
    );
    EXPECT_EQ(scan(scanner, server).message, "Server connected");
    EXPECT_EQ(conn_pool->size(), 1);
    EXPECT_EQ(scan(scanner, server).message, "Server connected");
    EXPECT_EQ(conn_pool->size(), 2);
}

/// @brief it should probe the server on each scan when no task gets replies, so the
/// reply to its own probe does not hide an outage on the next scan.
TEST_F(TestScanTask, testHealthCheckProbesEachScan) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server({.endpoint = this->server->endpoint()});
    EXPECT_EQ(scan(scanner, server).message, "Server connected");
    this->server->stop();
    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to reach server");
    EXPECT_FALSE(status.details.connected);
}

/// @brief it should report a server that goes down and comes back up.
TEST_F(TestScanTask, testHealthCheckDetectsConnectionStateChanges) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server({.endpoint = this->server->endpoint()});
    EXPECT_EQ(scan(scanner, server).variant, synnax::status::VARIANT_SUCCESS);
    this->server->stop();
    const auto down = scan(scanner, server);
    EXPECT_EQ(down.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(down.message, "Failed to reach server");
    auto server_cfg = testutil::ServerConfig::create_default();
    server_cfg.port = this->server->port();
    this->server = std::make_unique<testutil::Server>(server_cfg);
    this->server->start();
    ASSERT_TRUE(this->server->wait_until_ready());
    const auto up = scan(scanner, server);
    EXPECT_EQ(up.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(up.message, "Server connected");
}

/// @brief it should reply with a server certificate that the command does not trust,
/// and connect once the command trusts that certificate.
TEST_F(TestScanTask, testTestConnectionUntrustedCertificate) {
    start_secured_server(server_id);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto conn_cfg = secured_config();
    synnax::task::Command cmd{
        .task = task.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "untrusted_cmd",
        .args = {{"connection", testutil::connection_json(conn_cfg)}},
    };
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto rejected = ctx->statuses[0];
    EXPECT_EQ(rejected.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(rejected.message, "Server certificate not trusted");
    EXPECT_EQ(
        rejected.description,
        "The Driver does not trust the server certificate " +
            server_id.certificate.thumbprint() +
            " yet. Compare the thumbprint with the certificate on the server, then "
            "trust it."
    );
    ASSERT_TRUE(rejected.details.data.has_value());
    EXPECT_EQ(
        x::json::json(rejected.details.data.value()),
        x::json::json(
            {{"server_certificate", certificate::info(server_id.certificate).to_json()}}
        )
    );

    conn_cfg.server_certificate_item = secret::testutil::create_certificate(
        *this->client,
        server_id.certificate.pem()
    );
    cmd.key = "trusted_cmd";
    cmd.args = {{"connection", testutil::connection_json(conn_cfg)}};
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 2);
    EXPECT_EQ(ctx->statuses[1].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->statuses[1].message, "Connected to server");
}

/// @brief it should mark a reply when the server rejects the Driver certificate.
TEST_F(TestScanTask, testTestConnectionDriverCertificateRejected) {
    start_secured_server(server_id, {other_id.certificate});
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto conn_cfg = secured_config();
    conn_cfg.server_certificate_item = secret::testutil::create_certificate(
        *this->client,
        server_id.certificate.pem()
    );
    synnax::task::Command cmd{
        .task = task.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "rejected_cmd",
        .args = {{"connection", testutil::connection_json(conn_cfg)}},
    };
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &status = ctx->statuses[0];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Server rejected the Driver certificate");
    ASSERT_TRUE(status.details.data.has_value());
    EXPECT_EQ(
        x::json::json(status.details.data.value()),
        x::json::json({{"client_certificate_rejected", true}})
    );
}

/// @brief it should pin the first certificate of a secured server that trusts the
/// first one, and keep using its connection once the server pins that certificate.
TEST_F(TestScanTask, testHealthCheckTrustsFirstCertificate) {
    const auto id = start_new_secured_server();
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server(secured_connection());
    auto status = scan(scanner, server);
    EXPECT_EQ(status.message, TRUSTED_AUTOMATICALLY) << status.description;
    EXPECT_TRUE(status.details.connected);
    const auto stored = ASSERT_NIL_P(client->opcua.servers.retrieve(server.key));
    const auto &channel = std::get<srv::SignAndEncryptSecurity>(
        stored.connection.security
    );
    const auto &trust = std::get<srv::PinnedTrust>(channel.server_trust);
    EXPECT_TRUE(trust.unconfirmed);
    const auto pinned = std::get<synnax::certificate::StoredCertificate>(
        ASSERT_NIL_P(this->client->certificates.retrieve(trust.certificate))
    );
    EXPECT_EQ(pinned.name, server.name + " server certificate");
    EXPECT_EQ(pinned.pem, id.certificate.pem());
    EXPECT_FALSE(pinned.private_key.has_value());

    status = scan(scanner, server);
    EXPECT_EQ(status.message, TRUSTED_AUTOMATICALLY);
    EXPECT_EQ(conn_pool->size(), 1);
}

/// @brief it should warn about a server certificate that the Driver trusted
/// automatically until a person confirms it.
TEST_F(TestScanTask, testAutomaticTrustWarnsUntilConfirmed) {
    const auto id = start_new_secured_server();
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server(secured_connection());
    for (int i = 0; i < 2; i++) {
        const auto status = scan(scanner, server);
        EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
        EXPECT_EQ(status.message, TRUSTED_AUTOMATICALLY);
        EXPECT_TRUE(status.description.contains(id.certificate.thumbprint()))
            << status.description;
        EXPECT_TRUE(status.details.connected);
    }
    ASSERT_NIL_P(client->opcua.servers.dispatch(
        server.key,
        {srv::pin({
            .endpoint = secured_endpoint,
            .policy = srv::SECURITY_POLICY_BASIC_256_SHA_256,
            .certificate = pinned_key(server),
        })}
    ));
    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    EXPECT_EQ(status.message, "Server connected");
}

/// @brief it should keep the pinned certificate when the reply of the pin is lost.
TEST_F(TestScanTask, testPinReplyLost) {
    const auto id = start_new_secured_server();
    expect_second_scan_pins(
        intercept(DISPATCH_SERVER_ROUTE, first(lose_reply)),
        create_server(secured_connection()),
        id
    );
}

/// @brief it should pin the certificate of an earlier pin that never reached the Core.
TEST_F(TestScanTask, testPinRequestLost) {
    const auto id = start_new_secured_server();
    expect_second_scan_pins(
        intercept(DISPATCH_SERVER_ROUTE, first(lose_request)),
        create_server(secured_connection()),
        id
    );
}

/// @brief it should pin the certificate of an earlier create whose reply was lost.
TEST_F(TestScanTask, testCreateCertificateReplyLost) {
    save_driver_certificate();
    const auto id = start_new_secured_server();
    expect_second_scan_pins(
        intercept(CREATE_CERTIFICATE_ROUTE, first(lose_reply)),
        create_server(secured_connection()),
        id
    );
}

/// @brief it should pin the certificate of an earlier pin that the Core refused.
TEST_F(TestScanTask, testPinRefused) {
    const auto id = start_new_secured_server();
    const auto server = create_server(secured_connection());
    const auto refuse = [&](const freighter::Context &context, freighter::Next &next) {
        const auto &servers = this->client->opcua.servers;
        ASSERT_NIL_P(servers.dispatch(server.key, {srv::disable_validation({})}));
        auto res = next(context);
        ASSERT_NIL_P(servers.dispatch(server.key, {srv::reset_trust({})}));
        return res;
    };
    expect_second_scan_pins(
        intercept(DISPATCH_SERVER_ROUTE, first(refuse)),
        server,
        id
    );
}

/// @brief it should save a new certificate when the server presents another one than
/// the one that an earlier scan saved.
TEST_F(TestScanTask, testServerCertificateChangesBeforePin) {
    save_driver_certificate();
    const auto old_id = start_new_secured_server();
    const auto server = create_server(secured_connection());
    Scanner scanner(
        intercept(CREATE_CERTIFICATE_ROUTE, first(lose_reply)),
        task,
        conn_pool,
        store,
        reader
    );
    EXPECT_EQ(scan(scanner, server).message, "Failed to save server certificate");
    secured_server->stop();
    const auto new_id = start_new_secured_server();
    ASSERT_NIL_P(client->opcua.servers.dispatch(
        server.key,
        {srv::set({.path = {"connection", "endpoint"}, .value = secured_endpoint})}
    ));

    const auto status = scan(scanner, server);
    EXPECT_EQ(status.message, TRUSTED_AUTOMATICALLY) << status.description;
    const auto saved = saved_keys(new_id);
    ASSERT_EQ(saved.size(), 1);
    EXPECT_EQ(pinned_key(server), saved[0]);
    EXPECT_EQ(saved_keys(old_id).size(), 1);
}

/// @brief it should not pin a certificate that has a private key.
TEST_F(TestScanTask, testPinSkipsCertificateWithPrivateKey) {
    const auto id = start_new_secured_server();
    const auto keyed = secret::testutil::create_stored_certificate(
        *client,
        id.certificate.pem(),
        id.private_key
    );
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server(secured_connection());
    EXPECT_EQ(scan(scanner, server).message, TRUSTED_AUTOMATICALLY);
    const auto pinned = pinned_key(server);
    EXPECT_FALSE(pinned.is_nil());
    EXPECT_NE(pinned, keyed.key);
}

/// @brief it should read the certificates once in a scan that pins several servers, and
/// pin the servers that present one certificate to one record.
TEST_F(TestScanTask, testPinSeveralServers) {
    const auto id = start_new_secured_server();
    int reads = 0;
    Scanner scanner(
        intercept(
            RETRIEVE_CERTIFICATE_ROUTE,
            [&reads](const freighter::Context &context, freighter::Next &next) {
                reads++;
                return next(context);
            }
        ),
        task,
        conn_pool,
        store,
        reader
    );
    // The first scan also reads the records of the Driver certificate.
    ASSERT_NIL(scanner.scan({}));
    reads = 0;
    const auto a = create_server(secured_connection());
    const auto b = create_server(secured_connection());
    ASSERT_NIL(scanner.scan({}));
    EXPECT_EQ(reads, 1);
    const auto saved = saved_keys(id);
    ASSERT_EQ(saved.size(), 1);
    EXPECT_EQ(pinned_key(a), saved[0]);
    EXPECT_EQ(pinned_key(b), saved[0]);

    ASSERT_NIL(scanner.scan({}));
    EXPECT_EQ(reads, 1);
}

/// @brief it should save no certificate in a scan that cannot read the stored ones, and
/// pin each server at the next scan.
TEST_F(TestScanTask, testPinWaitsForCertificateRead) {
    const auto id = start_new_secured_server();
    bool lose = false;
    int reads = 0;
    Scanner scanner(
        intercept(
            RETRIEVE_CERTIFICATE_ROUTE,
            [&](const freighter::Context &context, freighter::Next &next) {
                if (!lose) return next(context);
                reads++;
                return lose_request(context, next);
            }
        ),
        task,
        conn_pool,
        store,
        reader
    );
    // The first scan reads the records of the Driver certificate, which no later scan
    // reads again.
    ASSERT_NIL(scanner.scan({}));
    const std::vector servers{
        create_server(secured_connection()),
        create_server(secured_connection()),
    };
    lose = true;
    ASSERT_NIL(scanner.scan({}));
    lose = false;
    EXPECT_EQ(reads, 1);
    EXPECT_TRUE(saved_keys(id).empty());
    for (const auto &server: servers) {
        EXPECT_EQ(stored_status(server).message, "Failed to save server certificate");
        EXPECT_TRUE(pinned_key(server).is_nil());
    }

    ASSERT_NIL(scanner.scan({}));
    const auto saved = saved_keys(id);
    ASSERT_EQ(saved.size(), 1);
    for (const auto &server: servers) {
        EXPECT_EQ(stored_status(server).message, TRUSTED_AUTOMATICALLY);
        EXPECT_EQ(pinned_key(server), saved[0]);
    }
}

/// @brief it should log in to a server with the password in its secret.
TEST_F(TestScanTask, testHealthCheckReadsPassword) {
    start_secured_server(server_id, {}, {{"user", x::x509::testutil::KEY}});
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto status = scan(scanner, create_password_server());
    EXPECT_EQ(status.message, TRUSTED_AUTOMATICALLY) << status.description;
}

/// @brief it should report a server whose password secret it cannot read.
TEST_F(TestScanTask, testHealthCheckMissingPassword) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto conn = secured_connection();
    conn.auth = srv::UsernameAuth{
        .username = "user",
        .password = secret::testutil::create_file_secret(rack.key, "password"),
    };
    const auto status = scan(scanner, create_server(conn));
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to read password");
    EXPECT_TRUE(status.description.starts_with("Cannot read secret \""))
        << status.description;
    EXPECT_FALSE(status.details.connected);
}

/// @brief it should report a server whose pinned certificate file is missing.
TEST_F(TestScanTask, testHealthCheckMissingCertificate) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    synnax::certificate::Certificate missing = synnax::certificate::FileCertificate{};
    auto &file = std::get<synnax::certificate::FileCertificate>(missing);
    file.name = "Missing " + x::uuid::create().to_string();
    file.path = (dir / "missing.der").string();
    file.rack = rack.key;
    ASSERT_NIL(client->certificates.create(missing));
    const auto status = scan(
        scanner,
        create_server(secured_connection(srv::PinnedTrust{.certificate = file.key}))
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to read certificate");
    EXPECT_TRUE(status.description.starts_with(
        "Failed to read certificate \"" + file.name + "\""
    )) << status.description;
    EXPECT_FALSE(status.details.connected);
}

/// @brief it should browse, find variables on, and read a node of a stored server with
/// the password in its secret.
TEST_F(TestScanTask, testServerCommandsReadPassword) {
    start_secured_server(server_id, {}, {{"user", x::x509::testutil::KEY}}, 1);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_password_server();
    ASSERT_EQ(scan(scanner, server).message, TRUSTED_AUTOMATICALLY);
    const std::vector<std::tuple<std::string, std::string, std::string>> cases{
        {BROWSE_CMD_TYPE, "i=85", "Browsed nodes"},
        {BROWSE_VARIABLES_CMD_TYPE, "NS=1;S=Generated", "Found variables"},
        {READ_NODE_CMD_TYPE, "NS=1;S=TestDouble", "Read node"},
    };
    for (const auto &[type, node_id, message]: cases) {
        ctx->statuses.clear();
        synnax::task::Command cmd{
            .type = type,
            .key = type + "_cmd",
            .args = {{"device", server.key.to_string()}, {"node_id", node_id}},
        };
        ASSERT_TRUE(scanner.exec(cmd, task, ctx));
        ASSERT_EQ(ctx->statuses.size(), 1);
        const auto &state = ctx->statuses[0];
        EXPECT_EQ(state.variant, synnax::status::VARIANT_SUCCESS)
            << type << ": " << state.description;
        EXPECT_EQ(state.message, message);
    }
}

/// @brief it should not browse, find variables on, or read a node of a stored server
/// until the health check pins its certificate.
TEST_F(TestScanTask, testServerCommandsWaitForPin) {
    start_secured_server(server_id, {}, {}, 1);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server(secured_connection());
    const std::vector<std::pair<std::string, std::string>> cases{
        {BROWSE_CMD_TYPE, "i=85"},
        {BROWSE_VARIABLES_CMD_TYPE, "NS=1;S=Generated"},
        {READ_NODE_CMD_TYPE, "NS=1;S=TestDouble"},
    };
    for (const auto &[type, node_id]: cases) {
        ctx->statuses.clear();
        synnax::task::Command cmd{
            .type = type,
            .key = type + "_cmd",
            .args = {{"device", server.key.to_string()}, {"node_id", node_id}},
        };
        ASSERT_TRUE(scanner.exec(cmd, task, ctx));
        ASSERT_EQ(ctx->statuses.size(), 1);
        const auto &state = ctx->statuses[0];
        EXPECT_EQ(state.variant, synnax::status::VARIANT_ERROR) << type;
        EXPECT_EQ(state.message, "Failed to connect to server") << type;
        EXPECT_EQ(state.description, errors::SERVER_CERTIFICATE_UNPINNED.data())
            << type;
    }
    ASSERT_EQ(conn_pool->size(), 0);
}

/// @brief it should log in with the password of the grant that a test command spends.
TEST_F(TestScanTask, testTestConnectionSpendsGrant) {
    start_secured_server(server_id, {}, {{"user", x::x509::testutil::KEY}});
    ASSERT_NIL(rack.tasks.create(task));
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto key = secret::testutil::create_secret(*client);
    auto cfg = password_config(key);
    cfg.server_certificate_item = secret::testutil::create_certificate(
        *this->client,
        server_id.certificate.pem()
    );
    const auto grant = secret::testutil::create_grant(
        rack.key,
        synnax::task::Command{
            .task = task.key,
            .type = TEST_CONNECTION_CMD_TYPE,
            .key = "granted",
            .args = {{"connection", testutil::connection_json(cfg)}},
        },
        {key}
    );
    synnax::task::Command cmd{
        .task = task.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "carrier",
        .args = {{"grant", grant.to_string()}},
    };
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.variant, synnax::status::VARIANT_SUCCESS) << state.description;
    EXPECT_EQ(state.message, "Connected to server");
    EXPECT_EQ(state.details.cmd, "carrier");
}

/// @brief it should refuse a command that sends a connection with a password and no
/// grant, so that a command cannot send a saved password to any server.
TEST_F(TestScanTask, testSentPasswordNeedsGrant) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto cfg = password_config(secret::testutil::create_secret(*client));
    for (const auto &type: {TEST_CONNECTION_CMD_TYPE, BROWSE_CMD_TYPE}) {
        ctx->statuses.clear();
        synnax::task::Command cmd{
            .type = type,
            .key = type + "_cmd",
            .args = {{"connection", testutil::connection_json(cfg)}},
        };
        ASSERT_TRUE(scanner.exec(cmd, task, ctx));
        ASSERT_EQ(ctx->statuses.size(), 1);
        const auto &state = ctx->statuses[0];
        EXPECT_EQ(state.variant, synnax::status::VARIANT_ERROR);
        EXPECT_EQ(state.message, "Failed to connect to server");
        EXPECT_EQ(
            state.description,
            "The command sends a connection with a password, so it must carry a grant."
        );
    }
}

/// @brief it should refuse a command that sends a connection with a client certificate
/// and no grant, so that a command cannot present a saved certificate to any server.
TEST_F(TestScanTask, testSentClientCertificateNeedsGrant) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto own = secret::testutil::create_stored_certificate(*client);
    auto cfg = secured_config();
    cfg.client_certificate_item = own.key;
    synnax::task::Command cmd{
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "client_certificate_cmd",
        .args = {{"connection", testutil::connection_json(cfg)}},
    };
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(
        state.description,
        "The command sends a connection with a client certificate, so it must carry "
        "a grant."
    );
}

/// @brief it should test an unsecured connection that names a client certificate
/// without a grant or a read of the certificate, since the connection presents none.
TEST_F(TestScanTask, testUnsecuredClientCertificateNeedsNoGrant) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    connection::Config cfg;
    cfg.endpoint = server->endpoint();
    cfg.client_certificate_item = x::uuid::create();
    synnax::task::Command cmd{
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "unsecured_cmd",
        .args = {{"connection", testutil::connection_json(cfg)}},
    };
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.variant, synnax::status::VARIANT_SUCCESS) << state.description;
    EXPECT_EQ(state.message, "Connected to server");
}

/// @brief it should trust a server certificate that has a private key without a grant,
/// since it reads only the certificate and never its key.
TEST_F(TestScanTask, testServerCertificateWithKeyNeedsNoGrant) {
    start_secured_server(server_id);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    auto cfg = secured_config();
    cfg.server_certificate_item = secret::testutil::create_stored_certificate(
                                      *client,
                                      server_id.certificate.pem(),
                                      server_id.private_key
    )
                                      .key;
    synnax::task::Command cmd{
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "server_certificate_cmd",
        .args = {{"connection", testutil::connection_json(cfg)}},
    };
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &state = ctx->statuses[0];
    EXPECT_EQ(state.variant, synnax::status::VARIANT_SUCCESS) << state.description;
    EXPECT_EQ(state.message, "Connected to server");
}

/// @brief it should present the stored client certificate of a server, reading its
/// private key because the server uses the certificate.
TEST_F(TestScanTask, testHealthCheckReadsClientCertificate) {
    start_secured_server(server_id, {other_id.certificate});
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto own = secret::testutil::create_stored_certificate(
        *client,
        other_id.certificate.pem(),
        other_id.private_key
    );
    auto conn = secured_connection(
        srv::PinnedTrust{
            .certificate = secret::testutil::create_certificate(
                *client,
                server_id.certificate.pem()
            ),
        }
    );
    std::get<srv::SignAndEncryptSecurity>(conn.security).client_certificate = own.key;
    const auto status = scan(scanner, create_server(conn));
    EXPECT_EQ(status.message, "Server connected") << status.description;
}

/// @brief it should refuse a command whose grant argument is not the key of a grant,
/// and report the Core's error for a grant that does not exist.
TEST_F(TestScanTask, testExecRejectsBadGrant) {
    ASSERT_NIL(rack.tasks.create(task));
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto missing = x::uuid::create();
    const std::vector<std::pair<x::json::json, std::string>> cases{
        {"not a key", "The grant argument must be the key of a grant."},
        {42, "The grant argument must be the key of a grant."},
        {missing.to_string(),
         "grant " + missing.to_string() +
             " has ended or does not exist: access denied: auth error"},
    };
    for (const auto &[grant, description]: cases) {
        ctx->statuses.clear();
        synnax::task::Command cmd{
            .task = task.key,
            .type = TEST_CONNECTION_CMD_TYPE,
            .key = "grant_cmd",
            .args = {{"grant", grant}},
        };
        ASSERT_TRUE(scanner.exec(cmd, task, ctx));
        ASSERT_EQ(ctx->statuses.size(), 1);
        const auto &state = ctx->statuses[0];
        EXPECT_EQ(state.variant, synnax::status::VARIANT_ERROR);
        EXPECT_EQ(state.message, "Failed to spend grant");
        EXPECT_EQ(state.description, description);
    }
}

/// @brief it should report a secured server that presents another certificate than
/// the pinned one, and keep the pinned one.
TEST_F(TestScanTask, testHealthCheckCertificateMismatch) {
    start_secured_server(server_id);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto pinned = secret::testutil::create_certificate(
        *this->client,
        other_id.certificate.pem()
    );
    const auto server = create_server(
        secured_connection(srv::PinnedTrust{.certificate = pinned})
    );
    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Server certificate not trusted");
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(
        status.description,
        "The server presented the certificate " + server_id.certificate.thumbprint() +
            " instead of the trusted certificate " + other_id.certificate.thumbprint() +
            ". If the server certificate changed on purpose, trust the new one in the "
            "device's connection settings."
    );
    const auto stored = ASSERT_NIL_P(client->opcua.servers.retrieve(server.key));
    const auto &trust = std::get<srv::PinnedTrust>(
        std::get<srv::SignAndEncryptSecurity>(stored.connection.security).server_trust
    );
    EXPECT_EQ(trust.certificate, pinned);
}

/// @brief it should warn about a secured server that accepts any server certificate.
TEST_F(TestScanTask, testHealthCheckValidationDisabled) {
    start_secured_server(server_id);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server(
        secured_connection(srv::ValidationDisabledTrust{})
    );
    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Connected without certificate validation");
    EXPECT_TRUE(status.details.connected);
    const auto stored = ASSERT_NIL_P(client->opcua.servers.retrieve(server.key));
    EXPECT_TRUE(
        std::holds_alternative<srv::ValidationDisabledTrust>(
            std::get<srv::SignAndEncryptSecurity>(stored.connection.security)
                .server_trust
        )
    );
}

/// @brief it should name the Driver certificate when the server rejects it.
TEST_F(TestScanTask, testHealthCheckDriverCertificateRejected) {
    start_secured_server(server_id, {other_id.certificate});
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto status = scan(scanner, create_server(pinned_connection()));
    const auto current = ASSERT_NIL_P(store->current());
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Server rejected the Driver certificate");
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(
        status.description,
        "The server rejected the connection's security checks "
        "(BadSecurityChecksFailed). Most often, the server does not trust the client "
        "certificate " +
            current.certificate.thumbprint() +
            ". Approve it in the server's trusted certificates, then connect again."
    );
}

/// @brief it should reply with the current Driver certificate.
TEST_F(TestScanTask, testGetCertificate) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    synnax::task::Command cmd{
        .task = task.key,
        .type = GET_CERTIFICATE_CMD_TYPE,
        .key = "get_cmd",
    };
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto current = ASSERT_NIL_P(store->current());
    const auto &status = ctx->statuses[0];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Retrieved the Driver certificate");
    EXPECT_EQ(status.details.cmd, "get_cmd");
    ASSERT_TRUE(status.details.data.has_value());
    EXPECT_EQ(
        x::json::json(status.details.data.value()),
        x::json::json({{"current", certificate::info(current.certificate).to_json()}})
    );
}

/// @brief it should replace the Driver certificate and reply with the new one.
TEST_F(TestScanTask, testRegenerateCertificate) {
    const auto old = ASSERT_NIL_P(store->current());
    Scanner scanner(ctx, task, conn_pool, store, reader);
    synnax::task::Command cmd{
        .task = task.key,
        .type = REGENERATE_CERTIFICATE_CMD_TYPE,
        .key = "regenerate_cmd",
    };
    ASSERT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto current = ASSERT_NIL_P(store->current());
    ASSERT_NE(current.certificate, old.certificate);
    const auto &status = ctx->statuses[0];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Regenerated the Driver certificate");
    ASSERT_TRUE(status.details.data.has_value());
    EXPECT_EQ(
        x::json::json(status.details.data.value()),
        x::json::json({{"current", certificate::info(current.certificate).to_json()}})
    );
}

/// @brief it should switch to the next Driver certificate once every secured server
/// accepts it.
TEST_F(TestScanTask, testRenewalSwitchesWhenServersAccept) {
    use_short_lived_store();
    const auto old = ASSERT_NIL_P(store->current());
    start_secured_server(server_id);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto status = scan(scanner, create_server(pinned_connection()));
    EXPECT_EQ(status.message, "Server connected");
    const auto current = ASSERT_NIL_P(store->current());
    EXPECT_NE(current.certificate, old.certificate);
    const auto next = ASSERT_NIL_P(store->next());
    EXPECT_FALSE(next.has_value());
}

/// @brief it should keep the current Driver certificate while a secured server has no
/// pinned certificate, since only the health check trusts the first one.
TEST_F(TestScanTask, testRenewalWaitsForPin) {
    use_short_lived_store();
    const auto old = ASSERT_NIL_P(store->current());
    start_secured_server(server_id);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto status = scan(scanner, create_server(secured_connection()));
    EXPECT_EQ(status.message, TRUSTED_AUTOMATICALLY);
    const auto current = ASSERT_NIL_P(store->current());
    EXPECT_EQ(current.certificate, old.certificate);
    const auto next = ASSERT_NIL_P(store->next());
    EXPECT_TRUE(next.has_value());
}

/// @brief it should keep the current Driver certificate and warn while a server does
/// not trust the next one.
TEST_F(TestScanTask, testRenewalWaitsForServers) {
    use_short_lived_store();
    const auto old = ASSERT_NIL_P(store->current());
    start_secured_server(server_id, {old.certificate});
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto status = scan(scanner, create_server(pinned_connection()));
    const auto current = ASSERT_NIL_P(store->current());
    EXPECT_EQ(current.certificate, old.certificate);
    const auto next = ASSERT_NIL_P(store->next());
    ASSERT_TRUE(next.has_value());
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Server does not trust the next certificate");
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(
        status.description,
        "Approve the next Driver certificate " + next.value().certificate.thumbprint() +
            " on the server before " + old.certificate.not_after().iso8601() +
            ", when the current certificate expires."
    );
}

/// @brief it should not report that a server distrusts the next Driver certificate
/// when the renewal attempt could not reach the server.
TEST_F(TestScanTask, testRenewalIgnoresUnreachableServer) {
    use_short_lived_store();
    const auto old = ASSERT_NIL_P(store->current());
    Scanner scanner(ctx, task, conn_pool, store, reader);
    start_secured_server(server_id);
    secured_server->stop();
    const auto server = create_server(pinned_connection());
    EXPECT_EQ(scan(scanner, server).message, "Failed to reach server");
    secured_server->start();
    ASSERT_TRUE(secured_server->wait_until_ready());
    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Server connected");
    const auto current = ASSERT_NIL_P(store->current());
    EXPECT_EQ(current.certificate, old.certificate);
}

/// @brief it should save the Driver certificate as a file certificate on the rack.
TEST_F(TestScanTask, testScanSavesDriverCertificate) {
    ctx->set_rack_name(rack.name);
    Scanner scanner(ctx, task, conn_pool, store, reader);
    ASSERT_NIL(scanner.scan({}));
    const auto current = ASSERT_NIL_P(store->current());
    const auto records = ASSERT_NIL_P(
        client->certificates.retrieve(synnax::certificate::Where{.racks = rack.key})
    );
    ASSERT_EQ(records.size(), 1);
    const auto &file = std::get<synnax::certificate::FileCertificate>(records[0]);
    EXPECT_EQ(file.name, rack.name + " OPC UA Driver certificate");
    EXPECT_EQ(file.path, store->cert_path(current).string());
}

/// @brief it should still check the servers and report a failed renewal as a partial
/// scan failure.
TEST_F(TestScanTask, testRenewalFailureIsPartialScan) {
    const auto certs = dir / "own" / "certs";
    std::filesystem::create_directories(certs);
    const auto corrupt = certs / "corrupt.der";
    std::ofstream(corrupt) << "not a certificate";
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto server = create_server({.endpoint = this->server->endpoint()});
    const auto err = scanner.scan({});
    ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
    ASSERT_EQ(
        err.data(),
        "Failed to renew the Driver certificate: Failed to parse " + corrupt.string()
    );
    EXPECT_EQ(stored_status(server).message, "Server connected");
}

/// @brief it should still check the servers and report a failed save of the Driver
/// certificate as a partial scan failure.
TEST_F(TestScanTask, testRecordsFailureIsPartialScan) {
    synnax::certificate::Certificate stale = synnax::certificate::FileCertificate{};
    auto &file = std::get<synnax::certificate::FileCertificate>(stale);
    file.name = "Stale " + x::uuid::create().to_string();
    file.path = "/var/lib/synnax/Synnax Driver [00].der";
    file.rack = rack.key;
    ASSERT_NIL(client->certificates.create(stale));
    // Another rack cannot delete the stale record on this rack.
    const auto other = ASSERT_NIL_P(client->racks.create("opc_scan_task_other_rack"));
    const auto denied = std::make_shared<task::MockContext>(
        std::make_shared<synnax::Synnax>(rack_client_config(*client, other.key))
    );
    denied->set_rack_name(rack.name);
    Scanner scanner(denied, task, conn_pool, store, reader);
    const auto err = scanner.scan({});
    ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
    ASSERT_EQ(
        err.data(),
        "Failed to save the Driver certificate in the Core: rack:" +
            std::to_string(other.key) + " cannot delete certificate:" +
            file.key.to_string() + ": access denied: auth error"
    );
}

/// @brief it should move each parked binding to the node ID that names its namespace
/// by URI, and keep the binding of a namespace the server does not list parked.
TEST_F(TestScanTask, testHealthCheckResolvesParkedBindings) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto read_ch = ASSERT_NIL_P(
        client->channels.create(make_unique_channel_name("read"), x::telem::FLOAT64_T)
    );
    const auto write_ch = ASSERT_NIL_P(
        client->channels.create(make_unique_channel_name("write"), x::telem::FLOAT64_T)
    );
    const auto missing_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("missing"),
        x::telem::FLOAT64_T
    ));
    srv::Server server{
        .rack = rack.key,
        .name = make_unique_name("Parked Server"),
        .connection = {.endpoint = this->server->endpoint()},
    };
    srv::ReadUnresolved read;
    read.key = std::to_string(read_ch.key);
    read.node = "ns=1;s=TestDouble";
    read.channel = read_ch.key;
    srv::WriteUnresolved write;
    write.key = std::to_string(write_ch.key);
    write.node = "ns=1;s=TestFloat";
    write.channel = write_ch.key;
    srv::ReadUnresolved missing;
    missing.key = std::to_string(missing_ch.key);
    missing.node = "ns=9;s=Gone";
    missing.channel = missing_ch.key;
    server.unresolved = {read, write, missing};
    ASSERT_NIL(client->opcua.servers.create(server));

    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to resolve node IDs");
    EXPECT_EQ(
        status.description,
        "Node ns=9;s=Gone stays unresolved: the server lists no namespace with its "
        "index."
    );
    EXPECT_TRUE(status.details.connected);
    const auto stored = ASSERT_NIL_P(client->opcua.servers.retrieve(server.key));
    ASSERT_EQ(stored.reads.size(), 1);
    EXPECT_EQ(
        stored.reads[0].node,
        "nsu=urn:open62541.server.application;s=TestDouble"
    );
    EXPECT_EQ(stored.reads[0].channel, read_ch.key);
    ASSERT_EQ(stored.writes.size(), 1);
    EXPECT_EQ(
        stored.writes[0].node,
        "nsu=urn:open62541.server.application;s=TestFloat"
    );
    ASSERT_EQ(stored.unresolved.size(), 1);
    EXPECT_EQ(std::get<srv::ReadUnresolved>(stored.unresolved[0]).node, "ns=9;s=Gone");
}

/// @brief it should keep a parked binding parked, with the error of the Core, when the
/// Core refuses its resolve.
TEST_F(TestScanTask, testHealthCheckKeepsRefusedResolveParked) {
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto read_ch = ASSERT_NIL_P(
        client->channels.create(make_unique_channel_name("read"), x::telem::FLOAT64_T)
    );
    const auto parked_ch = ASSERT_NIL_P(
        client->channels.create(make_unique_channel_name("parked"), x::telem::FLOAT64_T)
    );
    srv::Server server{
        .rack = rack.key,
        .name = make_unique_name("Duplicate Server"),
        .connection = {.endpoint = this->server->endpoint()},
    };
    srv::Read read;
    read.key = std::to_string(read_ch.key);
    read.node = "nsu=urn:open62541.server.application;s=TestDouble";
    read.channel = read_ch.key;
    server.reads = {read};
    srv::ReadUnresolved parked;
    parked.key = std::to_string(parked_ch.key);
    parked.node = "ns=1;s=TestDouble";
    parked.channel = parked_ch.key;
    server.unresolved = {parked};
    ASSERT_NIL(client->opcua.servers.create(server));

    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to resolve node IDs");
    EXPECT_TRUE(
        status.description.starts_with("Node ns=1;s=TestDouble stays unresolved: ")
    );
    const auto stored = ASSERT_NIL_P(client->opcua.servers.retrieve(server.key));
    ASSERT_EQ(stored.reads.size(), 1);
    EXPECT_EQ(stored.reads[0].channel, read_ch.key);
    ASSERT_EQ(stored.unresolved.size(), 1);
    EXPECT_EQ(
        std::get<srv::ReadUnresolved>(stored.unresolved[0]).node,
        "ns=1;s=TestDouble"
    );
}

/// @brief it should keep a binding parked when the URI of its namespace is not valid
/// UTF-8, and change nothing in the stored server.
TEST_F(TestScanTask, testHealthCheckParksInvalidNamespaceURI) {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.namespaces = {"urn:\xFF"};
    testutil::Server bad_server(cfg);
    bad_server.start();
    ASSERT_TRUE(bad_server.wait_until_ready());
    Scanner scanner(ctx, task, conn_pool, store, reader);
    const auto ch = ASSERT_NIL_P(
        client->channels.create(make_unique_channel_name("read"), x::telem::FLOAT64_T)
    );
    srv::Server server{
        .rack = rack.key,
        .name = make_unique_name("Invalid Namespace Server"),
        .connection = {.endpoint = bad_server.endpoint()},
    };
    srv::ReadUnresolved read;
    read.key = std::to_string(ch.key);
    read.node = "ns=2;s=Tank1";
    read.channel = ch.key;
    server.unresolved = {read};
    ASSERT_NIL(client->opcua.servers.create(server));

    const auto status = scan(scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to resolve node IDs");
    EXPECT_EQ(
        status.description,
        "Node ns=2;s=Tank1 stays unresolved: the URI of its namespace is not valid "
        "UTF-8."
    );
    const auto stored = ASSERT_NIL_P(client->opcua.servers.retrieve(server.key));
    EXPECT_TRUE(stored.reads.empty());
    ASSERT_EQ(stored.unresolved.size(), 1);
    EXPECT_EQ(std::get<srv::ReadUnresolved>(stored.unresolved[0]).node, "ns=2;s=Tank1");
    bad_server.stop();
}

/// @brief browses the node at path in the server at endpoint, and returns the status.
synnax::task::Status browse_node(
    const std::shared_ptr<task::MockContext> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<connection::Pool> &pool,
    const std::shared_ptr<certificate::Store> &store,
    const std::string &endpoint,
    const std::string &node_id,
    const std::string &field
) {
    connection::Config conn_cfg;
    conn_cfg.endpoint = endpoint;
    Scanner scanner(
        ctx,
        task,
        pool,
        store,
        std::make_shared<secret::Reader>(ctx->client, secret::Config{})
    );
    const auto before = ctx->statuses.size();
    synnax::task::Command cmd{
        .task = task.key,
        .type = BROWSE_CMD_TYPE,
        .key = "browse_cmd",
        .args = {
            {"connection", testutil::connection_json(conn_cfg)},
            {"node_id", node_id},
            {"field", field},
        },
    };
    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    EXPECT_EQ(ctx->statuses.size(), before + 1);
    return ctx->statuses.back();
}

/// @brief starts a server that holds a TestMotor node, of the Motor structure type, and
/// a TestSensor node, whose structure holds an array.
std::unique_ptr<testutil::Server> start_motor_server() {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.motor = testutil::Motor{
        .speed = 1500.0,
        .running = true,
        .position = {.x = 1.5F, .y = 2.5F},
    };
    cfg.sensor = std::vector<UA_Double>{1.5, 2.5};
    auto server = std::make_unique<testutil::Server>(cfg);
    server->start();
    EXPECT_TRUE(server->wait_until_ready());
    return server;
}

/// @brief it should list the members of a structure variable, with their fields, and
/// not the type definition of the variable.
TEST_F(TestScanTask, testBrowsesStructureMembers) {
    const auto motor_server = start_motor_server();
    const auto status = browse_node(
        ctx,
        task,
        conn_pool,
        store,
        motor_server->endpoint(),
        "NS=1;S=TestMotor",
        ""
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const auto &channels = status.details.data.value().at("channels");
    ASSERT_EQ(channels.size(), 3);
    EXPECT_EQ(channels[0]["name"], "Speed");
    EXPECT_EQ(channels[0]["field"], "Speed");
    EXPECT_EQ(channels[0]["data_type"], "float64");
    EXPECT_EQ(channels[0]["node_id"], "NS=1;S=TestMotor");
    EXPECT_EQ(channels[0]["node_class"], "Variable");
    EXPECT_EQ(channels[1]["field"], "Running");
    EXPECT_EQ(channels[1]["data_type"], "boolean");
    EXPECT_EQ(channels[2]["field"], "Position");
    motor_server->stop();
}

/// @brief it should leave out a structure member whose name is not valid UTF-8, and
/// list the other members with a warning.
TEST_F(TestScanTask, testBrowseLeavesOutInvalidMemberNames) {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.motor = testutil::Motor{.speed = 1.0, .running = true, .position = {}};
    cfg.motor_running_name = "Run\xFF";
    testutil::Server motor_server(cfg);
    ASSERT_TRUE(motor_server.start_and_wait());
    const auto status = browse_node(
        ctx,
        task,
        conn_pool,
        store,
        motor_server.endpoint(),
        "NS=1;S=TestMotor",
        ""
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        status.description,
        "Members left out because their names are not valid UTF-8: 1."
    );
    const auto &channels = status.details.data.value().at("channels");
    ASSERT_EQ(channels.size(), 2);
    EXPECT_EQ(channels[0]["name"], "Speed");
    EXPECT_EQ(channels[1]["name"], "Position");
    motor_server.stop();
}

/// @brief it should list the other nodes, with a warning or a skipped reason, when the
/// identifier of a node is not valid UTF-8.
TEST_F(TestScanTask, testBrowseWarnsAboutInvalidIdentifiers) {
    UA_Double value = 1.0;
    UA_Variant variant;
    UA_Variant_setScalar(&variant, &value, &UA_TYPES[UA_TYPES_DOUBLE]);
    auto cfg = testutil::ServerConfig::create_default();
    cfg.test_nodes = {
        {1, "Bad\xFF", &UA_TYPES[UA_TYPES_DOUBLE], variant, "Bad"},
        {1, "Good", &UA_TYPES[UA_TYPES_DOUBLE], variant, "Good"},
    };
    testutil::Server bad_server(cfg);
    ASSERT_TRUE(bad_server.start_and_wait());
    const auto has_good = [](const synnax::task::Status &status) {
        const x::json::json data = status.details.data.value();
        return std::ranges::any_of(data.at("channels"), [](const auto &ch) {
            return ch["name"] == "Good";
        });
    };
    const std::string text = "Nodes left out because their identifiers are not "
                             "valid UTF-8: 1.";
    const auto browsed = this->run_command(
        BROWSE_CMD_TYPE,
        bad_server.endpoint(),
        {{"node_id", "i=85"}}
    );
    EXPECT_EQ(browsed.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(browsed.message, "Failed to list all nodes");
    EXPECT_EQ(browsed.description, text);
    EXPECT_TRUE(has_good(browsed));
    const auto found = this->run_command(
        BROWSE_VARIABLES_CMD_TYPE,
        bad_server.endpoint(),
        {{"node_id", "i=85"}}
    );
    ASSERT_EQ(found.variant, synnax::status::VARIANT_SUCCESS) << found.description;
    EXPECT_TRUE(has_good(found));
    const x::json::json data = found.details.data.value();
    const auto skipped = data.at("skipped").get<std::vector<std::string>>();
    EXPECT_TRUE(std::ranges::contains(skipped, "NS=0;I=85: " + text));
    bad_server.stop();
}

/// @brief it should list the members of a nested structure member.
TEST_F(TestScanTask, testBrowsesNestedMembers) {
    const auto motor_server = start_motor_server();
    const auto status = browse_node(
        ctx,
        task,
        conn_pool,
        store,
        motor_server->endpoint(),
        "NS=1;S=TestMotor",
        "Position"
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const auto &channels = status.details.data.value().at("channels");
    ASSERT_EQ(channels.size(), 2);
    EXPECT_EQ(channels[0]["field"], "Position.X");
    EXPECT_EQ(channels[0]["data_type"], "float32");
    EXPECT_EQ(channels[1]["field"], "Position.Y");
    motor_server->stop();
}

/// @brief it should list a member that holds an array, and no members of it.
TEST_F(TestScanTask, testBrowsesArrayMember) {
    const auto motor_server = start_motor_server();
    const auto sensor = browse_node(
        ctx,
        task,
        conn_pool,
        store,
        motor_server->endpoint(),
        "NS=1;S=TestSensor",
        ""
    );
    ASSERT_EQ(sensor.variant, synnax::status::VARIANT_SUCCESS) << sensor.description;
    const auto &members = sensor.details.data.value().at("channels");
    ASSERT_EQ(members.size(), 1);
    EXPECT_EQ(members[0]["field"], "Readings");
    EXPECT_TRUE(members[0]["is_array"].get<bool>());
    const auto readings = browse_node(
        ctx,
        task,
        conn_pool,
        store,
        motor_server->endpoint(),
        "NS=1;S=TestSensor",
        "Readings"
    );
    ASSERT_EQ(readings.variant, synnax::status::VARIANT_SUCCESS)
        << readings.description;
    EXPECT_TRUE(readings.details.data.value().at("channels").empty());
    motor_server->stop();
}

/// @brief it should list the children of a structure variable whose type does not
/// build, and warn that its members do not list.
TEST_F(TestScanTask, testBrowsesChildrenOfUnbuiltStructure) {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.broken = testutil::Broken{};
    testutil::Server server(cfg);
    server.start();
    ASSERT_TRUE(server.wait_until_ready());
    const auto status = browse_node(
        ctx,
        task,
        conn_pool,
        store,
        server.endpoint(),
        "NS=1;S=TestBroken",
        ""
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to list structure members");
    EXPECT_EQ(
        status.description,
        "cannot decode Broken: the server did not define the type of a member"
    );
    const auto &channels = status.details.data.value().at("channels");
    const auto it = std::ranges::find_if(channels, [](const auto &ch) {
        return ch["name"] == "TestBrokenChild";
    });
    ASSERT_NE(it, channels.end()) << channels.dump();
    EXPECT_EQ(
        (*it)["node_id"],
        "nsu=urn:open62541.server.application;s=TestBrokenChild"
    );
    server.stop();
}

/// @brief it should fail to list the members of a node that holds no structure.
TEST_F(TestScanTask, testRejectsFieldOfScalar) {
    const auto motor_server = start_motor_server();
    const auto status = browse_node(
        ctx,
        task,
        conn_pool,
        store,
        motor_server->endpoint(),
        "NS=1;S=TestDouble",
        "Speed"
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to browse nodes");
    EXPECT_EQ(status.description, "Double has no member Speed");
    motor_server->stop();
}

/// @brief starts a server whose Generated folder holds the variables and empty folders.
std::unique_ptr<testutil::Server>
start_generated_server(const std::uint32_t variables, const std::uint32_t folders = 0) {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.generated_variables = variables;
    cfg.generated_folders = folders;
    cfg.max_nodes_per_browse = 1000;
    auto server = std::make_unique<testutil::Server>(cfg);
    server->start();
    EXPECT_TRUE(server->wait_until_ready());
    return server;
}

/// @brief it should find the variables under a folder at any depth, with their paths
/// from below the folder, and visit a folder that a cycle reaches only once.
TEST_F(TestScanTask, testBrowseVariables) {
    const auto generated = start_generated_server(3);
    const auto status = this->run_command(
        BROWSE_VARIABLES_CMD_TYPE,
        generated->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    EXPECT_EQ(status.message, "Found variables");
    const x::json::json data = status.details.data.value();
    EXPECT_FALSE(data.at("truncated").get<bool>());
    EXPECT_TRUE(data.at("skipped").empty());
    const auto &channels = data.at("channels");
    ASSERT_EQ(channels.size(), 4);
    EXPECT_EQ(channels[0]["name"], "V0");
    EXPECT_EQ(channels[0]["path"], x::json::json::array({"V0"}));
    EXPECT_EQ(channels[0]["data_type"], "float64");
    EXPECT_EQ(channels[0]["node_class"], "Variable");
    EXPECT_EQ(
        channels[0]["node_id"],
        "nsu=urn:open62541.server.application;s=Generated.V0"
    );
    EXPECT_EQ(channels[2]["path"], x::json::json::array({"V2"}));
    EXPECT_EQ(channels[3]["name"], "Deep");
    EXPECT_EQ(channels[3]["path"], x::json::json::array({"Inner", "Deep"}));
    generated->stop();
}

/// @brief it should return why it skipped a node that failed to browse.
TEST_F(TestScanTask, testBrowseVariablesReturnsSkippedErrors) {
    const auto generated = start_generated_server(1);
    const auto status = this->run_command(
        BROWSE_VARIABLES_CMD_TYPE,
        generated->endpoint(),
        {{"node_id", "NS=1;S=Missing"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_TRUE(data.at("channels").empty());
    const auto &skipped = data.at("skipped");
    ASSERT_EQ(skipped.size(), 1);
    const auto text = skipped[0].get<std::string>();
    EXPECT_TRUE(text.starts_with("NS=1;S=Missing: ")) << text;
    generated->stop();
}

/// @brief it should stop at the most variables that it returns, and say so.
TEST_F(TestScanTask, testBrowseVariablesStopsAtLimit) {
    const auto generated = start_generated_server(MAX_VARIABLES + 1);
    const auto status = this->run_command(
        BROWSE_VARIABLES_CMD_TYPE,
        generated->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_TRUE(data.at("truncated").get<bool>());
    EXPECT_EQ(data.at("channels").size(), MAX_VARIABLES);
    generated->stop();
}

/// @brief it should return the first children of a node that has more than the most
/// that a browse lists, and say so.
TEST_F(TestScanTask, testBrowseStopsAtChildLimit) {
    const auto generated = start_generated_server(connection::MAX_CHILDREN + 1);
    const auto status = this->run_command(
        BROWSE_CMD_TYPE,
        generated->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_TRUE(data.at("truncated").get<bool>());
    EXPECT_EQ(data.at("channels").size(), connection::MAX_CHILDREN);
    generated->stop();
}

/// @brief it should list the variables of a folder on a server that refuses to read
/// their types in one request but reports no limit.
TEST_F(TestScanTask, testBrowseSplitsAtHiddenLimit) {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.generated_variables = 50;
    cfg.max_nodes_per_read = 10;
    cfg.limits_hidden = true;
    const auto limited = std::make_unique<testutil::Server>(cfg);
    ASSERT_TRUE(limited->start_and_wait());
    const auto status = this->run_command(
        BROWSE_CMD_TYPE,
        limited->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_FALSE(data.at("truncated").get<bool>());
    std::set<std::string> variables;
    for (const auto &channel: data.at("channels"))
        if (channel.at("data_type") == "float64")
            variables.insert(channel.at("name").get<std::string>());
    std::set<std::string> expected;
    for (size_t i = 0; i < 50; ++i)
        expected.insert("V" + std::to_string(i));
    EXPECT_EQ(variables, expected);
    limited->stop();
}

/// @brief starts a server whose Generated folder holds the variables, which waits 100
/// ms before it handles each request and takes the type of one variable in each Read.
std::unique_ptr<testutil::Server> start_slow_server(
    const std::uint32_t variables,
    const bool limits_hidden = false,
    const std::uint32_t max_references_per_node = 0
) {
    auto cfg = testutil::ServerConfig::create_default();
    cfg.generated_variables = variables;
    // The Driver reads three nodes in one request when it connects, so a lower hidden
    // limit would not stay unknown until the browse.
    cfg.max_nodes_per_read = 3;
    cfg.limits_hidden = limits_hidden;
    cfg.max_references_per_node = max_references_per_node;
    auto server = std::make_unique<testutil::Server>(cfg);
    server->start();
    EXPECT_TRUE(server->wait_until_ready());
    server->probe_delay = 100 * x::telem::MILLISECOND;
    return server;
}

/// @brief it should return the nodes that it typed before the 10 s that the Console
/// waits, and say that it stopped early.
TEST_F(TestScanTask, testBrowseStopsAtDeadline) {
    const auto slow = start_slow_server(300);
    const auto start = std::chrono::steady_clock::now();
    const auto status = this->run_command(
        BROWSE_CMD_TYPE,
        slow->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(10));
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_TRUE(data.at("truncated").get<bool>());
    EXPECT_GT(data.at("channels").size(), 0);
    EXPECT_LT(data.at("channels").size(), 301);
    slow->stop();
}

/// @brief it should return some nodes before the 10 s that the Console waits when the
/// server reports no limit, and say that it stopped early.
TEST_F(TestScanTask, testBrowseStopsAtDeadlineAtHiddenLimit) {
    const auto slow = start_slow_server(300, true);
    const auto start = std::chrono::steady_clock::now();
    const auto status = this->run_command(
        BROWSE_CMD_TYPE,
        slow->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(10));
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_TRUE(data.at("truncated").get<bool>());
    EXPECT_GT(data.at("channels").size(), 0);
    EXPECT_LT(data.at("channels").size(), 301);
    slow->stop();
}

/// @brief it should return some nodes before the 10 s that the Console waits when the
/// deadline passes before it reads the first type and the server reports no limit.
TEST_F(TestScanTask, testBrowseReadsOneStepAfterDeadlineAtHiddenLimit) {
    const auto slow = start_slow_server(300, true, 1);
    const auto start = std::chrono::steady_clock::now();
    const auto status = this->run_command(
        BROWSE_CMD_TYPE,
        slow->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(10));
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_TRUE(data.at("truncated").get<bool>());
    EXPECT_EQ(data.at("channels").size(), 1);
    slow->stop();
}

/// @brief it should return the variables that it typed before the 30 s that the Console
/// waits, and say that it stopped early.
TEST_F(TestScanTask, testBrowseVariablesStopsAtDeadline) {
    const auto slow = start_slow_server(300);
    const auto start = std::chrono::steady_clock::now();
    const auto status = this->run_command(
        BROWSE_VARIABLES_CMD_TYPE,
        slow->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(30));
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_TRUE(data.at("truncated").get<bool>());
    EXPECT_GT(data.at("channels").size(), 0);
    EXPECT_LT(data.at("channels").size(), 301);
    slow->stop();
}

/// @brief it should stop at the most objects that it browses, and say so.
TEST_F(TestScanTask, testBrowseVariablesStopsAtObjectLimit) {
    const auto generated = start_generated_server(1, MAX_OBJECTS);
    const auto status = this->run_command(
        BROWSE_VARIABLES_CMD_TYPE,
        generated->endpoint(),
        {{"node_id", "NS=1;S=Generated"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_TRUE(data.at("truncated").get<bool>());
    EXPECT_EQ(data.at("channels")[0]["name"], "V0");
    generated->stop();
}

/// @brief it should send a separate read for each attribute of a node.
TEST_F(TestScanTask, testReadNodeOneNodePerRequest) {
    const auto delay = 50 * x::telem::MILLISECOND;
    const auto slow = this->start_one_node_server(delay);
    const auto start = std::chrono::steady_clock::now();
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        slow->endpoint(),
        {{"node_id", "NS=1;S=TestDouble"}}
    );
    EXPECT_GT(
        std::chrono::steady_clock::now() - start,
        11 * std::chrono::milliseconds(50)
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    slow->stop();
}

/// @brief it should fail with a reason once the reads of a node use up their time.
TEST_F(TestScanTask, testReadNodeStopsAtDeadline) {
    const auto delay = 100 * x::telem::MILLISECOND;
    const auto slow = this->start_one_node_server(delay);
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        slow->endpoint(),
        {{"node_id", "NS=1;S=TestDouble"}},
        300 * x::telem::MILLISECOND
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to read node");
    EXPECT_EQ(status.description, errors::DEADLINE_EXCEEDED.data());
    slow->stop();
}

/// @brief it should count the check of an idle connection against the deadline, so the
/// namespace read never goes out.
TEST_F(TestScanTask, testReadNodeDeadlineCoversNamespaceRead) {
    const auto delay = 100 * x::telem::MILLISECOND;
    const auto slow = this->start_one_node_server(delay);
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        slow->endpoint(),
        {{"node_id", "NS=1;S=TestDouble"}},
        10 * x::telem::MILLISECOND
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to read node");
    EXPECT_EQ(status.description, errors::DEADLINE_EXCEEDED.data());
    slow->stop();
}

/// @brief it should fail without connecting when the deadline passes first.
TEST_F(TestScanTask, testReadNodeDeadlineCoversConnection) {
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        server->endpoint(),
        {{"node_id", "NS=1;S=TestDouble"}},
        x::telem::TimeSpan(1)
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to connect to server");
    EXPECT_EQ(status.description, errors::DEADLINE_EXCEEDED.data());
}

/// @brief it should read the attributes and the value of a variable.
TEST_F(TestScanTask, testReadNode) {
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        server->endpoint(),
        {{"node_id", "NS=1;S=TestDouble"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    EXPECT_EQ(status.message, "Read node");
    const x::json::json data = status.details.data.value();
    EXPECT_EQ(data["node_class"], "Variable");
    EXPECT_EQ(data["browse_name"], "TestDouble");
    EXPECT_EQ(data["display_name"], "TestDouble");
    EXPECT_EQ(data["type_name"], "Double");
    EXPECT_EQ(data["value_rank"], UA_VALUERANK_SCALAR);
    EXPECT_TRUE(data["readable"].get<bool>());
    EXPECT_TRUE(data["writable"].get<bool>());
    EXPECT_FALSE(data["history_readable"].get<bool>());
    EXPECT_EQ(data["status"], "Good");
    EXPECT_DOUBLE_EQ(std::stod(data["value"].get<std::string>()), 2.71828);
    EXPECT_TRUE(data.contains("server_timestamp"));
    const auto &node = data["node"];
    EXPECT_EQ(node["name"], "TestDouble");
    EXPECT_EQ(node["data_type"], "float64");
    EXPECT_EQ(node["node_id"], "nsu=urn:open62541.server.application;s=TestDouble");
    EXPECT_FALSE(node["is_array"].get<bool>());
    EXPECT_EQ(node["field"], "");
}

/// @brief it should read the dimensions and every element of an array variable.
TEST_F(TestScanTask, testReadNodeArray) {
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        server->endpoint(),
        {{"node_id", "NS=1;S=TestDoubleArray"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_EQ(data["value_rank"], UA_VALUERANK_ONE_DIMENSION);
    ASSERT_EQ(data["array_dimensions"].size(), 1);
    const auto value = x::json::json::parse(data["value"].get<std::string>());
    ASSERT_TRUE(value.is_array());
    EXPECT_EQ(value.size(), data["array_dimensions"][0].get<size_t>());
    EXPECT_TRUE(data["node"]["is_array"].get<bool>());
}

/// @brief it should read a node that is not a variable without a value.
TEST_F(TestScanTask, testReadNodeObject) {
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        server->endpoint(),
        {{"node_id", "i=85"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json data = status.details.data.value();
    EXPECT_EQ(data["node_class"], "Object");
    EXPECT_EQ(data["browse_name"], "Objects");
    EXPECT_FALSE(data.contains("value"));
    EXPECT_FALSE(data.contains("type_name"));
    EXPECT_EQ(data["node"]["node_class"], "Object");
}

/// @brief it should decode a structure value that the client does not know, and read
/// one member of it.
TEST_F(TestScanTask, testReadNodeStructure) {
    const auto motor_server = start_motor_server();
    const auto whole = this->run_command(
        READ_NODE_CMD_TYPE,
        motor_server->endpoint(),
        {{"node_id", "NS=1;S=TestMotor"}}
    );
    ASSERT_EQ(whole.variant, synnax::status::VARIANT_SUCCESS) << whole.description;
    const x::json::json motor = whole.details.data.value();
    EXPECT_EQ(motor["type_name"], "Motor");
    const auto value = x::json::json::parse(motor["value"].get<std::string>());
    EXPECT_DOUBLE_EQ(value["Speed"].get<double>(), 1500.0);
    EXPECT_TRUE(value["Running"].get<bool>());
    EXPECT_DOUBLE_EQ(value["Position"]["Y"].get<double>(), 2.5);

    const auto member = this->run_command(
        READ_NODE_CMD_TYPE,
        motor_server->endpoint(),
        {{"node_id", "NS=1;S=TestMotor"}, {"field", "Position.Y"}}
    );
    ASSERT_EQ(member.variant, synnax::status::VARIANT_SUCCESS) << member.description;
    const x::json::json y = member.details.data.value();
    EXPECT_EQ(y["type_name"], "Float");
    EXPECT_DOUBLE_EQ(std::stod(y["value"].get<std::string>()), 2.5);
    EXPECT_EQ(y["node"]["name"], "Y");
    EXPECT_EQ(y["node"]["field"], "Position.Y");
    EXPECT_EQ(y["node"]["data_type"], "float32");
    motor_server->stop();
}

/// @brief it should read a member that holds an array, with its elements.
TEST_F(TestScanTask, testReadNodeArrayMember) {
    const auto motor_server = start_motor_server();
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        motor_server->endpoint(),
        {{"node_id", "NS=1;S=TestSensor"}, {"field", "Readings"}}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const x::json::json readings = status.details.data.value();
    EXPECT_EQ(readings["type_name"], "Double");
    EXPECT_EQ(readings["value_rank"], UA_VALUERANK_ONE_DIMENSION);
    EXPECT_EQ(readings["value"], "[1.5, 2.5]");
    EXPECT_EQ(readings["node"]["field"], "Readings");
    EXPECT_EQ(readings["node"]["data_type"], "float64");
    EXPECT_TRUE(readings["node"]["is_array"].get<bool>());
    motor_server->stop();
}

/// @brief it should fail to read a node that the server does not have.
TEST_F(TestScanTask, testReadNodeUnknown) {
    const auto status = this->run_command(
        READ_NODE_CMD_TYPE,
        server->endpoint(),
        {{"node_id", "NS=1;S=Missing"}}
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to read node");
    EXPECT_EQ(
        status.description,
        "The node id refers to a node that does not exist in the server address space."
    );
}
}
