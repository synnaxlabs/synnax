// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <set>
#include <string>
#include <thread>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/opcua/testutil/server.h"
#include "driver/opcua/testutil/testutil.h"
#include "driver/opcua/write_task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/secret/testutil/testutil.h"

namespace driver::opcua {
class TestWriteTask : public ::testing::Test {
protected:
    /// @brief the cancel token given to each start.
    x::breaker::Breaker cancel;
    synnax::task::Task task;
    std::unique_ptr<WriteTaskConfig> cfg;
    std::shared_ptr<task::MockContext> ctx;
    std::shared_ptr<pipeline::testutil::StreamerFactory> mock_factory;
    std::unique_ptr<testutil::Server> server;
    std::shared_ptr<connection::Pool> conn_pool;
    std::shared_ptr<secret::Reader> reader;
    connection::Config conn_cfg;
    synnax::opcua::server::Server opc_server;

    // Command channels for different data types
    synnax::channel::Channel bool_cmd_channel;
    synnax::channel::Channel uint16_cmd_channel;
    synnax::channel::Channel uint32_cmd_channel;
    synnax::channel::Channel uint64_cmd_channel;
    synnax::channel::Channel int8_cmd_channel;
    synnax::channel::Channel int16_cmd_channel;
    synnax::channel::Channel int32_cmd_channel;
    synnax::channel::Channel int64_cmd_channel;
    synnax::channel::Channel float_cmd_channel;
    synnax::channel::Channel double_cmd_channel;

