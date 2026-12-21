// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <iomanip>
#include <iostream>
#include <optional>
#include <thread>

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/modbus/device/device.h"
#include "driver/modbus/modbus.h"
#include "driver/modbus/read_task.h"
#include "driver/modbus/testutil/server.h"
#include "driver/modbus/testutil/slave.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::modbus {
/// @brief Allowed relative error of a task's achieved sample rate.
constexpr double RATE_TOLERANCE = 0.10;
/// @brief Wall time each rate runs for.
const auto RATE_SPAN = 1 * x::telem::SECOND;

/// @brief Logs the rate a task held and checks it against the tolerance.
void expect_rate(const double measured, const int rate_hz) {
    const double error = (measured - rate_hz) / rate_hz * 100;
    std::cout << std::fixed << std::setprecision(1);
    std::cout << rate_hz << " Hz: " << measured << " Hz measured (" << error << "%)\n";
    EXPECT_NEAR(measured, rate_hz, rate_hz * RATE_TOLERANCE)
        << "at " << rate_hz << " Hz";
}

/// @brief Test fixture for Modbus read task tests.
class ModbusReadTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to configure_task and exec.
    x::breaker::Breaker cancel;

    std::shared_ptr<synnax::Synnax> client;
    synnax::task::Task task;
    std::shared_ptr<task::MockContext> ctx;
    std::shared_ptr<pipeline::testutil::WriterFactory> mock_factory;
    synnax::channel::Channel index_channel;
    synnax::modbus::server::Server server;
    synnax::rack::Rack rack;

    void SetUp() override {
        this->cancel.start();
        client = std::make_shared<synnax::Synnax>(new_test_client());

        // Create index channel
        index_channel = synnax::channel::Channel{
            .name = make_unique_channel_name("time_channel"),
            .data_type = x::telem::TIMESTAMP_T,
            .is_index = true,
            .index = 0
        };
        ASSERT_NIL(client->channels.create(index_channel));

        // Create rack and device
        rack = ASSERT_NIL_P(client->racks.create("test_rack"));

        server = ASSERT_NIL_P(
            testutil::create_server(
                *client,
                rack.key,
                device::ConnectionConfig{"127.0.0.1", 1502}
            )
        );

        ctx = std::make_shared<driver::task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        mock_factory = std::make_shared<driver::pipeline::testutil::WriterFactory>();
    }

    /// @brief returns a read task named name that reads the channels of cfg through
    /// devs and writes to factory, and sets task to its metadata.
    std::pair<std::unique_ptr<common::ReadTask>, x::errors::Error> create_read_task(
        const std::string &name,
        const x::json::json &cfg,
        const std::shared_ptr<pipeline::testutil::WriterFactory> &factory,
        const std::shared_ptr<device::Manager> &devs =
            std::make_shared<device::Manager>()
    ) {
        auto p = x::json::Parser(cfg);
        ReadTaskConfig task_cfg(client, p);
        if (!p.ok()) return {nullptr, p.error()};
        task = synnax::task::Task{
            .rack = rack.key,
            .name = name,
            .type = "modbus_read"
        };
        return {
            std::make_unique<common::ReadTask>(
                task,
                ctx,
                x::breaker::default_config(name),
                std::make_unique<ReadTaskSource>(devs, std::move(task_cfg)),
                factory
            ),
            x::errors::NIL,
        };
    }

    /// @brief runs a read task built from cfg until it has written at least
    /// min_writes frames to mock_factory, then stops it.
    void run_until_writes(
        const std::string &name,
        const x::json::json &cfg,
        const size_t min_writes
    ) {
        auto read_task = ASSERT_NIL_P(this->create_read_task(name, cfg, mock_factory));
        read_task->start("start_cmd", this->cancel);
        x::defer::defer stop([&] { read_task->stop("stop_cmd", true); });
        ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), min_writes);
        read_task->stop("stop_cmd", true);
    }

    /// @brief points server, the device of the base config, at the slave on port.
    void serve(const std::uint16_t port) {
        server = ASSERT_NIL_P(
            testutil::create_server(
                *client,
                rack.key,
                device::ConnectionConfig{"127.0.0.1", port}
            )
        );
    }

    [[nodiscard]] x::json::json create_base_config() const {
        return {
            {"data_saving_disabled", true},
            {"sample_rate", 25},
            {"stream_rate", 25},
            {"device", server.key.to_string()},
            {"channels", x::json::json::array()}
        };
    }

    static x::json::json create_channel_config(
        const std::string &type,
        const synnax::channel::Channel &channel,
        uint16_t address,
        bool disabled = false
    ) {
        x::json::json cfg = {
            {"type", type},
            {"disabled", disabled},
            {"channel", channel.key},
            {"address", address}
        };

        // Add data_type for register inputs if the channel type requires it
        if (type == "holding_register" || type == "input_register") {
            cfg["data_type"] = channel.data_type.name();
        }
        return cfg;
    }

    void TearDown() override { this->cancel.stop(); }
};

/// @brief it should return a validation error for a device key that is not a UUID.
TEST_F(ModbusReadTest, testInvalidDeviceConfig) {
    auto cfg = create_base_config();
    cfg["device"] = "non_existent_device";

    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("test"),
        x::telem::UINT8_T,
        true
    ));
    cfg["channels"].push_back(create_channel_config("coil", ch, 0));

    auto p = x::json::Parser(cfg);
    auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should return a validation error for a key that no server has.
TEST_F(ModbusReadTest, testMissingServerConfig) {
    auto cfg = create_base_config();
    cfg["device"] = x::uuid::create().to_string();
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("test"),
        x::telem::UINT8_T,
        true
    ));
    cfg["channels"].push_back(create_channel_config("coil", ch, 0));
    auto p = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    EXPECT_EQ(p.error_json()["errors"][0]["path"], "device");
}

