// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <memory>
#include <thread>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/loop/loop.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/holders.h"
#include "driver/errors/errors.h"
#include "driver/ethercat/ethercat.h"
#include "driver/ethercat/testutil/master.h"
#include "driver/ethercat/testutil/slave.h"
#include "driver/ethercat/testutil/task.h"
#include "driver/ethercat/write_task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "engine/engine.h"

namespace driver::ethercat {
class EtherCATWriteTest : public testutil::TaskFixture {
protected:
    EtherCATWriteTest(): TaskFixture(slave_properties(1, SLAVE_SERIAL)) {}

    /// @brief returns the properties of a slave of the saved model on the bus.
    [[nodiscard]] static slave::Properties
    slave_properties(const uint16_t position, const uint32_t serial) {
        return {
            .position = position,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = serial,
            .name = "Test Module",
            .output_pdos = {
                {.pdo_index = 0x1600,
                 .index = 0x7000,
                 .sub_index = 1,
                 .bit_length = 16,
                 .is_input = false,
                 .name = "control_word",
                 .data_type = x::telem::INT16_T},
                {.pdo_index = 0x1600,
                 .index = 0x7000,
                 .sub_index = 2,
                 .bit_length = 32,
                 .is_input = false,
                 .name = "setpoint",
                 .data_type = x::telem::INT32_T},
            },
        };
    }

    /// @returns a new channel that the Core stores.
    synnax::channel::Channel create_cmd_channel(
        const std::string &name,
        const x::telem::DataType &data_type = x::telem::INT16_T
    ) {
        return ASSERT_NIL_P(
            this->client->channels.create(make_unique_channel_name(name), data_type)
        );
    }

    /// @brief the claims that the sinks take.
    common::OutputClaims outputs;

    /// @returns a sink on the fixture's engine for the write task that cfg configures.
    /// @param task the task that the sink claims its outputs for.
    WriteTaskSink create_sink(const x::json::json &cfg, synnax::task::Task task = {}) {
        auto parser = x::json::Parser(cfg);
        WriteTaskConfig task_cfg(this->client, parser);
        EXPECT_NIL(parser.error());
        return WriteTaskSink(
            this->engine,
            std::move(task_cfg),
            std::move(task),
            this->outputs
        );
    }

    /// @returns a sink of cfg on the fixture's engine.
    std::unique_ptr<WriteTaskSink> create_sink(WriteTaskConfig cfg) {
        return std::make_unique<WriteTaskSink>(
            this->engine,
            std::move(cfg),
            synnax::task::Task{},
            this->outputs
        );
    }

    /// @brief gives the fixture an engine on the host clock with a jump, which a spec
    /// moves so that a command gets old at once.
    /// @returns the jump in nanoseconds.
    std::shared_ptr<std::atomic<int64_t>> use_jumping_clock() {
        const auto jumped = std::make_shared<std::atomic<int64_t>>(0);
        engine::Config engine_cfg;
        engine_cfg.host_clock = x::loop::HostClock(
            x::loop::Clock{
                .now =
                    [jumped] {
                        return std::chrono::steady_clock::now() +
                               std::chrono::nanoseconds(jumped->load());
                    },
                .sleep = [](
                             const x::telem::TimeSpan span
                         ) { std::this_thread::sleep_for(span.chrono()); },
            }
        );
        this->engine = std::make_shared<engine::Engine>(
            NETWORK_INTERFACE,
            this->mock_master,
            engine_cfg
        );
        return jumped;
    }

    x::json::json create_base_config() {
        return {
            {"data_saving_disabled", true},
            {"state_rate", 10.0},
            {"channels", x::json::json::array()}
        };
    }

    /// @returns a base config with one channel that writes command_key to the control
    /// word.
    x::json::json create_control_word_config(const synnax::channel::Key &command_key) {
        auto cfg = this->create_base_config();
        cfg["channels"].push_back(
            this->create_output_channel_config(command_key, 0x7000, 1, "int16")
        );
        return cfg;
    }

    x::json::json create_output_channel_config(
        const synnax::channel::Key &command_key,
        uint16_t index,
        uint8_t sub_index,
        const std::string &data_type,
        synnax::channel::Key state_key = 0,
        bool disabled = false
    ) const {
        x::json::json cfg = {
            {"type", "entry"},
            {"device", saved_slave.key.to_string()},
            {"index", index},
            {"sub_index", sub_index},
            {"data_type", data_type},
            {"cmd_channel", command_key},
            {"disabled", disabled}
        };
        if (state_key != 0) cfg["state_channel"] = state_key;
        return cfg;
    }

