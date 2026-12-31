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
#include <chrono>
#include <functional>
#include <future>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/scale/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/curve/inverse.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/holders.h"
#include "driver/errors/errors.h"
#include "driver/ni/daqmx/mock.h"
#include "driver/ni/hardware/hardware.h"
#include "driver/ni/ni.h"
#include "driver/ni/testutil/testutil.h"
#include "driver/ni/write_task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::ni {
/// @brief creates an NI device on rack with the given model and alias, whose name
/// starts with name.
synnax::ni::device::Device create_device(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::rack::Key rack,
    const std::string &model,
    const std::string &alias = "dev1",
    const std::string &name = "my_device"
) {
    auto dev = synnax::ni::device::Device{
        .rack = rack,
        .name = make_unique_name(name),
        .resource_name = x::uuid::create().to_string(),
        .alias = alias,
        .model = model,
    };
    EXPECT_NIL(client->ni.devices.create(dev));
    return dev;
}

/// @brief creates the config of an analog voltage output from 0 to upper volts.
x::json::json ao_voltage_channel(
    const synnax::ni::device::Device &dev,
    const std::string &key,
    const int port,
    const int upper,
    const synnax::channel::Key state,
    const synnax::channel::Key cmd
) {
    return {
        {"type", "ao_voltage"},
        {"device", dev.key.to_string()},
        {"key", key},
        {"port", port},
        {"disabled", false},
        {"range", {{"lower", 0}, {"upper", upper}}},
        {"state_channel", state},
        {"cmd_channel", cmd}
    };
}

class SingleChannelAnalogWriteTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to each start.
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client;
    synnax::task::Task task;
    std::unique_ptr<WriteTaskConfig> cfg;
    std::shared_ptr<task::MockContext> ctx;
    std::shared_ptr<pipeline::testutil::WriterFactory> mock_writer_factory;
    std::shared_ptr<pipeline::testutil::StreamerFactory> mock_streamer_factory;
    synnax::channel::Channel state_ch_1 = synnax::channel::Channel{
        .name = make_unique_channel_name("state_ch_1"),
        .data_type = x::telem::FLOAT64_T
    };
    synnax::channel::Channel cmd_ch_1 = synnax::channel::Channel{
        .name = make_unique_channel_name("cmd_ch_1"),
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true
    };
    synnax::channel::Channel state_ch_2 = synnax::channel::Channel{
        .name = make_unique_channel_name("state_ch_2"),
        .data_type = x::telem::FLOAT64_T
    };
    synnax::channel::Channel cmd_ch_2 = synnax::channel::Channel{
        .name = make_unique_channel_name("cmd_ch_2"),
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true,
        .unit = "psi"
    };

    void parse_config() {
        client = std::make_shared<synnax::Synnax>(new_test_client());

        ASSERT_NIL(client->channels.create(state_ch_1));
        ASSERT_NIL(client->channels.create(state_ch_2));
        ASSERT_NIL(client->channels.create(cmd_ch_1));
        ASSERT_NIL(client->channels.create(cmd_ch_2));

        const auto rack = ASSERT_NIL_P(client->racks.create("cat"));

        auto dev = create_device(client, rack.key, "PXI-6255");

        task = synnax::task::Task{
            .rack = rack.key,
            .name = "my_task",
            .type = "ni_analog_write",
        };

        const x::json::json j{
            {"data_saving_disabled", true},
            {"state_rate", 25},
            {"channels",
             x::json::json::array({
                 ao_voltage_channel(
                     dev,
                     "output_key",
                     0,
                     1,
                     state_ch_1.key,
                     cmd_ch_1.key
                 ),
                 ao_voltage_channel(
                     dev,
                     "output_key",
                     1,
                     1,
                     state_ch_2.key,
                     cmd_ch_2.key
                 ),
             })}
        };

        auto p = x::json::Parser(j);
        cfg = std::make_unique<WriteTaskConfig>(client, p, "ni_analog_write");
        ASSERT_NIL(p.error());

        ctx = std::make_shared<driver::task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        mock_writer_factory = std::make_shared<
            driver::pipeline::testutil::WriterFactory>();
    }

    std::shared_ptr<hardware::mock::Writer<double>> mock_hw;
    std::atomic<std::size_t> make_hw_calls = 0;

    std::unique_ptr<common::WriteTask>
    create_task(std::unique_ptr<hardware::mock::Writer<double>> hw) {
        this->mock_hw = std::move(hw);
        WriteTaskSink<double>::MakeHardware make_hw = [this](const WriteTaskConfig &)
            -> std::pair<std::unique_ptr<hardware::Writer<double>>, x::errors::Error> {
            ++this->make_hw_calls;
            return {
                std::make_unique<hardware::mock::SharedWriter<double>>(this->mock_hw),
                x::errors::NIL
            };
        };
        return std::make_unique<common::WriteTask>(
            task,
            ctx,
            x::breaker::default_config(task.name),
            std::make_unique<WriteTaskSink<double>>(
                std::move(*cfg),
                std::move(make_hw),
                nullptr,
                task,
                common::OutputClaims()
            ),
            mock_writer_factory,
            mock_streamer_factory
        );
    }
};

/// @brief every start should claim fresh hardware and every stop should release
/// it, so a device that disconnects and returns between runs gets a new DAQmx
/// task on the next start.
TEST_F(SingleChannelAnalogWriteTest, testStartClaimsFreshHardware) {
    parse_config();
    mock_streamer_factory = pipeline::testutil::simple_streamer_factory(
        {cmd_ch_2.key},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    auto wt = create_task(std::make_unique<hardware::mock::Writer<double>>());

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    EXPECT_EQ(make_hw_calls.load(), 1);
    // The fixture and the running sink both hold the mock.
    EXPECT_EQ(mock_hw.use_count(), 2);

    wt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    // The stop released the sink's claim on the hardware.
    EXPECT_EQ(mock_hw.use_count(), 1);

    wt->start("start_cmd_2", this->cancel);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 3);
    EXPECT_EQ(make_hw_calls.load(), 2);
    EXPECT_EQ(ctx->snapshot()[2].variant, synnax::status::VARIANT_SUCCESS);
    wt->stop("stop_cmd_2", true);
}

/// @brief a writer that counts the instances currently alive.
template<typename T>
class CountingWriter final : public hardware::Writer<T> {
    std::shared_ptr<std::atomic<int>> live;

public:
    explicit CountingWriter(std::shared_ptr<std::atomic<int>> live):
        live(std::move(live)) {
        this->live->fetch_add(1);
    }

    ~CountingWriter() override { this->live->fetch_sub(1); }

    x::errors::Error start() override { return x::errors::NIL; }
    x::errors::Error stop() override { return x::errors::NIL; }
    x::errors::Error abort() override { return x::errors::NIL; }
    x::errors::Error write(const std::vector<T> &) override { return x::errors::NIL; }
    std::pair<bool, x::errors::Error> wait(x::telem::TimeSpan) override {
        return {false, x::errors::NIL};
    }
};

/// @brief a start must never build hardware over a live claim: DAQmx names each task
/// after the Synnax task and rejects a duplicate name.
TEST_F(SingleChannelAnalogWriteTest, testStartNeverBuildsOverALiveClaim) {
    parse_config();
    const auto live = std::make_shared<std::atomic<int>>(0);
    size_t builds = 0;
    int live_at_build = 0;
    const std::unique_ptr<common::Sink> sink = std::make_unique<WriteTaskSink<double>>(
        std::move(*cfg),
        [&](const WriteTaskConfig &)
            -> std::pair<std::unique_ptr<hardware::Writer<double>>, x::errors::Error> {
            ++builds;
            live_at_build = std::max(live_at_build, live->load());
            return {std::make_unique<CountingWriter<double>>(live), x::errors::NIL};
        },
        nullptr,
        task,
        common::OutputClaims()
    );

    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    EXPECT_EQ(live->load(), 1);
    ASSERT_NIL(sink->start("start_cmd", this->cancel));
    EXPECT_EQ(builds, 2);
    EXPECT_EQ(live_at_build, 0);
    EXPECT_EQ(live->load(), 1);
    ASSERT_NIL(sink->stop());
    EXPECT_EQ(live->load(), 0);
}