/// @brief it should return validation error for non-existent channel.
TEST_F(ModbusReadTest, testInvalidChannelConfig) {
    auto cfg = create_base_config();
    synnax::channel::Channel ch;
    ch.key = 12345;
    cfg["channels"].push_back(create_channel_config("coil", ch, 0));
    auto p = x::json::Parser(cfg);
    auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should return validation error for invalid channel type.
TEST_F(ModbusReadTest, testInvalidChannelType) {
    auto cfg = create_base_config();

    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("test"),
        x::telem::UINT8_T,
        true
    ));
    cfg["channels"].push_back(
        {{"type", "invalid_type"},
         {"disabled", false},
         {"channel", ch.key},
         {"address", 0}}
    );

    auto p = x::json::Parser(cfg);
    auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should read a whole register as uint16 when the config omits the data
/// type.
TEST(ModbusChannels, testMissingDataTypeDefaultsToUint16) {
    auto parser = x::json::Parser(
        x::json::json{
            {"type", "input_register"},
            {"key", "chan-1"},
            {"address", 3},
            {"channel", 42}
        }
    );
    const auto cfg = ::synnax::modbus::InputRegisterReadChannel::parse(parser);
    ASSERT_NIL(parser.error());
    const channel::InputRegister ch(cfg, device::ConnectionConfig{});
    EXPECT_EQ(ch.value_type, x::telem::UINT16_T);
}

/// @brief it should take the device's byte and word order when the channel has no
/// override.
TEST(ModbusChannels, RegisterInheritsDeviceOrder) {
    auto parser = x::json::Parser(
        x::json::json{{"type", "holding_register"}, {"data_type", "float32"}}
    );
    const auto cfg = ::synnax::modbus::HoldingRegisterReadChannel::parse(parser);
    ASSERT_NIL(parser.error());
    const channel::InputRegister ch(cfg, device::ConnectionConfig("h", 1, true, true));
    EXPECT_TRUE(ch.bytes_swapped);
    EXPECT_TRUE(ch.words_swapped);
}

/// @brief it should let a channel's override win over the device's order.
TEST(ModbusChannels, RegisterOverrideBeatsDevice) {
    auto parser = x::json::Parser(
        x::json::json{
            {"type", "input_register"},
            {"data_type", "float32"},
            {"bytes_swapped", false},
            {"words_swapped", true}
        }
    );
    const auto cfg = ::synnax::modbus::InputRegisterReadChannel::parse(parser);
    ASSERT_NIL(parser.error());
    const channel::InputRegister ch(cfg, device::ConnectionConfig("h", 1, true, false));
    EXPECT_FALSE(ch.bytes_swapped);
    EXPECT_TRUE(ch.words_swapped);
}

/// @brief it should read a string's characters from two per register, in the device's
/// byte order when the channel has no override.
TEST(ModbusChannels, StringInheritsDeviceByteOrder) {
    auto parser = x::json::Parser(
        x::json::json{{"type", "holding_register_string"}, {"length", 5}}
    );
    const auto cfg = ::synnax::modbus::HoldingRegisterStringReadChannel::parse(parser);
    ASSERT_NIL(parser.error());
    const channel::InputRegister ch(cfg, device::ConnectionConfig("h", 1, true, false));
    EXPECT_EQ(ch.value_type, x::telem::STRING_T);
    EXPECT_TRUE(ch.bytes_swapped);
    EXPECT_EQ(ch.width(), 3);
}

/// @brief it should parse configuration with multiple channel types.
TEST_F(ModbusReadTest, testMultiChannelConfig) {
    auto cfg = create_base_config();

    // Create channels for different types
    auto coil_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil"),
        x::telem::UINT8_T,
        true
    ));
    auto discrete_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("discrete"),
        x::telem::UINT8_T,
        true
    ));
    auto holding_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding"),
        x::telem::UINT16_T,
        true
    ));
    auto input_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("input"),
        x::telem::UINT16_T,
        true
    ));

    // Add different channel types
    cfg["channels"].push_back(create_channel_config("coil", coil_ch, 0));
    cfg["channels"].push_back(create_channel_config("discrete_input", discrete_ch, 1));
    cfg["channels"].push_back(create_channel_config("holding_register", holding_ch, 2));
    cfg["channels"].push_back(create_channel_config("input_register", input_ch, 3));

    auto p = x::json::Parser(cfg);
    auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_NIL(p.error());
}

/// @brief it should configure when a disabled channel has no Synnax channel bound
/// to it.
TEST_F(ModbusReadTest, testUnboundDisabledChannel) {
    auto cfg = create_base_config();
    const auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil"),
        x::telem::UINT8_T,
        true
    ));
    cfg["channels"].push_back(create_channel_config("coil", ch, 0));
    synnax::channel::Channel unbound;
    cfg["channels"].push_back(create_channel_config("coil", unbound, 1, true));

    auto p = x::json::Parser(cfg);
    const auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_NIL(p.error());
    EXPECT_EQ(task_cfg->data_channel_count, 1);
}

/// @brief it should bound the samples in one read across the enabled channels only.
TEST_F(ModbusReadTest, testReadSizeCountsEnabledChannels) {
    auto cfg = create_base_config();
    cfg["sample_rate"] = 60'000'000;
    cfg["stream_rate"] = 1;
    for (uint16_t addr = 0; addr < 2; addr++) {
        const auto ch = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("coil"),
            x::telem::UINT8_T,
            true
        ));
        cfg["channels"].push_back(create_channel_config("coil", ch, addr));
    }

    auto over = x::json::Parser(cfg);
    const auto over_cfg = std::make_unique<ReadTaskConfig>(client, over);
    ASSERT_OCCURRED_AS(over.error(), x::errors::VALIDATION);
    ASSERT_EQ(over.errors->size(), 1);
    EXPECT_EQ(over.errors->at(0)["path"], "sample_rate");

    cfg["channels"][1]["disabled"] = true;
    auto under = x::json::Parser(cfg);
    const auto under_cfg = std::make_unique<ReadTaskConfig>(client, under);
    ASSERT_NIL(under.error());
}