    x::json::json create_unresolved_output_channel_config(
        const synnax::channel::Key &command_key,
        const std::string &pdo_name
    ) const {
        return {
            {"type", "unresolved"},
            {"device", saved_slave.key.to_string()},
            {"pdo", pdo_name},
            {"cmd_channel", command_key},
            {"disabled", false}
        };
    }
};

/// @brief it should pair each state channel with the command channel that names it, not
/// with the channel at the same position.
TEST_F(EtherCATWriteTest, StateChannelPairsWithItsOwnCommandChannel) {
    synnax::channel::Channel cmd_1{
        .name = make_unique_channel_name("cmd_1"),
        .data_type = x::telem::INT16_T,
        .is_virtual = true,
        .unit = "psi",
    };
    ASSERT_NIL(this->client->channels.create(cmd_1));
    auto cmd_2 = this->create_cmd_channel("cmd_2", x::telem::INT32_T);
    auto state_2 = this->create_cmd_channel("state_2", x::telem::INT32_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(cmd_1.key, 0x7000, 1, "int16")
    );
    cfg["channels"].push_back(
        create_output_channel_config(cmd_2.key, 0x7000, 2, "int32", state_2.key)
    );

    auto parser = x::json::Parser(cfg);
    WriteTaskConfig task_cfg(client, parser);
    ASSERT_NIL(parser.error());
    const auto outs = task_cfg.output_channels();
    ASSERT_EQ(outs.size(), 2);
    EXPECT_EQ(outs[0].command, cmd_1.key);
    EXPECT_EQ(outs[0].name, cmd_1.name);
    EXPECT_EQ(outs[0].unit.text, "psi");
    EXPECT_EQ(outs[0].unit.key, cmd_1.unit_key);
    EXPECT_EQ(outs[0].data_type, x::telem::INT16_T);
    EXPECT_FALSE(outs[0].state.has_value());
    EXPECT_EQ(outs[1].command, cmd_2.key);
    EXPECT_EQ(outs[1].name, cmd_2.name);
    EXPECT_EQ(outs[1].data_type, x::telem::INT32_T);
    ASSERT_TRUE(outs[1].state.has_value());
    EXPECT_EQ(outs[1].state.value().key, state_2.key);
}

/// @brief it should start with two outputs that share a state channel, and give each
/// output its own command.
TEST_F(EtherCATWriteTest, TwoOutputsShareAStateChannel) {
    const auto cmd_1 = this->create_cmd_channel("cmd_1", x::telem::INT16_T);
    const auto cmd_2 = this->create_cmd_channel("cmd_2", x::telem::INT32_T);
    const auto state = this->create_cmd_channel("state", x::telem::INT32_T);
    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(cmd_1.key, 0x7000, 1, "int16", state.key)
    );
    cfg["channels"].push_back(
        create_output_channel_config(cmd_2.key, 0x7000, 2, "int32", state.key)
    );
    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    x::telem::Frame first(cmd_1.key, x::telem::Series(static_cast<int16_t>(5)));
    ASSERT_NIL(sink.write(first));
    x::telem::Frame second(cmd_2.key, x::telem::Series(static_cast<int32_t>(70000)));
    ASSERT_NIL(sink.write(second));
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int16_t>(0),
        static_cast<int16_t>(5)
    );
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int32_t>(2),
        static_cast<int32_t>(70000)
    );
    ASSERT_NIL(sink.stop());
}

/// @brief it should report a second write channel on an entry another channel already
/// uses.
TEST_F(EtherCATWriteTest, ParseConfigRejectsTwoChannelsOnOneEntry) {
    const auto ch1 = this->create_cmd_channel("ch1", x::telem::INT16_T);
    const auto ch2 = this->create_cmd_channel("ch2", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(ch1.key, 0x7000, 1, "int16")
    );
    cfg["channels"].push_back(
        create_output_channel_config(ch2.key, 0x7000, 1, "int16")
    );

    const auto errors = this->config_errors<WriteTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.1.index");
    EXPECT_EQ(
        errors[0]["message"],
        "another channel already uses entry 0x7000:01 on module " +
            this->saved_slave.name
    );
}

