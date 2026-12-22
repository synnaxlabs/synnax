// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <bit>
#include <cstdint>
#include <set>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/modbus/modbus.h"
#include "driver/modbus/testutil/server.h"
#include "driver/modbus/testutil/slave.h"
#include "driver/modbus/write_task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::modbus {
class ModbusWriteTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to each start.
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client;
    synnax::task::Task task;
    std::unique_ptr<WriteTaskConfig> cfg;
    std::shared_ptr<task::MockContext> ctx;
    std::shared_ptr<pipeline::testutil::StreamerFactory> mock_streamer_factory;
    std::shared_ptr<device::Manager> devs;
    synnax::modbus::server::Server dev;
    synnax::channel::Channel coil_ch;
    synnax::channel::Channel reg_ch;

    void setup_task_config() {
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->devs = std::make_shared<device::Manager>();
        this->ctx = std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        if (this->coil_ch.name.empty())
            this->coil_ch.name = make_unique_channel_name("coil");
        if (this->coil_ch.data_type.name().empty())
            this->coil_ch.data_type = x::telem::UINT8_T;
        this->coil_ch.is_virtual = true;
        ASSERT_NIL(client->channels.create(this->coil_ch));
        if (this->reg_ch.name.empty())
            this->reg_ch.name = make_unique_channel_name("register");
        if (this->reg_ch.data_type.name().empty())
            this->reg_ch.data_type = x::telem::UINT16_T;
        this->reg_ch.is_virtual = true;
        ASSERT_NIL(client->channels.create(this->reg_ch));
        auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));
        this->dev = ASSERT_NIL_P(
            testutil::create_server(
                *client,
                rack.key,
                device::ConnectionConfig{"127.0.0.1", 1502}
            )
        );

        task = synnax::task::Task{
            .rack = rack.key,
            .name = "modbus_write_test",
            .type = "modbus_write",
        };
    }

    /// @brief points dev at the slave on port.
    void serve(const std::uint16_t port) {
        this->dev = ASSERT_NIL_P(
            testutil::create_server(
                *client,
                task.rack.value(),
                device::ConnectionConfig{"127.0.0.1", port}
            )
        );
    }

    /// @brief parses task_cfg as the config of the write task.
    void parse_config(const x::json::json &task_cfg) {
        auto p = x::json::Parser(task_cfg);
        this->cfg = std::make_unique<WriteTaskConfig>(this->client, p);
        ASSERT_NIL(p.error());
    }

    /// @brief streams fr to the write task as its one command frame.
    void stream(x::telem::Frame fr) {
        const std::vector<synnax::channel::Key> keys(
            fr.channels->begin(),
            fr.channels->end()
        );
        const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
        reads->push_back(std::move(fr));
        this->mock_streamer_factory = pipeline::testutil::simple_streamer_factory(
            keys,
            reads
        );
    }

    /// @brief waits for the write task to open its command streamer.
    void wait_for_streamer() const {
        ASSERT_EVENTUALLY_GE(
            this->mock_streamer_factory->streamer_opens.load(std::memory_order_acquire),
            1
        );
    }

    /// @brief parses a config that writes coil_ch to coil 0 and reg_ch to holding
    /// register 1.
    void parse_coil_and_register() {
        x::json::json task_cfg{
            {"device", this->dev.key.to_string()},
            {"channels",
             x::json::json::array(
                 {{{"type", "coil"},
                   {"address", 0},
                   {"disabled", false},
                   {"channel", this->coil_ch.key}},
                  {{"type", "holding_register"},
                   {"address", 1},
                   {"disabled", false},
                   {"channel", this->reg_ch.key},
                   {"data_type", "uint16"}}}
             )}
        };
        ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    }

    /// @brief creates a write task of the parsed config that streams its commands from
    /// the mock streamer factory.
    std::unique_ptr<common::WriteTask> create_write_task() {
        return std::make_unique<common::WriteTask>(
            this->task,
            this->ctx,
            x::breaker::default_config(this->task.name),
            std::make_unique<WriteTaskSink>(this->devs, std::move(*this->cfg)),
            nullptr,
            this->mock_streamer_factory
        );
    }
};