/// @brief it should write analog values and update state channels correctly.
TEST_F(SingleChannelAnalogWriteTest, testBasicAnalogWrite) {
    parse_config();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    constexpr double v = 1;
    reads->emplace_back(cmd_ch_2.key, x::telem::Series(v, x::telem::FLOAT64_T));
    mock_streamer_factory = pipeline::testutil::simple_streamer_factory(
        {cmd_ch_2.key},
        reads
    );
    auto written_data = std::make_shared<std::vector<std::vector<double>>>();
    auto wt = create_task(
        std::make_unique<hardware::mock::Writer<double>>(written_data)
    );

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto first_state = ctx->snapshot()[0];
    EXPECT_EQ(first_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(first_state.details.cmd, "start_cmd");
    EXPECT_EQ(first_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(first_state.message, "Started task");
    ASSERT_EVENTUALLY_GE(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        1
    );
    ASSERT_EVENTUALLY_GE(
        mock_streamer_factory->streamer_opens.load(std::memory_order_acquire),
        1
    );
    ASSERT_EVENTUALLY_GE(mock_writer_factory->writes->size(), 6);

    wt->stop("stop_cmd", true);
    ASSERT_EQ(ctx->snapshot().size(), 2);
    const auto second_state = ctx->snapshot()[1];
    EXPECT_EQ(second_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(second_state.details.cmd, "stop_cmd");
    EXPECT_EQ(second_state.variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_EQ(second_state.message, "Stopped task");

    auto first = mock_writer_factory->writes
                     ->at(mock_writer_factory->writes->size() - 1)
                     .deep_copy();
    ASSERT_EQ(first.size(), 2);
    ASSERT_EQ(first.length(), 1);
    ASSERT_TRUE(first.contains(state_ch_1.key));
    ASSERT_TRUE(first.contains(state_ch_2.key));
    ASSERT_NE(first.times, nullptr);
    ASSERT_EQ(first.times->size(), 1);
    ASSERT_EQ(first.at<double>(state_ch_1.key, 0), 0);
    ASSERT_EQ(first.at<double>(state_ch_2.key, 0), 1);

    ASSERT_EQ(written_data->size(), 1);
    ASSERT_EQ(written_data->at(0).size(), 2);
    ASSERT_EQ(written_data->at(0).at(0), 0);
    ASSERT_EQ(written_data->at(0).at(1), 1);
}

/// @brief when a frame contains multiple samples for a channel, only the last
/// sample should be written to hardware.
TEST_F(SingleChannelAnalogWriteTest, testLastWriteWins) {
    parse_config();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame fr(1);
    fr.emplace(cmd_ch_2.key, x::telem::Series(std::vector<double>{1.0, 2.0, 3.0}));
    reads->push_back(std::move(fr));
    mock_streamer_factory = pipeline::testutil::simple_streamer_factory(
        {cmd_ch_2.key},
        reads
    );
    auto written_data = std::make_shared<std::vector<std::vector<double>>>();
    auto wt = create_task(
        std::make_unique<hardware::mock::Writer<double>>(written_data)
    );

    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(
        mock_streamer_factory->streamer_opens.load(std::memory_order_acquire),
        1
    );
    ASSERT_EVENTUALLY_GE(mock_hw->write_call_count.load(), 1);

    auto last_write = written_data->back();
    ASSERT_EQ(last_write.size(), 2);
    ASSERT_EQ(last_write.at(1), 3.0);
}

/// @brief creates a function generator channel with no Synnax channels.
x::json::json func_gen_channel(const int port, const synnax::ni::device::Device &dev) {
    return {
        {"type", "ao_func_gen"},
        {"device", dev.key.to_string()},
        {"key", "gen" + std::to_string(port)},
        {"port", port},
        {"disabled", false},
        {"wave_type", "Sine"},
        {"frequency", 100},
        {"amplitude", 1},
        {"offset", 0}
    };
}

/// @brief it should configure a task of only function generators with no Synnax
/// channels, and apply each generator to DAQmx.
TEST(WriteTaskConfigTest, testOnlyFunctionGenerators) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(client->racks.create("cat"));
    auto dev = create_device(client, rack.key, "ELVIS II");
    const x::json::json j{
        {"state_rate", 25},
        {"channels",
         x::json::json::array({func_gen_channel(0, dev), func_gen_channel(1, dev)})}
    };
    auto p = x::json::Parser(j);
    const WriteTaskConfig cfg(client, p, "ni_analog_write");
    ASSERT_NIL(p.error());
    EXPECT_TRUE(cfg.channels.empty());
    EXPECT_TRUE(cfg.buf_indexes.empty());
    EXPECT_TRUE(cfg.output_channels(x::telem::FLOAT64_T).empty());

    auto mock = std::make_shared<daqmx::MockAPI>();
    const auto dmx = std::make_shared<daqmx::SugaredAPI>(mock);
    ASSERT_NIL(cfg.apply(dmx, nullptr, {0, 1}));
    const auto calls = mock->calls_to("CreateAOFuncGenChan");
    ASSERT_EQ(calls.size(), 2);
    EXPECT_EQ(calls[0]["args"]["physicalChannel"], "dev1/ao0");
    EXPECT_EQ(calls[1]["args"]["physicalChannel"], "dev1/ao1");
}

/// @brief a write task with a function generator at config index 0 and a commanded
/// voltage output at index 1.
class GeneratorWriteTest : public SingleChannelAnalogWriteTest {
protected:
    void SetUp() override {
        client = std::make_shared<synnax::Synnax>(new_test_client());
        ASSERT_NIL(client->channels.create(state_ch_1));
        ASSERT_NIL(client->channels.create(cmd_ch_1));
        const auto rack = ASSERT_NIL_P(client->racks.create("cat"));
        auto dev = create_device(client, rack.key, "ELVIS II");
        const x::json::json j{
            {"state_rate", 25},
            {"channels",
             x::json::json::array(
                 {func_gen_channel(0, dev),
                  ao_voltage_channel(
                      dev,
                      "voltage",
                      1,
                      5,
                      state_ch_1.key,
                      cmd_ch_1.key
                  )}
             )}
        };
        auto p = x::json::Parser(j);
        cfg = std::make_unique<WriteTaskConfig>(client, p, "ni_analog_write");
        ASSERT_NIL(p.error());
    }
};

/// @brief it should address each output on the device of its own channel.
TEST(WriteTaskConfigTest, testChannelsOnTwoDevices) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(client->racks.create("cat"));
    const auto
        mod1 = create_device(client, rack.key, "NI 9263", "cDAQ1Mod1", "cDAQ1Mod1");
    const auto
        mod2 = create_device(client, rack.key, "NI 9263", "cDAQ1Mod2", "cDAQ1Mod2");
    const x::json::json j{
        {"state_rate", 25},
        {"channels",
         x::json::json::array({func_gen_channel(0, mod1), func_gen_channel(1, mod2)})}
    };
    auto p = x::json::Parser(j);
    const WriteTaskConfig cfg(client, p, "ni_analog_write");
    ASSERT_NIL(p.error());
    auto mock = std::make_shared<daqmx::MockAPI>();
    const auto dmx = std::make_shared<daqmx::SugaredAPI>(mock);
    EXPECT_EQ(cfg.daqmx_tasks(), (std::vector<std::vector<std::size_t>>{{0}, {1}}));
    ASSERT_NIL(cfg.apply(dmx, nullptr, {0, 1}));
    const auto calls = mock->calls_to("CreateAOFuncGenChan");
    ASSERT_EQ(calls.size(), 2);
    EXPECT_EQ(calls[0]["args"]["physicalChannel"], "cDAQ1Mod1/ao0");
    EXPECT_EQ(calls[1]["args"]["physicalChannel"], "cDAQ1Mod2/ao1");
}

/// @brief a config of one analog output of 0 to 5 V with a scale, and its errors.
struct ScaledOutputConfig {
    std::unique_ptr<x::json::Parser> parser;
    std::unique_ptr<WriteTaskConfig> cfg;
    synnax::channel::Channel cmd;

    /// @brief parses the config against a Core that holds only scale. The output names
    /// the scale with key.
    void parse(const synnax::scale::Scale &scale, const synnax::scale::Key key) {
        const auto client = std::make_shared<synnax::Synnax>(new_test_client());
        client->scales = synnax::scale::testutil::client({scale});
        const auto rack = ASSERT_NIL_P(client->racks.create("cat"));
        const auto dev = create_device(client, rack.key, "NI 9263");
        const auto create_channel = [&](const std::string &name) {
            return client->channels
                .create(make_unique_channel_name(name), x::telem::FLOAT64_T, true);
        };
        const auto state = ASSERT_NIL_P(create_channel("state"));
        this->cmd = ASSERT_NIL_P(create_channel("cmd"));
        auto output = ao_voltage_channel(dev, "ao0", 0, 5, state.key, this->cmd.key);
        output["scale"] = key.to_string();
        this->parser = std::make_unique<x::json::Parser>(x::json::json{
            {"state_rate", 25},
            {"channels", x::json::json::array({output})}
        });
        this->cfg = std::make_unique<WriteTaskConfig>(
            client,
            *this->parser,
            "ni_analog_write"
        );
    }
};

/// @brief it should invert the scale of an output over the range of the output.
TEST(WriteTaskConfigTest, testInvertsTheScaleOfAnOutput) {
    const auto scale = synnax::scale::testutil::line(100);
    ScaledOutputConfig out;
    ASSERT_NO_FATAL_FAILURE(out.parse(scale, scale.key));
    ASSERT_NIL(out.parser->error());
    const auto &inverse = out.cfg->channels.at(out.cmd.key)->inverse;
    ASSERT_TRUE(inverse.has_value());
    EXPECT_EQ(inverse.value().values().upper, 500);
    EXPECT_EQ(inverse.value().evaluate(250), 2.5);
}

/// @brief it should refuse an output whose scale does not exist, and name its channel.
TEST(WriteTaskConfigTest, testRefusesAnOutputWithAMissingScale) {
    ScaledOutputConfig out;
    ASSERT_NO_FATAL_FAILURE(
        out.parse(synnax::scale::testutil::line(100), x::uuid::create())
    );
    ASSERT_OCCURRED_AS(out.parser->error(), x::errors::VALIDATION);
    const auto errs = out.parser->error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    EXPECT_EQ(errs[0]["path"], "channels");
    EXPECT_EQ(
        errs[0]["message"],
        "The scale of channel " + out.cmd.name +
            " does not exist. Pick another scale for it."
    );
}

/// @brief it should refuse a write task that names no device.
TEST(WriteTaskConfigTest, testNoDevice) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto ch = func_gen_channel(0, synnax::ni::device::Device{});
    ch.erase("device");
    const x::json::json j{{"state_rate", 25}, {"channels", x::json::json::array({ch})}};
    auto p = x::json::Parser(j);
    const WriteTaskConfig cfg(client, p, "ni_analog_write");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    EXPECT_NE(p.error().message().find("must name a device"), std::string::npos);
}

/// @brief creates the config of a task of two outputs, on one port of the devices mod1
/// and mod2.
/// @param field the field that holds shared in both, "cmd_channel" or "state_channel".
x::json::json outputs_on_one_channel(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::string &field,
    const synnax::channel::Channel &shared
) {
    const auto rack = ASSERT_NIL_P(client->racks.create("cat"));
    const auto output = [&](const std::string &alias) {
        auto out = ao_voltage_channel(
            create_device(client, rack.key, "NI 9263", alias),
            alias,
            0,
            5,
            create_virtual_channel(*client, x::telem::FLOAT64_T).key,
            create_virtual_channel(*client, x::telem::FLOAT64_T).key
        );
        out[field] = shared.key;
        return out;
    };
    return {
        {"state_rate", 25},
        {"channels", x::json::json::array({output("mod1"), output("mod2")})}
    };
}

/// @brief expects a task to refuse two outputs that share the channel of field.
void expect_refuses_shared_channel(const std::string &field) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto shared = create_virtual_channel(*client, x::telem::FLOAT64_T);
    auto p = x::json::Parser(outputs_on_one_channel(client, field, shared));
    const WriteTaskConfig cfg(client, p, "ni_analog_write");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1) << errs.dump();
    EXPECT_EQ(errs[0]["path"], "channels.1." + field);
    EXPECT_EQ(
        errs[0]["message"],
        "mod1/ao0 and mod2/ao0 both use channel " + shared.name +
            ". Give each its own channel, or switch one off, then deploy the task."
    );
}