/// @brief it should report only the entry error of each write channel whose entry it
/// cannot find.
TEST_F(EtherCATWriteTest, ParseConfigReportsEachChannelWithNoEntry) {
    const auto ch1 = this->create_cmd_channel("ch1", x::telem::INT16_T);
    const auto ch2 = this->create_cmd_channel("ch2", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_unresolved_output_channel_config(ch1.key, "Missing")
    );
    cfg["channels"].push_back(
        create_unresolved_output_channel_config(ch2.key, "Missing")
    );

    const auto errors = this->config_errors<WriteTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 2);
    EXPECT_EQ(errors[0]["path"], "channels.0.pdo");
    EXPECT_EQ(errors[1]["path"], "channels.1.pdo");
    EXPECT_EQ(
        errors[1]["message"],
        "'Missing' matches no output entry on module " + this->saved_slave.name +
            ". Pick an entry."
    );
}

/// @brief it should allow a disabled write channel on an entry another channel uses.
TEST_F(EtherCATWriteTest, ParseConfigAllowsADisabledChannelOnAUsedEntry) {
    const auto ch1 = this->create_cmd_channel("ch1", x::telem::INT16_T);
    const auto ch2 = this->create_cmd_channel("ch2", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(ch1.key, 0x7000, 1, "int16")
    );
    cfg["channels"].push_back(
        create_output_channel_config(ch2.key, 0x7000, 1, "int16", 0, true)
    );

    auto parser = x::json::Parser(cfg);
    WriteTaskConfig task_cfg(client, parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(task_cfg.outputs.size(), 1);
}

/// @brief it should ignore a disabled write channel on a slave device that does not
/// exist.
TEST_F(EtherCATWriteTest, ParseConfigIgnoresTheDeviceOfADisabledChannel) {
    const auto enabled = this->create_cmd_channel("enabled", x::telem::INT16_T);
    const auto disabled = this->create_cmd_channel("disabled", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(enabled.key, 0x7000, 1, "int16")
    );
    auto disabled_cfg = create_output_channel_config(
        disabled.key,
        0x7000,
        1,
        "int16",
        0,
        true
    );
    disabled_cfg["device"] = "6f1c2b9e-1d0a-4d6e-9c3b-2a7f4e8d5c01";
    cfg["channels"].push_back(disabled_cfg);

    auto parser = x::json::Parser(cfg);
    WriteTaskConfig task_cfg(client, parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(task_cfg.outputs.size(), 1);
    EXPECT_EQ(task_cfg.outputs[0]->command_key, enabled.key);
}

/// @brief it should report each write channel on a slave device that does not exist.
TEST_F(EtherCATWriteTest, InvalidSlaveDevice) {
    auto cmd_ch = this->create_cmd_channel("cmd");

    x::json::json cfg = {
        {"data_saving_disabled", true},
        {"state_rate", 10.0},
        {"channels",
         {{{"type", "entry"},
           {"device", "6f1c2b9e-1d0a-4d6e-9c3b-2a7f4e8d5c01"},
           {"index", 0x7000},
           {"sub_index", 1},
           {"data_type", "int16"},
           {"cmd_channel", cmd_ch.key},
           {"disabled", false}}}}
    };
    auto second = cfg["channels"][0];
    second["sub_index"] = 2;
    cfg["channels"].push_back(second);

    const auto errors = this->config_errors<WriteTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 2);
    EXPECT_EQ(errors[0]["path"], "channels.0.device");
    EXPECT_EQ(errors[1]["path"], "channels.1.device");
    EXPECT_EQ(
        errors[1]["message"],
        R"(Found no slave where key = "6f1c2b9e-1d0a-4d6e-9c3b-2a7f4e8d5c01")"
    );
}

/// @brief it should send no status for a start that a stop ends while it waits for the
/// start of another task, so the stop answers it.
TEST_F(EtherCATWriteTest, StopDuringAStartSendsNoStatusForTheStart) {
    auto manager = std::make_unique<testutil::Manager>();
    manager->configure(NETWORK_INTERFACE, this->mock_master);
    Factory factory(std::move(manager), this->client, this->rack.key);
    const auto configure = [&](const std::string &name,
                               const uint8_t sub_index,
                               const x::telem::DataType &data_type) {
        const auto cmd_ch = this->create_cmd_channel(name, data_type);
        auto cfg = this->create_base_config();
        cfg["channels"].push_back(create_output_channel_config(
            cmd_ch.key,
            0x7000,
            sub_index,
            data_type.name()
        ));
        const synnax::task::Task task{
            .rack = this->rack.key,
            .name = name,
            .type = WRITE_TASK_TYPE,
            .config = cfg,
        };
        auto [tsk, ok] = factory.configure_task(this->ctx, task, "", this->cancel);
        EXPECT_TRUE(ok);
        return std::pair{task, std::move(tsk)};
    };
    auto [first, first_task] = configure("first", 1, x::telem::INT16_T);
    auto [second, second_task] = configure("second", 2, x::telem::INT32_T);
    this->expect_stopped_start_sends_no_status(
        first,
        *first_task,
        second,
        *second_task
    );
}

/// @brief it should start a write task that the Factory configures, with the bus at the
/// execution rate of the task, and send only the steps that the start reached before it
/// answers the start.
TEST_F(EtherCATWriteTest, FactoryStartsAWriteTaskAtItsExecutionRate) {
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    cfg["execution_rate"] = 250;
    cfg["channels"].push_back(
        create_output_channel_config(cmd_ch.key, 0x7000, 1, "int16")
    );
    auto manager = std::make_unique<testutil::Manager>();
    manager->configure(NETWORK_INTERFACE, this->mock_master);
    Factory factory(std::move(manager), this->client, this->rack.key);
    const synnax::task::Task task{
        .rack = this->rack.key,
        .name = "write",
        .type = WRITE_TASK_TYPE,
        .config = cfg,
    };
    auto [write_task, ok] = factory.configure_task(this->ctx, task, "", this->cancel);
    ASSERT_TRUE(ok);
    ASSERT_NE(write_task, nullptr);
    synnax::task::Command start{.task = task.key, .type = "start", .key = "start_cmd"};
    write_task->exec(start, this->cancel);
    x::defer::defer stop_task([&] { write_task->stop(false); });
    ASSERT_EVENTUALLY_EQ_F(
        [&] {
            const auto sent = this->ctx->snapshot();
            return sent.empty() ? std::string() : sent.back().message;
        },
        std::string("Started task")
    );
    const auto statuses = this->ctx->snapshot();
    ASSERT_NO_FATAL_FAILURE(expect_start_steps(statuses));
    EXPECT_EQ(statuses[statuses.size() - 2].variant, synnax::status::VARIANT_LOADING);
    EXPECT_EQ(this->mock_master->plan().period, x::telem::MILLISECOND * 4);
}

/// @brief it should reject a write task whose channels are all disabled.
TEST_F(EtherCATWriteTest, ParseConfigRejectsATaskWithNoEnabledChannel) {
    const auto ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(ch.key, 0x7000, 1, "int16", 0, true)
    );
    const auto errors = this->config_errors<WriteTaskConfig>(cfg);
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels");
    EXPECT_EQ(errors[0]["message"], "task must have at least one enabled channel");
}