/// @brief it should take the device's order for a register with no override and
/// let an override win.
TEST(ModbusChannels, OutputRegisterResolvesDeviceOrder) {
    auto inherit = x::json::Parser(
        x::json::json{{"type", "holding_register"}, {"data_type", "float32"}}
    );
    const auto inherit_cfg = ::synnax::modbus::HoldingRegisterWriteChannel::parse(
        inherit
    );
    ASSERT_NIL(inherit.error());
    const device::ConnectionConfig conn("h", 1, true, true);
    const channel::OutputHoldingRegister inherited(inherit_cfg, conn);
    EXPECT_TRUE(inherited.bytes_swapped);
    EXPECT_TRUE(inherited.words_swapped);

    auto override = x::json::Parser(
        x::json::json{
            {"type", "holding_register"},
            {"data_type", "float32"},
            {"bytes_swapped", false}
        }
    );
    const auto override_cfg = ::synnax::modbus::HoldingRegisterWriteChannel::parse(
        override
    );
    ASSERT_NIL(override.error());
    const channel::OutputHoldingRegister overridden(override_cfg, conn);
    EXPECT_FALSE(overridden.bytes_swapped);
    EXPECT_TRUE(overridden.words_swapped);
}

/// @brief it should write coil and register values to Modbus device.
TEST_F(ModbusWriteTest, testBasicWrite) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    ASSERT_NO_FATAL_FAILURE(this->parse_coil_and_register());
    x::telem::Frame fr(2);
    fr.emplace(coil_ch.key, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(reg_ch.key, x::telem::Series(static_cast<uint16_t>(12345)));
    this->stream(std::move(fr));

    auto wt = this->create_write_task();

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_NO_FATAL_FAILURE(this->wait_for_streamer());
    ASSERT_EVENTUALLY_EQ(slave.get_coil(0), 1);
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(1), 12345);
}

/// @brief it should write multiple data types to holding registers.
TEST_F(ModbusWriteTest, testMultipleDataTypes) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    auto int16_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("int16"),
        x::telem::INT16_T,
        true
    ));
    auto uint32_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("uint32"),
        x::telem::UINT32_T,
        true
    ));
    auto int32_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("int32"),
        x::telem::INT32_T,
        true
    ));
    auto float32_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("float32"),
        x::telem::FLOAT32_T,
        true
    ));
    auto float64_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("float64"),
        x::telem::FLOAT64_T,
        true
    ));

    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register"},
               {"address", 0},
               {"disabled", false},
               {"channel", int16_ch.key},
               {"data_type", "int16"}},
              {{"type", "holding_register"},
               {"address", 1},
               {"disabled", false},
               {"channel", uint32_ch.key},
               {"data_type", "uint32"}},
              {{"type", "holding_register"},
               {"address", 3},
               {"disabled", false},
               {"channel", int32_ch.key},
               {"data_type", "int32"}},
              {{"type", "holding_register"},
               {"address", 5},
               {"disabled", false},
               {"channel", float32_ch.key},
               {"data_type", "float32"}},
              {{"type", "holding_register"},
               {"address", 7},
               {"disabled", false},
               {"channel", float64_ch.key},
               {"data_type", "float64"}}}
         )}
    };

    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    const auto outs = cfg->outputs();
    ASSERT_EQ(outs.size(), 5);
    const auto uint32_out = std::ranges::find_if(outs, [&](const auto &o) {
        return o.command == uint32_ch.key;
    });
    ASSERT_NE(uint32_out, outs.end());
    EXPECT_EQ(uint32_out->data_type, x::telem::UINT32_T);
    EXPECT_EQ(uint32_out->name, uint32_ch.name);

    x::telem::Frame fr(5);
    fr.emplace(int16_ch.key, x::telem::Series(static_cast<int16_t>(-1234)));
    fr.emplace(uint32_ch.key, x::telem::Series(static_cast<uint32_t>(0xDEADBEEF)));
    fr.emplace(int32_ch.key, x::telem::Series(static_cast<int32_t>(-2147483648)));
    fr.emplace(float32_ch.key, x::telem::Series(3.14159f));
    fr.emplace(float64_ch.key, x::telem::Series(2.71828));
    this->stream(std::move(fr));

    auto wt = this->create_write_task();

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_NO_FATAL_FAILURE(this->wait_for_streamer());
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(0), static_cast<uint16_t>(-1234));
    uint32_t uint32_val = (static_cast<uint32_t>(slave.get_holding_register(2)) << 16) |
                          slave.get_holding_register(1);
    ASSERT_EVENTUALLY_EQ(uint32_val, 0xDEADBEEF);
}