    void SetUp() override {
        auto client = std::make_shared<synnax::Synnax>(new_test_client());

        // Create command channels for different OPC UA data types
        this->bool_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("bool_cmd"),
            x::telem::UINT8_T,
            true
        ));
        this->uint16_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("uint16_cmd"),
            x::telem::UINT16_T,
            true
        ));
        this->uint32_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("uint32_cmd"),
            x::telem::UINT32_T,
            true
        ));
        this->uint64_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("uint64_cmd"),
            x::telem::UINT64_T,
            true
        ));
        this->int8_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("int8_cmd"),
            x::telem::INT8_T,
            true
        ));
        this->int16_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("int16_cmd"),
            x::telem::INT16_T,
            true
        ));
        this->int32_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("int32_cmd"),
            x::telem::INT32_T,
            true
        ));
        this->int64_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("int64_cmd"),
            x::telem::INT64_T,
            true
        ));
        this->float_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("float_cmd"),
            x::telem::FLOAT32_T,
            true
        ));
        this->double_cmd_channel = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("double_cmd"),
            x::telem::FLOAT64_T,
            true
        ));

        auto rack = ASSERT_NIL_P(client->racks.create("cat"));

        server = std::make_unique<testutil::Server>(
            testutil::ServerConfig::create_default()
        );
        ASSERT_TRUE(server->start_and_wait());

        conn_cfg.endpoint = server->endpoint();
        conn_cfg.security_mode = "None";
        conn_cfg.security_policy = "None";

        this->opc_server = ASSERT_NIL_P(
            testutil::create_server(*client, rack.key, {.endpoint = conn_cfg.endpoint})
        );

        x::json::json task_cfg = {
            {"device", this->opc_server.key.to_string()},
            {"channels",
             x::json::json::array(
                 {{{"key", "NS=2;I=1"},
                   {"name", "bool_write_test"},
                   {"node_name", "TestBoolean"},
                   {"node_id", "NS=1;S=TestBoolean"},
                   {"cmd_channel", this->bool_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "uint8"}},
                  {{"key", "NS=2;I=2"},
                   {"name", "uint16_write_test"},
                   {"node_name", "TestUInt16"},
                   {"node_id", "NS=1;S=TestUInt16"},
                   {"cmd_channel", this->uint16_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "uint16"}},
                  {{"key", "NS=2;I=3"},
                   {"name", "uint32_write_test"},
                   {"node_name", "TestUInt32"},
                   {"node_id", "NS=1;S=TestUInt32"},
                   {"cmd_channel", this->uint32_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "uint32"}},
                  {{"key", "NS=2;I=4"},
                   {"name", "uint64_write_test"},
                   {"node_name", "TestUInt64"},
                   {"node_id", "NS=1;S=TestUInt64"},
                   {"cmd_channel", this->uint64_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "uint64"}},
                  {{"key", "NS=2;I=5"},
                   {"name", "int8_write_test"},
                   {"node_name", "TestInt8"},
                   {"node_id", "NS=1;S=TestInt8"},
                   {"cmd_channel", this->int8_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "int8"}},
                  {{"key", "NS=2;I=6"},
                   {"name", "int16_write_test"},
                   {"node_name", "TestInt16"},
                   {"node_id", "NS=1;S=TestInt16"},
                   {"cmd_channel", this->int16_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "int16"}},
                  {{"key", "NS=2;I=7"},
                   {"name", "int32_write_test"},
                   {"node_name", "TestInt32"},
                   {"node_id", "NS=1;S=TestInt32"},
                   {"cmd_channel", this->int32_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "int32"}},
                  {{"key", "NS=2;I=8"},
                   {"name", "int64_write_test"},
                   {"node_name", "TestInt64"},
                   {"node_id", "NS=1;S=TestInt64"},
                   {"cmd_channel", this->int64_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "int64"}},
                  {{"key", "NS=2;I=9"},
                   {"name", "float_write_test"},
                   {"node_name", "TestFloat"},
                   {"node_id", "NS=1;S=TestFloat"},
                   {"cmd_channel", this->float_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "float32"}},
                  {{"key", "NS=2;I=10"},
                   {"name", "double_write_test"},
                   {"node_name", "TestDouble"},
                   {"node_id", "NS=1;S=TestDouble"},
                   {"cmd_channel", this->double_cmd_channel.key},
                   {"disabled", false},
                   {"data_type", "float64"}}}
             )}
        };

        task = synnax::task::Task{
            .rack = rack.key,
            .name = "opc_ua_write_task_test",
            .type = "opc_write",
        };

        auto p = x::json::Parser(task_cfg);
        this->cfg = std::make_unique<WriteTaskConfig>(client, p);

        ctx = std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        reader = std::make_shared<secret::Reader>(client, secret::Config{});
        auto reads = std::make_shared<std::vector<::x::telem::Frame>>();

        // Create test frames with different data types
        auto fr = ::x::telem::Frame(10);

        // Create Series with single values using the value constructor
        fr.emplace(
            this->bool_cmd_channel.key,
            x::telem::Series(static_cast<uint8_t>(1), x::telem::UINT8_T)
        ); // bool = true = 1
        fr.emplace(
            this->uint16_cmd_channel.key,
            x::telem::Series(static_cast<uint16_t>(100), x::telem::UINT16_T)
        );
        fr.emplace(
            this->uint32_cmd_channel.key,
            x::telem::Series(static_cast<uint32_t>(54321), x::telem::UINT32_T)
        );
        fr.emplace(
            this->uint64_cmd_channel.key,
            x::telem::Series(static_cast<uint64_t>(12345), x::telem::UINT64_T)
        );
        fr.emplace(
            this->int8_cmd_channel.key,
            x::telem::Series(static_cast<int8_t>(100), x::telem::INT8_T)
        );
        fr.emplace(
            this->int32_cmd_channel.key,
            x::telem::Series(static_cast<int32_t>(54321), x::telem::INT32_T)
        );
        fr.emplace(
            this->int16_cmd_channel.key,
            x::telem::Series(static_cast<int16_t>(100), x::telem::INT16_T)
        );
        fr.emplace(
            this->int64_cmd_channel.key,
            x::telem::Series(static_cast<int64_t>(12345), x::telem::INT64_T)
        );
        fr.emplace(
            this->float_cmd_channel.key,
            x::telem::Series(2.718f, x::telem::FLOAT32_T)
        );
        fr.emplace(
            this->double_cmd_channel.key,
            x::telem::Series(3.14159, x::telem::FLOAT64_T)
        );
        reads->push_back(std::move(fr));

        mock_factory = driver::pipeline::testutil::simple_streamer_factory(
            {this->bool_cmd_channel.key,
             this->uint16_cmd_channel.key,
             this->uint32_cmd_channel.key,
             this->uint64_cmd_channel.key,
             this->int8_cmd_channel.key,
             this->int32_cmd_channel.key,
             this->int16_cmd_channel.key,
             this->int64_cmd_channel.key,
             this->float_cmd_channel.key,
             this->double_cmd_channel.key},
            reads
        );

        conn_pool = std::make_shared<connection::Pool>(testutil::create_store());
    }

    std::unique_ptr<common::WriteTask> create_task() {
        return std::make_unique<common::WriteTask>(
            task,
            ctx,
            x::breaker::default_config(task.name),
            std::make_unique<WriteTaskSink>(
                ctx->client,
                conn_pool,
                reader,
                std::move(*cfg)
            ),
            nullptr,
            mock_factory
        );
    }

    /// @brief creates a sink for write_cfg on a stopped clock, so a write that connects
    /// sends its command however slow the host is.
    [[nodiscard]] std::unique_ptr<WriteTaskSink>
    create_sink(WriteTaskConfig write_cfg) const {
        return std::make_unique<WriteTaskSink>(
            ctx->client,
            conn_pool,
            reader,
            std::move(write_cfg),
            [] { return std::chrono::steady_clock::time_point{}; }
        );
    }

    synnax::opcua::server::Server secured_server;
    synnax::channel::Channel secured_cmd_channel;

    /// @brief creates a command channel, and a stored server for the secured server
    /// that presents server_cert. It logs in as username with the password in
    /// password_secret when username is not empty.
    void create_secured_server(
        const std::string &endpoint,
        const x::x509::Certificate &server_cert,
        const std::string &username = "",
        const x::uuid::UUID &password_secret = {}
    ) {
        this->create_secured_server(
            endpoint,
            synnax::opcua::server::PinnedTrust{
                .certificate = secret::testutil::create_certificate(
                    *ctx->client,
                    server_cert.pem()
                )
            },
            username,
            password_secret
        );
    }

    void create_secured_server(
        const std::string &endpoint,
        synnax::opcua::server::Trust trust,
        const std::string &username = "",
        const x::uuid::UUID &password_secret = {}
    ) {
        this->secured_cmd_channel = ASSERT_NIL_P(ctx->client->channels.create(
            make_unique_channel_name("secured_cmd"),
            x::telem::UINT32_T,
            true
        ));
        const auto rack = ASSERT_NIL_P(ctx->client->racks.create("secured_write_rack"));
        auto conn = testutil::secured_connection(endpoint, std::move(trust));
        if (!username.empty())
            conn.auth = synnax::opcua::server::UsernameAuth{
                .username = username,
                .password = password_secret,
            };
        this->secured_server = ASSERT_NIL_P(
            testutil::create_server(*ctx->client, rack.key, conn)
        );
    }

    /// @brief creates a sink that writes the secured command channel to node_id.
    [[nodiscard]] std::unique_ptr<WriteTaskSink>
    create_secured_sink(const std::string &node_id) const {
        x::json::json task_cfg = {
            {"device", this->secured_server.key.to_string()},
            {"channels",
             x::json::json::array(
                 {{{"node_id", node_id},
                   {"cmd_channel", this->secured_cmd_channel.key},
                   {"disabled", false}}}
             )}
        };
        auto p = x::json::Parser(task_cfg);
        auto write_cfg = WriteTaskConfig(ctx->client, p);
        EXPECT_NIL(p.error());
        return this->create_sink(std::move(write_cfg));
    }
};