/// @brief it should reject a task with no enabled channels.
TEST_F(ModbusReadTest, testNoEnabledChannels) {
    auto cfg = create_base_config();
    synnax::channel::Channel unbound;
    cfg["channels"].push_back(create_channel_config("coil", unbound, 0, true));

    auto p = x::json::Parser(cfg);
    const auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    const auto err = p.error();
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("at least one enabled channel"), std::string::npos);
}

/// @brief it should read coil values from Modbus device.
TEST_F(ModbusReadTest, testBasicReadTask) {
    testutil::SlaveConfig slave_cfg;
    // Set up coil at address 0 with value 1 and ensure we have at least 1 coil mapped
    slave_cfg.coils[0] = 1;
    slave_cfg.coils[1] = 0; // Add an extra coil to ensure proper mapping size
    slave_cfg.host = "127.0.0.1";

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("data_channel"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", data_channel, 0));
    auto read_task = ASSERT_NIL_P(this->create_read_task("my_task", cfg, mock_factory));

    read_task->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { read_task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    const auto first_state = ctx->statuses[0];
    EXPECT_EQ(first_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(first_state.details.cmd, "start_cmd");
    EXPECT_EQ(first_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(first_state.message, "Started task");
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    read_task->stop("stop_cmd", true);
    ASSERT_EQ(ctx->statuses.size(), 2);
    const auto second_state = ctx->statuses[1];
    EXPECT_EQ(second_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(second_state.details.cmd, "stop_cmd");
    EXPECT_EQ(second_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(second_state.message, "Stopped task");

    ASSERT_GE(mock_factory->writes->size(), 1);
    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 1);
    ASSERT_EQ(fr.length(), 1);
    ASSERT_EQ(fr.contains(data_channel.key), true);
    ASSERT_EQ(fr.at<uint8_t>(data_channel.key, 0), 1);
    ASSERT_NE(fr.times, nullptr);
    ASSERT_EQ(fr.times->size(), 1);
    EXPECT_EQ(fr.times->at(0).series.size(), 1);
}

/// @brief it should stop at once when a read waits for its turn behind a slow request
/// from another device on the connection.
TEST_F(ModbusReadTest, testStopInterruptsReadWaitingForTurn) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    slave_cfg.host = "127.0.0.1";
    slave_cfg.port = 0;
    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("data"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    const auto dev = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            rack.key,
            device::ConnectionConfig{"127.0.0.1", slave.port()}
        )
    );
    auto cfg = create_base_config();
    cfg["device"] = dev.key.to_string();
    cfg["channels"].push_back(create_channel_config("coil", data_channel, 0));
    auto devs = std::make_shared<device::Manager>();
    auto read_task = ASSERT_NIL_P(
        this->create_read_task("my_task", cfg, mock_factory, devs)
    );
    device::ConnectionConfig busy_cfg{"127.0.0.1", slave.port()};
    busy_cfg.unit_id = 2;
    busy_cfg.timeout = x::telem::SECOND * 5;
    auto busy = ASSERT_NIL_P(devs->acquire(busy_cfg));

    read_task->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { read_task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(mock_factory->writer_opens.load(std::memory_order_acquire), 1);
    slave.stall_next(2, std::chrono::milliseconds(3000));
    std::jthread slow([&] {
        uint16_t r = 0;
        ASSERT_NIL(busy->read_registers(device::HoldingRegister, 0, 1, &r));
    });
    ASSERT_TRUE(slave.wait_for_stall(std::chrono::seconds(5)));
    const auto stopping = std::chrono::steady_clock::now();
    read_task->stop("stop_cmd", true);
    EXPECT_LT(std::chrono::steady_clock::now() - stopping, std::chrono::seconds(1));
    ASSERT_EQ(ctx->statuses.size(), 2);
    const auto stop_state = ctx->statuses[1];
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");
}

/// @brief it should stop at once with no error when the read that holds the turn waits
/// for its reply, at the largest timeout.
TEST_F(ModbusReadTest, testStopEndsReadThatHoldsTurn) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    slave_cfg.host = "127.0.0.1";
    slave_cfg.port = 0;
    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("data"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    device::ConnectionConfig conn{"127.0.0.1", slave.port()};
    conn.timeout = x::telem::SECOND * 60;
    conn.retries = 3;
    const auto dev = ASSERT_NIL_P(testutil::create_server(*client, rack.key, conn));
    auto cfg = create_base_config();
    cfg["device"] = dev.key.to_string();
    cfg["channels"].push_back(create_channel_config("coil", data_channel, 0));
    auto read_task = ASSERT_NIL_P(this->create_read_task("my_task", cfg, mock_factory));

    read_task->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { read_task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    slave.stall_next(MODBUS_TCP_SLAVE, std::chrono::milliseconds(3000));
    ASSERT_TRUE(slave.wait_for_stall(std::chrono::seconds(5)));
    const auto stopping = std::chrono::steady_clock::now();
    read_task->stop("stop_cmd", true);
    EXPECT_LT(std::chrono::steady_clock::now() - stopping, std::chrono::seconds(1));
    ASSERT_EQ(ctx->statuses.size(), 2);
    const auto stop_state = ctx->statuses[1];
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");
}

/// @brief it should reconnect to a restarted server on the next start.
TEST_F(ModbusReadTest, testReconnectAfterServerRestart) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    slave_cfg.coils[1] = 0;
    slave_cfg.host = "127.0.0.1";

    auto slave = ASSERT_NIL_P(testutil::start_restartable(slave_cfg));
    ASSERT_NO_FATAL_FAILURE(this->serve(slave->port()));

    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("data_channel"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", data_channel, 0));
    auto read_task = ASSERT_NIL_P(
        this->create_read_task("reconnect_task", cfg, mock_factory)
    );

    read_task->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { read_task->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_EVENTUALLY_GE(mock_factory->writer_opens.load(std::memory_order_acquire), 1);
    read_task->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 2);

    slave->stop();
    slave = std::make_unique<testutil::Slave>(slave_cfg);
    ASSERT_NIL(slave->start());
    x::defer::defer stop_slave([&slave] { slave->stop(); });

    read_task->start("start_cmd_2", this->cancel);
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 3);
    EXPECT_EQ(ctx->statuses[2].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->statuses[2].message, "Started task");
    ASSERT_EVENTUALLY_GE(mock_factory->writer_opens.load(std::memory_order_acquire), 2);
    read_task->stop("stop_cmd_2", true);
}

/// @brief it should read discrete input values from Modbus device.
TEST_F(ModbusReadTest, testDiscreteInputRead) {
    // Set up mock slave with discrete input values
    testutil::SlaveConfig slave_cfg;
    slave_cfg.discrete_inputs[1] = 1; // Set discrete input 1 to HIGH
    slave_cfg.discrete_inputs[2] = 0; // Set discrete input 2 to LOW
    slave_cfg.host = "127.0.0.1";

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    // Create data channel
    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("discrete_input"),
        x::telem::UINT8_T,
        index_channel.key,
        false
    ));

    // Create task configuration
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("discrete_input", data_channel, 1));

    ASSERT_NO_FATAL_FAILURE(this->run_until_writes("discrete_test", cfg, 1));

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 1);
    ASSERT_EQ(fr.length(), 1);
    ASSERT_EQ(fr.at<uint8_t>(data_channel.key, 0), 1);
}