/// @brief it should refuse to start on an entry that another task writes, hold its own
/// entries from start to stop, and let a new instance of its task claim them again.
TEST_F(EtherCATWriteTest, SinkHoldsItsEntriesUntilItStops) {
    const synnax::task::Task oven{.key = x::uuid::create(), .name = "oven"};
    const synnax::task::Task press{.key = x::uuid::create(), .name = "press"};
    const auto cmd_ch = this->create_cmd_channel("cmd");
    const auto cfg = this->create_control_word_config(cmd_ch.key);
    auto first = this->create_sink(cfg, press);
    auto second = this->create_sink(cfg, oven);
    ASSERT_NIL(first.start("start_cmd", this->cancel));
    const auto err = second.start("start_cmd", this->cancel);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "The task 'press' controls entry 0x7000:01 on '" + this->saved_slave.name +
            "'. Stop that task first."
    );
    ASSERT_NIL_P(this->outputs.claim(
        press,
        {{
            .serial = this->saved_slave.key.to_string(),
            .device = this->saved_slave.name,
            .key = "0x7000:01",
            .name = "entry 0x7000:01",
        }}
    ));
    ASSERT_NIL(first.stop());
    ASSERT_NIL(second.start("start_cmd", this->cancel));
    ASSERT_NIL(second.stop());
}