/// @brief it should refuse two outputs that take commands from one channel, instead of
/// dropping one of them.
TEST(WriteTaskConfigTest, testRefusesTwoOutputsOnOneCommandChannel) {
    expect_refuses_shared_channel("cmd_channel");
}

/// @brief it should refuse two outputs that write their state to one channel, instead
/// of leaving one of them with no state channel.
TEST(WriteTaskConfigTest, testRefusesTwoOutputsOnOneStateChannel) {
    expect_refuses_shared_channel("state_channel");
}

/// @brief it should accept two outputs on one channel when one of them is disabled.
TEST(WriteTaskConfigTest, testAcceptsADisabledEntryOnASharedChannel) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    for (const std::string field: {"cmd_channel", "state_channel"}) {
        const auto shared = create_virtual_channel(*client, x::telem::FLOAT64_T);
        auto j = outputs_on_one_channel(client, field, shared);
        j["channels"][1]["disabled"] = true;
        auto p = x::json::Parser(j);
        const WriteTaskConfig cfg(client, p, "ni_analog_write");
        ASSERT_NIL(p.error());
        EXPECT_EQ(cfg.channels.size(), 1);
    }
}

/// @brief it should name a digital output by its device, its port, and its line.
TEST(WriteTaskConfigTest, testNamesTheLinesOfDigitalOutputsOnOneChannel) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(client->racks.create("cat"));
    const auto dev = create_device(client, rack.key, "NI 9472");
    const auto cmd = create_virtual_channel(*client, x::telem::UINT8_T);
    const auto output = [&](const int line) {
        return x::json::json{
            {"type", "digital_output"},
            {"device", dev.key.to_string()},
            {"key", "line" + std::to_string(line)},
            {"port", 0},
            {"line", line},
            {"disabled", false},
            {"state_channel", create_virtual_channel(*client, x::telem::UINT8_T).key},
            {"cmd_channel", cmd.key}
        };
    };
    auto p = x::json::Parser(
        x::json::json{
            {"state_rate", 25},
            {"channels", x::json::json::array({output(3), output(4)})}
        }
    );
    const WriteTaskConfig cfg(client, p, "ni_digital_write");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errs = p.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1) << errs.dump();
    EXPECT_EQ(
        errs[0]["message"],
        "dev1/port0/line3 and dev1/port0/line4 both use channel " + cmd.name +
            ". Give each its own channel, or switch one off, then deploy the task."
    );
}

/// @brief it should give a function generator beside a commanded output no command or
/// state channel, and leave its write slot unused after the commanded value.
TEST_F(GeneratorWriteTest, testFunctionGeneratorIsNotCommanded) {
    ASSERT_EQ(cfg->output_channels(x::telem::FLOAT64_T).size(), 1);
    ASSERT_EQ(cfg->buf_indexes.size(), 1);
    EXPECT_EQ(cfg->buf_indexes.at(cmd_ch_1.key), 0);

    ctx = std::make_shared<driver::task::MockContext>(
        client,
        ::driver::outbox::testutil::open(client->statuses)
    );
    mock_writer_factory = std::make_shared<driver::pipeline::testutil::WriterFactory>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    constexpr double v = 3;
    reads->emplace_back(cmd_ch_1.key, x::telem::Series(v, x::telem::FLOAT64_T));
    mock_streamer_factory = pipeline::testutil::simple_streamer_factory(
        {cmd_ch_1.key},
        reads
    );
    auto written_data = std::make_shared<std::vector<std::vector<double>>>();
    auto wt = create_task(
        std::make_unique<hardware::mock::Writer<double>>(written_data)
    );
    wt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { wt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(mock_writer_factory->writes->size(), 2);
    wt->stop("stop_cmd", true);
    ASSERT_EQ(written_data->size(), 1);
    EXPECT_EQ(written_data->at(0), (std::vector<double>{3, 0}));
}

namespace {
const std::string AO_RANGE_ERROR = "Requested value is not a supported value for this "
                                   "property.\n\nProperty: DAQmx_AO_Min\nValue Must "
                                   "Be Greater Than: -10.0\nValue Must Be Less Than: "
                                   "10.0\n";

/// @brief a DAQmx API that fails Verify with DAQmx error text.
class RejectingAPI final : public testutil::ErrorTextAPI {
public:
    int32 TaskControl(TaskHandle, int32) override {
        return DAQmxErrorInvalidAttributeValue;
    }
};
}

/// @brief it should put a Verify error on the config index of the output that DAQmx
/// names, though DAQmx holds the commanded output first.
TEST_F(GeneratorWriteTest, testApplyPutsVerifyErrorAtConfigIndex) {
    auto api = std::make_shared<RejectingAPI>();
    api->error_text = AO_RANGE_ERROR + "Channel Name: channels_1\n";
    const auto err = cfg->apply(
        std::make_shared<daqmx::SugaredAPI>(api),
        nullptr,
        {0, 1}
    );
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    const auto fields = x::json::json::parse(err.data())["errors"];
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["path"], "channels.1.range.lower");
    EXPECT_EQ(fields[0]["message"], "Must be between -10 and 10");
}

/// @brief it should lead a range error on a function generator with its DAQmx channel
/// name, since a generator has no range field.
TEST_F(GeneratorWriteTest, testApplyPrefixesGeneratorRangeError) {
    auto api = std::make_shared<RejectingAPI>();
    api->error_text = AO_RANGE_ERROR + "Channel Name: channels_0\n";
    const auto err = cfg->apply(
        std::make_shared<daqmx::SugaredAPI>(api),
        nullptr,
        {0, 1}
    );
    EXPECT_FALSE(err.matches(x::errors::VALIDATION));
    EXPECT_EQ(err.data(), "channels_0: " + api->error_text);
}

/// @brief Test that an invalid channel type in the configuration is properly detected
/// and reported
TEST(WriteTaskConfigTest, testInvalidChannelType) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));

    // Create a device
    auto dev = create_device(client, rack.key, "PXI-6255", "dev1", "test_device");

    // Create state and command channels
    auto state_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("state_ch"),
        x::telem::FLOAT64_T
    ));
    auto cmd_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("cmd_ch"),
        x::telem::FLOAT64_T,
        true
    ));

    // Create a configuration with an invalid channel type
    x::json::json j{
        {"data_saving_disabled", true},
        {"state_rate", 25},
        {"channels",
         x::json::json::array(
             {{{"type", "INVALID_CHANNEL_TYPE"}, // Invalid channel type
               {"device", dev.key.to_string()},
               {"key", "output_key"},
               {"port", 0},
               {"disabled", false},
               {"range", {{"lower", 0}, {"upper", 1}}},
               {"state_channel", state_ch.key},
               {"cmd_channel", cmd_ch.key}}}
         )}
    };

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<WriteTaskConfig>(client, p, "ni_analog_write");

    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief runs write tasks on one device that write their states to one channel, each
/// writing to a live Core.
class SharedChannelWriteTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to each start.
    x::breaker::Breaker cancel;
    struct Run {
        std::shared_ptr<task::MockContext> ctx;
        std::shared_ptr<pipeline::testutil::CoreWriterFactory> writers;
        std::unique_ptr<common::WriteTask> write_task;
    };

    std::shared_ptr<synnax::Synnax> client;
    synnax::rack::Rack rack;
    synnax::ni::device::Device dev;
    synnax::channel::Channel state;

    void SetUp() override {
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->state = create_stored_channel(*this->client, x::telem::FLOAT64_T);
        this->rack = ASSERT_NIL_P(this->client->racks.create("cat"));
        this->dev = create_device(this->client, this->rack.key, "PXI-6255");
    }

    void create_task(const std::string &name, const int port, Run &run) {
        const auto cmd = ASSERT_NIL_P(this->client->channels.create(
            make_unique_channel_name("cmd"),
            x::telem::FLOAT64_T,
            true
        ));
        auto task = synnax::task::Task{
            .name = make_unique_channel_name(name),
            .type = "ni_analog_write"
        };
        ASSERT_NIL(this->rack.tasks.create(task));
        const x::json::json j{
            {"data_saving_disabled", false},
            {"state_rate", 25},
            {"channels",
             x::json::json::array({
                 ao_voltage_channel(
                     this->dev,
                     "output_key",
                     port,
                     1,
                     this->state.key,
                     cmd.key
                 ),
             })}
        };
        auto p = x::json::Parser(j);
        WriteTaskConfig cfg(this->client, p, "ni_analog_write");
        ASSERT_NIL(p.error());
        WriteTaskSink<double>::MakeHardware make_hw = [](const WriteTaskConfig &)
            -> std::pair<std::unique_ptr<hardware::Writer<double>>, x::errors::Error> {
            return {
                std::make_unique<hardware::mock::Writer<double>>(
                    std::make_shared<std::vector<std::vector<double>>>()
                ),
                x::errors::NIL,
            };
        };
        run.ctx = std::make_shared<task::MockContext>(
            this->client,
            ::driver::outbox::testutil::open(this->client->statuses)
        );
        run.writers = std::make_shared<pipeline::testutil::CoreWriterFactory>(
            this->client
        );
        run.write_task = std::make_unique<common::WriteTask>(
            task,
            run.ctx,
            x::breaker::default_config(task.name),
            std::make_unique<WriteTaskSink<double>>(
                std::move(cfg),
                std::move(make_hw),
                nullptr,
                task,
                common::OutputClaims()
            ),
            run.writers,
            pipeline::testutil::simple_streamer_factory(
                {cmd.key},
                std::make_shared<std::vector<x::telem::Frame>>()
            )
        );
    }
};