/// @brief it should read holding register values from Modbus device.
TEST_F(ModbusReadTest, testHoldingRegisterRead) {
    // Set up mock slave with holding register values
    testutil::SlaveConfig slave_cfg;
    slave_cfg.holding_registers[0] = 12345; // Set holding register 0
    slave_cfg.host = "127.0.0.1";

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    // Create data channel
    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding_register"),
        x::telem::UINT16_T, // Holding registers are 16-bit
        index_channel.key,
        false
    ));

    // Create task configuration
    auto cfg = create_base_config();
    cfg["channels"].push_back(
        create_channel_config("holding_register", data_channel, 0)
    );

    ASSERT_NO_FATAL_FAILURE(this->run_until_writes("holding_test", cfg, 1));

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 1);
    ASSERT_EQ(fr.length(), 1);
    ASSERT_EQ(fr.at<uint16_t>(data_channel.key, 0), 12345);
}

/// @brief reads one float32 holding register at address 0 from a device whose
/// connection swaps words, and checks the task wrote pi.
void expect_pi_from_word_swapped_device(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::shared_ptr<task::MockContext> &ctx,
    const synnax::rack::Rack &rack,
    const synnax::channel::Channel &index,
    const uint16_t first_register,
    const uint16_t second_register,
    const std::optional<bool> words_swapped
) {
    x::breaker::Breaker cancel;
    testutil::SlaveConfig slave_cfg;
    slave_cfg.holding_registers[0] = first_register;
    slave_cfg.holding_registers[1] = second_register;
    slave_cfg.host = "127.0.0.1";
    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    const auto dev = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            rack.key,
            device::ConnectionConfig{"127.0.0.1", slave.port(), false, true}
        )
    );
    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("float_register"),
        x::telem::FLOAT32_T,
        index.key,
        false
    ));
    x::json::json ch = {
        {"type", "holding_register"},
        {"channel", data_channel.key},
        {"address", 0},
        {"data_type", "float32"}
    };
    if (words_swapped.has_value()) ch["words_swapped"] = *words_swapped;
    x::json::json cfg = {
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"device", dev.key.to_string()},
        {"channels", x::json::json::array({ch})}
    };
    auto p = x::json::Parser(cfg);
    auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_NIL(p.error());

    auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    auto task = common::ReadTask(
        synnax::task::Task{.rack = rack.key, .name = "swap", .type = "modbus_read"},
        ctx,
        x::breaker::default_config("swap"),
        std::make_unique<ReadTaskSource>(
            std::make_shared<device::Manager>(),
            std::move(*task_cfg)
        ),
        factory
    );
    task.start("start_cmd", cancel);
    x::defer::defer stop([&] { task.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 1);
    task.stop("stop_cmd", true);
    ASSERT_FLOAT_EQ(factory->writes->at(0).at<float>(data_channel.key, 0), 3.14159274F);
}

/// @brief it should decode a channel with no override using the device's word swap.
TEST_F(ModbusReadTest, ChannelInheritsDeviceWordSwap) {
    // 0x40490FDB is pi as a float32. The device swaps words, so the high word comes
    // first.
    expect_pi_from_word_swapped_device(
        client,
        ctx,
        rack,
        index_channel,
        0x4049,
        0x0FDB,
        std::nullopt
    );
}

/// @brief it should decode a channel with an override using the channel's word order,
/// not the device's.
TEST_F(ModbusReadTest, ChannelOverridesDeviceWordSwap) {
    expect_pi_from_word_swapped_device(
        client,
        ctx,
        rack,
        index_channel,
        0x0FDB,
        0x4049,
        false
    );
}

/// @brief it should read multiple channel types simultaneously.
TEST_F(ModbusReadTest, testMultiChannelRead) {
    // Set up mock slave with various register values
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    slave_cfg.discrete_inputs[1] = 1;
    slave_cfg.holding_registers[2] = 12345;
    slave_cfg.input_registers[3] = 54321;
    slave_cfg.host = "127.0.0.1";

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    // Create channels for different types
    auto coil_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil"),
        x::telem::UINT8_T,
        true
    ));
    auto discrete_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("discrete"),
        x::telem::UINT8_T,
        true
    ));
    auto holding_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding"),
        x::telem::UINT16_T,
        true
    ));
    auto input_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("input"),
        x::telem::UINT16_T,
        true
    ));

    // Create task configuration with all channel types
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", coil_ch, 0));
    cfg["channels"].push_back(create_channel_config("discrete_input", discrete_ch, 1));
    cfg["channels"].push_back(create_channel_config("holding_register", holding_ch, 2));
    cfg["channels"].push_back(create_channel_config("input_register", input_ch, 3));

    ASSERT_NO_FATAL_FAILURE(this->run_until_writes("multi_test", cfg, 1));

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 4);
    ASSERT_EQ(fr.length(), 1);
    ASSERT_EQ(fr.at<uint8_t>(coil_ch.key, 0), 1);
    ASSERT_EQ(fr.at<uint8_t>(discrete_ch.key, 0), 1);
    ASSERT_EQ(fr.at<uint16_t>(holding_ch.key, 0), 12345);
    ASSERT_EQ(fr.at<uint16_t>(input_ch.key, 0), 54321);
}

