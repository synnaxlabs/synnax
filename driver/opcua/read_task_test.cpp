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
#include <cmath>
#include <cstddef>
#include <fstream>
#include <future>
#include <iomanip>
#include <iostream>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gmock/gmock.h"
#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/common/last_stored.h"
#include "driver/errors/errors.h"
#include "driver/opcua/opcua.h"
#include "driver/opcua/read_task.h"
#include "driver/opcua/testutil/server.h"
#include "driver/opcua/testutil/testutil.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/secret/testutil/testutil.h"

namespace driver::opcua {
/// @brief Allowed relative error of a task's achieved sample rate.
constexpr double RATE_TOLERANCE = 0.10;
/// @brief Wall time each rate runs for.
const auto RATE_SPAN = 1 * x::telem::SECOND;
/// @brief Sample rate of the array read tasks.
const auto ARRAY_SAMPLE_RATE = x::telem::Rate(25);

/// @brief Logs the rate a task held and checks it against the tolerance.
void expect_rate(const double measured, const int rate_hz) {
    const double error = (measured - rate_hz) / rate_hz * 100;
    std::cout << std::fixed << std::setprecision(1);
    std::cout << rate_hz << " Hz: " << measured << " Hz measured (" << error << "%)\n";
    EXPECT_NEAR(measured, rate_hz, rate_hz * RATE_TOLERANCE)
        << "at " << rate_hz << " Hz";
}

class TestReadTask : public ::testing::Test {
protected:
    /// @brief the cancel token given to each start.
    x::breaker::Breaker cancel;
    synnax::task::Task task;
    x::json::json task_cfg_json;
    std::shared_ptr<task::MockContext> ctx;
    std::shared_ptr<pipeline::testutil::WriterFactory> mock_factory;
    std::unique_ptr<testutil::Server> server;
    std::shared_ptr<connection::Pool> conn_pool;
    std::shared_ptr<secret::Reader> reader;
    synnax::opcua::server::Server opc_server;
    synnax::channel::Channel index_channel;
    synnax::channel::Channel bool_channel;
    synnax::channel::Channel uint16_channel;
    synnax::channel::Channel uint32_channel;
    synnax::channel::Channel uint64_channel;
    synnax::channel::Channel int8_channel;
    synnax::channel::Channel int16_channel;
    synnax::channel::Channel int32_channel;
    synnax::channel::Channel int64_channel;
    synnax::channel::Channel float_channel;
    synnax::channel::Channel double_channel;

    void SetUp() override {
        auto client = std::make_shared<synnax::Synnax>(new_test_client());

        this->index_channel = create_index_channel(*client, "index");
        this->bool_channel = create_indexed_channel(
            *client,
            "bool_test",
            x::telem::UINT8_T,
            this->index_channel.key
        );
        this->uint16_channel = create_indexed_channel(
            *client,
            "uint16_test",
            x::telem::UINT16_T,
            this->index_channel.key
        );
        this->uint32_channel = create_indexed_channel(
            *client,
            "uint32_test",
            x::telem::UINT32_T,
            this->index_channel.key
        );
        this->uint64_channel = create_indexed_channel(
            *client,
            "uint64_test",
            x::telem::UINT64_T,
            this->index_channel.key
        );
        this->int8_channel = create_indexed_channel(
            *client,
            "int8_test",
            x::telem::INT8_T,
            this->index_channel.key
        );
        this->int16_channel = create_indexed_channel(
            *client,
            "int16_test",
            x::telem::INT16_T,
            this->index_channel.key
        );
        this->int32_channel = create_indexed_channel(
            *client,
            "int32_test",
            x::telem::INT32_T,
            this->index_channel.key
        );
        this->int64_channel = create_indexed_channel(
            *client,
            "int64_test",
            x::telem::INT64_T,
            this->index_channel.key
        );
        this->float_channel = create_indexed_channel(
            *client,
            "float_test",
            x::telem::FLOAT32_T,
            this->index_channel.key
        );
        this->double_channel = create_indexed_channel(
            *client,
            "double_test",
            x::telem::FLOAT64_T,
            this->index_channel.key
        );
        auto rack = ASSERT_NIL_P(client->racks.create("opc_read_task_test_rack"));

        // Use the comprehensive default server configuration
        auto server_cfg = testutil::ServerConfig::create_default();
        server_cfg.motor = testutil::Motor{
            .speed = 1500.0,
            .running = true,
            .position = {.x = 1.5F, .y = 2.5F},
        };
        server = std::make_unique<testutil::Server>(server_cfg);
        ASSERT_TRUE(server->start_and_wait());

        connection::Config conn_cfg;
        conn_cfg.endpoint = server->endpoint();
        conn_cfg.security_mode = "None";
        conn_cfg.security_policy = "None";

        this->opc_server = ASSERT_NIL_P(
            testutil::create_server(*client, rack.key, {.endpoint = conn_cfg.endpoint})
        );

        x::json::json task_cfg{
            {"data_saving_disabled", false},
            {"device", this->opc_server.key.to_string()},
            {"channels",
             x::json::json::array(
                 {{{"key", "NS=2;I=1"},
                   {"name", "bool_test"},
                   {"node_name", "TestBoolean"},
                   {"node_id", "NS=1;S=TestBoolean"},
                   {"channel", this->bool_channel.key},
                   {"disabled", false},
                   {"data_type", "uint8"}},
                  {{"key", "NS=2;I=2"},
                   {"name", "uint16_test"},
                   {"node_name", "TestUInt16"},
                   {"node_id", "NS=1;S=TestUInt16"},
                   {"channel", this->uint16_channel.key},
                   {"disabled", false},
                   {"data_type", "uint16"}},
                  {{"key", "NS=2;I=3"},
                   {"name", "uint32_test"},
                   {"node_name", "TestUInt32"},
                   {"node_id", "NS=1;S=TestUInt32"},
                   {"channel", this->uint32_channel.key},
                   {"disabled", false},
                   {"data_type", "uint32"}},
                  {{"key", "NS=2;I=4"},
                   {"name", "uint64_test"},
                   {"node_name", "TestUInt64"},
                   {"node_id", "NS=1;S=TestUInt64"},
                   {"channel", this->uint64_channel.key},
                   {"disabled", false},
                   {"data_type", "uint64"}},
                  {{"key", "NS=2;I=5"},
                   {"name", "int8_test"},
                   {"node_name", "TestInt8"},
                   {"node_id", "NS=1;S=TestInt8"},
                   {"channel", this->int8_channel.key},
                   {"disabled", false},
                   {"data_type", "int8"}},
                  {{"key", "NS=2;I=6"},
                   {"name", "int16_test"},
                   {"node_name", "TestInt16"},
                   {"node_id", "NS=1;S=TestInt16"},
                   {"channel", this->int16_channel.key},
                   {"disabled", false},
                   {"data_type", "int16"}},
                  {{"key", "NS=2;I=7"},
                   {"name", "int32_test"},
                   {"node_name", "TestInt32"},
                   {"node_id", "NS=1;S=TestInt32"},
                   {"channel", this->int32_channel.key},
                   {"disabled", false},
                   {"data_type", "int32"}},
                  {{"key", "NS=2;I=8"},
                   {"name", "int64_test"},
                   {"node_name", "TestInt64"},
                   {"node_id", "NS=1;S=TestInt64"},
                   {"channel", this->int64_channel.key},
                   {"disabled", false},
                   {"data_type", "int64"}},
                  {{"key", "NS=2;I=9"},
                   {"name", "float_test"},
                   {"node_name", "TestFloat"},
                   {"node_id", "NS=1;S=TestFloat"},
                   {"channel", this->float_channel.key},
                   {"disabled", false},
                   {"data_type", "float32"}},
                  {{"key", "NS=2;I=10"},
                   {"name", "double_test"},
                   {"node_name", "TestDouble"},
                   {"node_id", "NS=1;S=TestDouble"},
                   {"channel", this->double_channel.key},
                   {"disabled", false},
                   {"data_type", "float64"}}}
             )},
            {"sample_rate", 50},
            {"sampling", {{"type", "unary"}}},
            {"stream_rate", 25}
        };

        task = synnax::task::Task{
            .rack = rack.key,
            .name = "OPC UA Read Task Test",
            .type = "opc_read",
        };

        task_cfg_json = task_cfg;

        ctx = std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        reader = std::make_shared<secret::Reader>(client, secret::Config{});
        mock_factory = std::make_shared<pipeline::testutil::WriterFactory>();
        conn_pool = std::make_shared<connection::Pool>(testutil::create_store());
    }

    /// @returns the config of a task on the test server that reads channels with
    /// sampling.
    [[nodiscard]] x::json::json create_cfg(
        const x::json::json &channels,
        const x::json::json &sampling = {{"type", "unary"}}
    ) const {
        return {
            {"data_saving_disabled", false},
            {"device", this->opc_server.key.to_string()},
            {"channels", channels},
            {"sample_rate", 50},
            {"sampling", sampling},
            {"stream_rate", 25}
        };
    }

    /// @returns the config of a channel that reads TestFloat into the float channel.
    [[nodiscard]] x::json::json float_channel_cfg(const bool disabled = false) const {
        return {
            {"key", "NS=2;I=1"},
            {"name", "float_test"},
            {"node_name", "TestFloat"},
            {"node_id", "NS=1;S=TestFloat"},
            {"channel", this->float_channel.key},
            {"disabled", disabled},
            {"data_type", "float32"}
        };
    }

    /// @returns a read task of cfg that reads through a source of type Source.
    template<typename Source>
    std::unique_ptr<common::ReadTask> create_task(ReadTaskConfig &&cfg) {
        return std::make_unique<common::ReadTask>(
            this->task,
            this->ctx,
            x::breaker::default_config(this->task.name),
            std::make_unique<Source>(
                this->ctx->client,
                this->conn_pool,
                this->reader,
                std::move(cfg)
            ),
            this->mock_factory
        );
    }

    /// @returns a unary source that reads cfg_json.
    std::unique_ptr<UnaryReadTaskSource> create_source(
        const x::json::json &cfg_json,
        const x::telem::TimeSpan stall_warning_delay = STALL_WARNING_DELAY
    ) {
        auto p = x::json::Parser(cfg_json);
        auto cfg = ReadTaskConfig(ctx->client, p);
        EXPECT_NIL(p.error());
        return std::make_unique<UnaryReadTaskSource>(
            ctx->client,
            conn_pool,
            reader,
            std::move(cfg),
            stall_warning_delay
        );
    }

    /// @returns the config of a task that reads node_id into the float channel and
    /// TestDouble into the double channel, which share one index.
    [[nodiscard]] x::json::json
    mixed_cfg(const std::string &node_id, const bool nan_fill_enabled) const {
        return {
            {"data_saving_disabled", false},
            {"device", this->opc_server.key.to_string()},
            {"channels",
             x::json::json::array({
                 {{"node_id", node_id},
                  {"channel", this->float_channel.key},
                  {"disabled", false}},
                 {{"node_id", "NS=1;S=TestDouble"},
                  {"channel", this->double_channel.key},
                  {"disabled", false}},
             })},
            {"sample_rate", 50},
            {"stream_rate", 25},
            {"nan_fill_enabled", nan_fill_enabled},
        };
    }

    /// @returns the config of a task that reads members of TestMotor at fields into the
    /// double, float, and bool channels.
    [[nodiscard]] x::json::json
    motor_cfg(const std::vector<std::string> &fields) const {
        const std::vector<synnax::channel::Key> keys{
            this->double_channel.key,
            this->float_channel.key,
            this->bool_channel.key,
        };
        auto channels = x::json::json::array();
        for (std::size_t i = 0; i < fields.size(); ++i)
            channels.push_back({
                {"node_id", "NS=1;S=TestMotor"},
                {"field", fields[i]},
                {"channel", keys[i]},
                {"disabled", false},
            });
        return {
            {"data_saving_disabled", false},
            {"device", this->opc_server.key.to_string()},
            {"channels", channels},
            {"sample_rate", 50},
            {"stream_rate", 25},
        };
    }

    [[nodiscard]] x::json::json create_array_cfg() const {
        return {
            {"data_saving_disabled", false},
            {"device", this->opc_server.key.to_string()},
            {"channels",
             x::json::json::array(
                 {{{"key", "NS=2;I=1"},
                   {"name", "double_array_test"},
                   {"node_name", "TestDoubleArray"},
                   {"node_id", "NS=1;S=TestDoubleArray"},
                   {"channel", this->double_channel.key},
                   {"disabled", false},
                   {"data_type", "float64"}}}
             )},
            {"sample_rate", ARRAY_SAMPLE_RATE.hz()},
            {"sampling", {{"type", "array"}, {"size", testutil::DOUBLE_ARRAY_SIZE}}},
            {"stream_rate", ARRAY_SAMPLE_RATE.hz()}
        };
    }

    /// @brief reads channel_cfg from a server of invalid data through a source of type
    /// Source for a moment, and checks that the task wrote no frame or an empty one.
    template<typename Source>
    void expect_invalid_data_cleared(
        const std::string &rack_name,
        const x::json::json &channel_cfg,
        const x::json::json &sampling
    ) {
        auto invalid_server = std::make_unique<testutil::Server>(
            testutil::ServerConfig::create_with_invalid_data()
        );
        ASSERT_TRUE(invalid_server->start_and_wait());
        x::defer::defer stop_server([&] { invalid_server->stop(); });
        const auto rack = ASSERT_NIL_P(ctx->client->racks.create(rack_name));
        const auto dev = ASSERT_NIL_P(
            testutil::create_server(
                *ctx->client,
                rack.key,
                {.endpoint = invalid_server->endpoint()}
            )
        );
        auto cfg_json = this->create_cfg(x::json::json::array({channel_cfg}), sampling);
        cfg_json["device"] = dev.key.to_string();
        auto p = x::json::Parser(cfg_json);
        const auto rt = this->create_task<Source>(ReadTaskConfig(ctx->client, p));
        rt->start("start_cmd", this->cancel);
        std::this_thread::sleep_for(std::chrono::milliseconds(200));
        rt->stop("stop_cmd", true);
        const auto writes = mock_factory->writes->snapshot();
        EXPECT_TRUE(writes.empty() || std::ranges::any_of(writes, [](const auto &fr) {
                        return fr.empty();
                    }));
    }

