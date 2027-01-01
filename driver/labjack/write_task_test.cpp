// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <map>
#include <memory>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/scale/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/holders.h"
#include "driver/errors/errors.h"
#include "driver/labjack/device/mock.h"
#include "driver/labjack/labjack.h"
#include "driver/labjack/testutil.h"
#include "driver/labjack/write_task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/task/task.h"

namespace driver::labjack {
/// @brief the error LJM returns while the device is unplugged.
const auto UNREACHABLE = x::errors::Error(
    ljm::UNREACHABLE.sub("LJME_DEVICE_NOT_FOUND"),
    ljm::UNREACHABLE_MESSAGE
);

class SinkClaimTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to each start.
    x::breaker::Breaker cancel;
    std::unique_ptr<WriteTaskConfig> cfg;
    std::shared_ptr<device::MockManager> devs;
    /// @brief the task of the sink.
    synnax::task::Task task{.key = x::uuid::create(), .name = "oven"};
    /// @brief the claims that the sink takes.
    common::OutputClaims outputs;
    synnax::channel::Channel state_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("state_ch"),
        .data_type = x::telem::FLOAT64_T
    };
    synnax::channel::Channel cmd_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("cmd_ch"),
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true,
        .unit = "psi"
    };
    synnax::channel::Channel state_ch_2 = synnax::channel::Channel{
        .name = make_unique_channel_name("state_ch_2"),
        .data_type = x::telem::FLOAT64_T
    };
    synnax::channel::Channel cmd_ch_2 = synnax::channel::Channel{
        .name = make_unique_channel_name("cmd_ch_2"),
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true
    };

    /// @brief the serial number of the device of the parsed config.
    std::string serial;

    /// @brief parses a config of two outputs, DAC0 and DAC1. DAC0 takes its commands
    /// through scale, when one is given.
    void parse_config(
        const std::optional<synnax::scale::Scale> &scale = std::nullopt,
        const std::string &model = synnax::labjack::device::MODEL_T_7
    ) {
        auto client = std::make_shared<synnax::Synnax>(new_test_client());
        if (scale.has_value())
            client->scales = synnax::scale::testutil::client({*scale});
        auto rack = ASSERT_NIL_P(client->racks.create("cat"));
        const auto dev = create_task_device(*client, rack.key, model);
        this->serial = std::to_string(dev.serial);
        ASSERT_NIL(client->channels.create(state_ch));
        ASSERT_NIL(client->channels.create(cmd_ch));
        ASSERT_NIL(client->channels.create(state_ch_2));
        ASSERT_NIL(client->channels.create(cmd_ch_2));

        x::json::json j{
            {"device", dev.key.to_string()},
            {"state_rate", 10},
            {"data_saving_disabled", false},
            {"channels",
             x::json::json::array(
                 {{{"type", "analog"},
                   {"key", "dac0"},
                   {"port", "DAC0"},
                   {"disabled", false},
                   {"cmd_channel", cmd_ch.key},
                   {"state_channel", state_ch.key}},
                  {{"type", "analog"},
                   {"key", "dac1"},
                   {"port", "DAC1"},
                   {"disabled", false},
                   {"cmd_channel", cmd_ch_2.key},
                   {"state_channel", state_ch_2.key}}}
             )}
        };
        if (scale.has_value()) j["channels"][0]["scale"] = scale->key.to_string();
        auto p = x::json::Parser(j);
        this->cfg = std::make_unique<WriteTaskConfig>(client, p);
        ASSERT_NIL(p.error());
        this->devs = std::make_shared<device::MockManager>();
    }

    /// @brief returns a frame that commands the given value on the command channel.
    static x::telem::Frame
    command(const synnax::channel::Channel &ch, const double value) {
        return {ch.key, x::telem::Series(value)};
    }
};