/// Regression test to ensure enable_auto_commit is set to true in WriterConfig.
/// This prevents data from being written but not committed, making it unavailable for
/// reads.
TEST_F(ModbusReadTest, testModbusDriverSetsAutoCommitTrue) {
    auto cfg = create_base_config();
    cfg["data_saving_disabled"] = false;

    auto coil_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    cfg["channels"].push_back(create_channel_config("coil", coil_ch, 0));

    auto p = x::json::Parser(cfg);
    auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_NIL(p.error());

    // Verify that writer_config has enable_auto_commit set to true
    auto writer_cfg = task_cfg->writer_config();
    ASSERT_TRUE(writer_cfg.enable_auto_commit);
}

/// @brief it should read each of several sequential UINT8 input registers, including
/// the last. The buffer size rounds density / 2 up.
TEST_F(ModbusReadTest, testMultipleUint8InputRegisters) {
    // Set up mock slave with multiple UINT8 input register values
    testutil::SlaveConfig slave_cfg;
    slave_cfg.input_registers[0] = static_cast<uint8_t>(100);
    slave_cfg.input_registers[1] = static_cast<uint8_t>(150);
    slave_cfg.input_registers[2] = static_cast<uint8_t>(200);
    slave_cfg.host = "127.0.0.1";

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    // Create three UINT8 channels for sequential input registers
    auto input0 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("input_reg_0"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    auto input1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("input_reg_1"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    auto input2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("input_reg_2"),
        x::telem::UINT8_T,
        index_channel.key
    ));

    // Create task configuration with three sequential UINT8 input registers
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("input_register", input0, 0));
    cfg["channels"].push_back(create_channel_config("input_register", input1, 1));
    cfg["channels"].push_back(create_channel_config("input_register", input2, 2));

    ASSERT_NO_FATAL_FAILURE(this->run_until_writes("uint8_test", cfg, 1));

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 3);
    ASSERT_EQ(fr.length(), 1);
    // All three channels should have correct values, including the last one
    ASSERT_EQ(fr.at<uint8_t>(input0.key, 0), 100);
    ASSERT_EQ(fr.at<uint8_t>(input1.key, 0), 150);
    ASSERT_EQ(fr.at<uint8_t>(input2.key, 0), 200);
}

/// Regression test for buffer size calculation bug with UINT8 holding registers.
/// Similar to testMultipleUint8InputRegisters but tests holding registers instead.
TEST_F(ModbusReadTest, testMultipleUint8HoldingRegisters) {
    // Set up mock slave with multiple UINT8 holding register values
    testutil::SlaveConfig slave_cfg;
    slave_cfg.holding_registers[0] = static_cast<uint8_t>(50);
    slave_cfg.holding_registers[1] = static_cast<uint8_t>(75);
    slave_cfg.holding_registers[2] = static_cast<uint8_t>(125);
    slave_cfg.host = "127.0.0.1";

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    // Create three UINT8 channels for sequential holding registers
    auto holding0 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding_reg_0"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    auto holding1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding_reg_1"),
        x::telem::UINT8_T,
        index_channel.key
    ));
    auto holding2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding_reg_2"),
        x::telem::UINT8_T,
        index_channel.key
    ));

    // Create task configuration with three sequential UINT8 holding registers
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("holding_register", holding0, 0));
    cfg["channels"].push_back(create_channel_config("holding_register", holding1, 1));
    cfg["channels"].push_back(create_channel_config("holding_register", holding2, 2));

    ASSERT_NO_FATAL_FAILURE(this->run_until_writes("uint8_holding_test", cfg, 1));

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 3);
    ASSERT_EQ(fr.length(), 1);
    // All three channels should have correct values, including the last one
    ASSERT_EQ(fr.at<uint8_t>(holding0.key, 0), 50);
    ASSERT_EQ(fr.at<uint8_t>(holding1.key, 0), 75);
    ASSERT_EQ(
        fr.at<uint8_t>(holding2.key, 0),
        125
    ); // This would have been 0 before the fix
}

/// Test that auto_start=true causes the task to start automatically
TEST_F(ModbusReadTest, testAutoStartTrue) {
    // Set up mock slave
    testutil::SlaveConfig slave_cfg;
    slave_cfg.input_registers[0] = 42;
    slave_cfg.host = "127.0.0.1";

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    // Create data channel
    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("input_reg"),
        x::telem::UINT8_T,
        index_channel.key,
        false
    ));

    // Create task with auto_start=true
    x::json::json config{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"device", server.key.to_string()},
        {"auto_start", true}, // Enable auto-start
        {"channels",
         x::json::json::array(
             {{{"type", "input_register"},
               {"disabled", false},
               {"channel", data_channel.key},
               {"address", 0},
               {"data_type", "uint8"}}}
         )}
    };

    task = synnax::task::Task{
        .rack = rack.key,
        .name = "test_task",
        .type = "modbus_read",
        .config = config
    };

    // Configure task through factory
    auto factory = Factory();
    auto [configured_task, ok] = factory.configure_task(ctx, task, "", this->cancel);

    ASSERT_TRUE(ok);
    ASSERT_NE(configured_task, nullptr);
    x::defer::defer stop([&] { configured_task->stop(false); });

    // Task should have auto-started - check that a start status was sent
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    bool found_start = false;
    for (const auto &s: ctx->statuses) {
        if (s.details.running && s.variant == synnax::status::VARIANT_SUCCESS) {
            found_start = true;
            break;
        }
    }
    ASSERT_TRUE(found_start);
}