/// @brief it should return validation errors for invalid configurations.
TEST_F(ModbusWriteTest, testInvalidWriteConfiguration) {
    this->setup_task_config();

    x::json::json task_cfg{
        {"device", "non_existent_device"},
        {"channels",
         x::json::json::array(
             {{{"type", "coil"},
               {"address", 0},
               {"disabled", false},
               {"channel", coil_ch.key}}}
         )}
    };

    auto p1 = x::json::Parser(task_cfg);
    cfg = std::make_unique<WriteTaskConfig>(client, p1);
    ASSERT_OCCURRED_AS(p1.error(), x::errors::VALIDATION);

    task_cfg["device"] = this->dev.key.to_string();
    task_cfg["channels"][0]["type"] = "invalid_type";
    auto p2 = x::json::Parser(task_cfg);
    cfg = std::make_unique<WriteTaskConfig>(client, p2);
    ASSERT_OCCURRED_AS(p2.error(), x::errors::VALIDATION);

    task_cfg["channels"][0]["type"] = "coil";
    task_cfg["channels"][0].erase("channel");
    auto p3 = x::json::Parser(task_cfg);
    cfg = std::make_unique<WriteTaskConfig>(client, p3);
    ASSERT_OCCURRED_AS(p3.error(), x::errors::VALIDATION);

    task_cfg["channels"][0]["channel"] = reg_ch.key;
    task_cfg["channels"][0]["type"] = "holding_register";
    task_cfg["channels"][0]["data_type"] = "uint16";
    task_cfg["channels"][0]["address"] = "not_an_address";
    auto p4 = x::json::Parser(task_cfg);
    cfg = std::make_unique<WriteTaskConfig>(client, p4);
    ASSERT_OCCURRED_AS(p4.error(), x::errors::VALIDATION);
}

/// @brief it should parse the device key and the start fields of a stored config.
TEST_F(ModbusWriteTest, testParsesDeviceAndStartFields) {
    this->setup_task_config();
    const x::json::json task_cfg{
        {"auto_start", true},
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "coil"},
               {"address", 0},
               {"disabled", false},
               {"channel", this->coil_ch.key}}}
         )}
    };
    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    EXPECT_EQ(cfg->device_key, this->dev.key.to_string());
    EXPECT_TRUE(cfg->auto_start);
}

/// @brief it should reject a config with no device or an empty device.
TEST_F(ModbusWriteTest, testRequiresDevice) {
    this->setup_task_config();
    x::json::json task_cfg{
        {"channels",
         x::json::json::array(
             {{{"type", "coil"},
               {"address", 0},
               {"disabled", false},
               {"channel", this->coil_ch.key}}}
         )}
    };
    auto missing = x::json::Parser(task_cfg);
    cfg = std::make_unique<WriteTaskConfig>(client, missing);
    ASSERT_OCCURRED_AS(missing.error(), x::errors::VALIDATION);
    EXPECT_TRUE(missing.field_has_err("device"));

    task_cfg["device"] = "";
    auto empty = x::json::Parser(task_cfg);
    cfg = std::make_unique<WriteTaskConfig>(client, empty);
    ASSERT_OCCURRED_AS(empty.error(), x::errors::VALIDATION);
    EXPECT_TRUE(empty.field_has_err("device"));
}

/// @brief it should configure when a disabled channel has no Synnax channel bound
/// to it.
TEST_F(ModbusWriteTest, testUnboundDisabledChannel) {
    this->setup_task_config();

    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "coil"},
               {"address", 0},
               {"disabled", false},
               {"channel", coil_ch.key}},
              {{"type", "coil"}, {"address", 1}, {"disabled", true}}}
         )}
    };

    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    EXPECT_EQ(cfg->outputs().size(), 1);
    EXPECT_EQ(cfg->outputs()[0].data_type, x::telem::BOOLEAN_T);
}