/// @brief it should give each output its command channel, the name and the unit of the
/// channel, a float64 data type, and its state channel.
TEST_F(SinkClaimTest, testOutputsNameTheirCommandChannels) {
    parse_config();
    const auto outs = cfg->output_channels();
    ASSERT_EQ(outs.size(), 2);
    const auto it = std::ranges::find_if(outs, [this](const auto &o) {
        return o.command == this->cmd_ch.key;
    });
    ASSERT_NE(it, outs.end());
    EXPECT_EQ(it->name, cmd_ch.name);
    EXPECT_EQ(it->unit.text, "psi");
    EXPECT_EQ(it->unit.key, cmd_ch.unit_key);
    EXPECT_EQ(it->data_type, x::telem::FLOAT64_T);
    ASSERT_TRUE(it->state.has_value());
    EXPECT_EQ(it->state.value().key, state_ch.key);
}

/// @brief it should claim the device on start and release it on stop, so a device
/// that disconnects and returns between runs gets a fresh handle on the next start.
TEST_F(SinkClaimTest, testSinkClaimsDeviceOnStart) {
    parse_config();
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    EXPECT_EQ(devs->acquire_call_count, 0);
    EXPECT_EQ(devs->dev.use_count(), 1);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    EXPECT_EQ(devs->acquire_call_count, 1);
    EXPECT_EQ(devs->acquired, std::vector{this->serial});
    EXPECT_EQ(devs->dev.use_count(), 2);
    ASSERT_NIL(sink.stop());
    EXPECT_EQ(devs->dev.use_count(), 1);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    EXPECT_EQ(devs->acquire_call_count, 2);
    ASSERT_NIL(sink.stop());
}

/// @brief it should refuse to start on an output that another task controls, and
/// release the device, whatever name the output has in each task. It starts once the
/// other task stops.
TEST_F(SinkClaimTest, testSinkRefusesAnOutputOfAnotherTask) {
    parse_config();
    const auto mock = std::make_shared<device::Mock>();
    mock->addresses = {{"DAC1", 1002}, {"TDAC1", 1002}};
    devs = std::make_shared<device::MockManager>(mock);
    const synnax::task::Task press{.key = x::uuid::create(), .name = "press"};
    auto held = ASSERT_NIL_P(
        this->outputs.claim(press, {{this->serial, "rig", "1002", "TDAC1"}})
    );
    const auto device_name = this->cfg->device_name;
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    const auto err = sink.start("start_cmd", this->cancel);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "The task 'press' controls DAC1 on '" + device_name + "'. Stop that task first."
    );
    EXPECT_EQ(devs->dev.use_count(), 2);
    held.clear();
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    ASSERT_NIL(sink.stop());
}

/// @brief it should hold its outputs from start to stop, and let a new instance of its
/// task start while the old one still holds them.
TEST_F(SinkClaimTest, testSinkHoldsItsOutputsUntilItStops) {
    parse_config();
    const auto mock = std::make_shared<device::Mock>();
    mock->addresses = {{"DAC0", 1000}, {"DAC1", 1002}};
    devs = std::make_shared<device::MockManager>(mock);
    const synnax::task::Task press{.key = x::uuid::create(), .name = "press"};
    const std::vector<common::OutputClaims::Output> dac0 = {
        {this->serial, "rig", "1000", "DAC0"}
    };
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    ASSERT_NIL_P(this->outputs.claim(press, dac0));
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    ASSERT_OCCURRED_AS_P(
        this->outputs.claim(press, dac0),
        driver::errors::CONFIGURATION_ERROR
    );
    ASSERT_NIL_P(this->outputs.claim(this->task, dac0));
    ASSERT_NIL(sink.stop());
    ASSERT_NIL_P(this->outputs.claim(press, dac0));
}

/// @brief it should surface an acquire failure on start and retry the acquisition
/// on the next start.
TEST_F(SinkClaimTest, testSinkAcquireFailureRetriesOnNextStart) {
    parse_config();
    devs->acquire_errors = {UNREACHABLE};
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    ASSERT_OCCURRED_AS(sink.start("start_cmd", this->cancel), ljm::UNREACHABLE);
    EXPECT_EQ(devs->dev.use_count(), 1);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    EXPECT_EQ(devs->acquire_call_count, 2);
    ASSERT_NIL(sink.stop());
}