/// @brief it should release its entries when the start fails after it claimed them.
TEST_F(EtherCATWriteTest, SinkReleasesItsEntriesWhenTheStartFails) {
    const auto cmd_ch = this->create_cmd_channel("cmd");
    const auto cfg = this->create_control_word_config(cmd_ch.key);
    auto parser = x::json::Parser(cfg);
    WriteTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    auto failed = WriteTaskSink(
        create_mismatched_engine(),
        std::move(task_cfg),
        {.key = x::uuid::create(), .name = "press"},
        this->outputs
    );
    ASSERT_OCCURRED_AS(
        failed.start("start_cmd", this->cancel),
        errors::TOPOLOGY_MISMATCH
    );
    auto sink = this->create_sink(cfg, {.key = x::uuid::create(), .name = "oven"});
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    ASSERT_NIL(sink.stop());
}

/// @brief it should start a task past the start timeout while another task brings the
/// slaves to OP.
TEST_F(EtherCATWriteTest, SinkStartBehindAnotherStartWaitsWhileTheSlavesReachOP) {
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto cfg = this->create_control_word_config(cmd_ch.key);
    this->expect_start_behind_another_start<WriteTaskSink, WriteTaskConfig>(
        cfg,
        synnax::task::Task{},
        this->outputs
    );
}

/// @brief it should write the stop value of each channel when the task stops.
TEST_F(EtherCATWriteTest, SinkWritesTheStopValueWhenTheTaskStops) {
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    auto ch = create_output_channel_config(cmd_ch.key, 0x7000, 1, "int16");
    ch["stop_value"] = -3;
    cfg["channels"].push_back(ch);
    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    x::telem::Frame frame(cmd_ch.key, x::telem::Series(static_cast<int16_t>(0x5678)));
    ASSERT_NIL(sink.write(frame));
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int16_t>(0),
        static_cast<int16_t>(0x5678)
    );
    ASSERT_NIL(sink.stop());
    EXPECT_FALSE(this->engine->running());
    EXPECT_EQ(this->mock_master->get_output<int16_t>(0), -3);
}

/// @brief it should hold a warning when the bus did not apply the startup parameters of
/// a slave that another program sets up.
TEST_F(EtherCATWriteTest, SinkHoldsAWarningForSkippedStartupSettings) {
    this->mock_master->set_settings(
        1,
        {{"mode", {{"shared", true}, {"shared_with", "DewesoftX"}}}}
    );
    engine::Config engine_cfg;
    engine_cfg.slave_configs = [] {
        return std::pair{
            std::vector{engine::SavedSlave{
                .identity =
                    {
                        .position = 1,
                        .vendor_id = 0x1,
                        .product_code = 0x2,
                        .serial = SLAVE_SERIAL,
                        .name = "Test Module",
                    },
                .config =
                    {.startup_parameters =
                         {
                             {.index = 0x8040,
                              .sub_index = 1,
                              .data_type = x::telem::UINT16_T,
                              .value = 6},
                         }},
            }},
            x::errors::NIL
        };
    };
    this->engine = std::make_shared<engine::Engine>(
        NETWORK_INTERFACE,
        this->mock_master,
        engine_cfg
    );
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto cfg = this->create_control_word_config(cmd_ch.key);
    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    EXPECT_EQ(
        sink.held_warning(),
        (common::Warning{
            .message = "Skipped startup settings",
            .description = "Module 1 (Test Module) is set up for DewesoftX, so Synnax "
                           "did not apply its 1 startup setting. Remove it, or switch "
                           "the device to Synnax in Configure.",
        })
    );
    ASSERT_NIL(sink.stop());
}