TEST_F(TestWriteTask, testBasicWriteTask) {
    auto wt = create_task();
    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    const auto first_state = ctx->statuses[0];
    EXPECT_EQ(first_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(first_state.details.cmd, "start_cmd");
    EXPECT_EQ(first_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(first_state.message, "Started task");
    ASSERT_EVENTUALLY_GE(
        mock_factory->streamer_opens.load(std::memory_order_acquire),
        1
    );

    wt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 2);
    const auto second_state = ctx->statuses[1];
    EXPECT_EQ(second_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(second_state.details.cmd, "stop_cmd");
    EXPECT_EQ(second_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(second_state.message, "Stopped task");
}

/// @brief reads the first value of the node, or the zero value when the read fails.
template<typename T>
T read_value(const std::shared_ptr<UA_Client> &client, const std::string &node) {
    auto [series, err] = testutil::simple_read(client, node);
    return err ? T{} : series.template at<T>(0);
}

TEST_F(TestWriteTask, testWriteValuesArePersisted) {
    auto wt = create_task();
    wt->start("start_cmd", this->cancel);
    x::defer::defer stop_task([&wt]() { wt->stop("defer_stop", true); });
    ASSERT_EVENTUALLY_GE(
        mock_factory->streamer_opens.load(std::memory_order_acquire),
        1
    );

    // The frame reaches the task through the mock streamer, so the writes land later.
    auto client = ASSERT_NIL_P(
        connection::connect(conn_cfg, {}, "[test.write_verification] ")
    );
    ASSERT_EVENTUALLY_EQ(read_value<float>(client, "NS=1;S=TestFloat"), 2.718f);
    ASSERT_EVENTUALLY_EQ(read_value<uint32_t>(client, "NS=1;S=TestUInt32"), 54321);
    // The server starts the boolean at true, so this check must follow a check that
    // waits for the write.
    ASSERT_EVENTUALLY_EQ(read_value<uint8_t>(client, "NS=1;S=TestBoolean"), 1);
}

/// @brief when a frame contains multiple samples for a channel, only the last
/// sample should be written to hardware.
TEST_F(TestWriteTask, testLastWriteWins) {
    auto sink = std::make_unique<WriteTaskSink>(
        ctx->client,
        conn_pool,
        reader,
        std::move(*cfg)
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));

    auto fr = ::x::telem::Frame(1);
    fr.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(std::vector<uint32_t>{111, 222, 333})
    );
    ASSERT_NIL(sink->write(fr));

    std::this_thread::sleep_for(std::chrono::milliseconds(500));

    auto client = ASSERT_NIL_P(
        connection::connect(conn_cfg, {}, "[test.last_write_wins] ")
    );
    const auto result = ASSERT_NIL_P(
        testutil::simple_read(client, "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(result.at<uint32_t>(0), 333);

    ASSERT_NIL(sink->stop());
}

TEST_F(TestWriteTask, testReconnectAfterServerRestart) {
    auto sink = this->create_sink(std::move(*cfg));
    ASSERT_NIL(sink->start("start_cmd", this->cancel));

    // First write should succeed
    auto fr1 = ::x::telem::Frame(1);
    fr1.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(11111), x::telem::UINT32_T)
    );
    ASSERT_NIL(sink->write(fr1));

    // Stop the server to simulate connection loss
    server->stop();
    std::this_thread::sleep_for(std::chrono::milliseconds(500));

    // Write while server is down - should fail
    auto fr2 = ::x::telem::Frame(1);
    fr2.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(22222), x::telem::UINT32_T)
    );
    ASSERT_OCCURRED_AS(sink->write(fr2), errors::UNREACHABLE);

    // Restart the server and wait for it to be ready
    ASSERT_TRUE(server->start_and_wait());

    // Write after server restart - should trigger reconnect and succeed
    auto fr3 = ::x::telem::Frame(1);
    fr3.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(33333), x::telem::UINT32_T)
    );
    ASSERT_NIL(sink->write(fr3));

    // Verify the third value was written
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.reconnect] "));
    const auto result = ASSERT_NIL_P(
        testutil::simple_read(client, "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(result.at<uint32_t>(0), 33333);

    ASSERT_NIL(sink->stop());
}

/// @brief it should retrieve the server again when its connection breaks, so a changed
/// endpoint takes effect without configuring the task again.
TEST_F(TestWriteTask, testReconnectUsesUpdatedServer) {
    auto sink = this->create_sink(std::move(*cfg));
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto moved_server_cfg = testutil::ServerConfig::create_default();
    testutil::Server moved_server(moved_server_cfg);
    ASSERT_TRUE(moved_server.start_and_wait());
    auto moved_cfg = conn_cfg;
    moved_cfg.endpoint = moved_server.endpoint();
    ASSERT_NIL(
        testutil::set_connection(
            *ctx->client,
            this->opc_server.key.to_string(),
            {.endpoint = moved_cfg.endpoint}
        )
    );
    server->stop();
    std::this_thread::sleep_for(std::chrono::milliseconds(500));

    auto fr = ::x::telem::Frame(1);
    fr.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(22222), x::telem::UINT32_T)
    );
    ASSERT_NIL(sink->write(fr));

    auto client = ASSERT_NIL_P(connection::connect(moved_cfg, {}, "[test.moved] "));
    const auto result = ASSERT_NIL_P(
        testutil::simple_read(client, "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(result.at<uint32_t>(0), 22222);
    ASSERT_NIL(sink->stop());
}

TEST_F(TestWriteTask, testMultipleSequentialWrites) {
    auto sink = std::make_unique<WriteTaskSink>(
        ctx->client,
        conn_pool,
        reader,
        std::move(*cfg)
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));

    // Perform multiple writes with different values
    for (int i = 0; i < 5; i++) {
        auto fr = ::x::telem::Frame(1);
        fr.emplace(
            this->uint32_cmd_channel.key,
            x::telem::Series(static_cast<uint32_t>(i * 1000), x::telem::UINT32_T)
        );
        ASSERT_NIL(sink->write(fr));
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
    }

    // Verify the final value
    auto client = ASSERT_NIL_P(
        connection::connect(conn_cfg, {}, "[test.multi_write] ")
    );
    const auto result = ASSERT_NIL_P(
        testutil::simple_read(client, "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(result.at<uint32_t>(0), 4000);

    ASSERT_NIL(sink->stop());
}

/// @brief it should warn about a node that the server rejects and still write the other
/// nodes in the command.
TEST_F(TestWriteTask, testRejectedNodeWritesOthers) {
    const auto bad_cmd = ASSERT_NIL_P(ctx->client->channels.create(
        make_unique_channel_name("bad_node_cmd"),
        x::telem::UINT32_T,
        true
    ));
    x::json::json task_cfg = {
        {"device", this->opc_server.key.to_string()},
        {"channels",
         x::json::json::array({
             {{"node_id", "NS=99;I=99999"},
              {"cmd_channel", bad_cmd.key},
              {"disabled", false}},
             {{"node_id", "NS=1;S=TestUInt32"},
              {"cmd_channel", this->uint32_cmd_channel.key},
              {"disabled", false}},
         })}
    };
    auto p = x::json::Parser(task_cfg);
    auto write_cfg = WriteTaskConfig(ctx->client, p);
    ASSERT_NIL(p.error());
    const auto sink = std::make_unique<WriteTaskSink>(
        ctx->client,
        conn_pool,
        reader,
        std::move(write_cfg)
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(2);
    fr.emplace(
        bad_cmd.key,
        x::telem::Series(static_cast<uint32_t>(1), x::telem::UINT32_T)
    );
    fr.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(4321), x::telem::UINT32_T)
    );
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(
        sink->take_warning().description,
        bad_cmd.name +
            " returned BadNodeIdUnknown. The node id refers to a node that does not "
            "exist in the server address space."
    );
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.rejected] "));
    const auto result = ASSERT_NIL_P(
        testutil::simple_read(client, "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(result.at<uint32_t>(0), 4321);
    EXPECT_EQ(sink->take_refused(), std::set<synnax::channel::Key>{bad_cmd.key});
    EXPECT_EQ(sink->command_name(bad_cmd.key), bad_cmd.name);
    ASSERT_NIL(sink->stop());
}

/// @brief it should write a good command at once after one that the server rejects, and
/// warn until then.
TEST_F(TestWriteTask, testRejectedNodeDelaysNoCommand) {
    x::json::Parser p(x::json::json{{"node_id", "NS=99;I=99999"}});
    this->cfg->channels.at(this->float_cmd_channel.key)->node = types::NodeId::parse(
        "node_id",
        p
    );
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(this->float_cmd_channel.key, x::telem::Series(1.0f));
    reads->emplace_back(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(8642))
    );
    // A breaker wait would outlast the timeout below.
    common::WriteTask wt(
        task,
        ctx,
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND},
        std::make_unique<WriteTaskSink>(
            ctx->client,
            conn_pool,
            reader,
            std::move(*cfg)
        ),
        nullptr,
        driver::pipeline::testutil::simple_streamer_factory(
            {this->float_cmd_channel.key, this->uint32_cmd_channel.key},
            reads
        )
    );
    ASSERT_TRUE(wt.start("start_cmd", this->cancel));
    x::defer::defer stop([&] { wt.stop("stop_cmd", true); });
    const auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.late] "));
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        read_value<uint32_t>(client, "NS=1;S=TestUInt32"),
        8642,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return ctx->last_status().message; },
        std::string("Task running"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto statuses = ctx->snapshot();
    const auto warning = std::ranges::find(
        statuses,
        synnax::status::VARIANT_WARNING,
        &synnax::task::Status::variant
    );
    ASSERT_NE(warning, statuses.end());
    EXPECT_EQ(warning->message, "Failed to write commands");
    EXPECT_EQ(
        warning->description,
        this->float_cmd_channel.name +
            " returned BadNodeIdUnknown. The node id refers to a node that does not "
            "exist in the server address space."
    );
    EXPECT_TRUE(warning->details.running);
}