/// @brief it should handle concurrent writes to multiple channels.
TEST_F(ModbusWriteTest, testConcurrentWrites) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    auto coil1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil1"),
        x::telem::UINT8_T,
        true
    ));
    auto coil2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil2"),
        x::telem::UINT8_T,
        true
    ));
    auto reg1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("reg1"),
        x::telem::UINT16_T,
        true
    ));
    auto reg2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("reg2"),
        x::telem::UINT16_T,
        true
    ));

    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "coil"},
               {"address", 0},
               {"disabled", false},
               {"channel", coil1.key}},
              {{"type", "coil"},
               {"address", 1},
               {"disabled", false},
               {"channel", coil2.key}},
              {{"type", "holding_register"},
               {"address", 0},
               {"disabled", false},
               {"channel", reg1.key},
               {"data_type", "uint16"}},
              {{"type", "holding_register"},
               {"address", 1},
               {"disabled", false},
               {"channel", reg2.key},
               {"data_type", "uint16"}}}
         )}
    };

    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));

    x::telem::Frame fr(4);
    fr.emplace(coil1.key, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(coil2.key, x::telem::Series(static_cast<uint8_t>(0)));
    fr.emplace(reg1.key, x::telem::Series(static_cast<uint16_t>(1000)));
    fr.emplace(reg2.key, x::telem::Series(static_cast<uint16_t>(2000)));
    this->stream(std::move(fr));

    auto wt = this->create_write_task();

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_NO_FATAL_FAILURE(this->wait_for_streamer());
    ASSERT_EVENTUALLY_EQ(slave.get_coil(0), 1);
    ASSERT_EVENTUALLY_EQ(slave.get_coil(1), 0);
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(0), 1000);
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(1), 2000);
}

/// @brief it should verify written values match expected values.
TEST_F(ModbusWriteTest, testWriteVerification) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;
    slave_cfg.coils[0] = 0;
    slave_cfg.holding_registers[0] = 0;
    slave_cfg.holding_registers[1] = 0;

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    ASSERT_NO_FATAL_FAILURE(this->parse_coil_and_register());

    x::telem::Frame fr(2);
    fr.emplace(coil_ch.key, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(reg_ch.key, x::telem::Series(static_cast<uint16_t>(42)));
    this->stream(std::move(fr));

    auto wt = this->create_write_task();

    ASSERT_EQ(slave.get_coil(0), 0);
    ASSERT_EQ(slave.get_holding_register(1), 0);

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_NO_FATAL_FAILURE(this->wait_for_streamer());

    ASSERT_EVENTUALLY_EQ(slave.get_coil(0), 1);
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(1), 42);

    ASSERT_EVENTUALLY_GE(ctx->statuses.size(), 1);
    const auto first_state = ctx->statuses[0];
    EXPECT_EQ(first_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(first_state.details.cmd, "start_cmd");
    EXPECT_EQ(first_state.variant, synnax::status::VARIANT_SUCCESS);

    wt->stop("stop_cmd", true);

    ASSERT_EQ(ctx->statuses.size(), 2);
    const auto second_state = ctx->statuses[1];
    EXPECT_EQ(second_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(second_state.details.cmd, "stop_cmd");
    EXPECT_EQ(second_state.variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief when a frame contains multiple samples for a channel, only the last
/// sample should be written to hardware.
TEST_F(ModbusWriteTest, testLastWriteWins) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    ASSERT_NO_FATAL_FAILURE(this->parse_coil_and_register());

    x::telem::Frame fr(2);
    fr.emplace(coil_ch.key, x::telem::Series(std::vector<uint8_t>{0, 0, 1}));
    fr.emplace(reg_ch.key, x::telem::Series(std::vector<uint16_t>{100, 200, 300}));
    this->stream(std::move(fr));

    auto wt = this->create_write_task();

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_NO_FATAL_FAILURE(this->wait_for_streamer());
    ASSERT_EVENTUALLY_EQ(slave.get_coil(0), 1);
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(1), 300);
}

/// @brief it should write each of several sequential UINT8 holding registers,
/// including the last. The buffer size rounds density / 2 up.
TEST_F(ModbusWriteTest, testMultipleUint8HoldingRegisters) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;

    auto slave = testutil::Slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    // Create three UINT8 channels for sequential holding registers
    auto holding0 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding0"),
        x::telem::UINT8_T,
        true
    ));
    auto holding1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding1"),
        x::telem::UINT8_T,
        true
    ));
    auto holding2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("holding2"),
        x::telem::UINT8_T,
        true
    ));

    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register"},
               {"address", 0},
               {"disabled", false},
               {"channel", holding0.key},
               {"data_type", "uint8"}},
              {{"type", "holding_register"},
               {"address", 1},
               {"disabled", false},
               {"channel", holding1.key},
               {"data_type", "uint8"}},
              {{"type", "holding_register"},
               {"address", 2},
               {"disabled", false},
               {"channel", holding2.key},
               {"data_type", "uint8"}}}
         )}
    };

    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));

    x::telem::Frame fr(3);
    fr.emplace(holding0.key, x::telem::Series(static_cast<uint8_t>(50)));
    fr.emplace(holding1.key, x::telem::Series(static_cast<uint8_t>(100)));
    fr.emplace(holding2.key, x::telem::Series(static_cast<uint8_t>(150)));
    this->stream(std::move(fr));

    auto wt = this->create_write_task();

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_NO_FATAL_FAILURE(this->wait_for_streamer());
    // All three registers should be written correctly, including the last one
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(0), 50);
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(1), 100);
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(2), 150);
}