/// Test that auto_start=false does NOT start the task automatically
TEST_F(ModbusReadTest, testAutoStartFalse) {
    // Set up mock slave
    testutil::SlaveConfig slave_cfg;
    slave_cfg.input_registers[0] = 99;
    slave_cfg.host = "127.0.0.1";

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    // Create data channel
    auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("input_reg_2"),
        x::telem::UINT8_T,
        index_channel.key,
        false
    ));

    // Create task with auto_start=false
    x::json::json config{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"device", server.key.to_string()},
        {"auto_start", false}, // Disable auto-start
        {"channels",
         x::json::json::array(
             {{{"type", "input_register"},
               {"disabled", false},
               {"channel", data_channel.key},
               {"address", 0},
               {"data_type", "uint8"}}}
         )}
    };

    task = synnax::task::Task{
        .rack = rack.key,
        .name = "test_task_no_auto",
        .type = "modbus_read",
        .config = config
    };

    // Configure task through factory
    auto factory = Factory();
    auto [configured_task, ok] = factory
                                     .configure_task(ctx, task, "cmd1", this->cancel);

    ASSERT_TRUE(ok);
    ASSERT_NE(configured_task, nullptr);
    x::defer::defer stop([&] { configured_task->stop(false); });

    // Task should NOT have auto-started. A successful configure writes no status, and
    // an auto-start would have written its start status before returning.
    ASSERT_TRUE(ctx->statuses.empty());

    // Manually start the task
    synnax::task::Command start_cmd{.task = task.key, .type = "start"};
    configured_task->exec(start_cmd, this->cancel);

    // Now task should be running
    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    bool found_start = false;
    for (const auto &s: ctx->statuses) {
        if (s.details.running && s.variant == synnax::status::VARIANT_SUCCESS) {
            found_start = true;
            break;
        }
    }
    ASSERT_TRUE(found_start);
}

/// @brief it should hold each configured sample rate over time.
TEST_F(ModbusReadTest, testHoldsSampleRate) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.input_registers[0] = 42;
    slave_cfg.host = "127.0.0.1";
    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    const auto data_channel = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("rate_input"),
        x::telem::UINT16_T,
        index_channel.key,
        false
    ));

    for (const int rate_hz: {25, 50, 100}) {
        auto cfg = create_base_config();
        cfg["sample_rate"] = rate_hz;
        cfg["stream_rate"] = rate_hz;
        cfg["channels"].push_back(
            create_channel_config("input_register", data_channel, 0)
        );
        auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
        auto read_task = ASSERT_NIL_P(
            this->create_read_task("rate_test", cfg, factory)
        );

        read_task->start("start_cmd", this->cancel);
        x::defer::defer stop([&] { read_task->stop("stop_cmd", true); });
        ASSERT_EVENTUALLY_GE(factory->writes->size(), 1);
        std::this_thread::sleep_for(RATE_SPAN.chrono());
        read_task->stop("stop_cmd", true);

        expect_rate(
            pipeline::testutil::measured_group_rate(*factory->writes, 0),
            rate_hz
        );
    }
}

/// @brief it should reject a Synnax channel that two channels of the task read into.
TEST_F(ModbusReadTest, testDuplicateChannelRejected) {
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("dup"),
        x::telem::UINT8_T,
        true
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", ch, 0));
    cfg["channels"].push_back(create_channel_config("coil", ch, 1));
    auto p = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.1.channel");
    EXPECT_EQ(errors[0]["message"], "another channel in the task reads into it");
}

/// @brief it should reject a register data type the Driver cannot decode.
TEST_F(ModbusReadTest, testUnsupportedDataTypeRejected) {
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ts"),
        x::telem::FLOAT32_T,
        true
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("holding_register", ch, 0));
    cfg["channels"][0]["data_type"] = "timestamp";
    auto p = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.data_type");
    EXPECT_EQ(errors[0]["message"], "unsupported data type: timestamp");
}

/// @brief it should reject a string of no characters, a string read into a channel
/// that is not a string, a bit past 15, and a register value of the string data type.
TEST_F(ModbusReadTest, testStringAndBitRejected) {
    auto str = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("str"),
        x::telem::STRING_T,
        true
    ));
    auto value = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("value"),
        x::telem::STRING_T,
        true
    ));
    auto num = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("num"),
        x::telem::UINT16_T,
        true
    ));
    auto bit = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("bit"),
        x::telem::UINT8_T,
        true
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(
        {{"type", "input_register_string"},
         {"channel", str.key},
         {"address", 0},
         {"length", 0}}
    );
    cfg["channels"].push_back(
        {{"type", "input_register_string"},
         {"channel", num.key},
         {"address", 10},
         {"length", 4}}
    );
    cfg["channels"].push_back(
        {{"type", "holding_register_bit"},
         {"channel", bit.key},
         {"address", 0},
         {"bit", 16}}
    );
    cfg["channels"].push_back(
        {{"type", "holding_register"},
         {"channel", value.key},
         {"address", 20},
         {"data_type", "string"}}
    );
    auto p = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 4);
    EXPECT_EQ(errors[0]["path"], "channels.0.length");
    EXPECT_EQ(errors[0]["message"], "must be greater than or equal to 1");
    EXPECT_EQ(errors[1]["path"], "channels.2.bit");
    EXPECT_EQ(errors[1]["message"], "must be less than or equal to 15");
    EXPECT_EQ(errors[2]["path"], "channels.3.data_type");
    EXPECT_EQ(errors[2]["message"], "unsupported data type: string");
    EXPECT_EQ(errors[3]["path"], "channels.1.channel");
    EXPECT_EQ(errors[3]["message"], "a string must read into a string channel");
}