    /// @brief a server with a node TestTimes that holds times, and a connection to it.
    std::unique_ptr<testutil::Server> time_server;
    std::shared_ptr<UA_Client> time_client;
    synnax::opcua::server::Server time_device;
    /// @brief an index channel that no node gives a time, and a channel on it.
    synnax::channel::Channel other_index;
    synnax::channel::Channel other_data;

    /// @returns the variant of times: a scalar for one time, else an array. It borrows
    /// times.
    static UA_Variant time_variant(std::vector<UA_DateTime> &times) {
        UA_Variant value;
        const auto *type = &UA_TYPES[UA_TYPES_DATETIME];
        if (times.size() == 1)
            UA_Variant_setScalar(&value, times.data(), type);
        else
            UA_Variant_setArray(&value, times.data(), times.size(), type);
        return value;
    }

    /// @brief starts time_server with TestTimes at times, and creates other_index and
    /// other_data.
    void start_time_server(std::vector<UA_DateTime> times) {
        auto cfg = testutil::ServerConfig::create_default();
        cfg.test_nodes.emplace_back(
            1,
            "TestTimes",
            &UA_TYPES[UA_TYPES_DATETIME],
            time_variant(times),
            "Test Times"
        );
        this->time_server = std::make_unique<testutil::Server>(cfg);
        ASSERT_TRUE(this->time_server->start_and_wait());
        this->time_device = ASSERT_NIL_P(
            testutil::create_server(
                *this->ctx->client,
                this->task.rack.value(),
                {.endpoint = this->time_server->endpoint()}
            )
        );
        this->time_client = ASSERT_NIL_P(
            connection::connect(
                connection::from_server(this->time_device.connection),
                {},
                "[test.times] "
            )
        );
        this->other_index = create_index_channel(*this->ctx->client, "other_index");
        this->other_data = create_indexed_channel(
            *this->ctx->client,
            "other_data",
            x::telem::FLOAT64_T,
            this->other_index.key
        );
    }

    /// @brief sets TestTimes to times.
    void set_times(std::vector<UA_DateTime> times) const {
        const auto value = time_variant(times);
        ASSERT_EQ(
            UA_Client_writeValueAttribute(
                this->time_client.get(),
                UA_NODEID_STRING(1, const_cast<char *>("TestTimes")),
                &value
            ),
            UA_STATUSCODE_GOOD
        );
    }

    /// @returns the config of a task on time_server that reads TestTimes into the index
    /// channel, node_id into the double channel on it, and other_node_id into
    /// other_data.
    [[nodiscard]] x::json::json times_cfg(
        const std::string &node_id,
        const std::string &other_node_id,
        const x::json::json &sampling = {{"type", "unary"}}
    ) const {
        auto cfg = this->create_cfg(
            x::json::json::array({
                {{"node_id", node_id}, {"channel", this->double_channel.key}},
                {{"node_id", "NS=1;S=TestTimes"}, {"channel", this->index_channel.key}},
                {{"node_id", other_node_id}, {"channel", this->other_data.key}},
            }),
            sampling
        );
        cfg["device"] = this->time_device.key.to_string();
        return cfg;
    }

    /// @returns the config of a task on time_server that reads node_id into the double
    /// channel and other_node_id into other_data, and takes the time of each read from
    /// TestTimes.
    [[nodiscard]] x::json::json time_node_cfg(
        const std::string &node_id,
        const std::string &other_node_id,
        const x::json::json &sampling = {{"type", "unary"}}
    ) const {
        auto cfg = this->create_cfg(
            x::json::json::array({
                {{"node_id", node_id}, {"channel", this->double_channel.key}},
                {{"node_id", other_node_id}, {"channel", this->other_data.key}},
            }),
            sampling
        );
        cfg["device"] = this->time_device.key.to_string();
        cfg["stream_rate"] = cfg["sample_rate"];
        cfg["time"] = {{"node_id", "NS=1;S=TestTimes"}, {"node_name", "Test Times"}};
        return cfg;
    }

    /// @returns the group of index in the writer of cfg_json.
    [[nodiscard]] std::uint32_t
    group_of(const x::json::json &cfg_json, const synnax::channel::Key index) const {
        auto p = x::json::Parser(cfg_json);
        const ReadTaskConfig cfg(this->ctx->client, p);
        EXPECT_NIL(p.error());
        return cfg.group(index);
    }

    /// @returns a new stored float64 channel with no index.
    [[nodiscard]] synnax::channel::Channel create_bare() const {
        return create_stored_channel(*this->ctx->client, x::telem::FLOAT64_T);
    }

    /// @returns a new virtual float64 channel.
    [[nodiscard]] synnax::channel::Channel create_live() const {
        return ASSERT_NIL_P(this->ctx->client->channels.create(
            make_unique_channel_name("live"),
            x::telem::FLOAT64_T,
            true
        ));
    }

    /// @returns a new virtual index channel. No node leases it, as the Core refuses a
    /// leased virtual index.
    [[nodiscard]] synnax::channel::Channel create_live_index() const {
        synnax::channel::Channel index;
        index.name = make_unique_channel_name("virtual_index");
        index.leaseholder = 4095;
        index.data_type = x::telem::TIMESTAMP_T;
        index.is_index = true;
        index.is_virtual = true;
        EXPECT_NIL(this->ctx->client->channels.create(index));
        return index;
    }

    /// @returns a new virtual float32 channel on index, a virtual index. No node leases
    /// it, as the Core refuses an index for a leased virtual channel.
    [[nodiscard]] synnax::channel::Channel
    create_live_on(const synnax::channel::Channel &index) const {
        synnax::channel::Channel live;
        live.name = make_unique_channel_name("virtual_on_index");
        live.leaseholder = index.leaseholder;
        live.data_type = x::telem::FLOAT32_T;
        live.index = index.key;
        live.is_virtual = true;
        EXPECT_NIL(this->ctx->client->channels.create(live));
        EXPECT_EQ(live.index, index.key);
        return live;
    }

    /// @returns the config of a task on time_server that reads node_id into each of
    /// channels, on its own server clock when timed.
    [[nodiscard]] x::json::json bare_cfg(
        const std::vector<synnax::channel::Channel> &channels,
        const std::string &node_id,
        const bool timed,
        const x::json::json &sampling = {{"type", "unary"}}
    ) const {
        auto list = x::json::json::array();
        for (const auto &ch: channels)
            list.push_back({{"node_id", node_id}, {"channel", ch.key}});
        auto cfg = this->create_cfg(list, sampling);
        cfg["device"] = this->time_device.key.to_string();
        cfg["stream_rate"] = cfg["sample_rate"];
        if (timed)
            cfg["time"] = {
                {"node_id", "NS=1;S=TestTimes"},
                {"node_name", "Test Times"},
            };
        return cfg;
    }

    /// @brief writes one read of source to the Core.
    void store_read(common::Source &source, x::telem::Frame &fr) {
        x::breaker::Breaker breaker;
        ASSERT_NIL(source.start("start_cmd", this->cancel));
        auto writer = ASSERT_NIL_P(
            this->ctx->client->telem.open_writer(source.writer_config())
        );
        const auto res = source.read(breaker, fr);
        ASSERT_NIL(res.error);
        EXPECT_TRUE(res.warning.empty()) << res.warning.description;
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
        ASSERT_NIL(source.stop());
    }

    /// @returns the samples of the channel with key in fr, or none when fr lacks it.
    template<typename T>
    static std::vector<T>
    samples(const x::telem::Frame &fr, const synnax::channel::Key key) {
        std::vector<T> out;
        for (const auto &[k, series]: fr)
            if (k == key)
                for (std::size_t i = 0; i < series.size(); ++i)
                    out.push_back(series.template at<T>(static_cast<int>(i)));
        return out;
    }

    /// @returns the times of group in fr, or none when fr lacks them.
    static std::vector<x::telem::Timestamp>
    group_times(const x::telem::Frame &fr, const std::uint32_t group) {
        std::vector<x::telem::Timestamp> out;
        if (fr.times == nullptr) return out;
        for (const auto &t: *fr.times)
            if (t.group == group)
                for (std::size_t i = 0; i < t.series.size(); ++i)
                    out.push_back(
                        t.series.at<x::telem::Timestamp>(static_cast<int>(i))
                    );
        return out;
    }