/// @brief it should retry a command on a new connection after the server drops the old
/// one.
TEST_F(ModbusWriteTest, testRetriesAfterDroppedConnection) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "coil"}, {"address", 0}, {"channel", coil_ch.key}}}
         )}
    };
    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    WriteTaskSink sink(devs, std::move(*cfg));
    ASSERT_NIL(sink.start("start_cmd", this->cancel));

    x::telem::Frame on(1);
    on.emplace(coil_ch.key, x::telem::Series(static_cast<uint8_t>(1)));
    ASSERT_NIL(sink.write(on));
    EXPECT_EQ(slave.get_coil(0), 1);

    slave.drop_connections();
    x::telem::Frame off(1);
    off.emplace(coil_ch.key, x::telem::Series(static_cast<uint8_t>(0)));
    ASSERT_NIL(sink.write(off));
    EXPECT_EQ(slave.get_coil(0), 0);
    ASSERT_NIL(sink.stop());
}

/// @brief it should warn about a command that the unit refuses and write the others at
/// once, so that a failed output never holds them back.
TEST_F(ModbusWriteTest, testRefusedCommandKeepsOthers) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;
    slave_cfg.port = 1502;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    ASSERT_NO_FATAL_FAILURE(this->parse_coil_and_register());
    this->cfg->props.connection.retries = 0;
    WriteTaskSink sink(devs, std::move(*cfg));
    ASSERT_NIL(sink.start("start_cmd", this->cancel));

    slave.answer_next(
        MODBUS_TCP_SLAVE,
        {MODBUS_TCP_SLAVE,
         MODBUS_FC_WRITE_MULTIPLE_COILS | 0x80,
         MODBUS_EXCEPTION_SLAVE_OR_SERVER_FAILURE}
    );
    x::telem::Frame fr(2);
    fr.emplace(coil_ch.key, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(reg_ch.key, x::telem::Series(static_cast<uint16_t>(7)));
    ASSERT_NIL(sink.write(fr));
    const auto warning = sink.take_warning();
    EXPECT_EQ(warning.message, "Failed to write commands");
    EXPECT_EQ(
        warning.description,
        coil_ch.name +
            " (coils 0): Slave device or server failure. Check the device, then send "
            "the command again."
    );
    EXPECT_EQ(sink.take_refused(), std::set<synnax::channel::Key>{coil_ch.key});
    EXPECT_EQ(slave.get_holding_register(1), 7);
    ASSERT_NIL(sink.stop());
}

/// @brief it should reject two holding registers whose addresses overlap.
TEST_F(ModbusWriteTest, testOverlappingRegistersRejected) {
    this->setup_task_config();
    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register"},
               {"address", 0},
               {"channel", reg_ch.key},
               {"data_type", "float32"}},
              {{"type", "holding_register"},
               {"address", 1},
               {"channel", coil_ch.key},
               {"data_type", "uint16"}}}
         )}
    };
    auto p = x::json::Parser(task_cfg);
    WriteTaskConfig write_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.1.address");
    EXPECT_EQ(errors[0]["message"], "overlaps the holding register at address 0");
}