/// @brief it should read a string and the bits of a register into one frame.
TEST_F(ModbusReadTest, testStringAndBitRead) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.holding_registers[0] = static_cast<uint16_t>('O' << 8 | 'K');
    slave_cfg.holding_registers[1] = static_cast<uint16_t>(0b10);
    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    auto str = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("str"),
        x::telem::STRING_T,
        index_channel.key,
        false
    ));
    auto bit = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("bit"),
        x::telem::UINT8_T,
        index_channel.key,
        false
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(
        {{"type", "holding_register_string"},
         {"channel", str.key},
         {"address", 0},
         {"length", 2}}
    );
    cfg["channels"].push_back(
        {{"type", "holding_register_bit"},
         {"channel", bit.key},
         {"address", 1},
         {"bit", 1}}
    );
    ASSERT_NO_FATAL_FAILURE(this->run_until_writes("string_bit_test", cfg, 2));

    for (std::size_t i = 0; i < 2; i++) {
        const auto &fr = mock_factory->writes->at(i);
        ASSERT_EQ(fr.length(), 1);
        EXPECT_EQ(fr.at<uint8_t>(bit.key, 0), 1);
        EXPECT_EQ(std::get<std::string>(fr.at(str.key, 0)), "OK");
    }
}

/// @brief it should reject a register value wider than one request of the device.
TEST_F(ModbusReadTest, testValueWiderThanMaxRegistersRejected) {
    server = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            rack.key,
            device::ConnectionConfig{"127.0.0.1", 1502},
            {.max_read_registers = 1}
        )
    );
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("wide"),
        x::telem::FLOAT32_T,
        true
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("holding_register", ch, 0));
    cfg["channels"][0]["data_type"] = "float32";
    auto p = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.data_type");
    EXPECT_EQ(
        errors[0]["message"],
        "needs 2 registers, but the device reads at most 1 per request"
    );
}

/// @brief it should reject a string wider than one request of the device.
TEST_F(ModbusReadTest, testStringWiderThanMaxRegistersRejected) {
    server = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            rack.key,
            device::ConnectionConfig{"127.0.0.1", 1502},
            {.max_read_registers = 2}
        )
    );
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("wide_str"),
        x::telem::STRING_T,
        true
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(
        {{"type", "holding_register_string"},
         {"channel", ch.key},
         {"address", 0},
         {"length", 5}}
    );
    auto p = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.length");
    EXPECT_EQ(
        errors[0]["message"],
        "needs 3 registers, but the device reads at most 2 per request"
    );
}

/// @brief it should reject a Synnax channel that cannot hold a number.
TEST_F(ModbusReadTest, testStringChannelRejected) {
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("str"),
        x::telem::STRING_T,
        true
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", ch, 0));
    auto p = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.channel");
    EXPECT_EQ(errors[0]["message"], "must be a numeric channel, not a string channel");
}

/// @brief it should keep reading after the server drops the connection, without a
/// restart.
TEST_F(ModbusReadTest, testKeepsReadingAfterDroppedConnection) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    auto data_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("coil"),
        .data_type = x::telem::UINT8_T,
        .index = index_channel.key,
    };
    ASSERT_NIL(client->channels.create(data_ch));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", data_ch, 0));
    auto p = x::json::Parser(cfg);
    auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_NIL(p.error());
    task = synnax::task::Task{.rack = rack.key, .name = "drop", .type = "modbus_read"};

    auto read_task = common::ReadTask(
        task,
        ctx,
        x::breaker::Config{
            .name = task.name,
            .base_interval = 10 * x::telem::MILLISECOND,
            .max_retries = x::breaker::RETRY_INFINITELY,
        },
        std::make_unique<ReadTaskSource>(
            std::make_shared<device::Manager>(),
            std::move(*task_cfg)
        ),
        mock_factory
    );
    read_task.start("start_cmd", this->cancel);
    x::defer::defer stop([&] { read_task.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 2);
    slave.drop_connections();
    const auto after_drop = mock_factory->writes->size();
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), after_drop + 5);
    read_task.stop("stop_cmd", true);
    for (const auto &status: ctx->statuses)
        EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR) << status.message;
}

/// @brief it should return no samples with a failed read, so the pipeline writes no
/// partial frame before it backs off.
TEST_F(ModbusReadTest, testClearsFrameOnReadError) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    auto data_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("coil"),
        .data_type = x::telem::UINT8_T,
        .index = index_channel.key,
    };
    ASSERT_NIL(client->channels.create(data_ch));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", data_ch, 0));
    auto p = x::json::Parser(cfg);
    auto task_cfg = std::make_unique<ReadTaskConfig>(client, p);
    ASSERT_NIL(p.error());
    ReadTaskSource source(std::make_shared<device::Manager>(), std::move(*task_cfg));
    x::breaker::Breaker breaker(x::breaker::default_config("read"));
    breaker.start();
    x::defer::defer stop_breaker([&breaker] { breaker.stop(); });
    ASSERT_NIL(source.start("start_cmd", breaker));
    slave.stop();
    x::telem::Frame fr(0);
    ASSERT_TRUE(static_cast<bool>(source.read(breaker, fr).error));
    EXPECT_TRUE(fr.empty());
    ASSERT_NIL(source.stop());
}
/// @brief returns two data channels, each on its own index, for one task to read.
std::pair<synnax::channel::Channel, synnax::channel::Channel>
create_two_indexed(synnax::Synnax &client) {
    std::vector<synnax::channel::Channel> data;
    for (const auto &name: {"coil_a", "coil_b"}) {
        auto idx = ASSERT_NIL_P(client.channels.create(
            make_unique_channel_name(std::string(name) + "_time"),
            x::telem::TIMESTAMP_T,
            0,
            true
        ));
        data.push_back(ASSERT_NIL_P(client.channels.create(
            make_unique_channel_name(name),
            x::telem::UINT8_T,
            idx.key
        )));
    }
    return {data[0], data[1]};
}