/// @returns a sink that writes cmd_channel to node_id on device.
std::unique_ptr<WriteTaskSink> sink_for(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::shared_ptr<connection::Pool> &pool,
    const std::string &device,
    const synnax::channel::Key cmd_channel,
    const std::string &node_id
) {
    x::json::json task_cfg = {
        {"device", device},
        {"channels",
         x::json::json::array({
             {{"node_id", node_id}, {"cmd_channel", cmd_channel}, {"disabled", false}},
         })}
    };
    auto p = x::json::Parser(task_cfg);
    auto write_cfg = WriteTaskConfig(client, p);
    EXPECT_NIL(p.error());
    return std::make_unique<WriteTaskSink>(
        client,
        pool,
        std::make_shared<secret::Reader>(client, secret::Config{}),
        std::move(write_cfg)
    );
}

/// @brief it should write a node by the URI of its namespace.
TEST_F(TestWriteTask, testWritesNamespaceURINode) {
    const auto sink = sink_for(
        ctx->client,
        conn_pool,
        this->opc_server.key.to_string(),
        this->uint32_cmd_channel.key,
        "nsu=urn:open62541.server.application;s=TestUInt32"
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(2468), x::telem::UINT32_T)
    );
    ASSERT_NIL(sink->write(fr));
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.nsu] "));
    const auto result = ASSERT_NIL_P(
        testutil::simple_read(client, "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(result.at<uint32_t>(0), 2468);
    ASSERT_NIL(sink->stop());
}

/// @brief it should reject a value for a node in a namespace that the server lacks.
TEST_F(TestWriteTask, testUnknownNamespaceRejectsValue) {
    const auto sink = sink_for(
        ctx->client,
        conn_pool,
        this->opc_server.key.to_string(),
        this->uint32_cmd_channel.key,
        "nsu=urn:missing;s=TestUInt32"
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(1357), x::telem::UINT32_T)
    );
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(
        sink->take_warning().description,
        this->uint32_cmd_channel.name + ": the server has no namespace urn:missing."
    );
    ASSERT_NIL(sink->stop());
}