/// @brief it should hold a warning while its slave is lost, tell when the slave
/// returns, and end the warning at the next command.
TEST_F(EtherCATWriteTest, SinkHoldsAWarningWhileItsSlaveIsLost) {
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto cfg = this->create_control_word_config(cmd_ch.key);
    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    EXPECT_TRUE(sink.held_warning().empty());

    this->mock_master->set_slave_lost(1, true);
    ASSERT_EVENTUALLY_EQ_F(
        [&] { return sink.held_warning().description; },
        std::string("Lost contact with module 1 (Test Module).")
    );
    EXPECT_EQ(sink.held_warning().message, "Interrupted outputs");
    this->mock_master->set_slave_lost(1, false);
    ASSERT_EVENTUALLY_EQ_F(
        [&] { return sink.held_warning().description; },
        std::string(
            "Module 1 (Test Module) returned and took the last commanded values."
        )
    );
    x::telem::Frame frame(cmd_ch.key, x::telem::Series(static_cast<int16_t>(1)));
    ASSERT_NIL(sink.write(frame));
    EXPECT_TRUE(sink.held_warning().empty());
    ASSERT_NIL(sink.stop());
}

/// @brief it should write to a slave with its serial number at the position where it is
/// on the bus, not at its saved position.
TEST_F(EtherCATWriteTest, SinkWritesASlaveThatMoved) {
    this->mock_master->replace_slave(1, slave_properties(1, 999));
    this->mock_master->add_slave(slave_properties(2, SLAVE_SERIAL));
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto cfg = this->create_control_word_config(cmd_ch.key);
    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    x::telem::Frame frame(cmd_ch.key, x::telem::Series(static_cast<int16_t>(0x5678)));
    ASSERT_NIL(sink.write(frame));
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int16_t>(6),
        static_cast<int16_t>(0x5678)
    );
    EXPECT_EQ(this->mock_master->get_output<int16_t>(0), 0);
    ASSERT_NIL(sink.stop());
}

/// @brief it should wake the next state read for a command written before the state
/// loop waits.
TEST_F(EtherCATWriteTest, SinkStateReadWakesForCommandSetBeforeWait) {
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    const auto state_ch = this->create_cmd_channel("state", x::telem::INT16_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(cmd_ch.key, 0x7000, 1, "int16", state_ch.key)
    );

    auto parser = x::json::Parser(cfg);
    WriteTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    const auto period = task_cfg.state_rate.period().chrono();

    const auto owned = this->create_sink(std::move(task_cfg));
    auto &sink = *owned;
    ASSERT_NIL(sink.start("start_cmd", this->cancel));

    x::telem::Frame frame(cmd_ch.key, x::telem::Series(static_cast<int16_t>(0x5678)));
    ASSERT_NIL(sink.write(frame));

    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    pipeline::Authorities authorities;
    const auto start = std::chrono::steady_clock::now();
    ASSERT_NIL(sink.read(breaker, fr, authorities));
    const auto elapsed = std::chrono::steady_clock::now() - start;
    EXPECT_EQ(fr.at<int16_t>(state_ch.key, 0), static_cast<int16_t>(0x5678));
    EXPECT_LT(elapsed, period / 2);

    ASSERT_NIL(sink.stop());
}

/// @brief it should write only the last sample of a channel in a frame.
TEST_F(EtherCATWriteTest, SinkLastWriteWins) {
    auto cmd_ch = this->create_cmd_channel("cmd");

    auto cfg = this->create_control_word_config(cmd_ch.key);

    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));

    x::telem::Series series(x::telem::INT16_T, 3);
    series.write(static_cast<int16_t>(0x1111));
    series.write(static_cast<int16_t>(0x2222));
    series.write(static_cast<int16_t>(0x3333));
    x::telem::Frame frame(cmd_ch.key, std::move(series));

    ASSERT_NIL(sink.write(frame));

    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int16_t>(0),
        static_cast<int16_t>(0x3333)
    );

    ASSERT_NIL(sink.stop());
}

/// @brief it should write each channel of a frame to its own output entry.
TEST_F(EtherCATWriteTest, SinkWritesMultipleChannels) {
    auto ch1 = this->create_cmd_channel("ch1");
    auto ch2 = this->create_cmd_channel("ch2", x::telem::INT32_T);

    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(ch1.key, 0x7000, 1, "int16")
    );
    cfg["channels"].push_back(
        create_output_channel_config(ch2.key, 0x7000, 2, "int32")
    );

    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));

    x::telem::Series series1(x::telem::INT16_T, 1);
    series1.write(static_cast<int16_t>(0x1234));
    x::telem::Series series2(x::telem::INT32_T, 1);
    series2.write(static_cast<int32_t>(0xDEADBEEF));

    x::telem::Frame frame(2);
    frame.emplace(ch1.key, std::move(series1));
    frame.emplace(ch2.key, std::move(series2));

    ASSERT_NIL(sink.write(frame));
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int16_t>(0),
        static_cast<int16_t>(0x1234)
    );
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int32_t>(2),
        static_cast<int32_t>(0xDEADBEEF)
    );

    ASSERT_NIL(sink.stop());
}