/// @brief it should reject a holding register value wider than one write of the
/// device.
TEST_F(ModbusWriteTest, testValueWiderThanMaxWriteRegistersRejected) {
    this->setup_task_config();
    const auto server = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            task.rack.value(),
            device::ConnectionConfig{"127.0.0.1", 1502},
            {.max_write_registers = 1}
        )
    );
    x::json::json task_cfg{
        {"device", server.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register"},
               {"address", 0},
               {"channel", reg_ch.key},
               {"data_type", "float32"}}}
         )}
    };
    auto p = x::json::Parser(task_cfg);
    WriteTaskConfig write_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.data_type");
    EXPECT_EQ(
        errors[0]["message"],
        "needs 2 registers, but the device writes at most 1 per request"
    );
}

/// @brief it should split coil and register writes at the write limits of the server.
TEST_F(ModbusWriteTest, testSplitsWritesAtServerLimits) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    const auto server = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            task.rack.value(),
            device::ConnectionConfig{"127.0.0.1", slave.port()},
            {.max_write_registers = 1, .max_write_bits = 1}
        )
    );
    auto coil2_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("coil"),
        x::telem::UINT8_T,
        true
    ));
    auto reg2_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("register"),
        x::telem::UINT16_T,
        true
    ));
    x::json::json task_cfg{
        {"device", server.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "coil"}, {"address", 0}, {"channel", coil_ch.key}},
              {{"type", "coil"}, {"address", 1}, {"channel", coil2_ch.key}},
              {{"type", "holding_register"},
               {"address", 0},
               {"channel", reg_ch.key},
               {"data_type", "uint16"}},
              {{"type", "holding_register"},
               {"address", 1},
               {"channel", reg2_ch.key},
               {"data_type", "uint16"}}}
         )}
    };
    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    WriteTaskSink sink(devs, std::move(*cfg));
    ASSERT_NIL(sink.start("start_cmd", this->cancel));

    x::telem::Frame fr(4);
    fr.emplace(coil_ch.key, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(coil2_ch.key, x::telem::Series(static_cast<uint8_t>(1)));
    fr.emplace(reg_ch.key, x::telem::Series(static_cast<uint16_t>(10)));
    fr.emplace(reg2_ch.key, x::telem::Series(static_cast<uint16_t>(20)));
    ASSERT_NIL(sink.write(fr));
    EXPECT_EQ(slave.get_coil(1), 1);
    EXPECT_EQ(slave.get_holding_register(1), 20);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_COILS), 2);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_REGISTERS), 2);
    ASSERT_NIL(sink.stop());
}

/// @brief it should accept a holding register value wider than max_write_registers
/// when the server writes each register with its own request.
TEST_F(ModbusWriteTest, testSingleWritesAcceptValueWiderThanMaxWriteRegisters) {
    this->reg_ch.data_type = x::telem::FLOAT32_T;
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    const auto server = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            task.rack.value(),
            device::ConnectionConfig{"127.0.0.1", slave.port()},
            {.max_write_registers = 1,
             .write_function = synnax::modbus::server::WRITE_FUNCTION_SINGLE}
        )
    );
    x::json::json task_cfg{
        {"device", server.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register"},
               {"address", 0},
               {"channel", reg_ch.key},
               {"data_type", "float32"}}}
         )}
    };
    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    WriteTaskSink sink(devs, std::move(*cfg));
    ASSERT_NIL(sink.start("start_cmd", this->cancel));

    x::telem::Frame fr(1);
    fr.emplace(reg_ch.key, x::telem::Series(3.5f));
    ASSERT_NIL(sink.write(fr));
    const uint32_t bits = (static_cast<uint32_t>(slave.get_holding_register(1)) << 16) |
                          slave.get_holding_register(0);
    EXPECT_EQ(std::bit_cast<float>(bits), 3.5f);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_SINGLE_REGISTER), 2);
    EXPECT_EQ(slave.requests(MODBUS_FC_WRITE_MULTIPLE_REGISTERS), 0);
    ASSERT_NIL(sink.stop());
}

/// @brief it should reject a holding register data type the Driver cannot encode.
TEST_F(ModbusWriteTest, testUnsupportedDataTypeRejected) {
    this->setup_task_config();
    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register"},
               {"address", 0},
               {"channel", reg_ch.key},
               {"data_type", "string"}}}
         )}
    };
    auto p = x::json::Parser(task_cfg);
    WriteTaskConfig write_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.0.data_type");
    EXPECT_EQ(errors[0]["message"], "unsupported data type: string");
}