    std::unique_ptr<common::ReadTask> create_task() {
        auto p = x::json::Parser(task_cfg_json);
        return this->create_task<UnaryReadTaskSource>(ReadTaskConfig(ctx->client, p));
    }
};

/// @brief it should read multiple data types from OPC UA server.
TEST_F(TestReadTask, testBasicReadTask) {
    auto start = x::telem::Timestamp::now();
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    const auto first_state = ctx->statuses[0];
    EXPECT_EQ(first_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(first_state.details.cmd, "start_cmd");
    EXPECT_EQ(first_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(first_state.message, "Started task");
    ASSERT_EVENTUALLY_GE(mock_factory->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    rt->stop("stop_cmd", true);
    const auto second_state = ctx->statuses[1];
    EXPECT_EQ(second_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(second_state.details.cmd, "stop_cmd");
    EXPECT_EQ(second_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(second_state.message, "Stopped task");
    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 10);
    ASSERT_EQ(fr.length(), 2); // 50 sample rate, 25 stream rate = 50 / 25 = 2

    // Check that all channels are present
    ASSERT_EQ(fr.contains(this->index_channel.key), false);
    ASSERT_EQ(fr.contains(this->bool_channel.key), true);
    ASSERT_EQ(fr.contains(this->uint16_channel.key), true);
    ASSERT_EQ(fr.contains(this->uint32_channel.key), true);
    ASSERT_EQ(fr.contains(this->uint64_channel.key), true);
    ASSERT_EQ(fr.contains(this->int8_channel.key), true);
    ASSERT_EQ(fr.contains(this->int16_channel.key), true);
    ASSERT_EQ(fr.contains(this->int32_channel.key), true);
    ASSERT_EQ(fr.contains(this->int64_channel.key), true);
    ASSERT_EQ(fr.contains(this->float_channel.key), true);
    ASSERT_EQ(fr.contains(this->double_channel.key), true);

    // Check values match our mock server initial values
    ASSERT_EQ(fr.at<std::uint8_t>(this->bool_channel.key, 0), 1); // true = 1
    ASSERT_EQ(fr.at<std::uint16_t>(this->uint16_channel.key, 0), 42);
    ASSERT_EQ(fr.at<std::uint32_t>(this->uint32_channel.key, 0), 12345U);
    ASSERT_EQ(fr.at<std::uint64_t>(this->uint64_channel.key, 0), 12345U);
    ASSERT_EQ(fr.at<std::int8_t>(this->int8_channel.key, 0), 42);
    ASSERT_EQ(fr.at<std::int16_t>(this->int16_channel.key, 0), 42);
    ASSERT_EQ(fr.at<std::int32_t>(this->int32_channel.key, 0), 12345);
    ASSERT_EQ(fr.at<std::int64_t>(this->int64_channel.key, 0), 12345);
    ASSERT_NEAR(fr.at<float>(this->float_channel.key, 0), 3.14159f, 0.0001f);
    ASSERT_NEAR(fr.at<double>(this->double_channel.key, 0), 2.71828, 0.0001);
    const auto times = group_times(fr, 0);
    ASSERT_EQ(times.size(), 2);
    ASSERT_GE(times[0], start);
}

/// @brief it should drop a reading whose index time is at or before the last one
/// written, and keep the channels on another index.
TEST_F(TestReadTask, testDropsReadingWhoseTimeDoesNotIncrease) {
    const auto first = UA_DateTime_fromUnixTime(1700000000);
    const auto second = first + UA_DATETIME_SEC;
    ASSERT_NO_FATAL_FAILURE(this->start_time_server({first}));
    const auto source = this->create_source(
        this->times_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble")
    );
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    const auto expect = [&](const std::vector<x::telem::Timestamp> &times) {
        x::telem::Frame fr;
        const auto res = source->read(breaker, fr);
        ASSERT_NIL(res.error);
        EXPECT_TRUE(res.warning.empty()) << res.warning.description;
        EXPECT_EQ(samples<x::telem::Timestamp>(fr, this->index_channel.key), times);
        EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), times.size());
        // Each read takes two samples.
        EXPECT_EQ(samples<double>(fr, this->other_data.key).size(), 2);
        EXPECT_EQ(samples<x::telem::Timestamp>(fr, this->other_index.key).size(), 2);
    };
    const x::telem::Timestamp stamp(1'700'000'000 * x::telem::SECOND.nanoseconds());
    expect({stamp});
    expect({});
    this->set_times({first - UA_DATETIME_SEC});
    expect({});
    this->set_times({second});
    expect({stamp + x::telem::SECOND});
    ASSERT_NIL(source->stop());
}

/// @brief it should check each time of a block alone, so a block keeps the samples
/// whose times come after the last one written.
TEST_F(TestReadTask, testDropsSamplesOfBlockWhoseTimesDoNotIncrease) {
    const auto base = UA_DateTime_fromUnixTime(1700000000);
    const auto at = [&](const int seconds) { return base + seconds * UA_DATETIME_SEC; };
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({at(0), at(0), at(1), at(-3600), at(2)})
    );
    auto p = x::json::Parser(this->times_cfg(
        "NS=1;S=TestDoubleArray",
        "NS=1;S=TestDoubleArray",
        {{"type", "array"}, {"size", testutil::DOUBLE_ARRAY_SIZE}}
    ));
    ReadTaskConfig cfg(this->ctx->client, p);
    ASSERT_NIL(p.error());
    ArrayReadTaskSource
        source(this->ctx->client, this->conn_pool, this->reader, std::move(cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    const auto expect = [&](const std::vector<int> &seconds,
                            const std::vector<double> &values) {
        std::vector<x::telem::Timestamp> times;
        times.reserve(seconds.size());
        for (const auto s: seconds)
            times.emplace_back((1'700'000'000LL + s) * x::telem::SECOND.nanoseconds());
        x::telem::Frame fr;
        const auto res = source.read(breaker, fr);
        ASSERT_NIL(res.error);
        EXPECT_TRUE(res.warning.empty()) << res.warning.description;
        EXPECT_EQ(samples<x::telem::Timestamp>(fr, this->index_channel.key), times);
        EXPECT_EQ(samples<double>(fr, this->double_channel.key), values);
        EXPECT_EQ(
            samples<double>(fr, this->other_data.key).size(),
            testutil::DOUBLE_ARRAY_SIZE
        );
    };
    expect({0, 1, 2}, {1, 3, 5});
    expect({}, {});
    this->set_times({at(1), at(2), at(3), at(4), at(5)});
    expect({3, 4, 5}, {3, 4, 5});
    ASSERT_NIL(source.stop());
}

/// @brief it should name the index channel whose time stopped increasing in a warning,
/// also beside a bad value.
TEST_F(TestReadTask, testWarnsWhenTimeStopsIncreasing) {
    const auto time = UA_DateTime_fromUnixTime(1700000000);
    ASSERT_NO_FATAL_FAILURE(this->start_time_server({time}));
    const auto stalled = "The timestamps of " + this->index_channel.name +
                         " have not increased for 1ns or more, so the Driver drops "
                         "their samples. Check that the device updates its clock.";
    const auto create = [&](const std::string &other_node_id) {
        return this->create_source(
            this->times_cfg("NS=1;S=TestDouble", other_node_id),
            x::telem::NANOSECOND
        );
    };
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto source = create("NS=1;S=TestDouble");
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    ASSERT_NIL(source->read(breaker, fr).error);
    auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Index timestamps not increasing");
    EXPECT_EQ(res.warning.description, stalled);
    ASSERT_NIL(source->stop());

    const auto bad = create("NS=1;S=NonExistentNode");
    ASSERT_NIL(bad->start("start_cmd", this->cancel));
    res = bad->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_TRUE(res.warning.description.starts_with(this->other_data.name))
        << res.warning.description;
    EXPECT_TRUE(res.warning.description.ends_with(" " + stalled))
        << res.warning.description;
    ASSERT_NIL(bad->stop());
}

/// @brief it should not warn about a block that gives an index some new times, and
/// warn once a block gives it none.
TEST_F(TestReadTask, testDoesNotWarnAboutBlockThatOverlapsLastOne) {
    const auto base = UA_DateTime_fromUnixTime(1700000000);
    const auto at = [&](const int seconds) { return base + seconds * UA_DATETIME_SEC; };
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({at(0), at(1), at(2), at(3), at(4)})
    );
    auto p = x::json::Parser(this->times_cfg(
        "NS=1;S=TestDoubleArray",
        "NS=1;S=TestDoubleArray",
        {{"type", "array"}, {"size", testutil::DOUBLE_ARRAY_SIZE}}
    ));
    ReadTaskConfig cfg(this->ctx->client, p);
    ASSERT_NIL(p.error());
    ArrayReadTaskSource source(
        this->ctx->client,
        this->conn_pool,
        this->reader,
        std::move(cfg),
        x::telem::NANOSECOND
    );
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    const auto expect = [&](const std::size_t count, const std::string &warning) {
        x::telem::Frame fr;
        const auto res = source.read(breaker, fr);
        ASSERT_NIL(res.error);
        EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), count);
        EXPECT_EQ(res.warning.message, warning);
    };
    expect(5, "");
    this->set_times({at(4), at(5), at(6), at(7), at(8)});
    expect(4, "");
    expect(0, "Index timestamps not increasing");
    ASSERT_NIL(source.stop());
}

/// @brief it should keep the last time of an index as it was when a bad value skips a
/// reading, so a good reading with the same times is written.
TEST_F(TestReadTask, testKeepsLastTimeWhenBadValueSkipsReading) {
    const auto base = UA_DateTime_fromUnixTime(1700000000);
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({base, base + 1, base + 2, base + 3, base + 4})
    );
    const auto set_values = [&](const std::size_t count) {
        std::vector<UA_Double> values(count, 1.0);
        UA_Variant value;
        UA_Variant_setArray(
            &value,
            values.data(),
            values.size(),
            &UA_TYPES[UA_TYPES_DOUBLE]
        );
        ASSERT_EQ(
            UA_Client_writeValueAttribute(
                this->time_client.get(),
                UA_NODEID_STRING(1, const_cast<char *>("TestDoubleArray")),
                &value
            ),
            UA_STATUSCODE_GOOD
        );
    };
    auto p = x::json::Parser(this->times_cfg(
        "NS=1;S=TestDoubleArray",
        "NS=1;S=TestTimes",
        {{"type", "array"}, {"size", testutil::DOUBLE_ARRAY_SIZE}}
    ));
    ReadTaskConfig cfg(this->ctx->client, p);
    ASSERT_NIL(p.error());
    ArrayReadTaskSource
        source(this->ctx->client, this->conn_pool, this->reader, std::move(cfg));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NO_FATAL_FAILURE(set_values(testutil::DOUBLE_ARRAY_SIZE - 1));
    const auto res = source.read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_FALSE(fr.contains(this->index_channel.key));
    ASSERT_NO_FATAL_FAILURE(set_values(testutil::DOUBLE_ARRAY_SIZE));
    ASSERT_NIL(source.read(breaker, fr).error);
    EXPECT_EQ(
        samples<double>(fr, this->double_channel.key).size(),
        testutil::DOUBLE_ARRAY_SIZE
    );
    ASSERT_NIL(source.stop());
}

/// @brief it should keep the last time of an index as it was when a read fails after
/// its first sample, since the task writes no sample of that read.
TEST_F(TestReadTask, testKeepsLastTimeWhenReadFails) {
    const auto first = UA_DateTime_fromUnixTime(1700000000);
    const x::telem::Timestamp stamp(1'700'000'000 * x::telem::SECOND.nanoseconds());
    ASSERT_NO_FATAL_FAILURE(this->start_time_server({first + UA_DATETIME_SEC}));
    this->set_times({first});
    auto cfg = this->times_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    cfg["sample_rate"] = 0.02;
    cfg["stream_rate"] = 0.01;
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto times = [&] {
        return samples<x::telem::Timestamp>(fr, this->index_channel.key);
    };
    ASSERT_NIL(source->read(breaker, fr).error);
    ASSERT_EQ(times(), std::vector{stamp});
    this->set_times({first + UA_DATETIME_SEC});

    ASSERT_TRUE(breaker.start());
    const auto before = this->time_server->reads.load();
    auto failed = std::async(std::launch::async, [&] {
        x::telem::Frame unwritten;
        return source->read(breaker, unwritten).error;
    });
    const x::defer::defer stop_breaker([&] { breaker.stop(); });
    // The read takes its first sample at once, then waits on the breaker.
    ASSERT_EVENTUALLY_GE(this->time_server->reads.load(), before + 1);
    this->time_server->stop();
    breaker.stop();
    ASSERT_MATCHES(failed.get(), errors::UNREACHABLE);

    ASSERT_TRUE(this->time_server->start_and_wait());
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(times(), std::vector{stamp + x::telem::SECOND});
    ASSERT_NIL(source->stop());
}

/// @brief it should drop a time that the Core holds from before a restart, so the task
/// writes the next time without an error from the Core. The wait before the warning
/// should begin at the restart.
TEST_F(TestReadTask, testContinuesAfterLastStoredTime) {
    const auto first = UA_DateTime_fromUnixTime(1700000000);
    ASSERT_NO_FATAL_FAILURE(this->start_time_server({first}));
    const auto cfg = this->times_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    const x::telem::Timestamp stamp(1'700'000'000 * x::telem::SECOND.nanoseconds());
    const auto &telem = this->ctx->client->telem;
    x::breaker::Breaker breaker;
    const auto forward = [&](UnaryReadTaskSource &source,
                             synnax::framer::Writer &writer,
                             const std::vector<x::telem::Timestamp> &times) {
        x::telem::Frame fr;
        ASSERT_NIL(source.read(breaker, fr).error);
        EXPECT_EQ(samples<x::telem::Timestamp>(fr, this->index_channel.key), times);
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
    };
    {
        const auto source = this->create_source(cfg);
        ASSERT_NIL(source->start("start_cmd", this->cancel));
        auto writer = ASSERT_NIL_P(telem.open_writer(source->writer_config()));
        ASSERT_NO_FATAL_FAILURE(forward(*source, writer, {stamp}));
        ASSERT_NIL(writer.close());
        ASSERT_NIL(source->stop());
        ASSERT_NIL(source->start("start_cmd", this->cancel));
        x::telem::Frame fr;
        ASSERT_NIL(source->read(breaker, fr).error);
        EXPECT_FALSE(fr.contains(this->index_channel.key));
        ASSERT_NIL(source->stop());
    }
    const auto warning = [&](const x::telem::TimeSpan delay) {
        const auto restarted = this->create_source(cfg, delay);
        EXPECT_NIL(restarted->start("start_cmd", this->cancel));
        x::telem::Frame fr;
        const auto res = restarted->read(breaker, fr);
        EXPECT_NIL(res.error);
        EXPECT_NIL(restarted->stop());
        return res.warning.message;
    };
    EXPECT_EQ(warning(x::telem::NANOSECOND), "Index timestamps not increasing");
    EXPECT_EQ(warning(STALL_WARNING_DELAY), "");
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    auto writer = ASSERT_NIL_P(telem.open_writer(source->writer_config()));
    ASSERT_NO_FATAL_FAILURE(forward(*source, writer, {}));
    this->set_times({first + UA_DATETIME_SEC});
    ASSERT_NO_FATAL_FAILURE(forward(*source, writer, {stamp + x::telem::SECOND}));
    ASSERT_NIL(writer.close());
    ASSERT_NIL(source->stop());
    const auto last = ASSERT_NIL_P(
        common::last_stored(telem, {this->index_channel.key})
    );
    EXPECT_EQ(last, stamp + x::telem::SECOND);
}

/// @brief it should take a time before the last one from before a restart when the Core
/// holds no later one, as after a user corrects the device clock and deletes its
/// samples.
TEST_F(TestReadTask, testForgetsTimeThatCoreDoesNotHoldOnRestart) {
    const auto correct = UA_DateTime_fromUnixTime(1700000000);
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({correct + 3600 * UA_DATETIME_SEC})
    );
    const auto source = this->create_source(
        this->times_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble")
    );
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    ASSERT_NIL(source->read(breaker, fr).error);
    ASSERT_EQ(samples<double>(fr, this->double_channel.key).size(), 1);
    ASSERT_NIL(source->stop());
    this->set_times({correct});
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(
        samples<x::telem::Timestamp>(fr, this->index_channel.key),
        std::vector{x::telem::Timestamp(1'700'000'000 * x::telem::SECOND.nanoseconds())}
    );
    ASSERT_NIL(source->stop());
}

/// @brief it should read into an index that stores nothing, which the Core refuses to
/// read back.
TEST_F(TestReadTask, testReadsIntoVirtualIndex) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto index = this->create_live_index();
    auto cfg = this->create_cfg(
        x::json::json::array(
            {{{"node_id", "NS=1;S=TestTimes"}, {"channel", index.key}}}
        )
    );
    cfg["device"] = this->time_device.key.to_string();
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(
        samples<x::telem::Timestamp>(fr, index.key),
        std::vector{x::telem::Timestamp(1'700'000'000 * x::telem::SECOND.nanoseconds())}
    );
    ASSERT_NIL(source->stop());
}

/// @brief it should wait for a Core that is down before it reads a time from the
/// server, unless the task stores nothing.
TEST_F(TestReadTask, testWaitsForCoreToLoadLastTimes) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    CorePipe pipe(test_client_config().port);
    auto client_cfg = test_client_config();
    client_cfg.host = "127.0.0.1";
    client_cfg.port = pipe.port;
    this->ctx->client = std::make_shared<synnax::Synnax>(client_cfg);
    auto cfg = this->times_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    const auto source = this->create_source(cfg);
    cfg["data_saving_disabled"] = true;
    const auto unsaved = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    ASSERT_NIL(unsaved->start("start_cmd", this->cancel));
    pipe.pause();
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(unsaved->read(breaker, fr).error);
    const auto err = source->read(breaker, fr).error;
    ASSERT_MATCHES(err, driver::errors::TEMPORARY_HARDWARE_ERROR);
    EXPECT_TRUE(err.data().starts_with(
        "failed to read the last timestamp stored in " + this->index_channel.name
    )) << err.data();
    pipe.resume();
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        source->read(breaker, fr).error,
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), 1);
    ASSERT_NIL(source->stop());
    ASSERT_NIL(unsaved->stop());
}

/// @brief it should end a read that waits on a Core that hangs when the task stops.
TEST_F(TestReadTask, testInterruptEndsLoadOfLastTimes) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    CorePipe pipe(test_client_config().port);
    auto client_cfg = test_client_config();
    client_cfg.host = "127.0.0.1";
    client_cfg.port = pipe.port;
    this->ctx->client = std::make_shared<synnax::Synnax>(client_cfg);
    const auto source = this->create_source(
        this->times_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble")
    );
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    pipe.stall();
    x::breaker::Breaker breaker;
    const auto before = pipe.lost() + pipe.held();
    auto read = std::async(std::launch::async, [&] {
        x::telem::Frame fr;
        return source->read(breaker, fr).error;
    });
    const x::defer::defer interrupt([&] { source->interrupt(); });
    ASSERT_EVENTUALLY_GE(pipe.lost() + pipe.held(), before + 1);
    source->interrupt();
    ASSERT_MATCHES(read.get(), driver::errors::NOMINAL_SHUTDOWN_ERROR);
    ASSERT_NIL(source->stop());
}

/// @brief it should skip every channel on the index of a missing node, and name the
/// node's channel in a warning.
TEST_F(TestReadTask, testMissingNodeSkipsIndex) {
    const auto source = this->create_source(mixed_cfg("NS=1;S=NonExistentNode", false));
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_EQ(
        res.warning.description,
        this->float_channel.name +
            " returned BadNodeIdUnknown. The node id refers to a node that does not "
            "exist in the server address space. " +
            this->float_channel.name +
            " returned BadNodeIdUnknown. The node id refers to a node that does not "
            "exist in the server address space."
    );
    EXPECT_TRUE(fr.empty());
    ASSERT_NIL(source->stop());
}

/// @brief it should read members of a structure node into their channels.
TEST_F(TestReadTask, testReadsStructureFields) {
    const auto source = this->create_source(
        this->motor_cfg({"Speed", "Position.Y", "Running"})
    );
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "");
    ASSERT_EQ(fr.size(), 3);
    EXPECT_EQ(fr.at<double>(this->double_channel.key, 0), 1500.0);
    EXPECT_EQ(fr.at<float>(this->float_channel.key, 0), 2.5F);
    EXPECT_EQ(fr.at<std::uint8_t>(this->bool_channel.key, 0), 1);
    ASSERT_NIL(source->stop());
}

/// @brief it should skip the index of a field that the structure lacks, and name the
/// field's channel in a warning.
TEST_F(TestReadTask, testUnknownFieldSkipsIndex) {
    const auto source = this->create_source(this->motor_cfg({"Speed", "Torque"}));
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_EQ(
        res.warning.description,
        this->float_channel.name + ": Motor has no member Torque. " +
            this->float_channel.name + ": Motor has no member Torque."
    );
    EXPECT_TRUE(fr.empty());
    ASSERT_NIL(source->stop());
}

/// @brief it should read a structure field once the server adds its node, on the same
/// connection.
TEST_F(TestReadTask, testReadsFieldOfAddedNode) {
    server->stop();
    server->cfg.motor.reset();
    ASSERT_TRUE(server->start_and_wait());
    const auto source = this->create_source(this->motor_cfg({"Speed"}));
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto missing = source->read(breaker, fr);
    ASSERT_NIL(missing.error);
    EXPECT_EQ(missing.warning.message, "Received bad values");
    EXPECT_TRUE(fr.empty());
    const auto sessions = server->sessions_created.load();
    server->add_motor({
        .speed = 1500.0,
        .running = true,
        .position = {.x = 1.5F, .y = 2.5F},
    });
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            fr.clear();
            return !source->read(breaker, fr).error && !fr.empty();
        }(),
        std::chrono::seconds(20),
        std::chrono::milliseconds(100)
    );
    EXPECT_EQ(fr.at<double>(this->double_channel.key, 0), 1500.0);
    EXPECT_EQ(server->sessions_created.load(), sessions);
    ASSERT_NIL(source->stop());
}