/// @brief a second task on a running task's state channel should fail and name that
/// task.
TEST_F(SharedChannelWriteTest, testSecondTaskFails) {
    Run first, second;
    this->create_task("first_task", 0, first);
    this->create_task("second_task", 1, second);
    first.write_task->start("start_first", this->cancel);
    x::defer::defer stop([&] { first.write_task->stop("stop_first", true); });
    ASSERT_EVENTUALLY_EQ(
        first.writers->writers_open.load(std::memory_order_acquire),
        1
    );
    second.write_task->start("start_second", this->cancel);
    x::defer::defer stop_second([&] { second.write_task->stop("stop_second", true); });
    ASSERT_EVENTUALLY_GE(second.ctx->snapshot().size(), 2);
    const auto failed = second.ctx->snapshot().back();
    EXPECT_EQ(failed.variant, synnax::status::VARIANT_ERROR);
    EXPECT_FALSE(failed.details.running);
    EXPECT_TRUE(failed.description.contains("first_task"));
    EXPECT_TRUE(failed.description.contains("no control authority"));
    EXPECT_EQ(second.writers->writers_open.load(), 0);
    for (const auto &status: first.ctx->snapshot())
        EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR);
    first.write_task->stop("stop_first", true);
}

/// @brief a task should reopen its writer after a stop, and a stopped task should
/// leave the state channel free for another task.
TEST_F(SharedChannelWriteTest, testRestartIgnoresReleasedWriter) {
    Run first, second;
    this->create_task("first_task", 0, first);
    this->create_task("second_task", 1, second);
    for (size_t i = 1; i <= 3; i++) {
        first.write_task->start("start_first", this->cancel);
        x::defer::defer stop([&] { first.write_task->stop("stop_first", true); });
        ASSERT_EVENTUALLY_EQ(
            first.writers->writers_open.load(std::memory_order_acquire),
            i
        );
    }
    second.write_task->start("start_second", this->cancel);
    x::defer::defer stop_second([&] { second.write_task->stop("stop_second", true); });
    ASSERT_EVENTUALLY_EQ(
        second.writers->writers_open.load(std::memory_order_acquire),
        1
    );
    second.write_task->stop("stop_second", true);
    for (const auto &status: first.ctx->snapshot())
        EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR) << status.description;
    for (const auto &status: second.ctx->snapshot())
        EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR) << status.description;
}

namespace {
/// @brief returns a config of the task type with two outputs. Output k takes commands
/// from channel k, named cmd_k, and writes its state to channel k + 10.
WriteTaskConfig create_two_output_config(
    const std::string &type,
    const x::telem::DataType &state_type
) {
    x::json::Parser p(x::json::json{{"channels", x::json::json::array()}});
    WriteTaskConfig cfg(nullptr, p, type);
    for (const synnax::channel::Key key: {1, 2}) {
        auto out = std::make_unique<channel::Output>();
        out->dev_key = x::uuid::create();
        out->cmd_ch_key = key;
        out->cmd_ch_name = "cmd_" + std::to_string(key);
        out->state_ch = {.key = key + 10, .data_type = state_type};
        cfg.buf_indexes[key] = cfg.channels.size();
        cfg.channels[key] = std::move(out);
    }
    return cfg;
}

/// @brief a DAQmx API whose task holds a set number of DAQmx channels, as when a
/// device location names a channel list.
class ChannelCountAPI final : public daqmx::MockAPI {
public:
    uInt32 channels = 0;

    int32 GetTaskAttributeUInt32(
        TaskHandle task,
        const int32 attribute,
        uInt32 *value
    ) override {
        MockAPI::GetTaskAttributeUInt32(task, attribute, value);
        if (attribute == DAQmx_Task_NumChans) *value = this->channels;
        return 0;
    }
};

/// @brief it should refuse an output that makes more DAQmx channels than one, since a
/// write gives DAQmx one value for each output.
TEST(WriteTaskConfigTest, testApplyRefusesOutputWithManyDAQmxChannels) {
    auto api = std::make_shared<ChannelCountAPI>();
    api->channels = 4;
    auto cfg = create_two_output_config("ni_analog_write", x::telem::FLOAT64_T);
    cfg.channels[1]->path = "channels.0";
    const auto err = cfg.apply(
        std::make_shared<daqmx::SugaredAPI>(api),
        nullptr,
        {0, 1}
    );
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    const auto fields = x::json::json::parse(err.data())["errors"];
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["path"], "channels.0");
    EXPECT_NE(
        fields[0]["message"].get<std::string>().find(
            "names more than one physical channel"
        ),
        std::string::npos
    );
    EXPECT_TRUE(api->calls_to("TaskControl").empty());
}

/// @brief it should apply the outputs when DAQmx holds one channel for each.
TEST(WriteTaskConfigTest, testApplyAcceptsOneDAQmxChannelPerOutput) {
    auto api = std::make_shared<ChannelCountAPI>();
    api->channels = 1;
    ASSERT_NIL(create_two_output_config("ni_analog_write", x::telem::FLOAT64_T)
                   .apply(std::make_shared<daqmx::SugaredAPI>(api), nullptr, {0}));
}

/// @returns a sink of cfg that writes to hw and claims its outputs for task.
template<typename T>
std::unique_ptr<WriteTaskSink<T>> create_sink(
    WriteTaskConfig cfg,
    const std::shared_ptr<hardware::mock::Writer<T>> &hw,
    synnax::task::Task task = {},
    common::OutputClaims outputs = {}
) {
    return std::make_unique<WriteTaskSink<T>>(
        std::move(cfg),
        [hw](const WriteTaskConfig &)
            -> std::pair<std::unique_ptr<hardware::Writer<T>>, x::errors::Error> {
            return {
                std::make_unique<hardware::mock::SharedWriter<T>>(hw),
                x::errors::NIL
            };
        },
        nullptr,
        std::move(task),
        std::move(outputs)
    );
}
}

/// @brief it should give each output its command channel, the name and the unit of the
/// channel, and the data type that the hardware takes.
TEST_F(SingleChannelAnalogWriteTest, testOutputsNameTheirCommandChannels) {
    parse_config();
    const auto outs = cfg->output_channels(x::telem::FLOAT64_T);
    ASSERT_EQ(outs.size(), 2);
    for (const auto &cmd: {cmd_ch_1, cmd_ch_2}) {
        const auto out = std::ranges::find_if(outs, [&](const auto &o) {
            return o.command == cmd.key;
        });
        ASSERT_NE(out, outs.end());
        EXPECT_EQ(out->name, cmd.name);
        EXPECT_EQ(out->unit.text, cmd.unit);
        EXPECT_EQ(out->unit.key, cmd.unit_key);
        EXPECT_EQ(out->data_type, x::telem::FLOAT64_T);
    }
}

/// @brief it should not keep a command that DAQmx rejects as out of bounds in the write
/// buffer, where it would fail every later command to the other channels.
TEST(WriteTaskSinkTest, testOutOfBoundsCommandIsNotWrittenAgain) {
    auto written = std::make_shared<std::vector<std::vector<double>>>();
    auto hw = std::make_shared<hardware::mock::Writer<double>>(
        written,
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{daqmx::ANALOG_WRITE_OUT_OF_BOUNDS, x::errors::NIL}
    );
    const auto sink = create_sink(
        create_two_output_config("ni_analog_write", x::telem::FLOAT64_T),
        hw
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame rejected(1, x::telem::Series(5.0));
    ASSERT_NIL(s.write(rejected));
    x::telem::Frame accepted(2, x::telem::Series(1.0));
    ASSERT_NIL(s.write(accepted));
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 2);
    EXPECT_EQ(written->at(0), (std::vector<double>{5, 0}));
    EXPECT_EQ(written->at(1), (std::vector<double>{0, 1}));
    EXPECT_EQ(hw->wait_call_count.load(), 0);
}