/// @brief it should write no output on start, so each output keeps the value the
/// device has until a command comes.
TEST_F(SinkClaimTest, testSinkWritesNoOutputOnStart) {
    parse_config();
    const auto mock = std::make_shared<device::Mock>();
    devs = std::make_shared<device::MockManager>(mock);
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    EXPECT_TRUE(mock->name_write_calls.empty());
    ASSERT_NIL(sink.stop());
}

/// @brief it should write no output when a stopped task starts again, and not
/// write the last command again.
TEST_F(SinkClaimTest, testSinkWritesNoOutputOnRestart) {
    parse_config();
    const auto mock = std::make_shared<device::Mock>();
    devs = std::make_shared<device::MockManager>(mock);
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    auto first = command(this->cmd_ch, 3);
    ASSERT_NIL(sink.write(first));
    ASSERT_NIL(sink.stop());
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    EXPECT_EQ(devs->acquire_call_count, 2);
    ASSERT_EQ(mock->name_write_calls.size(), 1);
    EXPECT_EQ(mock->name_write_calls[0], (std::map<std::string, double>{{"DAC0", 3}}));
    ASSERT_NIL(sink.stop());
}

/// @brief it should write the volts that give the command of an output with a scale,
/// and echo the command.
TEST_F(SinkClaimTest, testSinkWritesTheVoltsOfAScaledOutput) {
    parse_config(synnax::scale::testutil::line(100));
    const auto mock = std::make_shared<device::Mock>();
    devs = std::make_shared<device::MockManager>(mock);
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    x::telem::Frame both(2);
    both.emplace(this->cmd_ch.key, x::telem::Series(250.0));
    both.emplace(this->cmd_ch_2.key, x::telem::Series(4.0));
    ASSERT_NIL(sink.write(both));
    ASSERT_NIL(sink.stop());
    ASSERT_EQ(mock->name_write_calls.size(), 1);
    EXPECT_EQ(
        mock->name_write_calls[0],
        (std::map<std::string, double>{{"DAC0", 2.5}, {"DAC1", 4}})
    );
    std::lock_guard lock(sink.chan_state_lock);
    EXPECT_EQ(std::get<double>(sink.chan_state.at(this->state_ch.key)), 250);
    EXPECT_EQ(std::get<double>(sink.chan_state.at(this->state_ch_2.key)), 4);
}

/// @brief it should not write a command that no voltage of its output gives, warn with
/// the commands that the output takes, and write the other output.
TEST_F(SinkClaimTest, testSinkSkipsAScaledCommandPastTheRange) {
    parse_config(synnax::scale::testutil::line(100));
    const auto mock = std::make_shared<device::Mock>();
    devs = std::make_shared<device::MockManager>(mock);
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    x::telem::Frame both(2);
    both.emplace(this->cmd_ch.key, x::telem::Series(600.0));
    both.emplace(this->cmd_ch_2.key, x::telem::Series(4.0));
    ASSERT_NIL(sink.write(both));
    const auto warning = sink.take_warning();
    EXPECT_EQ(warning.message, "Skipped out-of-range command");
    EXPECT_EQ(
        warning.description,
        "Channel " + this->cmd_ch.name +
            " takes 0 to 500 through its scale, and the command was 600. Send a value "
            "inside the range, or pick another scale."
    );
    auto alone = command(this->cmd_ch, -1);
    ASSERT_NIL(sink.write(alone));
    ASSERT_NIL(sink.stop());
    ASSERT_EQ(mock->name_write_calls.size(), 1);
    EXPECT_EQ(mock->name_write_calls[0], (std::map<std::string, double>{{"DAC1", 4}}));
    std::lock_guard lock(sink.chan_state_lock);
    EXPECT_EQ(std::get<double>(sink.chan_state.at(this->state_ch.key)), 0);
}

/// @brief it should invert the scale of an output of a T8 over 0 to 10 V, the range of
/// its outputs.
TEST_F(SinkClaimTest, testScaleOfAT8OutputCoversTenVolts) {
    parse_config(
        synnax::scale::testutil::line(100),
        synnax::labjack::device::MODEL_T_8
    );
    const auto &inverse = this->cfg->outputs.at(this->cmd_ch.key)->inverse;
    EXPECT_EQ(inverse.value().values().upper, 1000);
    EXPECT_FALSE(this->cfg->outputs.at(this->cmd_ch_2.key)->inverse.has_value());
}