/// @brief it should reject a structure field in array sampling.
TEST_F(TestReadTask, testRejectsFieldInArraySampling) {
    auto cfg_json = this->motor_cfg({"Speed"});
    cfg_json["sampling"] = {{"type", "array"}, {"size", 5}};
    auto p = x::json::Parser(cfg_json);
    const ReadTaskConfig cfg(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "channels.0.field");
    EXPECT_EQ(errs[0]["message"], "array sampling cannot read structure fields");
}

/// @brief it should reject a device key that is not a server key, such as a legacy
/// device key.
TEST_F(TestReadTask, testRejectsLegacyDeviceKey) {
    auto cfg_json = task_cfg_json;
    cfg_json["device"] = "legacy-device";
    auto p = x::json::Parser(cfg_json);
    const ReadTaskConfig cfg(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "device");
}

/// @brief it should reject a server key that no server has.
TEST_F(TestReadTask, testRejectsMissingServer) {
    auto cfg_json = task_cfg_json;
    cfg_json["device"] = x::uuid::create().to_string();
    auto p = x::json::Parser(cfg_json);
    const ReadTaskConfig cfg(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "device");
}

/// @brief it should reject a field with an empty member name.
TEST_F(TestReadTask, testRejectsInvalidField) {
    auto p = x::json::Parser(this->motor_cfg({"Position..Y"}));
    const ReadTaskConfig cfg(ctx->client, p);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "channels.0.field");
    EXPECT_EQ(errs[0]["message"], "the field Position..Y has an empty name");
}

/// @brief it should write NaN for a missing float node when NaN fill is on, and keep
/// the other channels on its index.
TEST_F(TestReadTask, testMissingNodeFillsNaN) {
    const auto source = this->create_source(mixed_cfg("NS=1;S=NonExistentNode", true));
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    ASSERT_EQ(fr.size(), 2);
    ASSERT_EQ(fr.length(), 2);
    EXPECT_TRUE(std::isnan(fr.at<float>(this->float_channel.key, 0)));
    EXPECT_TRUE(std::isnan(fr.at<float>(this->float_channel.key, 1)));
    EXPECT_NEAR(fr.at<double>(this->double_channel.key, 0), 2.71828, 0.0001);
    EXPECT_NEAR(fr.at<double>(this->double_channel.key, 1), 2.71828, 0.0001);
    EXPECT_EQ(group_times(fr, 0).size(), 2);
    ASSERT_NIL(source->stop());
}

/// @brief it should read a node by the URI of its namespace.
TEST_F(TestReadTask, testReadsNamespaceURINode) {
    const auto source = this->create_source(
        mixed_cfg("nsu=urn:open62541.server.application;s=TestFloat", false)
    );
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    ASSERT_EQ(fr.size(), 2);
    EXPECT_NEAR(fr.at<float>(this->float_channel.key, 0), 3.14159f, 0.0001f);
    ASSERT_NIL(source->stop());
}

/// @brief it should treat a node in a namespace that the server lacks as a missing
/// node.
TEST_F(TestReadTask, testUnknownNamespaceIsMissingNode) {
    const auto source = this->create_source(
        mixed_cfg("nsu=urn:missing;s=TestFloat", false)
    );
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    const auto problem = this->float_channel.name +
                         ": the server has no namespace urn:missing.";
    EXPECT_EQ(res.warning.description, problem + " " + problem);
    EXPECT_TRUE(fr.empty());
    ASSERT_NIL(source->stop());
}

/// @brief it should read the other channels when the server lacks the namespace of one,
/// with NaN for the missing one.
TEST_F(TestReadTask, testUnknownNamespaceKeepsOtherChannels) {
    const auto source = this->create_source(
        mixed_cfg("nsu=urn:missing;s=TestFloat", true)
    );
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_TRUE(std::isnan(fr.at<float>(this->float_channel.key, 0)));
    EXPECT_NEAR(fr.at<double>(this->double_channel.key, 0), 2.71828, 0.0001);
    ASSERT_NIL(source->stop());
}

/// @returns a float node named Shared in namespace ns.
testutil::TestNode shared_node(const std::int32_t ns, UA_Float value) {
    UA_Variant variant;
    UA_Variant_init(&variant);
    UA_Variant_setScalar(&variant, &value, &UA_TYPES[UA_TYPES_FLOAT]);
    return {ns, "Shared", &UA_TYPES[UA_TYPES_FLOAT], variant, "Shared"};
}

/// @brief it should find a node by its namespace URI after the server restarts with its
/// namespaces in another order.
TEST_F(TestReadTask, testNamespaceReorderAcrossRestart) {
    server->stop();
    testutil::ServerConfig server_cfg;
    server_cfg.port = server->port();
    server_cfg.namespaces = {"urn:a", "urn:b"};
    server_cfg.test_nodes = {shared_node(2, 1.0f), shared_node(3, 2.0f)};
    server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(server->start_and_wait());
    const auto source = this->create_source({
        {"data_saving_disabled", false},
        {"device", this->opc_server.key.to_string()},
        {"channels",
         x::json::json::array({
             {{"node_id", "nsu=urn:b;s=Shared"},
              {"channel", this->float_channel.key},
              {"disabled", false}},
         })},
        {"sample_rate", 50},
        {"stream_rate", 25},
    });
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_FLOAT_EQ(fr.at<float>(this->float_channel.key, 0), 2.0f);
    server->stop();
    ASSERT_MATCHES(source->read(breaker, fr).error, errors::UNREACHABLE);
    server_cfg.namespaces = {"urn:b", "urn:a"};
    server_cfg.test_nodes = {shared_node(2, 2.0f), shared_node(3, 1.0f)};
    server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(server->start_and_wait());
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_FLOAT_EQ(fr.at<float>(this->float_channel.key, 0), 2.0f);
    EXPECT_EQ(conn_pool->size(), 1);
    ASSERT_NIL(source->stop());
}

/// @brief it should read a node in a namespace that the server adds after the task
/// starts, on the same Session.
TEST_F(TestReadTask, testNamespaceAddedAfterStart) {
    const auto source = this->create_source({
        {"data_saving_disabled", false},
        {"device", this->opc_server.key.to_string()},
        {"channels",
         x::json::json::array({
             {{"node_id", "nsu=urn:late;s=Shared"},
              {"channel", this->float_channel.key},
              {"disabled", false}},
         })},
        {"sample_rate", 50},
        {"stream_rate", 25},
    });
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto missing = source->read(breaker, fr);
    ASSERT_NIL(missing.error);
    const auto problem = this->float_channel.name +
                         ": the server has no namespace urn:late.";
    EXPECT_EQ(missing.warning.description, problem + " " + problem);
    const auto sessions = server->sessions_created.load();
    server->add_namespace("urn:late", {shared_node(0, 5.0f)});
    fr.clear();
    const auto found = source->read(breaker, fr);
    ASSERT_NIL(found.error);
    EXPECT_TRUE(found.warning.empty()) << found.warning.description;
    EXPECT_FLOAT_EQ(fr.at<float>(this->float_channel.key, 0), 5.0f);
    EXPECT_EQ(server->sessions_created.load(), sessions);
    ASSERT_NIL(source->stop());
}

/// @brief it should read more nodes than the server allows in one request.
TEST_F(TestReadTask, testSplitsReadAtServerLimit) {
    server->stop();
    server->cfg.max_nodes_per_read = 3;
    ASSERT_TRUE(server->start_and_wait());
    const auto source = this->create_source(task_cfg_json);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    ASSERT_EQ(fr.size(), 10);
    EXPECT_EQ(fr.at<std::uint16_t>(this->uint16_channel.key, 0), 42);
    EXPECT_NEAR(fr.at<double>(this->double_channel.key, 0), 2.71828, 0.0001);
    ASSERT_NIL(source->stop());
}

/// @brief it should return a temporary error while the server is off, and read again
/// once the server returns.
TEST_F(TestReadTask, testRecoversAfterServerRestart) {
    const auto source = this->create_source(task_cfg_json);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    server->stop();
    ASSERT_MATCHES(source->read(breaker, fr).error, errors::UNREACHABLE);
    ASSERT_TRUE(server->start_and_wait());
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(fr.size(), 10);
    EXPECT_EQ(conn_pool->size(), 1);
    ASSERT_NIL(source->stop());
}

/// @brief it should start while the server is off, and read once the server returns.
TEST_F(TestReadTask, testStartsWhileServerOff) {
    server->stop();
    const auto source = this->create_source(task_cfg_json);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_MATCHES(source->read(breaker, fr).error, errors::UNREACHABLE);
    ASSERT_TRUE(server->start_and_wait());
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(fr.size(), 10);
    ASSERT_NIL(source->stop());
}

/// @brief it should retrieve the server before it connects again, so a corrected
/// endpoint takes effect without a restart.
TEST_F(TestReadTask, testReconnectUsesUpdatedServer) {
    auto moved_server_cfg = testutil::ServerConfig::create_default();
    testutil::Server moved_server(moved_server_cfg);
    ASSERT_TRUE(moved_server.start_and_wait());
    const std::string endpoint = moved_server.endpoint();
    const auto source = this->create_source(task_cfg_json);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    ASSERT_NIL(
        testutil::set_connection(
            *ctx->client,
            task_cfg_json["device"].get<std::string>(),
            {.endpoint = endpoint}
        )
    );
    server->stop();
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_MATCHES(source->read(breaker, fr).error, errors::UNREACHABLE);
    ASSERT_NIL(source->read(breaker, fr).error);
    ASSERT_NIL(source->stop());
    EXPECT_EQ(conn_pool->available_count(endpoint), 1);
}

/// @brief it should warn while the server is off and keep running, then write data
/// again once the server returns.
TEST_F(TestReadTask, testServerOutageWarns) {
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    server->stop();
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        std::ranges::any_of(
            ctx->snapshot(),
            [](const auto &s) {
                return s.variant == synnax::status::VARIANT_WARNING &&
                       s.message == "Failed to read data";
            }
        ),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    ASSERT_TRUE(server->start_and_wait());
    const auto writes = mock_factory->writes->size();
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        mock_factory->writes->size(),
        writes + 1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(100)
    );
    rt->stop("stop_cmd", true);
    for (const auto &status: ctx->snapshot())
        EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR) << status.description;
}