/// @brief it should warn with the channel and the value of a command that DAQmx
/// refuses as out of range, keep the old state, and clear the warning at the next
/// write that DAQmx accepts.
TEST(WriteTaskSinkTest, testOutOfRangeCommandWarns) {
    auto hw = std::make_shared<hardware::mock::Writer<double>>(
        std::make_shared<std::vector<std::vector<double>>>(),
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{daqmx::ANALOG_WRITE_OUT_OF_BOUNDS, x::errors::NIL}
    );
    const auto sink = create_sink(
        create_two_output_config("ni_analog_write", x::telem::FLOAT64_T),
        hw
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame refused(1, x::telem::Series(12.5));
    ASSERT_NIL(s.write(refused));
    const auto warning = s.take_warning();
    EXPECT_EQ(warning.message, "Skipped out-of-range command");
    EXPECT_NE(warning.description.find("12.5 for channel cmd_1"), std::string::npos);
    {
        std::lock_guard lock(s.chan_state_lock);
        EXPECT_EQ(std::get<double>(s.chan_state.at(11)), 0);
    }
    x::telem::Frame accepted(1, x::telem::Series(1.0));
    ASSERT_NIL(s.write(accepted));
    EXPECT_TRUE(s.take_warning().empty());
    {
        std::lock_guard lock(s.chan_state_lock);
        EXPECT_EQ(std::get<double>(s.chan_state.at(11)), 1);
    }
    ASSERT_NIL(s.stop());
}

/// @brief it should write the other outputs of a write that DAQmx refuses as out of
/// range, and warn with only the output that DAQmx refuses alone.
TEST(WriteTaskSinkTest, testOutOfRangeCommandKeepsOtherOutputs) {
    auto written = std::make_shared<std::vector<std::vector<double>>>();
    auto hw = std::make_shared<hardware::mock::Writer<double>>(
        written,
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{
            daqmx::ANALOG_WRITE_OUT_OF_BOUNDS,
            daqmx::ANALOG_WRITE_OUT_OF_BOUNDS,
            x::errors::NIL
        }
    );
    const auto sink = create_sink(
        create_two_output_config("ni_analog_write", x::telem::FLOAT64_T),
        hw
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame both(2);
    both.emplace(1, x::telem::Series(99.0));
    both.emplace(2, x::telem::Series(2.0));
    ASSERT_NIL(s.write(both));
    const auto warning = s.take_warning();
    EXPECT_NE(warning.description.find("99 for channel cmd_1"), std::string::npos);
    EXPECT_EQ(warning.description.find("cmd_2"), std::string::npos);
    {
        std::lock_guard lock(s.chan_state_lock);
        EXPECT_EQ(std::get<double>(s.chan_state.at(11)), 0);
        EXPECT_EQ(std::get<double>(s.chan_state.at(12)), 2);
    }
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 3);
    EXPECT_EQ(written->at(1), (std::vector<double>{99, 0}));
    EXPECT_EQ(written->at(2), (std::vector<double>{0, 2}));
}

/// @brief it should return an error other than out of range from the writes of each
/// output alone, keep the state of the outputs that DAQmx took, and put back the
/// others.
TEST(WriteTaskSinkTest, testOutOfRangeRetryReturnsOtherError) {
    auto written = std::make_shared<std::vector<std::vector<double>>>();
    auto hw = std::make_shared<hardware::mock::Writer<double>>(
        written,
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{
            daqmx::ANALOG_WRITE_OUT_OF_BOUNDS,
            x::errors::NIL,
            daqmx::DEVICE_DISCONNECTED
        }
    );
    const auto sink = create_sink(
        create_two_output_config("ni_analog_write", x::telem::FLOAT64_T),
        hw
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame both(2);
    both.emplace(1, x::telem::Series(3.0));
    both.emplace(2, x::telem::Series(4.0));
    ASSERT_OCCURRED_AS(s.write(both), daqmx::TEMPORARILY_UNREACHABLE);
    {
        std::lock_guard lock(s.chan_state_lock);
        EXPECT_EQ(std::get<double>(s.chan_state.at(11)), 3);
        EXPECT_EQ(std::get<double>(s.chan_state.at(12)), 0);
    }
    ASSERT_EQ(written->size(), 3);
    EXPECT_EQ(written->at(1), (std::vector<double>{3, 0}));
    EXPECT_EQ(written->at(2), (std::vector<double>{3, 4}));
}

/// @brief it should keep the warning of a command that does not convert when DAQmx
/// refuses another command of the same write as out of range.
TEST(WriteTaskSinkTest, testOutOfRangeKeepsInvalidCommandWarning) {
    auto hw = std::make_shared<hardware::mock::Writer<double>>(
        std::make_shared<std::vector<std::vector<double>>>(),
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{daqmx::ANALOG_WRITE_OUT_OF_BOUNDS}
    );
    const auto sink = create_sink(
        create_two_output_config("ni_analog_write", x::telem::FLOAT64_T),
        hw
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame mixed(2);
    mixed.emplace(1, x::telem::Series(std::string("open")));
    mixed.emplace(2, x::telem::Series(99.0));
    ASSERT_NIL(s.write(mixed));
    const auto warning = s.take_warning();
    EXPECT_EQ(warning.message, "Skipped invalid and out-of-range commands");
    EXPECT_NE(warning.description.find("channel cmd_1"), std::string::npos);
    EXPECT_NE(warning.description.find("99 for channel cmd_2"), std::string::npos);
    ASSERT_NIL(s.stop());
}

/// @brief it should give an output with no command the value in its range nearest to
/// 0, so that DAQmx does not refuse a write to another output.
TEST(WriteTaskSinkTest, testOutputWithNoCommandWritesValueInRange) {
    auto written = std::make_shared<std::vector<std::vector<double>>>();
    auto hw = std::make_shared<hardware::mock::Writer<double>>(written);
    auto cfg = create_two_output_config("ni_analog_write", x::telem::FLOAT64_T);
    ::synnax::ni::AOCurrentChannel current;
    current.range = {.lower = 0.004, .upper = 0.02};
    cfg.channels[2]->channel = ::synnax::ni::AOChannel(current);
    const auto sink = create_sink(std::move(cfg), hw);
    common::Sink &s = *sink;
    {
        std::lock_guard lock(s.chan_state_lock);
        EXPECT_EQ(std::get<double>(s.chan_state.at(12)), 0.004);
    }
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame first(1, x::telem::Series(3.0));
    ASSERT_NIL(s.write(first));
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<double>{3, 0.004}));
}

namespace {
/// @returns the inverse of the line slope * x + offset over 0 to 5 V.
x::curve::Inverse inverse_line(const double slope, const double offset = 0) {
    return ASSERT_NIL_P(
        x::curve::Inverse::make(
            x::curve::LinearCurve{.slope = slope, .offset = offset},
            {.lower = 0, .upper = 5}
        )
    );
}
}

/// @brief it should write the signal that gives the command of an output with a scale,
/// echo the command, and leave the other output as it is.
TEST(WriteTaskSinkTest, testScaledOutputWritesItsSignal) {
    auto written = std::make_shared<std::vector<std::vector<double>>>();
    auto hw = std::make_shared<hardware::mock::Writer<double>>(written);
    auto cfg = create_two_output_config("ni_analog_write", x::telem::FLOAT64_T);
    cfg.channels[1]->inverse = inverse_line(100);
    const auto sink = create_sink(std::move(cfg), hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame both(2);
    both.emplace(1, x::telem::Series(250.0));
    both.emplace(2, x::telem::Series(4.0));
    ASSERT_NIL(s.write(both));
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<double>{2.5, 4}));
    std::lock_guard lock(s.chan_state_lock);
    EXPECT_EQ(std::get<double>(s.chan_state.at(11)), 250);
    EXPECT_EQ(std::get<double>(s.chan_state.at(12)), 4);
}

/// @brief it should not write a command that no signal of its output gives, warn with
/// the commands that the output takes, and write the other output.
TEST(WriteTaskSinkTest, testScaledCommandPastTheRangeWarns) {
    auto written = std::make_shared<std::vector<std::vector<double>>>();
    auto hw = std::make_shared<hardware::mock::Writer<double>>(written);
    auto cfg = create_two_output_config("ni_analog_write", x::telem::FLOAT64_T);
    cfg.channels[1]->inverse = inverse_line(100);
    const auto sink = create_sink(std::move(cfg), hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame both(2);
    both.emplace(1, x::telem::Series(600.0));
    both.emplace(2, x::telem::Series(4.0));
    ASSERT_NIL(s.write(both));
    const auto warning = s.take_warning();
    EXPECT_EQ(warning.message, "Skipped out-of-range command");
    EXPECT_NE(
        warning.description.find(
            "600 for channel cmd_1, which takes 0 to 500 through its scale."
        ),
        std::string::npos
    ) << warning.description;
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<double>{0, 4}));
    std::lock_guard lock(s.chan_state_lock);
    EXPECT_EQ(std::get<double>(s.chan_state.at(11)), 0);
    EXPECT_EQ(std::get<double>(s.chan_state.at(12)), 4);
}

/// @brief it should give a scaled output with no command the signal of the command
/// nearest to 0.
TEST(WriteTaskSinkTest, testScaledOutputWithNoCommandWritesTheSignalNearestToZero) {
    auto written = std::make_shared<std::vector<std::vector<double>>>();
    auto hw = std::make_shared<hardware::mock::Writer<double>>(written);
    auto cfg = create_two_output_config("ni_analog_write", x::telem::FLOAT64_T);
    cfg.channels[2]->inverse = inverse_line(-20, 110);
    const auto sink = create_sink(std::move(cfg), hw);
    common::Sink &s = *sink;
    {
        std::lock_guard lock(s.chan_state_lock);
        EXPECT_EQ(std::get<double>(s.chan_state.at(12)), 10);
    }
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame first(1, x::telem::Series(3.0));
    ASSERT_NIL(s.write(first));
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<double>{3, 5}));
}