/// @brief it should convert a command to the data type of its node.
TEST_F(TestWriteTask, testConvertsCommandToNodeType) {
    const auto cmd = ASSERT_NIL_P(ctx->client->channels.create(
        make_unique_channel_name("float_cmd"),
        x::telem::FLOAT64_T,
        true
    ));
    const auto sink = sink_for(
        ctx->client,
        conn_pool,
        this->opc_server.key.to_string(),
        cmd.key,
        "NS=1;S=TestUInt32"
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(cmd.key, x::telem::Series(77.0));
    ASSERT_NIL(sink->write(fr));
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.convert] "));
    const auto result = ASSERT_NIL_P(
        testutil::simple_read(client, "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(result.at<uint32_t>(0), 77);
    ASSERT_NIL(sink->stop());
}

/// @brief it should not send a command that the type of its node cannot hold.
TEST_F(TestWriteTask, testRejectsCommandOutOfRange) {
    const auto cmd = ASSERT_NIL_P(ctx->client->channels.create(
        make_unique_channel_name("float_cmd"),
        x::telem::FLOAT64_T,
        true
    ));
    const auto sink = sink_for(
        ctx->client,
        conn_pool,
        this->opc_server.key.to_string(),
        cmd.key,
        "NS=1;S=TestUInt32"
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(cmd.key, x::telem::Series(-1.0));
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(
        sink->take_warning().description,
        cmd.name + ": -1 is out of range for a UInt32 node."
    );
    ASSERT_NIL(sink->stop());
}

/// @brief it should write a node in a namespace that the server adds after the task
/// starts, on the same Session, converted to the data type of the node.
TEST_F(TestWriteTask, testNamespaceAddedAfterStart) {
    const auto cmd = ASSERT_NIL_P(ctx->client->channels.create(
        make_unique_channel_name("float_cmd"),
        x::telem::FLOAT64_T,
        true
    ));
    const auto sink = sink_for(
        ctx->client,
        conn_pool,
        this->opc_server.key.to_string(),
        cmd.key,
        "nsu=urn:late;s=Late"
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(cmd.key, x::telem::Series(97.0));
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(sink->take_warning().message, "Failed to write commands");
    const auto sessions = server->sessions_created.load();
    UA_UInt32 initial = 0;
    UA_Variant value;
    UA_Variant_setScalar(&value, &initial, &UA_TYPES[UA_TYPES_UINT32]);
    server->add_namespace(
        "urn:late",
        {{0, "Late", &UA_TYPES[UA_TYPES_UINT32], value, "Late"}}
    );
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(server->sessions_created.load(), sessions);
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.late] "));
    const auto result = ASSERT_NIL_P(testutil::simple_read(client, "NS=2;S=Late"));
    EXPECT_EQ(result.at<uint32_t>(0), 97);
    ASSERT_NIL(sink->stop());
}

/// @brief it should convert a command to the data type of a node that the server adds
/// after the task starts, on the same Session.
TEST_F(TestWriteTask, testNodeAddedAfterStart) {
    const auto cmd = ASSERT_NIL_P(ctx->client->channels.create(
        make_unique_channel_name("float_cmd"),
        x::telem::FLOAT64_T,
        true
    ));
    const auto sink = sink_for(
        ctx->client,
        conn_pool,
        this->opc_server.key.to_string(),
        cmd.key,
        "NS=1;S=Late"
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(cmd.key, x::telem::Series(97.0));
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(sink->take_warning().message, "Failed to write commands");
    const auto sessions = server->sessions_created.load();
    UA_UInt32 initial = 0;
    UA_Variant value;
    UA_Variant_setScalar(&value, &initial, &UA_TYPES[UA_TYPES_UINT32]);
    server->add_namespace(
        testutil::SERVER_APPLICATION_URI,
        {{0, "Late", &UA_TYPES[UA_TYPES_UINT32], value, "Late"}}
    );
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(server->sessions_created.load(), sessions);
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.late] "));
    const auto result = ASSERT_NIL_P(testutil::simple_read(client, "NS=1;S=Late"));
    EXPECT_EQ(result.at<uint32_t>(0), 97);
    ASSERT_NIL(sink->stop());
}

/// @brief it should write more nodes than the server allows in one request.
TEST_F(TestWriteTask, testSplitsWriteAtServerLimit) {
    server->stop();
    server->cfg.max_nodes_per_write = 2;
    ASSERT_TRUE(server->start_and_wait());
    const auto sink = std::make_unique<WriteTaskSink>(
        ctx->client,
        conn_pool,
        reader,
        std::move(*cfg)
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(3);
    fr.emplace(
        this->bool_cmd_channel.key,
        x::telem::Series(static_cast<uint8_t>(0), x::telem::UINT8_T)
    );
    fr.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(9753), x::telem::UINT32_T)
    );
    fr.emplace(
        this->float_cmd_channel.key,
        x::telem::Series(1.5f, x::telem::FLOAT32_T)
    );
    ASSERT_NIL(sink->write(fr));
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.split] "));
    EXPECT_EQ(
        ASSERT_NIL_P(testutil::simple_read(client, "NS=1;S=TestBoolean"))
            .at<uint8_t>(0),
        0
    );
    EXPECT_EQ(
        ASSERT_NIL_P(testutil::simple_read(client, "NS=1;S=TestUInt32"))
            .at<uint32_t>(0),
        9753
    );
    EXPECT_FLOAT_EQ(
        ASSERT_NIL_P(testutil::simple_read(client, "NS=1;S=TestFloat")).at<float>(0),
        1.5f
    );
    ASSERT_NIL(sink->stop());
}

/// @brief it should start while the server is off, and write once the server returns.
TEST_F(TestWriteTask, testStartsWhileServerOff) {
    server->stop();
    const auto sink = this->create_sink(std::move(*cfg));
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(777), x::telem::UINT32_T)
    );
    ASSERT_OCCURRED_AS(sink->write(fr), errors::UNREACHABLE);
    ASSERT_TRUE(server->start_and_wait());
    ASSERT_NIL(sink->write(fr));
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.off] "));
    const auto result = ASSERT_NIL_P(
        testutil::simple_read(client, "NS=1;S=TestUInt32")
    );
    EXPECT_EQ(result.at<uint32_t>(0), 777);
    ASSERT_NIL(sink->stop());
}