/// @brief it should accept a frame that has no command for a channel.
TEST_F(EtherCATWriteTest, SinkIgnoresMissingChannelInFrame) {
    auto cmd_ch = this->create_cmd_channel("cmd");

    auto cfg = this->create_control_word_config(cmd_ch.key);

    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));

    x::telem::Frame empty_frame(0);
    ASSERT_NIL(sink.write(empty_frame));

    ASSERT_NIL(sink.stop());
}

/// @brief it should refuse to start when a slave on the bus is not the device that
/// the task names.
TEST_F(EtherCATWriteTest, SinkStartFailsOnTopologyMismatch) {
    auto cmd_ch = this->create_cmd_channel("cmd");

    auto cfg = this->create_control_word_config(cmd_ch.key);

    auto parser = x::json::Parser(cfg);
    WriteTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());

    auto sink = WriteTaskSink(
        create_mismatched_engine(),
        std::move(task_cfg),
        synnax::task::Task{},
        this->outputs
    );
    const auto err = sink.start("start_cmd", this->cancel);
    ASSERT_OCCURRED_AS(err, errors::TOPOLOGY_MISMATCH);
    EXPECT_EQ(
        err.data(),
        this->saved_slave.name + " (serial 12345) is not on the bus."
    );
}

/// @brief it should write the command of a channel that two entries share to each
/// entry, and skip with a warning only the entry whose data type cannot hold it.
TEST_F(EtherCATWriteTest, SharedCommandChannelSkipsOnlyTheEntryThatCannotHoldIt) {
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT32_T);
    auto cfg = this->create_control_word_config(cmd_ch.key);
    cfg["channels"].push_back(
        create_output_channel_config(cmd_ch.key, 0x7000, 2, "int32")
    );
    auto parser = x::json::Parser(cfg);
    WriteTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(cmd_ch.key, x::telem::Series(static_cast<int32_t>(40000)));
    common::WriteTask wt(
        synnax::task::Task{
            .rack = this->rack.key,
            .name = "shared_cmd",
            .type = "ethercat_write"
        },
        this->ctx,
        x::breaker::default_config("shared_cmd"),
        this->create_sink(std::move(task_cfg)),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({cmd_ch.key}, reads)
    );
    ASSERT_TRUE(wt.start("start_cmd", this->cancel));
    x::defer::defer stop([&] { wt.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int32_t>(2),
        static_cast<int32_t>(40000)
    );
    EXPECT_EQ(this->mock_master->get_output<int16_t>(0), 0);
    ASSERT_EVENTUALLY_EQ_F(
        [&] {
            for (const auto &status: this->ctx->snapshot())
                if (status.message == "Skipped invalid command")
                    return status.description;
            return std::string();
        },
        "channel " + cmd_ch.name +
            ": value 40000 of an int32 series is out of range of int16."
    );
}

/// @brief it should name the channel of a command that its lost slave did not take
/// within 5 s in the status of the task.
TEST_F(EtherCATWriteTest, StatusNamesTheCommandThatALostSlaveMissed) {
    const auto jumped = this->use_jumping_clock();
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto parser = x::json::Parser(this->create_control_word_config(cmd_ch.key));
    WriteTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(cmd_ch.key, x::telem::Series(static_cast<int16_t>(9)));
    common::WriteTask wt(
        synnax::task::Task{
            .rack = this->rack.key,
            .name = "late_cmd",
            .type = "ethercat_write"
        },
        this->ctx,
        x::breaker::default_config("late_cmd"),
        this->create_sink(std::move(task_cfg)),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({cmd_ch.key}, reads)
    );
    this->mock_master->set_slave_lost(1, true);
    ASSERT_TRUE(wt.start("start_cmd", this->cancel));
    x::defer::defer stop([&] { wt.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int16_t>(0),
        static_cast<int16_t>(9)
    );
    const auto checks = this->mock_master->call_count("check");
    ASSERT_EVENTUALLY_GE(this->mock_master->call_count("check"), checks + 2);
    jumped->fetch_add((x::telem::SECOND * 10).nanoseconds());
    ASSERT_EVENTUALLY_EQ(this->mock_master->get_output<int16_t>(0), 0);
    // A status can wait out the window of the one before it.
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] {
            for (const auto &status: this->ctx->snapshot())
                if (status.message == "Dropped command") return status.description;
            return std::string();
        },
        "The hardware did not take the last command on " + cmd_ch.name +
            " within 5 s. Check the hardware, then send the command again. "
            "Interrupted outputs: Lost contact with module 1 (Test Module).",
        std::chrono::seconds(5),
        std::chrono::milliseconds(5)
    );
}