namespace {
/// @brief returns the configuration of an analog write task with two outputs, on
/// devices dev1 and dev2. The outputs take commands on channels 1 and 2, named cmd_1
/// and cmd_2, and write their state to channels 11 and 12.
WriteTaskConfig two_output_config(const x::telem::Rate execution_rate) {
    x::json::Parser p(x::json::json{{"channels", x::json::json::array()}});
    WriteTaskConfig cfg(nullptr, p, "ni_analog_write");
    cfg.execution_rate = execution_rate;
    for (const synnax::channel::Key key: {1, 2}) {
        auto out = std::make_unique<channel::Output>();
        out->dev_key = x::uuid::create();
        out->cmd_ch_key = key;
        out->cmd_ch_name = "cmd_" + std::to_string(key);
        out->state_ch = {.key = key + 10, .data_type = x::telem::FLOAT64_T};
        out->dev_loc = "dev" + std::to_string(key);
        cfg.buf_indexes[key] = cfg.channels.size();
        cfg.channels[key] = std::move(out);
    }
    return cfg;
}

/// @brief returns a sink of cfg that writes to hw, by default at 1 kHz.
std::unique_ptr<WriteTaskSink<double>> clocked_sink(
    const std::shared_ptr<hardware::Writer<double>> &hw,
    WriteTaskConfig cfg = two_output_config(x::telem::Rate(1000))
) {
    return std::make_unique<WriteTaskSink<double>>(
        std::move(cfg),
        [hw](const WriteTaskConfig &)
            -> std::pair<std::unique_ptr<hardware::Writer<double>>, x::errors::Error> {
            return {
                std::make_unique<hardware::mock::SharedWriter<double>>(hw),
                x::errors::NIL
            };
        },
        std::make_shared<x::thread::rt::Manager>(),
        synnax::task::Task{},
        common::OutputClaims()
    );
}

/// @brief returns a frame that commands value on the channel with key.
x::telem::Frame command(const synnax::channel::Key key, const double value) {
    return {key, x::telem::Series(value)};
}

/// @brief returns the state the sink reports for the state channel with key.
double state_of(common::Sink &sink, const synnax::channel::Key key) {
    std::lock_guard lock(sink.chan_state_lock);
    return std::get<double>(sink.chan_state.at(key));
}

/// @brief forwards to a mock writer, and calls during_write inside each write after
/// the mock takes the values.
class HookedWriter final : public hardware::Writer<double> {
    std::shared_ptr<hardware::mock::Writer<double>> mock;
    std::function<void()> during_write;

public:
    HookedWriter(
        std::shared_ptr<hardware::mock::Writer<double>> mock,
        std::function<void()> during_write
    ):
        mock(std::move(mock)), during_write(std::move(during_write)) {}

    x::errors::Error start() override { return this->mock->start(); }
    x::errors::Error stop() override { return this->mock->stop(); }
    x::errors::Error abort() override { return this->mock->abort(); }
    x::errors::Error write(const std::vector<double> &data) override {
        auto err = this->mock->write(data);
        this->during_write();
        return err;
    }
    std::pair<bool, x::errors::Error> wait(const x::telem::TimeSpan timeout) override {
        return this->mock->wait(timeout);
    }
};
}

/// @brief it should run all the outputs of a clocked task as one DAQmx task, so that
/// one clock applies them together.
TEST(WriteTaskConfigTest, testClockedOutputsShareOneDAQmxTask) {
    EXPECT_EQ(
        two_output_config(x::telem::Rate(1000)).daqmx_tasks(),
        (std::vector<std::vector<std::size_t>>{{0, 1}})
    );
    EXPECT_EQ(
        two_output_config(x::telem::Rate(0)).daqmx_tasks(),
        (std::vector<std::vector<std::size_t>>{{0}, {1}})
    );
}

/// @brief it should give a clocked task a hardware timed single point sample clock at
/// its execution rate.
TEST(WriteTaskConfigTest, testClockedTaskConfiguresSampleClock) {
    const auto api = std::make_shared<daqmx::MockAPI>();
    const auto dmx = std::make_shared<daqmx::SugaredAPI>(api);
    ASSERT_NIL(two_output_config(x::telem::Rate(1000)).apply(dmx, nullptr, {}));
    const auto calls = api->calls_to("CfgSampClkTiming");
    ASSERT_EQ(calls.size(), 1);
    EXPECT_EQ(calls[0]["args"]["rate"], 1000.0);
    EXPECT_EQ(calls[0]["args"]["sampleMode"], DAQmx_Val_HWTimedSinglePoint);
    EXPECT_EQ(calls[0]["args"]["sampsPerChan"], 1);
    ASSERT_NIL(two_output_config(x::telem::Rate(0)).apply(dmx, nullptr, {}));
    EXPECT_EQ(api->calls_to("CfgSampClkTiming").size(), 1);
}

/// @brief it should put a sample clock rate that DAQmx rejects on the execution rate
/// field of a clocked task.
TEST(WriteTaskConfigTest, testClockedApplyPutsRateErrorOnExecutionRate) {
    auto api = std::make_shared<RejectingAPI>();
    api->error_text = "Requested value is not a supported value for this "
                      "property.\n\nProperty: DAQmx_SampClk_Rate\nRequested Value: "
                      "2.0e6\nMaximum Value: 1.0e6\nMinimum Value: 1.0\n";
    const auto err = two_output_config(x::telem::Rate(2e6))
                         .apply(std::make_shared<daqmx::SugaredAPI>(api), nullptr, {});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    const auto fields = x::json::json::parse(err.data())["errors"];
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["path"], "execution_rate");
    EXPECT_EQ(fields[0]["message"], "Must be between 1 and 1000000");
}

/// @brief it should write a command to a clocked sink once, wait for the tick that
/// applies it, and report the commanded state.
TEST(WriteTaskSinkTest, testClockedWriteWaitsForTickAfterEachWrite) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto hw = std::make_shared<hardware::mock::Writer<double>>(written);
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto fr = command(1, 3);
    ASSERT_NIL(s.write(fr));
    EXPECT_EQ(state_of(s, 11), 3);
    ASSERT_EVENTUALLY_EQ(hw->wait_call_count.load(), 1);
    ASSERT_NIL(s.stop());
    EXPECT_EQ(hw->write_call_count.load(), 1);
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<double>{3, 0}));
}

/// @brief it should write the latest value of each output of a clocked sink once per
/// tick, so commands that one tick replaces never reach the outputs.
TEST(WriteTaskSinkTest, testClockedWriteSendsLatestValuesOncePerTick) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto hw = std::make_shared<hardware::mock::Writer<double>>(written);
    hw->wait_responses = {{.blocks = true}};
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto first = command(1, 1);
    ASSERT_NIL(s.write(first));
    ASSERT_TRUE(hw->wait_until_waiting(std::chrono::seconds(5)));
    for (const auto &[key, value]:
         std::vector<std::pair<synnax::channel::Key, double>>{{1, 2}, {2, 5}, {1, 3}}) {
        auto fr = command(key, value);
        ASSERT_NIL(s.write(fr));
    }
    hw->tick();
    ASSERT_EVENTUALLY_EQ(hw->write_call_count.load(), 2);
    ASSERT_TRUE(hw->wait_until_waiting(std::chrono::seconds(5)));
    hw->tick();
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 2);
    EXPECT_EQ(written->at(0), (std::vector<double>{1, 0}));
    EXPECT_EQ(written->at(1), (std::vector<double>{3, 5}));
}

/// @brief it should show a failed clocked write at once, put the state back to the
/// last written values, and return the error from the next write, which it still
/// stages.
TEST(WriteTaskSinkTest, testClockedWriteErrorShowsAtOnce) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto hw = std::make_shared<hardware::mock::Writer<double>>(
        written,
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL, daqmx::DEVICE_DISCONNECTED, x::errors::NIL}
    );
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto accepted = command(1, 1);
    ASSERT_NIL(s.write(accepted));
    ASSERT_EVENTUALLY_EQ(hw->wait_call_count.load(), 1);
    auto refused = command(1, 2);
    ASSERT_NIL(s.write(refused));
    ASSERT_EVENTUALLY_EQ(s.held_warning().message, "Failed to write commands");
    EXPECT_EQ(state_of(s, 11), 1);
    auto next = command(1, 4);
    ASSERT_OCCURRED_AS(s.write(next), daqmx::TEMPORARILY_UNREACHABLE);
    EXPECT_TRUE(s.held_warning().empty());
    EXPECT_EQ(state_of(s, 11), 4);
    ASSERT_EVENTUALLY_EQ(hw->wait_call_count.load(), 2);
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 3);
    EXPECT_EQ(written->at(2), (std::vector<double>{4, 0}));
}

/// @brief it should return from flush the error of a clocked write that no later
/// write returned, such as a safe-state command sent right before the stop.
TEST(WriteTaskSinkTest, testClockedFlushReturnsErrorOfLastWrite) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto hw = std::make_shared<hardware::mock::Writer<double>>(
        written,
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{daqmx::DEVICE_DISCONNECTED}
    );
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto safe = command(1, 0);
    ASSERT_NIL(s.write(safe));
    ASSERT_OCCURRED_AS(s.flush(), daqmx::TEMPORARILY_UNREACHABLE);
    EXPECT_TRUE(s.held_warning().empty());
    ASSERT_NIL(s.stop());
}

/// @brief it should clear the error of a failed clocked write once a later write
/// succeeds, so that flush does not return an error the outputs no longer have.
TEST(WriteTaskSinkTest, testClockedWriteAfterFailedWriteClearsError) {
    const auto hw = std::make_shared<hardware::mock::Writer<double>>();
    hw->wait_responses = {{.error = daqmx::DEVICE_DISCONNECTED, .blocks = true}, {}};
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto first = command(1, 1);
    ASSERT_NIL(s.write(first));
    ASSERT_TRUE(hw->wait_until_waiting(std::chrono::seconds(5)));
    auto second = command(1, 2);
    ASSERT_NIL(s.write(second));
    hw->tick();
    ASSERT_EVENTUALLY_EQ(hw->wait_call_count.load(), 2);
    ASSERT_EVENTUALLY_TRUE(s.held_warning().empty());
    ASSERT_NIL(s.flush());
    ASSERT_NIL(s.stop());
    EXPECT_EQ(state_of(s, 11), 2);
}