/// @brief it should send nothing after a slow connect, so that the pipeline checks the
/// age of the command again, and send the command at the next write.
TEST_F(TestWriteTask, testSlowConnectSendsNothing) {
    const auto sink = std::make_unique<WriteTaskSink>(
        ctx->client,
        conn_pool,
        reader,
        std::move(*cfg),
        // Each Session that the server creates takes 2 s on this clock.
        [this] {
            return std::chrono::steady_clock::time_point{} +
                   std::chrono::seconds(2) * server->sessions_created.load();
        }
    );
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    server->stop();
    auto fr = x::telem::Frame(1);
    fr.emplace(
        this->uint32_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(778), x::telem::UINT32_T)
    );
    ASSERT_OCCURRED_AS(sink->write(fr), errors::NOT_OPENED);
    ASSERT_TRUE(server->start_and_wait());
    auto client = ASSERT_NIL_P(connection::connect(conn_cfg, {}, "[test.slow] "));
    const auto err = sink->write(fr);
    ASSERT_OCCURRED_AS(err, errors::UNREACHABLE);
    EXPECT_EQ(err.data(), "The server took too long to connect.");
    const auto read = [&] {
        return testutil::simple_read(client, "NS=1;S=TestUInt32");
    };
    EXPECT_NE(ASSERT_NIL_P(read()).at<uint32_t>(0), 778);
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(ASSERT_NIL_P(read()).at<uint32_t>(0), 778);
    ASSERT_NIL(sink->stop());
}