/// @brief it should release the device after a temporary write error, then claim it
/// again and write only the commanded output, with no old value of another output.
TEST_F(SinkClaimTest, testSinkWritesOnlyCommandedOutputAfterReconnect) {
    parse_config();
    const auto mock = std::make_shared<device::Mock>();
    devs = std::make_shared<device::MockManager>(mock);
    WriteSink sink(devs, std::move(*cfg), this->task, this->outputs);
    ASSERT_NIL(sink.start("start_cmd", this->cancel));
    auto first = command(this->cmd_ch, 3);
    ASSERT_NIL(sink.write(first));
    mock->write_errors = {UNREACHABLE};
    auto lost = command(this->cmd_ch_2, 4);
    ASSERT_OCCURRED_AS(sink.write(lost), ljm::UNREACHABLE);
    EXPECT_EQ(mock.use_count(), 2);
    mock->name_write_calls.clear();
    auto next = command(this->cmd_ch_2, 5);
    ASSERT_NIL(sink.write(next));
    EXPECT_EQ(devs->acquire_call_count, 2);
    ASSERT_EQ(mock->name_write_calls.size(), 1);
    EXPECT_EQ(mock->name_write_calls[0], (std::map<std::string, double>{{"DAC1", 5}}));
    ASSERT_NIL(sink.stop());
}

/// @brief write tasks of one factory that command DAC0 of one device, each with its own
/// command and state channels.
class OutputHoldTest : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        client,
        ::driver::outbox::testutil::open(client->statuses)
    );
    std::shared_ptr<device::Mock> dev = std::make_shared<device::Mock>();
    std::shared_ptr<device::MockManager> devs = std::make_shared<device::MockManager>(
        dev
    );
    Factory factory = Factory(
        [this]() -> std::pair<std::shared_ptr<device::Manager>, x::errors::Error> {
            return {this->devs, x::errors::NIL};
        }
    );
    synnax::labjack::device::Device rig;

    void SetUp() override {
        this->cancel.start();
        const auto rack = ASSERT_NIL_P(this->client->racks.create("output_hold"));
        this->rig = create_task_device(*this->client, rack.key);
    }

    void TearDown() override { this->cancel.stop(); }

    synnax::channel::Key channel(const std::string &name, const bool is_virtual) {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name(name),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = is_virtual,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        return ch.key;
    }

    /// @returns a write task with name that commands DAC0 and writes its state to
    /// state, or to a channel of its own.
    synnax::task::Task write_task(
        const std::string &name,
        const std::optional<synnax::channel::Key> state = std::nullopt
    ) {
        return {
            .key = x::uuid::create(),
            .rack = this->rig.rack,
            .name = name,
            .type = WRITE_TASK_TYPE,
            .config = {
                {"device", this->rig.key.to_string()},
                {"state_rate", 10},
                {"channels",
                 x::json::json::array({{
                     {"type", "analog"},
                     {"key", "dac0"},
                     {"port", "DAC0"},
                     {"cmd_channel", this->channel(name + "_cmd", true)},
                     {"state_channel",
                      state.has_value() ? *state
                                        : this->channel(name + "_state", false)},
                 }})},
            },
        };
    }

    /// @returns an instance of the task.
    std::unique_ptr<task::Task> configure(const synnax::task::Task &t) {
        auto [instance, handled] = this->factory.configure_task(
            this->ctx,
            t,
            "configure",
            this->cancel
        );
        EXPECT_TRUE(handled);
        EXPECT_NE(instance, nullptr);
        return std::move(instance);
    }

    /// @brief starts instance, and waits until the task has a status with variant.
    void start(
        const synnax::task::Task &t,
        task::Task &instance,
        const std::string &variant
    ) {
        synnax::task::Command cmd{.task = t.key, .type = "start", .key = "start_cmd"};
        instance.exec(cmd, this->cancel);
        ASSERT_EVENTUALLY_TRUE(this->variant(t) == variant);
    }

    /// @returns the variant of the latest status of the task, or nothing before its
    /// first status.
    std::string variant(const synnax::task::Task &t) const {
        const auto s = this->ctx->latest_status(t.key);
        return s.has_value() ? s->variant : "";
    }

    /// @returns the channel that the output of the task takes from field.
    static synnax::channel::Key
    channel_of(const synnax::task::Task &t, const std::string &field) {
        return t.config.at("channels").at(0).at(field).get<synnax::channel::Key>();
    }

    /// @brief starts press while oven controls DAC0 and commands of 5 keep coming for
    /// press. Expects that only the commands of oven, 1 and 2, reach the device.
    void refuse_with_no_command(
        const synnax::task::Task &oven,
        const synnax::task::Task &press
    ) {
        const auto oven_cmd = channel_of(oven, "cmd_channel");
        const auto press_cmd = channel_of(press, "cmd_channel");
        const auto state = channel_of(oven, "state_channel");
        const auto first = this->configure(oven);
        const auto second = this->configure(press);
        x::defer::defer stop([&] {
            first->stop(false);
            second->stop(false);
        });
        auto writer = ASSERT_NIL_P(this->client->telem.open_writer({
            .channels = {oven_cmd, press_cmd},
            .start = x::telem::Timestamp::now(),
        }));
        auto streamer = ASSERT_NIL_P(
            this->client->telem.open_streamer({.channels = {state}})
        );
        const auto command = [&](const double value) {
            ASSERT_NIL(writer.write({oven_cmd, x::telem::Series(value)}));
            for (double got = 0; got != value;) {
                const auto fr = ASSERT_NIL_P(streamer.read());
                for (const auto &[key, series]: fr)
                    if (key == state) got = series.at<double>(-1);
            }
        };
        this->start(oven, *first, synnax::status::VARIANT_SUCCESS);
        command(1);
        std::atomic<bool> refused = false;
        x::errors::Error write_err;
        std::thread flood([&] {
            while (!refused && !write_err)
                write_err = writer.write({press_cmd, x::telem::Series(5.0)});
        });
        this->start(press, *second, synnax::status::VARIANT_ERROR);
        refused = true;
        flood.join();
        ASSERT_NIL(write_err);
        command(2);
        ASSERT_NIL(streamer.close());
        ASSERT_NIL(writer.close());
        first->stop(false);
        EXPECT_EQ(
            this->dev->name_write_calls,
            (std::vector<std::map<std::string, double>>{{{"DAC0", 1}}, {{"DAC0", 2}}})
        );
    }
};