/// @brief it should put back the value and state of an output that a clocked write
/// refused, and write a command staged during that write with the last written values
/// of the other outputs.
TEST(WriteTaskSinkTest, testClockedRefusedValueIsNotWrittenAgain) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto mock = std::make_shared<hardware::mock::Writer<double>>(
        written,
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL, daqmx::ANALOG_WRITE_OUT_OF_BOUNDS, x::errors::NIL}
    );
    common::Sink *sp = nullptr;
    const auto hooked = std::make_shared<HookedWriter>(mock, [&sp, &mock] {
        if (mock->write_call_count.load() != 2) return;
        auto fr = command(2, 5);
        EXPECT_NIL(sp->write(fr));
    });
    const auto sink = clocked_sink(hooked);
    common::Sink &s = *sink;
    sp = &s;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto accepted = command(1, 1);
    ASSERT_NIL(s.write(accepted));
    ASSERT_EVENTUALLY_EQ(mock->wait_call_count.load(), 1);
    auto refused = command(1, 99);
    ASSERT_NIL(s.write(refused));
    ASSERT_EVENTUALLY_EQ(mock->wait_call_count.load(), 2);
    // Joins the loop thread, which clears the warning after the wait returns.
    ASSERT_NIL(s.flush());
    EXPECT_TRUE(s.held_warning().empty());
    EXPECT_EQ(state_of(s, 11), 1);
    EXPECT_EQ(state_of(s, 12), 5);
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 3);
    EXPECT_EQ(written->at(1), (std::vector<double>{99, 0}));
    EXPECT_EQ(written->at(2), (std::vector<double>{1, 5}));
}

/// @brief it should hold a warning with the channel and the value of a command that a
/// clocked write refuses as out of range until a later write succeeds.
TEST(WriteTaskSinkTest, testClockedOutOfRangeCommandWarns) {
    const auto mock = std::make_shared<hardware::mock::Writer<double>>(
        std::make_shared<std::vector<std::vector<double>>>(),
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{daqmx::ANALOG_WRITE_OUT_OF_BOUNDS, x::errors::NIL}
    );
    const auto sink = clocked_sink(mock);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto refused = command(2, 42);
    ASSERT_NIL(s.write(refused));
    ASSERT_EVENTUALLY_EQ(s.held_warning().message, "Skipped out-of-range command");
    EXPECT_NE(
        s.held_warning().description.find("42 for channel cmd_2"),
        std::string::npos
    );
    EXPECT_EQ(state_of(s, 12), 0);
    auto accepted = command(2, 3);
    ASSERT_NIL(s.write(accepted));
    ASSERT_NIL(s.flush());
    EXPECT_TRUE(s.held_warning().empty());
    ASSERT_NIL(s.stop());
    EXPECT_EQ(mock->wait_call_count.load(), 1);
    EXPECT_EQ(state_of(s, 12), 3);
}

/// @brief it should write the signal of a scaled output at each tick, and hold a
/// warning for a command that no signal of the output gives.
TEST(WriteTaskSinkTest, testClockedScaledOutputWritesItsSignal) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto mock = std::make_shared<hardware::mock::Writer<double>>(written);
    auto cfg = two_output_config(x::telem::Rate(1000));
    cfg.channels[1]->inverse = inverse_line(100);
    const auto sink = clocked_sink(mock, std::move(cfg));
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto taken = command(1, 250);
    ASSERT_NIL(s.write(taken));
    ASSERT_EVENTUALLY_EQ(mock->wait_call_count.load(), 1);
    EXPECT_EQ(state_of(s, 11), 250);
    auto refused = command(1, 600);
    ASSERT_NIL(s.write(refused));
    ASSERT_EVENTUALLY_EQ(s.held_warning().message, "Skipped out-of-range command");
    EXPECT_EQ(state_of(s, 11), 250);
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<double>{2.5, 0}));
}

/// @brief it should keep the warning of a command that does not convert in the held
/// warning when a clocked write refuses another command of the same write.
TEST(WriteTaskSinkTest, testClockedOutOfRangeKeepsInvalidCommandWarning) {
    const auto mock = std::make_shared<hardware::mock::Writer<double>>(
        std::make_shared<std::vector<std::vector<double>>>(),
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{daqmx::ANALOG_WRITE_OUT_OF_BOUNDS}
    );
    const auto sink = clocked_sink(mock);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame mixed(2);
    mixed.emplace(1, x::telem::Series(std::string("open")));
    mixed.emplace(2, x::telem::Series(42.0));
    ASSERT_NIL(s.write(mixed));
    EXPECT_EQ(s.take_warning().message, "Skipped invalid command");
    ASSERT_NIL(s.flush());
    const auto held = s.held_warning();
    EXPECT_EQ(held.message, "Skipped invalid and out-of-range commands");
    EXPECT_NE(held.description.find("channel cmd_1"), std::string::npos);
    EXPECT_NE(held.description.find("42 for channel cmd_2"), std::string::npos);
    ASSERT_NIL(s.stop());
}

/// @brief it should show a missed tick of a clocked write that came right after the
/// last tick until the sink restarts.
TEST(WriteTaskSinkTest, testClockedLateBackToBackWriteHoldsMissedTicks) {
    const auto hw = std::make_shared<hardware::mock::Writer<double>>();
    hw->wait_responses = {{.blocks = true}, {.late = true}, {}};
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto first = command(1, 1);
    ASSERT_NIL(s.write(first));
    ASSERT_TRUE(hw->wait_until_waiting(std::chrono::seconds(5)));
    auto second = command(1, 2);
    ASSERT_NIL(s.write(second));
    hw->tick();
    ASSERT_EVENTUALLY_EQ(s.held_warning().message, MISSED_CLOCK_TICKS.message);
    auto third = command(1, 3);
    ASSERT_NIL(s.write(third));
    ASSERT_EVENTUALLY_EQ(hw->wait_call_count.load(), 3);
    EXPECT_EQ(s.held_warning(), MISSED_CLOCK_TICKS);
    ASSERT_NIL(s.stop());
    ASSERT_NIL(s.start("", cancel));
    EXPECT_TRUE(s.held_warning().empty());
    ASSERT_NIL(s.stop());
}

/// @brief it should keep the values of a clocked write that DAQmx flags as late after
/// an idle stretch, with no warning, since DAQmx still applies them.
TEST(WriteTaskSinkTest, testClockedLateWriteAfterIdleIsNotMissed) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto hw = std::make_shared<hardware::mock::Writer<double>>(
        written,
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{daqmx::WRITE_LATE, x::errors::NIL}
    );
    hw->wait_responses = {{.late = true}, {}};
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto fr = command(2, 7);
    ASSERT_NIL(s.write(fr));
    ASSERT_EVENTUALLY_EQ(hw->wait_call_count.load(), 1);
    EXPECT_TRUE(s.held_warning().empty());
    EXPECT_EQ(state_of(s, 12), 7);
    ASSERT_NIL(s.stop());
    EXPECT_TRUE(s.held_warning().empty());
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<double>{0, 7}));
}

/// @brief it should wait once per clocked write when DAQmx flags each wait as late,
/// since a late wait still returns at the tick that applies the write.
TEST(WriteTaskSinkTest, testClockedLateWaitWaitsOncePerWrite) {
    const auto hw = std::make_shared<hardware::mock::Writer<double>>();
    hw->wait_responses = {{.late = true}};
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    for (std::size_t i = 1; i <= 3; i++) {
        auto fr = command(1, static_cast<double>(i));
        ASSERT_NIL(s.write(fr));
        ASSERT_EVENTUALLY_EQ(hw->write_call_count.load(), i);
    }
    ASSERT_NIL(s.stop());
    EXPECT_EQ(hw->wait_call_count.load(), 3);
}

/// @brief it should keep the values of a clocked write that DAQmx reports as a second
/// write in one tick after a wait that reported it, since DAQmx still applies them.
TEST(WriteTaskSinkTest, testClockedWriteReportedAsMultipleWritesIsKept) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto hw = std::make_shared<hardware::mock::Writer<double>>(
        written,
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector{daqmx::MULTIPLE_WRITES_PER_CLOCK, x::errors::NIL}
    );
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto first = command(1, 1);
    ASSERT_NIL(s.write(first));
    ASSERT_EVENTUALLY_EQ(hw->wait_call_count.load(), 1);
    EXPECT_TRUE(s.held_warning().empty());
    EXPECT_EQ(state_of(s, 11), 1);
    auto next = command(1, 2);
    ASSERT_NIL(s.write(next));
    ASSERT_EVENTUALLY_EQ(hw->wait_call_count.load(), 2);
    ASSERT_NIL(s.stop());
    EXPECT_TRUE(s.held_warning().empty());
    ASSERT_EQ(written->size(), 2);
    EXPECT_EQ(written->at(0), (std::vector<double>{1, 0}));
    EXPECT_EQ(written->at(1), (std::vector<double>{2, 0}));
}

/// @brief it should write the pending command of a clocked sink before it stops, and
/// wait for the tick that applies it.
TEST(WriteTaskSinkTest, testClockedStopWritesPendingCommand) {
    const auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto hw = std::make_shared<hardware::mock::Writer<double>>(written);
    hw->wait_responses = {{.blocks = true}};
    const auto sink = clocked_sink(hw);
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    auto first = command(1, 1);
    ASSERT_NIL(s.write(first));
    ASSERT_TRUE(hw->wait_until_waiting(std::chrono::seconds(5)));
    auto last = command(1, 0);
    ASSERT_NIL(s.write(last));
    auto stopped = std::async(std::launch::async, [&s] { return s.stop(); });
    hw->tick();
    hw->tick();
    ASSERT_NIL(stopped.get());
    EXPECT_EQ(hw->wait_call_count.load(), 2);
    ASSERT_EQ(written->size(), 2);
    EXPECT_EQ(written->at(1), (std::vector<double>{0, 0}));
}