/// @brief it should keep writing after the Driver certificate changes and the server
/// trusts only the new certificate.
TEST_F(TestWriteTask, testWriteUsesNewCertificate) {
    const auto store = testutil::create_store();
    conn_pool = std::make_shared<connection::Pool>(store);
    const auto old = ASSERT_NIL_P(store->current());
    const auto server_id = ASSERT_NIL_P(testutil::create_server_identity());
    auto server_cfg = testutil::ServerConfig::create_default();
    server_cfg.identity = server_id;
    server_cfg.trusted_clients = {old.certificate};
    auto secured = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(secured->start_and_wait());
    this->create_secured_server(secured->endpoint(), server_id.certificate);
    const auto sink = this->create_secured_sink("NS=1;S=TestUInt32");
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(
        this->secured_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(1), x::telem::UINT32_T)
    );
    ASSERT_NIL(sink->write(fr));
    const auto next = ASSERT_NIL_P(store->regenerate());
    secured->stop();
    server_cfg.port = secured->port();
    server_cfg.trusted_clients = {next.certificate};
    secured = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(secured->start_and_wait());
    ASSERT_NIL(sink->write(fr));
    ASSERT_NIL(sink->stop());
}

/// @brief it should wait for a server that trusts the first certificate to pin one,
/// then write with the pin without a new configuration.
TEST_F(TestWriteTask, testWriteWaitsForServerCertificatePin) {
    const auto server_id = ASSERT_NIL_P(testutil::create_server_identity());
    auto server_cfg = testutil::ServerConfig::create_default();
    server_cfg.identity = server_id;
    testutil::Server secured(server_cfg);
    ASSERT_TRUE(secured.start_and_wait());
    this->create_secured_server(
        secured.endpoint(),
        synnax::opcua::server::FirstUseTrust{}
    );
    const auto sink = this->create_secured_sink("NS=1;S=TestUInt32");
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(
        this->secured_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(1), x::telem::UINT32_T)
    );
    const auto err = sink->write(fr);
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNPINNED);
    ASSERT_MATCHES(err, driver::errors::TEMPORARY_HARDWARE_ERROR);
    ASSERT_EQ(conn_pool->size(), 0);
    ASSERT_NIL(
        testutil::pin(
            *ctx->client,
            this->secured_server.key,
            secured.endpoint(),
            secret::testutil::create_certificate(
                *ctx->client,
                server_id.certificate.pem()
            )
        )
    );
    ASSERT_NIL(sink->write(fr));
    ASSERT_NIL(sink->stop());
}

/// @brief it should log in to the server with the password in its secret.
TEST_F(TestWriteTask, testWriteLogsInWithPasswordSecret) {
    const auto server_id = ASSERT_NIL_P(testutil::create_server_identity());
    auto server_cfg = testutil::ServerConfig::create_default();
    server_cfg.identity = server_id;
    server_cfg.users = {{"user", x::x509::testutil::KEY}};
    testutil::Server secured(server_cfg);
    ASSERT_TRUE(secured.start_and_wait());
    this->create_secured_server(
        secured.endpoint(),
        server_id.certificate,
        "user",
        secret::testutil::create_secret(*ctx->client)
    );
    reader = std::make_shared<secret::Reader>(
        std::make_shared<synnax::Synnax>(
            rack_client_config(*ctx->client, this->secured_server.rack)
        ),
        secret::Config{.rack = this->secured_server.rack}
    );
    const auto sink = this->create_secured_sink("NS=1;S=TestUInt32");
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(
        this->secured_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(1), x::telem::UINT32_T)
    );
    ASSERT_NIL(sink->write(fr));
    ASSERT_NIL(sink->stop());
}