/// @brief it should accept two bits of one register, and reject a bit inside a register
/// value, a second channel on the same bit, and a bit past 15.
TEST_F(ModbusWriteTest, testRegisterBitOverlaps) {
    this->setup_task_config();
    auto third = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("bit"),
        x::telem::UINT8_T,
        true
    ));
    const auto bit =
        [](const synnax::channel::Key key, const int address, const int b) {
            return x::json::json{
                {"type", "holding_register_bit"},
                {"address", address},
                {"channel", key},
                {"bit", b}
            };
        };
    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register"},
               {"address", 0},
               {"channel", reg_ch.key},
               {"data_type", "float32"}},
              bit(coil_ch.key, 2, 1),
              bit(third.key, 2, 2),
              bit(third.key, 1, 0),
              bit(third.key, 2, 1),
              bit(third.key, 3, 16)}
         )}
    };
    auto p = x::json::Parser(task_cfg);
    WriteTaskConfig write_cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 3);
    EXPECT_EQ(errors[0]["path"], "channels.3.address");
    EXPECT_EQ(errors[0]["message"], "overlaps the holding register at address 0");
    EXPECT_EQ(errors[1]["path"], "channels.4.bit");
    EXPECT_EQ(errors[1]["message"], "another channel writes this bit of the register");
    EXPECT_EQ(errors[2]["path"], "channels.5.bit");
    EXPECT_EQ(errors[2]["message"], "must be less than or equal to 15");
}

/// @brief it should set one bit of a holding register and keep its other bits.
TEST_F(ModbusWriteTest, testRegisterBitWrite) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;
    slave_cfg.holding_registers[4] = static_cast<uint16_t>(0xFF00);
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register_bit"},
               {"address", 4},
               {"channel", coil_ch.key},
               {"bit", 3}}}
         )}
    };
    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    WriteTaskSink sink(devs, std::move(*cfg));
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    x::telem::Frame on(1);
    on.emplace(coil_ch.key, x::telem::Series(static_cast<uint8_t>(1)));
    ASSERT_NIL(sink.write(on));
    EXPECT_EQ(slave.get_holding_register(4), 0xFF08);
    ASSERT_NIL(sink.stop());
}

/// @brief it should write the command of a channel that a coil, a holding register, and
/// a register bit share to each of them, as the data type of each.
TEST_F(ModbusWriteTest, testSharedCommandChannel) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "coil"}, {"address", 0}, {"channel", reg_ch.key}},
              {{"type", "holding_register"},
               {"address", 1},
               {"channel", reg_ch.key},
               {"data_type", "uint16"}},
              {{"type", "holding_register_bit"},
               {"address", 4},
               {"channel", reg_ch.key},
               {"bit", 3}}}
         )}
    };
    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    this->stream(
        x::telem::Frame(reg_ch.key, x::telem::Series(static_cast<uint16_t>(1500)))
    );

    auto wt = this->create_write_task();
    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(4), 0x0008);
    EXPECT_EQ(slave.get_holding_register(1), 1500);
    EXPECT_EQ(slave.get_coil(0), 1);
}

/// @brief it should give each holding register that shares a command channel the
/// command as its own data type.
TEST_F(ModbusWriteTest, testSharedCommandChannelRegisterTypes) {
    this->setup_task_config();
    testutil::SlaveConfig slave_cfg;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    ASSERT_NO_FATAL_FAILURE(this->serve(slave.port()));
    x::defer::defer stop_slave([&slave] { slave.stop(); });

    const auto cmd_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("setpoint"),
        x::telem::FLOAT64_T,
        true
    ));
    x::json::json task_cfg{
        {"device", this->dev.key.to_string()},
        {"channels",
         x::json::json::array(
             {{{"type", "holding_register"},
               {"address", 0},
               {"channel", cmd_ch.key},
               {"data_type", "float32"}},
              {{"type", "holding_register"},
               {"address", 2},
               {"channel", cmd_ch.key},
               {"data_type", "uint16"}}}
         )}
    };
    ASSERT_NO_FATAL_FAILURE(this->parse_config(task_cfg));
    this->stream(x::telem::Frame(cmd_ch.key, x::telem::Series(1.5)));

    auto wt = this->create_write_task();
    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(slave.get_holding_register(2), 1);
    const auto bits = static_cast<uint32_t>(slave.get_holding_register(1)) << 16 |
                      slave.get_holding_register(0);
    EXPECT_EQ(std::bit_cast<float>(bits), 1.5F);
}
}