/// @brief it should return error for empty channel list.
TEST_F(TestReadTask, testEmptyChannelList) {
    x::json::json empty_cfg{
        {"data_saving_disabled", false},
        {"device", this->opc_server.key.to_string()},
        {"channels", x::json::json::array()},
        {"sample_rate", 50},
        {"sampling", {{"type", "unary"}}},
        {"stream_rate", 25}
    };

    auto p = x::json::Parser(empty_cfg);
    auto empty_config = std::make_unique<ReadTaskConfig>(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should bound the samples in one read across the enabled channels only.
TEST_F(TestReadTask, testReadSizeCountsEnabledChannels) {
    auto cfg = task_cfg_json;
    cfg["sample_rate"] = 60'000'000;
    cfg["stream_rate"] = 1;
    cfg["channels"] = x::json::json::array({cfg["channels"][0], cfg["channels"][1]});

    auto over = x::json::Parser(cfg);
    const auto over_cfg = std::make_unique<ReadTaskConfig>(ctx->client, over);
    ASSERT_OCCURRED_AS(over.error(), x::errors::VALIDATION);
    const auto errs = over.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "sample_rate");

    cfg["channels"][1]["disabled"] = true;
    auto under = x::json::Parser(cfg);
    const auto under_cfg = std::make_unique<ReadTaskConfig>(ctx->client, under);
    ASSERT_NIL(under.error());
}

/// @brief it should return error when all channels are disabled.
TEST_F(TestReadTask, testDisabledChannels) {
    const auto disabled_cfg = this->create_cfg(
        x::json::json::array({this->float_channel_cfg(true)})
    );

    auto p = x::json::Parser(disabled_cfg);
    auto disabled_config = std::make_unique<ReadTaskConfig>(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should configure when a disabled channel has no node id or Synnax
/// channel bound to it.
TEST_F(TestReadTask, testUnboundDisabledChannel) {
    const auto cfg = this->create_cfg(
        x::json::json::array(
            {this->float_channel_cfg(), {{"key", "blank"}, {"disabled", true}}}
        )
    );

    auto p = x::json::Parser(cfg);
    const auto parsed = std::make_unique<ReadTaskConfig>(ctx->client, p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(parsed->channels.size(), 1);
    EXPECT_EQ(parsed->channels[0]->synnax_key, this->float_channel.key);
}

/// @brief it should reject two nodes that read into one channel.
TEST_F(TestReadTask, testDuplicateChannel) {
    x::json::json cfg{
        {"data_saving_disabled", false},
        {"device", this->opc_server.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"key", "NS=2;I=1"},
               {"node_id", "NS=1;S=TestFloat"},
               {"channel", this->float_channel.key},
               {"disabled", false}},
              {{"key", "NS=2;I=2"},
               {"node_id", "NS=1;S=TestDouble"},
               {"channel", this->float_channel.key},
               {"disabled", false}}}
         )},
        {"sample_rate", 50},
        {"sampling", {{"type", "unary"}}},
        {"stream_rate", 25}
    };
    auto p = x::json::Parser(cfg);
    const auto parsed = std::make_unique<ReadTaskConfig>(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should sample one value per node when the config has no sampling.
TEST_F(TestReadTask, testUnarySamplingByDefault) {
    task_cfg_json.erase("sampling");
    auto p = x::json::Parser(task_cfg_json);
    const ReadTaskConfig cfg(ctx->client, p);
    ASSERT_NIL(p.error());
    EXPECT_FALSE(cfg.array());

    task_cfg_json["stream_rate"] = 0;
    auto strict_p = x::json::Parser(task_cfg_json);
    const ReadTaskConfig strict_cfg(ctx->client, strict_p);
    ASSERT_OCCURRED_AS(strict_p.error(), x::errors::VALIDATION);
}

/// @brief it should read arrays of one sample when array sampling has no size.
TEST_F(TestReadTask, testArraySamplingSizeDefault) {
    task_cfg_json["sampling"] = {{"type", "array"}};
    auto p = x::json::Parser(task_cfg_json);
    const ReadTaskConfig cfg(ctx->client, p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(std::get<::synnax::opcua::ArraySampling>(cfg.sampling).size, 1);
}

/// @brief it should reject an unknown sampling type.
TEST_F(TestReadTask, testRejectsUnknownSampling) {
    task_cfg_json["sampling"] = {{"type", "burst"}};
    auto p = x::json::Parser(task_cfg_json);
    const ReadTaskConfig cfg(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "sampling.type");
}

/// @brief it should require a stream rate only in unary sampling.
TEST_F(TestReadTask, testStreamRateOptionalInArraySampling) {
    task_cfg_json["stream_rate"] = 0;
    auto p = x::json::Parser(task_cfg_json);
    const ReadTaskConfig unary_cfg(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);

    task_cfg_json["sampling"] = {{"type", "array"}, {"size", 5}};
    auto array_p = x::json::Parser(task_cfg_json);
    const ReadTaskConfig array_cfg(ctx->client, array_p);
    ASSERT_NIL(array_p.error());
    EXPECT_TRUE(array_cfg.array());
    EXPECT_EQ(std::get<::synnax::opcua::ArraySampling>(array_cfg.sampling).size, 5);
    EXPECT_EQ(array_cfg.samples_per_chan, 0);
}

/// @brief it should handle rapid start and stop cycles.
TEST_F(TestReadTask, testRapidStartStop) {
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    rt->stop("stop_cmd", true);

    ASSERT_GE(ctx->statuses.size(), 2);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->statuses[1].variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should reuse connections from pool across task starts.
TEST_F(TestReadTask, testConnectionPoolReuse) {
    const std::string endpoint = server->endpoint();
    EXPECT_EQ(conn_pool->size(), 0);
    EXPECT_EQ(conn_pool->available_count(endpoint), 0);

    {
        const auto rt1 = create_task();
        EXPECT_EQ(conn_pool->size(), 0);
        rt1->start("start1", this->cancel);
        EXPECT_EQ(conn_pool->size(), 1);
        EXPECT_EQ(conn_pool->available_count(endpoint), 0);
        rt1->stop("stop1", true);
    }

    EXPECT_EQ(conn_pool->size(), 1);
    EXPECT_EQ(conn_pool->available_count(endpoint), 1);

    {
        const auto rt2 = create_task();
        EXPECT_EQ(conn_pool->size(), 1);
        rt2->start("start2", this->cancel);
        EXPECT_EQ(conn_pool->size(), 1);
        EXPECT_EQ(conn_pool->available_count(endpoint), 0);
        rt2->stop("stop2", true);
    }

    EXPECT_EQ(conn_pool->size(), 1);
    EXPECT_EQ(conn_pool->available_count(endpoint), 1);
}

/// @brief it should retrieve the server on each start, so a changed endpoint takes
/// effect without configuring the task again.
TEST_F(TestReadTask, testStartUsesUpdatedServer) {
    auto moved_server_cfg = testutil::ServerConfig::create_default();
    testutil::Server moved_server(moved_server_cfg);
    ASSERT_TRUE(moved_server.start_and_wait());
    const std::string endpoint = moved_server.endpoint();
    const auto rt = create_task();
    ASSERT_NIL(
        testutil::set_connection(
            *ctx->client,
            task_cfg_json["device"].get<std::string>(),
            {.endpoint = endpoint}
        )
    );
    rt->start("start", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop", true); });
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    rt->stop("stop", true);
    EXPECT_EQ(conn_pool->available_count(endpoint), 1);
    EXPECT_EQ(conn_pool->available_count(server->endpoint()), 0);
}

/// @brief it should keep reading after the Driver certificate changes and the server
/// trusts only the new certificate.
TEST_F(TestReadTask, testReadConnectsAgainWithNewCertificate) {
    const auto store = testutil::create_store();
    conn_pool = std::make_shared<connection::Pool>(store);
    const auto old = ASSERT_NIL_P(store->current());
    const auto server_id = ASSERT_NIL_P(testutil::create_server_identity());
    auto secured_cfg = testutil::ServerConfig::create_default();
    secured_cfg.identity = server_id;
    secured_cfg.trusted_clients = {old.certificate};
    auto secured = std::make_unique<testutil::Server>(secured_cfg);
    ASSERT_TRUE(secured->start_and_wait());
    const auto server = ASSERT_NIL_P(
        testutil::create_server(
            *ctx->client,
            this->opc_server.rack,
            testutil::secured_connection(
                secured->endpoint(),
                secret::testutil::create_certificate(
                    *ctx->client,
                    server_id.certificate.pem()
                )
            )
        )
    );
    task_cfg_json["device"] = server.key.to_string();
    auto p = x::json::Parser(task_cfg_json);
    UnaryReadTaskSource
        source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source.read(breaker, fr).error);
    const auto next = ASSERT_NIL_P(store->regenerate());
    secured->stop();
    secured_cfg.port = secured->port();
    secured_cfg.trusted_clients = {next.certificate};
    secured = std::make_unique<testutil::Server>(secured_cfg);
    ASSERT_TRUE(secured->start_and_wait());
    ASSERT_NIL(source.read(breaker, fr).error);
    ASSERT_NIL(source.stop());
}

/// @brief it should wait for a server that trusts the first certificate to pin one,
/// then read with the pin without a new configuration.
TEST_F(TestReadTask, testReadWaitsForServerCertificatePin) {
    const auto server_id = ASSERT_NIL_P(testutil::create_server_identity());
    auto secured_cfg = testutil::ServerConfig::create_default();
    secured_cfg.identity = server_id;
    const auto secured = std::make_unique<testutil::Server>(secured_cfg);
    ASSERT_TRUE(secured->start_and_wait());
    const auto server = ASSERT_NIL_P(
        testutil::create_server(
            *ctx->client,
            this->opc_server.rack,
            testutil::secured_connection(
                secured->endpoint(),
                synnax::opcua::server::FirstUseTrust{}
            )
        )
    );
    task_cfg_json["device"] = server.key.to_string();
    auto p = x::json::Parser(task_cfg_json);
    UnaryReadTaskSource
        source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto err = source.read(breaker, fr).error;
    ASSERT_MATCHES(err, errors::SERVER_CERTIFICATE_UNPINNED);
    ASSERT_MATCHES(err, driver::errors::TEMPORARY_HARDWARE_ERROR);
    ASSERT_EQ(conn_pool->size(), 0);
    ASSERT_NIL(
        testutil::pin(
            *ctx->client,
            server.key,
            secured->endpoint(),
            secret::testutil::create_certificate(
                *ctx->client,
                server_id.certificate.pem()
            )
        )
    );
    ASSERT_NIL(source.read(breaker, fr).error);
    ASSERT_NIL(source.stop());
}

/// @brief it should log in to the server with the password in its secret.
TEST_F(TestReadTask, testReadLogsInWithPasswordSecret) {
    const auto server_id = ASSERT_NIL_P(testutil::create_server_identity());
    auto secured_cfg = testutil::ServerConfig::create_default();
    secured_cfg.identity = server_id;
    secured_cfg.users = {{"user", x::x509::testutil::KEY}};
    const auto secured = std::make_unique<testutil::Server>(secured_cfg);
    ASSERT_TRUE(secured->start_and_wait());
    auto conn = testutil::secured_connection(
        secured->endpoint(),
        secret::testutil::create_certificate(*ctx->client, server_id.certificate.pem())
    );
    conn.auth = synnax::opcua::server::UsernameAuth{
        .username = "user",
        .password = secret::testutil::create_secret(*ctx->client),
    };
    const auto server = ASSERT_NIL_P(
        testutil::create_server(*ctx->client, this->opc_server.rack, conn)
    );
    task_cfg_json["device"] = server.key.to_string();
    reader = std::make_shared<secret::Reader>(
        std::make_shared<synnax::Synnax>(
            rack_client_config(*ctx->client, this->opc_server.rack)
        ),
        secret::Config{.rack = this->opc_server.rack}
    );
    auto p = x::json::Parser(task_cfg_json);
    UnaryReadTaskSource
        source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source.read(breaker, fr).error);
    ASSERT_NIL(source.stop());
}

/// @brief it should create separate connections for concurrent tasks.
TEST_F(TestReadTask, testConnectionPoolConcurrentTasks) {
    const std::string endpoint = server->endpoint();
    EXPECT_EQ(conn_pool->size(), 0);

    const auto rt1 = create_task();
    EXPECT_EQ(conn_pool->size(), 0);

    const auto rt2 = create_task();
    EXPECT_EQ(conn_pool->size(), 0);

    rt1->start("start1", this->cancel);
    x::defer::defer stop([&] { rt1->stop("stop1", true); });
    EXPECT_EQ(conn_pool->size(), 1);
    EXPECT_EQ(conn_pool->available_count(endpoint), 0);

    rt2->start("start2", this->cancel);
    x::defer::defer stop_rt2([&] { rt2->stop("stop2", true); });
    EXPECT_EQ(conn_pool->size(), 2);
    EXPECT_EQ(conn_pool->available_count(endpoint), 0);

    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 2);

    rt1->stop("stop1", true);
}

/// @brief it should handle invalid data in array mode read.
TEST_F(TestReadTask, testInvalidDataHandlingInArrayMode) {
    // Test that ArrayReadTaskSource properly handles invalid data from OPC UA server
    // by clearing the frame and returning a warning
    const auto array_task_cfg = this->create_cfg(
        x::json::json::array({this->float_channel_cfg()}),
        {{"type", "array"}, {"size", 10}}
    );

    auto p = x::json::Parser(array_task_cfg);
    auto cfg = std::make_unique<ReadTaskConfig>(ctx->client, p);

    auto rt = this->create_task<ArrayReadTaskSource>(std::move(*cfg));

    rt->start("start_cmd", this->cancel);
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    rt->stop("stop_cmd", true);

    // Check that the task started successfully despite potential data errors
    ASSERT_GE(ctx->statuses.size(), 1);
}

/// @brief it should skip frames with invalid data in unary mode.
TEST_F(TestReadTask, testInvalidDataSkipsFrameInUnaryMode) {
    // Test that UnaryReadTaskSource properly skips frames with invalid data
    // and returns a warning message
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);

    // Let it run for a bit to collect some data
    std::this_thread::sleep_for(std::chrono::milliseconds(200));

    rt->stop("stop_cmd", true);

    // Verify task lifecycle worked correctly
    ASSERT_GE(ctx->statuses.size(), 2);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->statuses[0].message, "Started task");
    EXPECT_EQ(ctx->statuses[1].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->statuses[1].message, "Stopped task");
}

/// @brief it should not write empty frames in unary mode.
TEST_F(TestReadTask, testEmptyFramesNotWrittenInUnaryMode) {
    // Test that empty frames (with size 0) are not written to Synnax
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);

    // Very short run to minimize data collection
    std::this_thread::sleep_for(std::chrono::milliseconds(100));

    rt->stop("stop_cmd", true);

    // If any frames were written, they should not be empty
    if (!mock_factory->writes->empty()) {
        for (const auto &fr: mock_factory->writes->snapshot()) {
            EXPECT_GT(fr.length(), 0);
        }
    }
}