/// @brief it should put every stored channel in one time group, with both index
/// channels in the keys and in no group, when the channels sit on two index
/// channels, and keep a virtual channel out of the group.
TEST_F(ModbusReadTest, testWriterTimesStoredChannelsAsOneGroup) {
    const auto [a, b] = create_two_indexed(*client);
    const auto v = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil_virtual"),
        x::telem::UINT8_T,
        true
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", a, 0));
    cfg["channels"].push_back(create_channel_config("coil", b, 1));
    cfg["channels"].push_back(create_channel_config("coil", v, 2));
    auto p = x::json::Parser(cfg);
    const ReadTaskConfig task_cfg(client, p);
    ASSERT_NIL(p.error());
    const auto writer_cfg = task_cfg.writer_config();
    EXPECT_THAT(
        writer_cfg.channels,
        ::testing::UnorderedElementsAre(a.key, b.key, v.key, a.index, b.index)
    );
    ASSERT_EQ(writer_cfg.time_groups.size(), 1);
    EXPECT_THAT(
        writer_cfg.time_groups[0],
        ::testing::UnorderedElementsAre(a.key, b.key)
    );
}

/// @brief it should write one time for the group in each frame, and no index series.
TEST_F(ModbusReadTest, testReadWritesOneGroupTimePerFrame) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    slave_cfg.coils[1] = 0;
    slave_cfg.host = "127.0.0.1";
    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    const auto [a, b] = create_two_indexed(*client);
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", a, 0));
    cfg["channels"].push_back(create_channel_config("coil", b, 1));
    ASSERT_NO_FATAL_FAILURE(this->run_until_writes("group_test", cfg, 2));

    for (const auto &fr: mock_factory->writes->snapshot()) {
        ASSERT_EQ(fr.size(), 2);
        ASSERT_NE(fr.times, nullptr);
        ASSERT_EQ(fr.times->size(), 1);
        EXPECT_EQ(fr.times->at(0).group, 0);
        EXPECT_EQ(fr.times->at(0).series.size(), fr.length());
    }
}

/// @brief it should declare no time group and write no time when every channel of
/// the task is virtual.
TEST_F(ModbusReadTest, testVirtualOnlyTaskDeclaresNoGroup) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    slave_cfg.coils[1] = 0;
    slave_cfg.host = "127.0.0.1";
    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    const auto v = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil_virtual"),
        x::telem::UINT8_T,
        true
    ));
    auto cfg = create_base_config();
    cfg["channels"].push_back(create_channel_config("coil", v, 0));
    auto p = x::json::Parser(cfg);
    const ReadTaskConfig task_cfg(client, p);
    ASSERT_NIL(p.error());
    EXPECT_THAT(task_cfg.writer_config().channels, ::testing::ElementsAre(v.key));
    EXPECT_TRUE(task_cfg.writer_config().time_groups.empty());

    ASSERT_NO_FATAL_FAILURE(this->run_until_writes("virtual_test", cfg, 1));
    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 1);
    EXPECT_TRUE(fr.times == nullptr || fr.times->empty());
}

/// @returns the stamps that the Core stores for index in bounds, in time order.
std::vector<x::telem::Timestamp> stored_stamps(
    synnax::Synnax &client,
    const synnax::channel::Key index,
    const x::telem::TimeRange &bounds
) {
    std::vector<x::telem::Timestamp> stamps;
    auto iter = ASSERT_NIL_P(
        client.telem.open_iterator({.channels = {index}, .bounds = bounds})
    );
    auto ok = ASSERT_NIL_P(iter.seek_ge(bounds.start));
    while (ok) {
        ok = ASSERT_NIL_P(iter.next());
        for (size_t i = 0; i < iter.value.size(); i++) {
            if (iter.value.channels->at(i) != index) continue;
            const auto &series = iter.value.series->at(i);
            for (size_t j = 0; j < series.size(); j++)
                stamps.push_back(series.at<x::telem::Timestamp>(static_cast<int>(j)));
        }
    }
    EXPECT_NIL(iter.close());
    return stamps;
}

/// @brief it should store the same stamps in both index channels of a task whose
/// channels sit on two indexes, written as one time group on a live Core.
TEST_F(ModbusReadTest, testCoreStoresTheGroupTimeInEachIndex) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 1;
    slave_cfg.coils[1] = 0;
    slave_cfg.host = "127.0.0.1";
    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    const auto [a, b] = create_two_indexed(*client);
    auto cfg = create_base_config();
    cfg["data_saving_disabled"] = false;
    cfg["sample_rate"] = 50;
    cfg["stream_rate"] = 25;
    cfg["channels"].push_back(create_channel_config("coil", a, 0));
    cfg["channels"].push_back(create_channel_config("coil", b, 1));
    const auto writers = std::make_shared<pipeline::testutil::CoreWriterFactory>(
        client
    );
    const auto start = x::telem::Timestamp::now();
    auto p = x::json::Parser(cfg);
    ReadTaskConfig task_cfg(client, p);
    ASSERT_NIL(p.error());
    task = synnax::task::Task{
        .rack = rack.key,
        .name = "core_group",
        .type = "modbus_read"
    };
    common::ReadTask read_task(
        task,
        ctx,
        x::breaker::default_config(task.name),
        std::make_unique<ReadTaskSource>(
            std::make_shared<device::Manager>(),
            std::move(task_cfg)
        ),
        writers
    );
    read_task.start("start_cmd", this->cancel);
    x::defer::defer stop([&] { read_task.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(writers->writers_open.load(std::memory_order_acquire), 1);
    const auto bounds = x::telem::TimeRange(
        start,
        x::telem::Timestamp::now() + x::telem::SECOND * 5
    );
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        stored_stamps(*client, a.index, bounds).size(),
        10,
        std::chrono::seconds(10),
        std::chrono::milliseconds(100)
    );
    read_task.stop("stop_cmd", true);
    for (const auto &status: ctx->snapshot())
        EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR) << status.description;

    const auto a_stamps = stored_stamps(*client, a.index, bounds);
    const auto b_stamps = stored_stamps(*client, b.index, bounds);
    ASSERT_GE(a_stamps.size(), 10);
    EXPECT_EQ(a_stamps, b_stamps);
}
}