/// @brief it should write the command of an analog output as a float64, with its
/// fraction.
TEST(WriteTaskSinkTest, testAnalogSinkTakesFloat64Commands) {
    auto written = std::make_shared<std::vector<std::vector<double>>>();
    const auto sink = create_sink(
        create_two_output_config("ni_analog_write", x::telem::FLOAT64_T),
        std::make_shared<hardware::mock::Writer<double>>(written)
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame fr(1, x::telem::Series(static_cast<float>(1.5)));
    ASSERT_NIL(s.write(fr));
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<double>{1.5, 0}));
    EXPECT_EQ(std::get<double>(sink->chan_state.at(11)), 1.5);
}

/// @brief it should turn a digital line on for any nonzero command and off for zero,
/// with no warning, and echo 1 or 0 as its state.
TEST(WriteTaskSinkTest, testDigitalSinkTakesBooleanCommands) {
    auto written = std::make_shared<std::vector<std::vector<uint8_t>>>();
    const auto sink = create_sink(
        create_two_output_config("ni_digital_write", x::telem::UINT8_T),
        std::make_shared<hardware::mock::Writer<uint8_t>>(written)
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL(s.start("", cancel));
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(300.0));
    fr.emplace(2, x::telem::Series(0.0));
    ASSERT_NIL(s.write(fr));
    ASSERT_NIL(s.stop());
    ASSERT_EQ(written->size(), 1);
    EXPECT_EQ(written->at(0), (std::vector<uint8_t>{1, 0}));
    EXPECT_EQ(std::get<uint8_t>(sink->chan_state.at(11)), 1);
    EXPECT_EQ(std::get<uint8_t>(sink->chan_state.at(12)), 0);
    EXPECT_EQ(s.take_warning().message, "");
}

/// @brief it should refuse to start on an output that another task controls, and build
/// no hardware. It starts once the other task stops.
TEST(WriteTaskSinkTest, testSinkRefusesAnOutputOfAnotherTask) {
    auto cfg = create_two_output_config("ni_digital_write", x::telem::UINT8_T);
    const auto &out = *cfg.channels.at(2);
    const auto device = out.dev_key.value().to_string();
    const auto location = out.port_name();
    const auto expected = "The task 'press' controls " + location + " on '" +
                          out.dev_loc + "'. Stop that task first.";
    common::OutputClaims outputs;
    const synnax::task::Task press{.key = x::uuid::create(), .name = "press"};
    auto held = ASSERT_NIL_P(
        outputs.claim(press, {{device, "rig", location, location}})
    );
    const auto &free = *cfg.channels.at(1);
    const auto free_device = free.dev_key.value().to_string();
    const auto free_location = free.port_name();
    const auto sink = create_sink(
        std::move(cfg),
        std::make_shared<hardware::mock::Writer<uint8_t>>(),
        {.key = x::uuid::create(), .name = "oven"},
        outputs
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    const auto err = s.start("", cancel);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(err.data(), expected);
    ASSERT_NIL_P(
        outputs.claim(press, {{free_device, "rig", free_location, free_location}})
    );
    held.clear();
    ASSERT_NIL(s.start("", cancel));
    ASSERT_NIL(s.stop());
}

/// @brief it should hold its outputs from start to stop, and let a new instance of its
/// task start while the old one still holds them.
TEST(WriteTaskSinkTest, testSinkHoldsItsOutputsUntilItStops) {
    auto cfg = create_two_output_config("ni_analog_write", x::telem::FLOAT64_T);
    const auto device = cfg.channels.at(1)->dev_key.value().to_string();
    const auto location = cfg.channels.at(1)->port_name();
    common::OutputClaims outputs;
    const synnax::task::Task oven{.key = x::uuid::create(), .name = "oven"};
    const synnax::task::Task press{.key = x::uuid::create(), .name = "press"};
    const auto claim = [&](const synnax::task::Task &task) {
        return outputs.claim(task, {{device, "rig", location, location}});
    };
    const auto sink = create_sink(
        std::move(cfg),
        std::make_shared<hardware::mock::Writer<double>>(),
        oven,
        outputs
    );
    common::Sink &s = *sink;
    x::breaker::Breaker cancel;
    ASSERT_NIL_P(claim(press));
    ASSERT_NIL(s.start("", cancel));
    ASSERT_OCCURRED_AS_P(claim(press), driver::errors::CONFIGURATION_ERROR);
    ASSERT_NIL_P(claim(oven));
    ASSERT_NIL(s.stop());
    ASSERT_NIL_P(claim(press));
}

/// @brief it should name an analog output by its port, and a digital output by its port
/// and line.
TEST(WriteTaskConfigTest, testOutputPortName) {
    channel::Output out;
    synnax::ni::AOVoltageChannel ao;
    ao.port = 3;
    out.channel = synnax::ni::AOChannel(ao);
    EXPECT_EQ(out.port_name(), "ao3");
    out.channel = synnax::ni::DOChannel{.port = 1, .line = 7};
    EXPECT_EQ(out.port_name(), "port1/line7");
}

namespace {
using SplitWriteTest = testutil::SplitTest;
using testutil::args_per_task;
using testutil::task_names;
}

/// @brief it should give each device of a write a DAQmx task of its own, and write
/// each DAQmx task the values of its outputs.
TEST_F(SplitWriteTest, testWriteRunsOneDAQmxTaskPerDevice) {
    const std::vector devices{this->create_device("dev1"), this->create_device("dev2")};
    std::vector<synnax::channel::Channel> states;
    std::vector<synnax::channel::Channel> cmds;
    for (int i = 0; i < 2; i++) {
        auto state = synnax::channel::Channel{
            .name = make_unique_channel_name("ni_split_state"),
            .data_type = x::telem::FLOAT64_T,
        };
        ASSERT_NIL(this->client->channels.create(state));
        states.push_back(state);
        synnax::channel::Channel cmd;
        ASSERT_NO_FATAL_FAILURE(this->create_virtual_channel(cmd));
        cmds.push_back(cmd);
    }
    auto channels = x::json::json::array();
    for (int i = 0; i < 2; i++)
        channels.push_back(ao_voltage_channel(
            devices[i],
            "ao" + std::to_string(i),
            i,
            1,
            states[i].key,
            cmds[i].key
        ));
    const x::json::json j{
        {"data_saving_disabled", true},
        {"state_rate", 25},
        {"channels", channels},
    };
    auto p = x::json::Parser(j);
    WriteTaskConfig cfg(this->client, p, "ni_analog_write");
    ASSERT_NIL(p.error());
    const auto hw = ASSERT_NIL_P(
        (make_hardware<hardware::daqmx::AnalogWriter, WriteTaskSink<double>>(
            this->dmx,
            "my_task",
            cfg
        ))
    );
    EXPECT_EQ(
        task_names(*this->mock),
        (std::vector<std::string>{"my_task [0]", "my_task [1]"})
    );
    EXPECT_EQ(
        args_per_task(*this->mock, "CreateAOVoltageChan", "physicalChannel"),
        (std::vector<std::vector<std::string>>{{"dev1/ao0"}, {"dev2/ao1"}})
    );
    ASSERT_NIL(hw->write({0.25, 0.75}));
    EXPECT_EQ(this->mock->calls_to("WriteAnalogF64").size(), 2);
}

/// @brief it should run the outputs of a clocked write on two devices as one DAQmx
/// task with one sample clock.
TEST_F(SplitWriteTest, testClockedWriteRunsOneDAQmxTask) {
    const std::vector devices{this->create_device("dev1"), this->create_device("dev2")};
    auto channels = x::json::json::array();
    for (int i = 0; i < 2; i++) {
        auto state = synnax::channel::Channel{
            .name = make_unique_channel_name("ni_clocked_state"),
            .data_type = x::telem::FLOAT64_T,
        };
        ASSERT_NIL(this->client->channels.create(state));
        synnax::channel::Channel cmd;
        ASSERT_NO_FATAL_FAILURE(this->create_virtual_channel(cmd));
        channels.push_back(ao_voltage_channel(
            devices[i],
            "ao" + std::to_string(i),
            i,
            1,
            state.key,
            cmd.key
        ));
    }
    const x::json::json j{
        {"data_saving_disabled", true},
        {"state_rate", 25},
        {"execution_rate", 1000},
        {"channels", channels},
    };
    auto p = x::json::Parser(j);
    WriteTaskConfig cfg(this->client, p, "ni_analog_write");
    ASSERT_NIL(p.error());
    ASSERT_NIL_P((make_hardware<hardware::daqmx::AnalogWriter, WriteTaskSink<double>>(
        this->dmx,
        "my_task",
        cfg
    )));
    EXPECT_EQ(task_names(*this->mock), (std::vector<std::string>{"my_task"}));
    EXPECT_EQ(
        args_per_task(*this->mock, "CreateAOVoltageChan", "physicalChannel"),
        (std::vector<std::vector<std::string>>{{"dev1/ao0", "dev2/ao1"}})
    );
    const auto clocks = this->mock->calls_to("CfgSampClkTiming");
    ASSERT_EQ(clocks.size(), 1);
    EXPECT_EQ(clocks[0]["args"]["sampleMode"], DAQmx_Val_HWTimedSinglePoint);
}
}