/// @brief it should not send a write again for a node error after the Driver
/// certificate changes, since a new connection cannot fix it.
TEST_F(TestWriteTask, testNodeErrorKeepsConnection) {
    const auto store = testutil::create_store();
    conn_pool = std::make_shared<connection::Pool>(store);
    const auto server_id = ASSERT_NIL_P(testutil::create_server_identity());
    auto server_cfg = testutil::ServerConfig::create_default();
    server_cfg.identity = server_id;
    testutil::Server secured(server_cfg);
    ASSERT_TRUE(secured.start_and_wait());
    this->create_secured_server(secured.endpoint(), server_id.certificate);
    const auto sink = this->create_secured_sink("NS=99;I=99999");
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    auto fr = x::telem::Frame(1);
    fr.emplace(
        this->secured_cmd_channel.key,
        x::telem::Series(static_cast<uint32_t>(1), x::telem::UINT32_T)
    );
    ASSERT_NIL_P(store->regenerate());
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(sink->take_warning().message, "Failed to write commands");
    ASSERT_EQ(conn_pool->size(), 1);
    ASSERT_NIL(sink->stop());
}

/// @brief it should configure when a disabled channel has no node id or Synnax
/// channel bound to it.
TEST_F(TestWriteTask, testUnboundDisabledChannel) {
    x::json::json task_cfg{
        {"device", this->opc_server.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"key", "NS=2;I=1"},
               {"name", "bool_write_test"},
               {"node_name", "TestBoolean"},
               {"node_id", "NS=1;S=TestBoolean"},
               {"cmd_channel", this->bool_cmd_channel.key},
               {"disabled", false},
               {"data_type", "uint8"}},
              {{"key", "blank"}, {"disabled", true}}}
         )}
    };

    auto p = x::json::Parser(task_cfg);
    const auto parsed = std::make_unique<WriteTaskConfig>(ctx->client, p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(parsed->channels.size(), 1);
    EXPECT_TRUE(parsed->channels.contains(this->bool_cmd_channel.key));
}

/// @brief it should parse the device key and the start fields of a stored config.
TEST_F(TestWriteTask, testParsesDeviceAndStartFields) {
    x::json::json task_cfg{
        {"auto_start", true},
        {"device", this->opc_server.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"key", "NS=2;I=1"},
               {"node_id", "NS=1;S=TestBoolean"},
               {"cmd_channel", this->bool_cmd_channel.key},
               {"disabled", false}}}
         )}
    };
    auto p = x::json::Parser(task_cfg);
    const auto parsed = std::make_unique<WriteTaskConfig>(ctx->client, p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(parsed->device_key, this->opc_server.key.to_string());
    EXPECT_TRUE(parsed->auto_start);
}

/// @brief it should reject a config with no device or an empty device.
TEST_F(TestWriteTask, testRequiresDevice) {
    x::json::json task_cfg{
        {"channels",
         x::json::json::array(
             {{{"key", "NS=2;I=1"},
               {"node_id", "NS=1;S=TestBoolean"},
               {"cmd_channel", this->bool_cmd_channel.key},
               {"disabled", false}}}
         )}
    };
    auto missing = x::json::Parser(task_cfg);
    const auto missing_cfg = std::make_unique<WriteTaskConfig>(ctx->client, missing);
    ASSERT_OCCURRED_AS(missing.error(), x::errors::VALIDATION);
    EXPECT_TRUE(missing.field_has_err("device"));

    task_cfg["device"] = "";
    auto empty = x::json::Parser(task_cfg);
    const auto empty_cfg = std::make_unique<WriteTaskConfig>(ctx->client, empty);
    ASSERT_OCCURRED_AS(empty.error(), x::errors::VALIDATION);
    EXPECT_TRUE(empty.field_has_err("device"));
}

/// @brief it should reject two channels that take commands from one channel.
TEST_F(TestWriteTask, testDuplicateCommandChannel) {
    x::json::json task_cfg{
        {"device", this->opc_server.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"key", "NS=2;I=1"},
               {"node_id", "NS=1;S=TestBoolean"},
               {"cmd_channel", this->bool_cmd_channel.key},
               {"disabled", false}},
              {{"key", "NS=2;I=2"},
               {"node_id", "NS=1;S=TestUInt16"},
               {"cmd_channel", this->bool_cmd_channel.key},
               {"disabled", false}}}
         )}
    };
    auto p = x::json::Parser(task_cfg);
    const auto parsed = std::make_unique<WriteTaskConfig>(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

}