/// @brief it should refuse a second task on an output and write none of its commands,
/// when each task has a state channel of its own.
TEST_F(OutputHoldTest, testRefusedTaskWritesNoCommand) {
    this->refuse_with_no_command(this->write_task("oven"), this->write_task("press"));
}

/// @brief it should refuse a second task on an output and write none of its commands,
/// when both tasks have one state channel.
TEST_F(OutputHoldTest, testRefusedTaskWithTheStateChannelWritesNoCommand) {
    const auto oven = this->write_task("oven");
    this->refuse_with_no_command(
        oven,
        this->write_task("press", channel_of(oven, "state_channel"))
    );
}

/// @brief it should fail the start of a second task on an output, name the task that
/// controls it, and start the second task once the first stops.
TEST_F(OutputHoldTest, testSecondTaskStartsOnceTheFirstStops) {
    const auto oven = this->write_task("oven");
    const auto press = this->write_task("press");
    const auto first = this->configure(oven);
    const auto second = this->configure(press);
    x::defer::defer stop([&] {
        first->stop(false);
        second->stop(false);
    });
    this->start(oven, *first, synnax::status::VARIANT_SUCCESS);
    this->start(press, *second, synnax::status::VARIANT_ERROR);
    const auto refused = this->ctx->latest_status(press.key).value();
    EXPECT_EQ(refused.message, "Failed to start task");
    EXPECT_EQ(
        refused.description,
        "The task 'oven' controls DAC0 on '" + this->rig.name +
            "'. Stop that task first."
    );
    EXPECT_EQ(this->variant(oven), synnax::status::VARIANT_SUCCESS);
    first->stop(false);
    this->start(press, *second, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should start a new instance of a task while the old one runs, and keep
/// the output of the task after the old one stops.
TEST_F(OutputHoldTest, testRedeployKeepsTheOutput) {
    const auto oven = this->write_task("oven");
    const auto press = this->write_task("press");
    auto old = this->configure(oven);
    this->start(oven, *old, synnax::status::VARIANT_SUCCESS);
    const auto next = this->configure(oven);
    const auto other = this->configure(press);
    x::defer::defer stop([&] {
        next->stop(false);
        other->stop(false);
    });
    this->start(oven, *next, synnax::status::VARIANT_SUCCESS);
    old->stop(true);
    old.reset();
    this->start(press, *other, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(this->variant(oven), synnax::status::VARIANT_SUCCESS);
}

/// @brief it should give the output back when a write stops the task with an error, so
/// that the task and any other task can start on it.
TEST_F(OutputHoldTest, testFailedTaskGivesTheOutputBack) {
    const auto oven = this->write_task("oven");
    const auto press = this->write_task("press");
    const auto first = this->configure(oven);
    const auto second = this->configure(press);
    x::defer::defer stop([&] {
        first->stop(false);
        second->stop(false);
    });
    const auto idle = this->dev.use_count();
    this->start(oven, *first, synnax::status::VARIANT_SUCCESS);
    this->dev->write_errors = {x::errors::Error("broken")};
    const auto cmd = channel_of(oven, "cmd_channel");
    auto writer = ASSERT_NIL_P(this->client->telem.open_writer({
        .channels = {cmd},
        .start = x::telem::Timestamp::now(),
    }));
    ASSERT_NIL(writer.write({cmd, x::telem::Series(1.0)}));
    ASSERT_EVENTUALLY_TRUE(this->variant(oven) == synnax::status::VARIANT_ERROR);
    ASSERT_NIL(writer.close());
    ASSERT_EVENTUALLY_EQ(this->dev.use_count(), idle);
    this->start(press, *second, synnax::status::VARIANT_SUCCESS);
    second->stop(false);
    this->start(oven, *first, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should refuse a write task config that names no device.
TEST(WriteTaskConfigTest, testRefusesConfigWithoutDevice) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const x::json::json j{
        {"state_rate", 10},
        {"data_saving_disabled", false},
        {"channels",
         x::json::json::array(
             {{{"type", "analog"},
               {"key", "dac0"},
               {"port", "DAC0"},
               {"disabled", false},
               {"cmd_channel", 1},
               {"state_channel", 2}}}
         )}
    };
    auto p = x::json::Parser(j);
    WriteTaskConfig cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    ASSERT_NE(p.error().message().find("device"), std::string::npos);
}

/// @brief creates the config of a task of the analog outputs DAC0 and DAC1.
/// @param field the field that holds shared in both, "cmd_channel" or "state_channel".
x::json::json outputs_on_one_channel(
    const synnax::Synnax &client,
    const std::string &field,
    const synnax::channel::Channel &shared
) {
    const auto rack = ASSERT_NIL_P(client.racks.create("cat"));
    const auto dev = create_task_device(client, rack.key);
    const auto output = [&](const std::string &port) {
        x::json::json out{
            {"type", "analog"},
            {"key", port},
            {"port", port},
            {"disabled", false},
            {"cmd_channel", create_virtual_channel(client).key},
            {"state_channel", create_virtual_channel(client).key}
        };
        out[field] = shared.key;
        return out;
    };
    return {
        {"device", dev.key.to_string()},
        {"state_rate", 10},
        {"channels", x::json::json::array({output("DAC0"), output("DAC1")})}
    };
}

/// @brief expects a task to refuse two outputs that share the channel of field.
void expect_refuses_shared_channel(const std::string &field) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto shared = create_virtual_channel(*client);
    auto p = x::json::Parser(outputs_on_one_channel(*client, field, shared));
    const WriteTaskConfig cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1) << errs.dump();
    EXPECT_EQ(errs[0]["path"], "channels.1." + field);
    EXPECT_EQ(
        errs[0]["message"],
        "DAC0 and DAC1 both use channel " + shared.name +
            ". Give each its own channel, or switch one off, then deploy the task."
    );
}

/// @brief it should refuse two outputs that take commands from one channel, instead of
/// dropping one of them.
TEST(WriteTaskConfigTest, testRefusesTwoOutputsOnOneCommandChannel) {
    expect_refuses_shared_channel("cmd_channel");
}

/// @brief it should refuse two enabled outputs that share one state channel.
TEST(WriteTaskConfigTest, testRefusesTwoOutputsOnOneStateChannel) {
    expect_refuses_shared_channel("state_channel");
}

/// @brief it should accept two outputs on one channel when one of them is disabled.
TEST(WriteTaskConfigTest, testAcceptsADisabledEntryOnASharedChannel) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    for (const std::string field: {"cmd_channel", "state_channel"}) {
        const auto shared = create_virtual_channel(*client);
        auto j = outputs_on_one_channel(*client, field, shared);
        j["channels"][1]["disabled"] = true;
        auto p = x::json::Parser(j);
        const WriteTaskConfig cfg(client, p);
        ASSERT_NIL(p.error());
        EXPECT_EQ(cfg.outputs.size(), 1);
    }
}

/// @brief it should refuse an enabled output whose port is a register that changes the
/// device, and accept it when the output is disabled.
TEST(WriteTaskConfigTest, testRefusesARegisterThatChangesTheDevice) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto shared = create_virtual_channel(*client);
    auto j = outputs_on_one_channel(*client, "cmd_channel", shared);
    j["channels"][0]["cmd_channel"] = create_virtual_channel(*client).key;
    j["channels"][1]["port"] = "power_led";
    auto p = x::json::Parser(j);
    const WriteTaskConfig cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1) << errs.dump();
    EXPECT_EQ(errs[0]["path"], "channels.1.port");
    EXPECT_EQ(
        errs[0]["message"],
        "POWER_LED changes the device itself. Select an output port."
    );

    j["channels"][1]["disabled"] = true;
    auto disabled = x::json::Parser(j);
    const WriteTaskConfig disabled_cfg(client, disabled);
    ASSERT_NIL(disabled.error());
}