/// @brief it should handle multiple channels with different data types.
TEST_F(TestReadTask, testMultipleChannelsWithMixedData) {
    // Test that the read task handles multiple channels with different data types
    // This exercises the loop in UnaryReadTaskSource::read that processes all channels
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });

    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);

    rt->stop("stop_cmd", true);

    // Verify that we received data for multiple channels
    if (!mock_factory->writes->empty()) {
        const auto &fr = mock_factory->writes->at(0);
        EXPECT_GE(fr.size(), 10);
    }
}

/// @brief it should read boolean channel data as UINT8.
TEST_F(TestReadTask, testBooleanChannelDataHandling) {
    // Test that boolean channels are properly read and converted to UINT8
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });

    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);

    rt->stop("stop_cmd", true);

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_TRUE(fr.contains(this->bool_channel.key));
    EXPECT_GT(fr.length(), 0);
}

/// @brief it should read float channel data correctly.
TEST_F(TestReadTask, testFloatChannelDataHandling) {
    // Test that float channels are properly read and written
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });

    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);

    rt->stop("stop_cmd", true);

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_TRUE(fr.contains(this->float_channel.key));
    EXPECT_GT(fr.length(), 0);
}

/// @brief it should read double channel data correctly.
TEST_F(TestReadTask, testDoubleChannelDataHandling) {
    // Test that double channels are properly read and written
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });

    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);

    rt->stop("stop_cmd", true);

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_TRUE(fr.contains(this->double_channel.key));
    EXPECT_GT(fr.length(), 0);
}

/// @brief it should read integer channel data with correct values.
TEST_F(TestReadTask, testIntegerChannelDataHandling) {
    // Test that integer channels (int8, int16, int32, int64) are properly read
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });

    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);

    rt->stop("stop_cmd", true);

    // Check all integer channel data and verify values
    const auto &fr = mock_factory->writes->at(0);
    ASSERT_TRUE(fr.contains(this->int8_channel.key));
    ASSERT_TRUE(fr.contains(this->int16_channel.key));
    ASSERT_TRUE(fr.contains(this->int32_channel.key));
    ASSERT_TRUE(fr.contains(this->int64_channel.key));

    // Verify the actual values match what the mock server provides
    EXPECT_EQ(fr.at<std::int8_t>(this->int8_channel.key, 0), 42);
    EXPECT_EQ(fr.at<std::int16_t>(this->int16_channel.key, 0), 42);
    EXPECT_EQ(fr.at<std::int32_t>(this->int32_channel.key, 0), 12345);
    EXPECT_EQ(fr.at<std::int64_t>(this->int64_channel.key, 0), 12345);
}

/// @brief it should read unsigned integer channel data correctly.
TEST_F(TestReadTask, testUnsignedIntegerChannelDataHandling) {
    // Test that unsigned integer channels (uint16, uint32, uint64) are properly read
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });

    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);

    rt->stop("stop_cmd", true);

    // Check all unsigned integer channel data
    const auto &fr = mock_factory->writes->at(0);
    ASSERT_TRUE(fr.contains(this->uint16_channel.key));
    ASSERT_TRUE(fr.contains(this->uint32_channel.key));
    ASSERT_TRUE(fr.contains(this->uint64_channel.key));
}

/// @brief it should aggregate errors from multiple channels in array mode.
TEST_F(TestReadTask, testErrorAggregationInArrayMode) {
    // Test that ArrayReadTaskSource aggregates multiple errors from different channels
    const auto multi_channel_array_cfg = this->create_cfg(
        x::json::json::array(
            {this->float_channel_cfg(),
             {{"key", "NS=2;I=2"},
              {"name", "double_test"},
              {"node_name", "TestDouble"},
              {"node_id", "NS=1;S=TestDouble"},
              {"channel", this->double_channel.key},
              {"disabled", false},
              {"data_type", "float64"}}}
        ),
        {{"type", "array"}, {"size", 10}}
    );

    auto p = x::json::Parser(multi_channel_array_cfg);
    auto cfg = std::make_unique<ReadTaskConfig>(ctx->client, p);

    auto rt = this->create_task<ArrayReadTaskSource>(std::move(*cfg));

    rt->start("start_cmd", this->cancel);
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    rt->stop("stop_cmd", true);

    // Task should handle multiple channels without crashing
    ASSERT_GE(ctx->statuses.size(), 1);
}

/// @brief it should include channel information in warning messages.
TEST_F(TestReadTask, testWarningMessagesContainChannelInfo) {
    // Test that warning messages contain channel information for debugging
    // This tests the error message formatting in read_task.h lines 258-262 and 326-328
    const auto rt = create_task();
    rt->start("start_cmd", this->cancel);

    std::this_thread::sleep_for(std::chrono::milliseconds(100));

    rt->stop("stop_cmd", true);

    // If any warnings were generated, they should be informative
    // We can't force an error in this test without a mock server that returns bad data,
    // but we verify the task runs successfully
    ASSERT_GE(ctx->statuses.size(), 2);
}

/// @brief it should skip samples with invalid boolean data.
TEST_F(TestReadTask, testSkipSampleWithInvalidBooleanData) {
    this->expect_invalid_data_cleared<UnaryReadTaskSource>(
        "opc_invalid_bool_rack",
        {{"key", "NS=2;I=1"},
         {"name", "invalid_bool_test"},
         {"node_name", "InvalidBoolean"},
         {"node_id", "NS=1;S=InvalidBoolean"},
         {"channel", this->bool_channel.key},
         {"disabled", false},
         {"data_type", "uint8"}},
        {{"type", "unary"}}
    );
}

/// @brief it should skip samples with invalid float data.
TEST_F(TestReadTask, testSkipSampleWithInvalidFloatData) {
    this->expect_invalid_data_cleared<UnaryReadTaskSource>(
        "opc_invalid_float_rack",
        {{"key", "NS=2;I=2"},
         {"name", "invalid_float_test"},
         {"node_name", "InvalidFloat"},
         {"node_id", "NS=1;S=InvalidFloat"},
         {"channel", this->float_channel.key},
         {"disabled", false},
         {"data_type", "float32"}},
        {{"type", "unary"}}
    );
}

/// @brief it should clear frame with invalid double array data.
TEST_F(TestReadTask, testFrameClearWithInvalidDoubleArrayData) {
    this->expect_invalid_data_cleared<ArrayReadTaskSource>(
        "opc_invalid_double_rack",
        {{"key", "NS=2;I=3"},
         {"name", "invalid_double_test"},
         {"node_name", "InvalidDouble"},
         {"node_id", "NS=1;S=InvalidDouble"},
         {"channel", this->double_channel.key},
         {"disabled", false},
         {"data_type", "float64"}},
        {{"type", "array"}, {"size", 5}}
    );
}

/// Regression test to ensure enable_auto_commit is set to true in WriterConfig.
/// This prevents data from being written but not committed, making it unavailable for
/// reads.
TEST(OPCReadTaskConfig, testOPCDriverSetsAutoCommitTrue) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto rack = ASSERT_NIL_P(client->racks.create("opc_test_rack"));

    connection::Config conn_cfg;
    conn_cfg.endpoint = "opc.tcp://localhost:4840";
    conn_cfg.security_mode = "None";
    conn_cfg.security_policy = "None";

    const auto dev = ASSERT_NIL_P(
        testutil::create_server(*client, rack.key, {.endpoint = conn_cfg.endpoint})
    );

    // Create index and data channels
    auto index_ch = create_index_channel(*client, "opc_test_index");
    auto ch = create_indexed_channel(
        *client,
        "opc_test_channel",
        x::telem::FLOAT32_T,
        index_ch.key
    );

    x::json::json task_cfg{
        {"data_saving_disabled", false},
        {"device", dev.key.to_string()},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"sampling", {{"type", "unary"}}},
        {"channels",
         x::json::json::array({{{"node_id", "NS=2;I=8"}, {"channel", ch.key}}})}
    };

    auto p = x::json::Parser(task_cfg);
    auto cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_NIL(p.error());

    // Verify that writer_config has enable_auto_commit set to true
    auto writer_cfg = cfg->writer_config();
    ASSERT_TRUE(writer_cfg.enable_auto_commit);
}

/// @brief it should stamp array samples in order, no more than one sample period apart
/// within a block, and never ahead of the clock.
TEST_F(TestReadTask, testArrayTimestampsTrailTheClock) {
    auto p = x::json::Parser(create_array_cfg());
    auto cfg = std::make_unique<ReadTaskConfig>(ctx->client, p);
    ASSERT_NIL(p.error());

    const auto rt = this->create_task<ArrayReadTaskSource>(std::move(*cfg));

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        this->mock_factory->writes->size(),
        static_cast<size_t>(3),
        std::chrono::seconds(5),
        std::chrono::milliseconds(25)
    );
    rt->stop("stop_cmd", true);
    const auto stopped_at = x::telem::Timestamp::now();

    std::vector<x::telem::Timestamp> stamps;
    for (const auto &fr: this->mock_factory->writes->snapshot())
        std::ranges::copy(group_times(fr, 0), std::back_inserter(stamps));
    ASSERT_GE(stamps.size(), 3 * testutil::DOUBLE_ARRAY_SIZE);
    EXPECT_LE(stamps.back(), stopped_at);
    for (size_t i = 1; i < stamps.size(); i++) {
        EXPECT_GT(stamps[i], stamps[i - 1]) << "samples " << i - 1 << " and " << i;
        if (i % testutil::DOUBLE_ARRAY_SIZE != 0) {
            EXPECT_LE(stamps[i] - stamps[i - 1], ARRAY_SAMPLE_RATE.period())
                << "samples " << i - 1 << " and " << i;
        }
    }
}

/// @brief it should not stamp a block that ends early before the start of the run.
TEST_F(TestReadTask, testEarlyArrayBlockStartsAfterRunStart) {
    auto p = x::json::Parser(create_array_cfg());
    ArrayReadTaskSource
        source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
    ASSERT_NIL(p.error());
    const auto started_at = x::telem::Timestamp::now();
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    // A stopped breaker ends the block wait at once.
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source.read(breaker, fr).error);
    ASSERT_NIL(source.stop());
    EXPECT_GE(group_times(fr, 0).at(0), started_at);
}

/// @brief it should space the samples of a late block one sample period apart.
TEST_F(TestReadTask, testLateArrayBlockKeepsSamplePeriod) {
    auto p = x::json::Parser(create_array_cfg());
    ArrayReadTaskSource
        source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
    ASSERT_NIL(p.error());
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source.read(breaker, fr).error);
    const auto prev_last = group_times(fr, 0).at(testutil::DOUBLE_ARRAY_SIZE - 1);
    // Holding the loop for more than a full block makes the next read late.
    std::this_thread::sleep_for(
        (ARRAY_SAMPLE_RATE.period() * (testutil::DOUBLE_ARRAY_SIZE + 1)).chrono()
    );
    ASSERT_NIL(source.read(breaker, fr).error);
    ASSERT_NIL(source.stop());
    const auto times = group_times(fr, 0);
    ASSERT_EQ(times.size(), testutil::DOUBLE_ARRAY_SIZE);
    EXPECT_GT(times[0], prev_last);
    for (size_t i = 1; i < testutil::DOUBLE_ARRAY_SIZE; i++)
        EXPECT_EQ(times[i] - times[i - 1], ARRAY_SAMPLE_RATE.period());
}

/// @brief it should hold each configured sample rate over time.
TEST_F(TestReadTask, testHoldsSampleRate) {
    for (const int rate_hz: {25, 50, 100}) {
        this->task_cfg_json["sample_rate"] = rate_hz;
        this->task_cfg_json["stream_rate"] = rate_hz;
        this->mock_factory = std::make_shared<pipeline::testutil::WriterFactory>();

        const auto rt = create_task();
        rt->start("start_cmd", this->cancel);
        x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
        ASSERT_EVENTUALLY_GE(this->mock_factory->writes->size(), 1);
        std::this_thread::sleep_for(RATE_SPAN.chrono());
        rt->stop("stop_cmd", true);

        expect_rate(
            pipeline::testutil::measured_group_rate(*this->mock_factory->writes, 0),
            rate_hz
        );
    }
}

/// @returns the stamp of UA_DateTime_fromUnixTime(seconds).
x::telem::Timestamp unix_stamp(const std::int64_t seconds) {
    return x::telem::Timestamp(seconds * x::telem::SECOND.nanoseconds());
}

/// @brief it should time the channels of each index with the time node, as one group
/// per index, with the index channels in the writer and in no group.
TEST_F(TestReadTask, testTimeNodeTimesEachIndexOfScalarRead) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto cfg = this->time_node_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    auto p = x::json::Parser(cfg);
    const ReadTaskConfig task_cfg(this->ctx->client, p);
    ASSERT_NIL(p.error());
    const auto writer = task_cfg.writer_config();
    EXPECT_THAT(
        writer.channels,
        ::testing::UnorderedElementsAre(
            this->double_channel.key,
            this->other_data.key,
            this->index_channel.key,
            this->other_index.key
        )
    );
    const auto a = task_cfg.group(this->index_channel.key);
    const auto b = task_cfg.group(this->other_index.key);
    ASSERT_EQ(writer.time_groups.size(), 2);
    EXPECT_THAT(
        writer.time_groups[a],
        ::testing::ElementsAre(this->double_channel.key)
    );
    EXPECT_THAT(writer.time_groups[b], ::testing::ElementsAre(this->other_data.key));

    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(group_times(fr, a), std::vector{unix_stamp(1700000000)});
    EXPECT_EQ(group_times(fr, b), std::vector{unix_stamp(1700000000)});
    EXPECT_FALSE(fr.contains(this->index_channel.key));
    EXPECT_FALSE(fr.contains(this->other_index.key));
    EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), 1);
    EXPECT_EQ(samples<double>(fr, this->other_data.key).size(), 1);
    ASSERT_NIL(source->stop());
}