/// @brief it should count the 5 s of a command from its arrival when the command waited
/// in the pipeline before the engine took it.
TEST_F(EtherCATWriteTest, CommandThatWaitedInThePipelineDropsFiveSecondsAfterArrival) {
    const auto jumped = this->use_jumping_clock();
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    auto parser = x::json::Parser(this->create_control_word_config(cmd_ch.key));
    WriteTaskConfig task_cfg(this->client, parser);
    ASSERT_NIL(parser.error());
    const auto backlog = std::make_shared<pipeline::testutil::Backlog>();
    common::WriteTask wt(
        synnax::task::Task{
            .rack = this->rack.key,
            .name = "waited_cmd",
            .type = "ethercat_write"
        },
        this->ctx,
        x::breaker::default_config("waited_cmd"),
        this->create_sink(std::move(task_cfg)),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        std::make_shared<pipeline::testutil::BacklogStreamerFactory>(backlog)
    );
    this->mock_master->set_slave_lost(1, true);
    backlog->push({{cmd_ch.key, 9}}, 3 * x::telem::SECOND);
    ASSERT_TRUE(wt.start("start_cmd", this->cancel));
    x::defer::defer stop([&] { wt.stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_EQ(
        this->mock_master->get_output<int16_t>(0),
        static_cast<int16_t>(9)
    );
    // The command is now over 5 s old, but the engine took it under 3 s ago.
    jumped->fetch_add((x::telem::SECOND * 2).nanoseconds());
    ASSERT_EVENTUALLY_EQ(this->mock_master->get_output<int16_t>(0), 0);
}

/// @brief it should set the state of an output back to the value that its slave took
/// when the engine drops a later command, and then take the next command.
TEST_F(EtherCATWriteTest, StateGoesBackWhenALostSlaveMissesACommand) {
    const auto jumped = this->use_jumping_clock();
    const auto cmd_ch = this->create_cmd_channel("cmd", x::telem::INT16_T);
    const auto state_ch = this->create_cmd_channel("state", x::telem::INT16_T);
    auto cfg = this->create_base_config();
    cfg["channels"].push_back(
        create_output_channel_config(cmd_ch.key, 0x7000, 1, "int16", state_ch.key)
    );
    auto sink = this->create_sink(cfg);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    const auto command = [&](const int16_t value) {
        x::telem::Frame frame(cmd_ch.key, x::telem::Series(value));
        sink.arrived({.at = std::chrono::steady_clock::now()});
        ASSERT_NIL(sink.write(frame));
    };
    const auto state = [&] {
        x::breaker::Breaker breaker;
        x::telem::Frame frame;
        pipeline::Authorities authorities;
        EXPECT_NIL(sink.read(breaker, frame, authorities));
        return frame.at<int16_t>(state_ch.key, 0);
    };
    const auto wait_for_checks = [&] {
        const auto checks = this->mock_master->call_count("check");
        ASSERT_EVENTUALLY_GE(this->mock_master->call_count("check"), checks + 4);
    };
    command(5);
    ASSERT_NO_FATAL_FAILURE(wait_for_checks());
    this->mock_master->set_slave_lost(1, true);
    ASSERT_NO_FATAL_FAILURE(wait_for_checks());
    command(9);
    EXPECT_EQ(state(), 9);
    jumped->fetch_add((x::telem::SECOND * 10).nanoseconds());
    ASSERT_EVENTUALLY_EQ_F(state, 5);
    this->mock_master->set_slave_lost(1, false);
    ASSERT_NO_FATAL_FAILURE(wait_for_checks());
    EXPECT_EQ(state(), 5);
    command(7);
    EXPECT_EQ(state(), 7);
    ASSERT_NIL(sink.stop());
}
}