/// @brief it should refuse an output whose scale does not exist, and name its channel.
TEST(WriteTaskConfigTest, testRefusesAnOutputWithAMissingScale) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    client->scales = synnax::scale::testutil::client({});
    auto rack = ASSERT_NIL_P(client->racks.create("cat"));
    const auto dev = create_task_device(*client, rack.key);
    const auto cmd = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("cmd"),
        x::telem::FLOAT64_T,
        true
    ));
    const auto state = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("state"),
        x::telem::FLOAT64_T,
        true
    ));
    auto p = x::json::Parser(
        x::json::json{
            {"device", dev.key.to_string()},
            {"state_rate", 10},
            {"channels",
             x::json::json::array(
                 {{{"type", "analog"},
                   {"key", "dac0"},
                   {"port", "DAC0"},
                   {"cmd_channel", cmd.key},
                   {"state_channel", state.key},
                   {"scale", x::uuid::create().to_string()}}}
             )}
        }
    );
    WriteTaskConfig cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "channels");
    EXPECT_EQ(
        errs[0]["message"],
        "The scale of channel " + cmd.name +
            " does not exist. Pick another scale for it."
    );
}

/// @brief it should fail to parse a config whose device key is not a UUID.
TEST(WriteTaskConfigTest, testRejectsDeviceKeyThatIsNotAUUID) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto p = x::json::Parser(
        x::json::json{
            {"device", "not-a-uuid"},
            {"state_rate", 10},
            {"channels",
             x::json::json::array(
                 {{{"type", "analog"},
                   {"port", "DAC0"},
                   {"cmd_channel", 1},
                   {"state_channel", 2}}}
             )}
        }
    );
    WriteTaskConfig cfg(client, p);
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    EXPECT_TRUE(std::ranges::any_of(errs, [](const auto &e) {
        return e["path"] == "device";
    })) << errs.dump();
}
}