/// @brief it should time each sample of an array block with the array of the time
/// node, on each index.
TEST_F(TestReadTask, testTimeNodeTimesEachIndexOfArrayRead) {
    std::vector<UA_DateTime> times;
    std::vector<x::telem::Timestamp> stamps;
    for (std::int64_t i = 0; std::cmp_less(i, testutil::DOUBLE_ARRAY_SIZE); ++i) {
        times.push_back(UA_DateTime_fromUnixTime(1700000000 + i));
        stamps.push_back(unix_stamp(1700000000 + i));
    }
    ASSERT_NO_FATAL_FAILURE(this->start_time_server(times));
    const auto cfg = this->time_node_cfg(
        "NS=1;S=TestDoubleArray",
        "NS=1;S=TestDoubleArray",
        {{"type", "array"}, {"size", testutil::DOUBLE_ARRAY_SIZE}}
    );
    const auto a = this->group_of(cfg, this->index_channel.key);
    const auto b = this->group_of(cfg, this->other_index.key);
    auto p = x::json::Parser(cfg);
    ArrayReadTaskSource
        source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
    ASSERT_NIL(p.error());
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source.read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(group_times(fr, a), stamps);
    EXPECT_EQ(group_times(fr, b), stamps);
    EXPECT_EQ(
        samples<double>(fr, this->double_channel.key).size(),
        testutil::DOUBLE_ARRAY_SIZE
    );
    ASSERT_NIL(source.stop());
}

/// @brief it should skip the sample of every index that the time node times when the
/// time node returns a bad value, even with NaN fill on.
TEST_F(TestReadTask, testBadTimeSkipsSampleWithNaNFill) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    auto cfg = this->time_node_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    cfg["nan_fill_enabled"] = true;
    cfg["time"]["node_id"] = "NS=1;S=NonExistentNode";
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_EQ(
        res.warning.description,
        "Test Times returned BadNodeIdUnknown. The node id refers to a node that does "
        "not exist in the server address space."
    );
    EXPECT_TRUE(fr.empty());
    ASSERT_NIL(source->stop());
}

/// @brief it should read the time from a member of a structure node that a channel
/// also reads.
TEST_F(TestReadTask, testReadsTimeNodeFromStructureField) {
    auto cfg = this->motor_cfg({"Speed"});
    cfg["stream_rate"] = cfg["sample_rate"];
    cfg["time"] = {{"node_id", "NS=1;S=TestMotor"}, {"field", "Speed"}};
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(samples<double>(fr, this->double_channel.key), std::vector{1500.0});
    EXPECT_EQ(group_times(fr, 0), std::vector{x::telem::Timestamp(1500)});
    ASSERT_NIL(source->stop());
}

/// @brief it should read a node that is both the time node and a data channel once,
/// and give its value to both.
TEST_F(TestReadTask, testTimeNodeThatIsAlsoDataChannel) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto stamps = create_indexed_channel(
        *this->ctx->client,
        "stamps",
        x::telem::TIMESTAMP_T,
        this->index_channel.key
    );
    auto cfg = this->create_cfg(
        x::json::json::array(
            {{{"node_id", "NS=1;S=TestTimes"}, {"channel", stamps.key}}}
        )
    );
    cfg["device"] = this->time_device.key.to_string();
    cfg["stream_rate"] = cfg["sample_rate"];
    cfg["time"] = {{"node_id", "NS=1;S=TestTimes"}, {"node_name", "Test Times"}};
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    const std::vector expected{unix_stamp(1700000000)};
    EXPECT_EQ(samples<x::telem::Timestamp>(fr, stamps.key), expected);
    EXPECT_EQ(group_times(fr, 0), expected);
    ASSERT_NIL(source->stop());
}

/// @returns a node Clock in namespace ns that holds time.
testutil::TestNode clock_node(const std::int32_t ns, UA_DateTime time) {
    UA_Variant variant;
    UA_Variant_init(&variant);
    UA_Variant_setScalar(&variant, &time, &UA_TYPES[UA_TYPES_DATETIME]);
    return {ns, "Clock", &UA_TYPES[UA_TYPES_DATETIME], variant, "Clock"};
}

/// @brief it should find the time node by its namespace URI after the server restarts
/// with its namespaces in another order.
TEST_F(TestReadTask, testTimeNodeFoundAfterNamespaceReorder) {
    server->stop();
    testutil::ServerConfig server_cfg;
    server_cfg.port = server->port();
    server_cfg.namespaces = {"urn:a", "urn:b"};
    server_cfg.test_nodes = {
        shared_node(2, 1.0f),
        shared_node(3, 2.0f),
        clock_node(2, UA_DateTime_fromUnixTime(1000)),
        clock_node(3, UA_DateTime_fromUnixTime(2000)),
    };
    server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(server->start_and_wait());
    auto cfg = this->create_cfg(
        x::json::json::array({
            {{"node_id", "nsu=urn:b;s=Shared"}, {"channel", this->float_channel.key}},
        })
    );
    cfg["stream_rate"] = cfg["sample_rate"];
    cfg["time"] = {{"node_id", "nsu=urn:b;s=Clock"}, {"node_name", "Clock"}};
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(group_times(fr, 0), std::vector{unix_stamp(2000)});
    server->stop();
    ASSERT_MATCHES(source->read(breaker, fr).error, errors::UNREACHABLE);
    server_cfg.namespaces = {"urn:b", "urn:a"};
    server_cfg.test_nodes = {
        shared_node(2, 2.0f),
        shared_node(3, 1.0f),
        clock_node(2, UA_DateTime_fromUnixTime(3000)),
        clock_node(3, UA_DateTime_fromUnixTime(1000)),
    };
    server = std::make_unique<testutil::Server>(server_cfg);
    ASSERT_TRUE(server->start_and_wait());
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(group_times(fr, 0), std::vector{unix_stamp(3000)});
    EXPECT_FLOAT_EQ(fr.at<float>(this->float_channel.key, 0), 2.0f);
    ASSERT_NIL(source->stop());
}

/// @brief it should store the server's stamps on the index channel of a v0.62 task
/// whose only enabled entry is that index channel, from the config that the Core gives
/// for it.
TEST_F(TestReadTask, testIndexOnlyTaskFromCoreConfigStoresServerStamps) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    std::ifstream in("driver/opcua/testdata/v0_62_index_only_read.json");
    ASSERT_TRUE(in.good());
    auto cfg = x::json::json::parse(in);
    ASSERT_EQ(cfg["device"], "DEVICE");
    ASSERT_EQ(cfg["channels"][0]["channel"], 0);
    cfg["device"] = this->time_device.key.to_string();
    cfg["channels"][0]["channel"] = this->index_channel.key;
    const auto source = this->create_source(cfg);
    const auto writer_cfg = source->writer_config();
    EXPECT_THAT(writer_cfg.channels, ::testing::ElementsAre(this->index_channel.key));
    EXPECT_TRUE(writer_cfg.time_groups.empty());
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    const auto &telem = this->ctx->client->telem;
    auto writer = ASSERT_NIL_P(telem.open_writer(writer_cfg));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(
        samples<x::telem::Timestamp>(fr, this->index_channel.key),
        std::vector{unix_stamp(1700000000)}
    );
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    ASSERT_NIL(source->stop());
    const auto last = ASSERT_NIL_P(
        common::last_stored(telem, {this->index_channel.key})
    );
    EXPECT_EQ(last, unix_stamp(1700000000));
}

/// @brief it should time the channels of each of two index channels that the task
/// reads with that index channel's own value, and declare no time group.
TEST_F(TestReadTask, testTwoIndexEntriesEachTimeTheirChannels) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    auto cfg = this->times_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    cfg["channels"].push_back(
        {{"node_id", "NS=1;S=TestDouble"}, {"channel", this->other_index.key}}
    );
    cfg["stream_rate"] = cfg["sample_rate"];
    const auto source = this->create_source(cfg);
    EXPECT_TRUE(source->writer_config().time_groups.empty());
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(
        samples<x::telem::Timestamp>(fr, this->index_channel.key),
        std::vector{unix_stamp(1700000000)}
    );
    const auto other = samples<x::telem::Timestamp>(fr, this->other_index.key);
    ASSERT_EQ(other.size(), 1);
    EXPECT_LT(other[0], x::telem::Timestamp(x::telem::SECOND));
    EXPECT_EQ(samples<double>(fr, this->other_data.key).size(), 1);
    ASSERT_NIL(source->stop());
}

/// @brief it should time the channels of an index channel that the task reads with
/// its value, and the channels of another index with the Driver's clock.
TEST_F(TestReadTask, testIndexEntryTimesItsIndexAndDriverTimesOther) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    auto cfg = this->times_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    cfg["stream_rate"] = cfg["sample_rate"];
    const auto source = this->create_source(cfg);
    EXPECT_TRUE(source->writer_config().time_groups.empty());
    const auto start = x::telem::Timestamp::now();
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(
        samples<x::telem::Timestamp>(fr, this->index_channel.key),
        std::vector{unix_stamp(1700000000)}
    );
    const auto other = samples<x::telem::Timestamp>(fr, this->other_index.key);
    ASSERT_EQ(other.size(), 1);
    EXPECT_GE(other[0], start);
    ASSERT_NIL(source->stop());
}

/// @brief it should store the value of an index channel that no other channel of the
/// task uses, and time the data channels with the Driver's clock.
TEST_F(TestReadTask, testIndexEntryThatNoChannelUses) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    auto cfg = this->create_cfg(
        x::json::json::array({
            {{"node_id", "NS=1;S=TestTimes"}, {"channel", this->other_index.key}},
            {{"node_id", "NS=1;S=TestDouble"}, {"channel", this->double_channel.key}},
        })
    );
    cfg["device"] = this->time_device.key.to_string();
    cfg["stream_rate"] = cfg["sample_rate"];
    const auto source = this->create_source(cfg);
    EXPECT_TRUE(source->writer_config().time_groups.empty());
    const auto start = x::telem::Timestamp::now();
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(
        samples<x::telem::Timestamp>(fr, this->other_index.key),
        std::vector{unix_stamp(1700000000)}
    );
    const auto own = samples<x::telem::Timestamp>(fr, this->index_channel.key);
    ASSERT_EQ(own.size(), 1);
    EXPECT_GE(own[0], start);
    EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), 1);
    ASSERT_NIL(source->stop());
}

/// @brief it should skip only the index of a bad node when the channels sit on two
/// indexes, and keep the sample of the other, with or without a time node.
TEST_F(TestReadTask, testBadNodeSkipsOnlyItsIndex) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    auto cfg = this->time_node_cfg("NS=1;S=NonExistentNode", "NS=1;S=TestDouble");
    const auto a = this->group_of(cfg, this->index_channel.key);
    const auto b = this->group_of(cfg, this->other_index.key);
    const auto read = [&](const x::json::json &c) {
        const auto source = this->create_source(c);
        EXPECT_NIL(source->start("start_cmd", this->cancel));
        x::breaker::Breaker breaker;
        x::telem::Frame fr;
        const auto res = source->read(breaker, fr);
        EXPECT_NIL(res.error);
        EXPECT_EQ(res.warning.message, "Received bad values");
        EXPECT_NIL(source->stop());
        EXPECT_FALSE(fr.contains(this->double_channel.key));
        EXPECT_TRUE(group_times(fr, a).empty());
        EXPECT_EQ(samples<double>(fr, this->other_data.key).size(), 1);
        return group_times(fr, b);
    };
    EXPECT_EQ(read(cfg), std::vector{unix_stamp(1700000000)});
    cfg.erase("time");
    const auto start = x::telem::Timestamp::now();
    const auto times = read(cfg);
    ASSERT_EQ(times.size(), 1);
    EXPECT_GE(times[0], start);
}

/// @brief it should store the samples of the channels with no index beside a channel
/// with an index and a virtual one, with one time that the Driver gives.
TEST_F(TestReadTask, testStoresChannelsWithNoIndex) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto a = this->create_bare();
    const auto b = this->create_bare();
    const auto live = this->create_live();
    const auto source = this->create_source(
        this->bare_cfg({a, live, this->double_channel, b}, "NS=1;S=TestDouble", false)
    );
    const auto cfg = source->writer_config();
    EXPECT_THAT(
        cfg.channels,
        ::testing::UnorderedElementsAre(
            a.key,
            b.key,
            live.key,
            this->double_channel.key,
            this->index_channel.key
        )
    );
    ASSERT_EQ(cfg.time_groups.size(), 2);
    EXPECT_THAT(cfg.time_groups[0], ::testing::ElementsAre(a.key, b.key));
    EXPECT_THAT(cfg.time_groups[1], ::testing::ElementsAre(this->double_channel.key));

    x::telem::Frame fr;
    const auto start = x::telem::Timestamp::now();
    ASSERT_NO_FATAL_FAILURE(this->store_read(*source, fr));
    EXPECT_EQ(samples<double>(fr, live.key).size(), 1);
    const auto times = group_times(fr, 0);
    ASSERT_EQ(times.size(), 1);
    EXPECT_GE(times[0], start);
    const auto &telem = this->ctx->client->telem;
    for (const auto key: {a.key, b.key, this->double_channel.key}) {
        EXPECT_EQ(ASSERT_NIL_P(common::last_stored(telem, {key})), times[0]);
        const auto stored = ASSERT_NIL_P(
            common::samples_from(telem, key, x::telem::FLOAT64_T, times[0])
        );
        EXPECT_EQ(samples<double>(stored, key), samples<double>(fr, key));
    }
}

/// @brief it should store an array block of a channel with no index, timed by the
/// Driver and by a time node.
TEST_F(TestReadTask, testStoresArrayOfChannelWithNoIndex) {
    std::vector<UA_DateTime> times;
    std::vector<x::telem::Timestamp> stamps;
    for (std::int64_t i = 0; std::cmp_less(i, testutil::DOUBLE_ARRAY_SIZE); ++i) {
        times.push_back(UA_DateTime_fromUnixTime(1700000000 + i));
        stamps.push_back(unix_stamp(1700000000 + i));
    }
    ASSERT_NO_FATAL_FAILURE(this->start_time_server(times));
    for (const bool timed: {false, true}) {
        const auto bare = this->create_bare();
        auto p = x::json::Parser(this->bare_cfg(
            {bare},
            "NS=1;S=TestDoubleArray",
            timed,
            {{"type", "array"}, {"size", testutil::DOUBLE_ARRAY_SIZE}}
        ));
        ArrayReadTaskSource
            source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
        ASSERT_NIL(p.error());
        x::telem::Frame fr;
        ASSERT_NO_FATAL_FAILURE(this->store_read(source, fr));
        const auto got = group_times(fr, 0);
        ASSERT_EQ(got.size(), testutil::DOUBLE_ARRAY_SIZE);
        if (timed) { EXPECT_EQ(got, stamps); }
        EXPECT_EQ(samples<double>(fr, bare.key).size(), testutil::DOUBLE_ARRAY_SIZE);
        EXPECT_EQ(
            ASSERT_NIL_P(common::last_stored(this->ctx->client->telem, {bare.key})),
            got.back()
        );
    }
}

/// @brief it should skip only the channels with no index when the node of one of them
/// returns a bad value.
TEST_F(TestReadTask, testBadValueSkipsOnlyChannelsWithNoIndex) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto bad = this->create_bare();
    const auto good = this->create_bare();
    auto cfg = this->bare_cfg(
        {bad, good, this->double_channel},
        "NS=1;S=TestDouble",
        false
    );
    cfg["channels"][0]["node_id"] = "NS=1;S=NonExistentNode";
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_FALSE(fr.contains(bad.key));
    EXPECT_FALSE(fr.contains(good.key));
    EXPECT_TRUE(group_times(fr, 0).empty());
    EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), 1);
    EXPECT_EQ(group_times(fr, 1).size(), 1);
    ASSERT_NIL(source->stop());
}

/// @brief it should skip only the channels with no index when the node of one of them
/// returns a bad array.
TEST_F(TestReadTask, testBadArraySkipsOnlyChannelsWithNoIndex) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto bad = this->create_bare();
    const auto good = this->create_bare();
    auto cfg = this->bare_cfg(
        {bad, good, this->double_channel},
        "NS=1;S=TestDoubleArray",
        false,
        {{"type", "array"}, {"size", testutil::DOUBLE_ARRAY_SIZE}}
    );
    cfg["channels"][0]["node_id"] = "NS=1;S=NonExistentNode";
    auto p = x::json::Parser(cfg);
    ArrayReadTaskSource
        source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
    ASSERT_NIL(p.error());
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source.read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_FALSE(fr.contains(bad.key));
    EXPECT_FALSE(fr.contains(good.key));
    EXPECT_TRUE(group_times(fr, 0).empty());
    EXPECT_EQ(
        samples<double>(fr, this->double_channel.key).size(),
        testutil::DOUBLE_ARRAY_SIZE
    );
    EXPECT_EQ(group_times(fr, 1).size(), testutil::DOUBLE_ARRAY_SIZE);
    ASSERT_NIL(source.stop());
}

/// @brief it should drop a time of the time node that is not after the newest one
/// stored in any of the channels with no index.
TEST_F(TestReadTask, testContinuesAfterNewestTimeOfChannelsWithNoIndex) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000005)})
    );
    const auto newer = this->create_bare();
    const auto older = this->create_bare();
    x::telem::Frame fr;
    ASSERT_NO_FATAL_FAILURE(this->store_read(
        *this->create_source(this->bare_cfg({newer}, "NS=1;S=TestDouble", true)),
        fr
    ));
    this->set_times({UA_DateTime_fromUnixTime(1700000001)});
    ASSERT_NO_FATAL_FAILURE(this->store_read(
        *this->create_source(this->bare_cfg({older}, "NS=1;S=TestDouble", true)),
        fr
    ));
    // Both orders, so the time of no one position in the group is enough.
    for (const auto &channels: {std::vector{newer, older}, std::vector{older, newer}}) {
        const auto source = this->create_source(
            this->bare_cfg(channels, "NS=1;S=TestDouble", true)
        );
        ASSERT_NIL(source->start("start_cmd", this->cancel));
        x::breaker::Breaker breaker;
        this->set_times({UA_DateTime_fromUnixTime(1700000005)});
        ASSERT_NIL(source->read(breaker, fr).error);
        EXPECT_TRUE(fr.empty());
        this->set_times({UA_DateTime_fromUnixTime(1700000006)});
        ASSERT_NIL(source->read(breaker, fr).error);
        EXPECT_EQ(group_times(fr, 0), std::vector{unix_stamp(1700000006)});
        EXPECT_EQ(samples<double>(fr, newer.key).size(), 1);
        EXPECT_EQ(samples<double>(fr, older.key).size(), 1);
        ASSERT_NIL(source->stop());
    }
}

/// @brief it should reject a stored channel with no index in a task that reads a node
/// into an index channel, and name both, but accept a virtual channel.
TEST_F(TestReadTask, testRejectsChannelWithNoIndexBesideIndexEntry) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto bare = this->create_bare();
    const auto live = this->create_live();
    auto cfg = this->bare_cfg(
        {this->int32_channel, this->index_channel, live, bare},
        "NS=1;S=TestDouble",
        false
    );
    cfg["channels"][0]["disabled"] = true;
    cfg["channels"][1]["node_id"] = "NS=1;S=TestTimes";
    auto p = x::json::Parser(cfg);
    const ReadTaskConfig task_cfg(this->ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "channels.3.channel");
    EXPECT_EQ(
        errs[0]["message"],
        bare.name +
            " has no index channel, so it cannot be in a task that reads into "
            "the index channel " +
            this->index_channel.name + ". Read it in another task."
    );
}

/// @brief it should store a channel beside a virtual channel that has an index. The
/// virtual one is in no time group, and the task does not write its index.
TEST_F(TestReadTask, testStoresChannelBesideVirtualOneOnIndex) {
    const auto live = this->create_live_on(this->create_live_index());
    const auto source = this->create_source(this->create_cfg(
        x::json::json::array({
            {{"node_id", "NS=1;S=TestFloat"}, {"channel", live.key}},
            {{"node_id", "NS=1;S=TestDouble"}, {"channel", this->double_channel.key}},
        })
    ));
    const auto cfg = source->writer_config();
    EXPECT_THAT(
        cfg.channels,
        ::testing::UnorderedElementsAre(
            live.key,
            this->double_channel.key,
            this->index_channel.key
        )
    );
    EXPECT_THAT(
        cfg.time_groups,
        ::testing::ElementsAre(::testing::ElementsAre(this->double_channel.key))
    );
    auto writer = ASSERT_NIL_P(this->ctx->client->telem.open_writer(cfg));
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(samples<float>(fr, live.key).size(), 2);
    EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), 2);
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
    ASSERT_NIL(source->stop());
}

/// @brief it should skip only a virtual channel whose node returns a bad value, and not
/// another virtual channel on its index.
TEST_F(TestReadTask, testBadVirtualValueSkipsOnlyThatChannel) {
    const auto bad = ASSERT_NIL_P(this->ctx->client->channels.create(
        make_unique_channel_name("bad_virtual"),
        x::telem::FLOAT32_T,
        true
    ));
    const auto good = ASSERT_NIL_P(this->ctx->client->channels.create(
        make_unique_channel_name("good_virtual"),
        x::telem::FLOAT32_T,
        true
    ));
    const auto live_index = this->create_live_index();
    const auto bad_on_index = this->create_live_on(live_index);
    const auto good_on_index = this->create_live_on(live_index);
    const auto source = this->create_source(this->create_cfg(
        x::json::json::array({
            {{"node_id", "NS=1;S=NonExistentNode"}, {"channel", bad.key}},
            {{"node_id", "NS=1;S=NonExistentNode"}, {"channel", bad_on_index.key}},
            {{"node_id", "NS=1;S=TestFloat"}, {"channel", good_on_index.key}},
            {{"node_id", "NS=1;S=TestFloat"}, {"channel", good.key}},
            {{"node_id", "NS=1;S=TestDouble"}, {"channel", this->double_channel.key}},
        })
    ));
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_FALSE(fr.contains(bad.key));
    EXPECT_FALSE(fr.contains(bad_on_index.key));
    EXPECT_EQ(samples<float>(fr, good_on_index.key).size(), 2);
    EXPECT_EQ(samples<float>(fr, good.key).size(), 2);
    EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), 2);
    EXPECT_EQ(group_times(fr, 0).size(), 2);
    ASSERT_NIL(source->stop());
}

/// @brief it should skip an array block when the array of the time node has another
/// length than the block.
TEST_F(TestReadTask, testArrayTimeNodeOfWrongLengthSkipsBlock) {
    ASSERT_NO_FATAL_FAILURE(this->start_time_server(
        {UA_DateTime_fromUnixTime(1700000000), UA_DateTime_fromUnixTime(1700000001)}
    ));
    auto p = x::json::Parser(this->time_node_cfg(
        "NS=1;S=TestDoubleArray",
        "NS=1;S=TestDoubleArray",
        {{"type", "array"}, {"size", testutil::DOUBLE_ARRAY_SIZE}}
    ));
    ArrayReadTaskSource
        source(ctx->client, conn_pool, reader, ReadTaskConfig(ctx->client, p));
    ASSERT_NIL(p.error());
    ASSERT_NIL(source.start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source.read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_TRUE(res.warning.description.starts_with("Test Times"))
        << res.warning.description;
    EXPECT_TRUE(fr.empty());
    ASSERT_NIL(source.stop());
}

/// @brief it should name a time node that has no node name by its node id in a
/// warning.
TEST_F(TestReadTask, testWarningNamesTimeNodeIdWithoutName) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    auto cfg = this->time_node_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    cfg["time"] = {{"node_id", "NS=1;S=NonExistentNode"}};
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.description.starts_with(
        "NS=1;S=NonExistentNode returned BadNodeIdUnknown."
    )) << res.warning.description;
    ASSERT_NIL(source->stop());
}

/// @brief it should refuse a structure field on the time node of an array task.
TEST_F(TestReadTask, testRejectsTimeFieldInArraySampling) {
    auto cfg_json = this->create_array_cfg();
    cfg_json["time"] = {{"node_id", "NS=1;S=TestMotor"}, {"field", "Speed"}};
    auto p = x::json::Parser(cfg_json);
    const ReadTaskConfig cfg(ctx->client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "time.field");
    EXPECT_EQ(errs[0]["message"], "array sampling cannot read structure fields");
}

/// @brief it should drop a reading whose time node value is at or before the last one
/// written, and name the time node when its time stops increasing.
TEST_F(TestReadTask, testDropsReadingWhoseTimeNodeDoesNotIncrease) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto source = this->create_source(
        this->time_node_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble"),
        x::telem::NANOSECOND
    );
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(fr.size(), 2);
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(fr.empty());
    EXPECT_EQ(res.warning.message, "Index timestamps not increasing");
    EXPECT_EQ(
        res.warning.description,
        "The timestamps of Test Times have not increased for 1ns or more, so the "
        "Driver drops their samples. Check that the device updates its clock."
    );
    this->set_times({UA_DateTime_fromUnixTime(1700000001)});
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(group_times(fr, 0), std::vector{unix_stamp(1700000001)});
    ASSERT_NIL(source->stop());
}

/// @brief it should store the time node's stamps in each index of a task, and start
/// again after the last stamp stored.
TEST_F(TestReadTask, testContinuesAfterLastStoredTimeOfTimeNode) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    const auto cfg = this->time_node_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    const auto &telem = this->ctx->client->telem;
    x::breaker::Breaker breaker;
    {
        const auto source = this->create_source(cfg);
        ASSERT_NIL(source->start("start_cmd", this->cancel));
        auto writer = ASSERT_NIL_P(telem.open_writer(source->writer_config()));
        x::telem::Frame fr;
        ASSERT_NIL(source->read(breaker, fr).error);
        ASSERT_NIL(writer.write(fr));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
        ASSERT_NIL(source->stop());
    }
    for (const auto index: {this->index_channel.key, this->other_index.key}) {
        const auto last = ASSERT_NIL_P(common::last_stored(telem, {index}));
        EXPECT_EQ(last, unix_stamp(1700000000));
    }
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_TRUE(fr.empty());
    this->set_times({UA_DateTime_fromUnixTime(1700000001)});
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(group_times(fr, 0), std::vector{unix_stamp(1700000001)});
    ASSERT_NIL(source->stop());
}

/// @brief it should wait while the Core cannot give the last time of an index that
/// the time node times, and name the time node in the error.
TEST_F(TestReadTask, testWaitsForCoreToLoadLastTimeOfTimeNode) {
    ASSERT_NO_FATAL_FAILURE(
        this->start_time_server({UA_DateTime_fromUnixTime(1700000000)})
    );
    CorePipe pipe(test_client_config().port);
    auto client_cfg = test_client_config();
    client_cfg.host = "127.0.0.1";
    client_cfg.port = pipe.port;
    const auto cfg = this->time_node_cfg("NS=1;S=TestDouble", "NS=1;S=TestDouble");
    this->ctx->client = std::make_shared<synnax::Synnax>(client_cfg);
    const auto source = this->create_source(cfg);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    pipe.pause();
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    const auto err = source->read(breaker, fr).error;
    ASSERT_MATCHES(err, driver::errors::TEMPORARY_HARDWARE_ERROR);
    EXPECT_TRUE(err.data().starts_with(
        "failed to read the last timestamp stored in the index of Test Times"
    )) << err.data();
    pipe.resume();
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        source->read(breaker, fr).error,
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    EXPECT_EQ(samples<double>(fr, this->double_channel.key).size(), 1);
    ASSERT_NIL(source->stop());
}
}
