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
#include <memory>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/scale/scale.h"
#include "client/cpp/scale/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/testutil.h"
#include "driver/errors/errors.h"
#include "driver/ni/daqmx/mock.h"
#include "driver/ni/hardware/hardware.h"
#include "driver/ni/ni.h"
#include "driver/ni/read_task.h"
#include "driver/ni/testutil/testutil.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

/// @brief it should correctly parse a basic analog read task.
namespace driver::ni {
x::json::json base_analog_config() {
    return {
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels",
         x::json::json::array({{
             {"type", "ai_accel"},
             {"key", "ks1VnWdrSVA"},
             {"port", 0},
             {"disabled", false},
             {"name", ""},
             {"channel", ""}, // Will be overridden
             {"terminal_config", "Cfg_Default"},
             {"range", {{"lower", 0}, {"upper", 1}}},
             {"sensitivity", 0},
             {"current_excit_source", "Internal"},
             {"current_excit_val", 0},
             {"units", "g"},
             {"sensitivity_units", "mVoltsPerG"},
             {"device", ""} // Will be overridden
         }})}
    };
}

/// @brief creates an NI device and a virtual channel, and returns the base analog
/// config with its one channel set to read them.
x::json::json create_analog_config(const std::shared_ptr<synnax::Synnax> &client) {
    const auto rack = ASSERT_NIL_P(client->racks.create("cat"));
    synnax::ni::device::Device dev{
        .rack = rack.key,
        .name = make_unique_name("my_device"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "dev1",
        .model = "PXI-6255",
    };
    EXPECT_NIL(client->ni.devices.create(dev));
    const auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("virtual"),
        x::telem::FLOAT64_T,
        true
    ));
    auto j = base_analog_config();
    j["channels"][0]["device"] = dev.key.to_string();
    j["channels"][0]["channel"] = ch.key;
    return j;
}

/// @brief it should give the span of the DAQmx default buffer of the rate, or of
/// samples_per_chan when that is larger.
TEST(InputBufferTest, testSpansDefaultOrSamplesPerChan) {
    EXPECT_EQ(input_buffer(x::telem::HERTZ * 50, 5), x::telem::SECOND * 20);
    EXPECT_EQ(input_buffer(x::telem::HERTZ * 1000, 40), x::telem::SECOND * 10);
    EXPECT_EQ(input_buffer(x::telem::KILOHERTZ * 100, 1000), x::telem::SECOND);
    EXPECT_EQ(input_buffer(x::telem::MEGAHERTZ * 2, 100), x::telem::MILLISECOND * 500);
    EXPECT_EQ(input_buffer(x::telem::HERTZ * 1000, 20000), x::telem::SECOND * 20);
}

/// @brief it should parse basic analog read task configuration.
TEST(ReadTaskConfigTest, testBasicAnalogReadTaskConfigParse) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_NIL(p.error());
}

/// @brief it should turn off read auto start, so a read that follows an abort fails at
/// once instead of starting the task again.
TEST(ReadTaskConfigTest, testApplyTurnsOffReadAutoStart) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    auto p = x::json::Parser(j);
    const ni::ReadTaskConfig cfg(client, p, "ni_analog_read");
    ASSERT_NIL(p.error());
    const auto mock = std::make_shared<testutil::ClockAPI>();
    ASSERT_NIL(cfg.apply(std::make_shared<daqmx::SugaredAPI>(mock), nullptr, {0}));
    const auto calls = mock->calls_to("SetReadAttributeBool");
    ASSERT_EQ(calls.size(), 1);
    EXPECT_EQ(calls[0]["args"]["attribute"], DAQmx_Read_AutoStart);
    EXPECT_EQ(calls[0]["args"]["value"], 0);
}

/// @brief it should end the tare of a channel when a setting that changes its readings
/// changes, and keep it for a new name.
TEST(ReadTaskConfigTest, testTareEndsWithTheSettings) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto other = create_analog_config(client)["channels"][0]["device"];
    common::expect_tare_ends(
        create_analog_config(client),
        [&](const x::json::json &j) {
            x::json::Parser parser(j);
            const ni::ReadTaskConfig cfg(client, parser, "ni_analog_read");
            EXPECT_NIL(parser.error());
            return cfg.inputs.at(0);
        },
        {
            {"/channels/0/port", 1},
            {"/channels/0/terminal_config", "RSE"},
            {"/channels/0/range/upper", 2},
            {"/channels/0/sensitivity", 5},
            {"/channels/0/device", other},
        },
        {{"/channels/0/key", "other"},
         {"/channels/0/name", "PT-1"},
         {"/sample_rate", 50}}
    );
}

/// @brief it should refuse a channel whose scale the Core does not hold.
TEST(ReadTaskConfigTest, testRefusesMissingScale) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    client->scales = synnax::scale::testutil::client({});
    j["channels"][0]["scale"] = x::uuid::create().to_string();
    auto p = x::json::Parser(j);
    const ni::ReadTaskConfig cfg(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    EXPECT_TRUE(p.error().data().contains("does not exist. Pick another scale"))
        << p.error().data();
}

/// @brief it should return a validation error if the device does not exist.
TEST(ReadTaskConfigTest, testNonExistingAnalogReadDevice) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("cat"));
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("virtual"),
        x::telem::FLOAT64_T,
        true
    ));

    auto j = base_analog_config();
    j["channels"][0]["device"] = x::uuid::create().to_string();
    j["channels"][0]["channel"] = ch.key;

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should return a validation error if the channel does not exist.
TEST(ReadTaskConfigTest, testNonExistentAnalogReadChannel) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(client->racks.create("cat"));
    auto dev = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("my_device"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "dev1",
        .model = "PXI-6255",
    };
    ASSERT_NIL(client->ni.devices.create(dev));

    auto j = base_analog_config();
    j["channels"][0]["device"] = dev.key.to_string();
    j["channels"][0]["channel"] = 12121212;

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should return a validation error if the sample rate is less than the
/// stream rate.
TEST(ReadTaskConfigTest, testSampleRateLessThanStreamRate) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    j["sample_rate"] = 10;

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should bound the samples in one read across the enabled channels only.
TEST(ReadTaskConfigTest, testReadSizeCountsEnabledChannels) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    j["sample_rate"] = 60'000'000;
    j["stream_rate"] = 1;
    auto second = j["channels"][0];
    second["key"] = "second";
    second["port"] = 1;
    second["channel"] = ASSERT_NIL_P(client->channels.create(
                                         make_unique_channel_name("virtual"),
                                         x::telem::FLOAT64_T,
                                         true
                                     ))
                            .key;
    j["channels"].push_back(second);

    auto over = x::json::Parser(j);
    ni::ReadTaskConfig over_cfg(client, over, "ni_analog_read");
    ASSERT_OCCURRED_AS(over.error(), x::errors::VALIDATION);
    ASSERT_EQ(over.errors->size(), 1);
    EXPECT_EQ(over.errors->at(0)["path"], "sample_rate");

    j["channels"][1]["disabled"] = true;
    auto under = x::json::Parser(j);
    ni::ReadTaskConfig under_cfg(client, under, "ni_analog_read");
    ASSERT_NIL(under.error());
}

/// @brief it should return a validation error if no channels in the task are enabled.
TEST(ReadTaskConfigTest, testNoEnabledChannels) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    j["channels"][0]["disabled"] = true;

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should return a validation error if a channel has an unknown type.
TEST(ReadTaskConfigTest, testUnknownChannelType) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    j["channels"][0]["type"] = "unknown_channel_type"; // Set an invalid channel type

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief the parts of a mock read task that differ between the kinds of read.
struct MockReadSpec {
    std::string rack_name;
    std::string device_name;
    std::string alias;
    std::string model;
    std::string task_name;
    std::string task_type;
    bool data_saving_disabled;
    /// @brief the config of the one channel, which gets the device and the data
    /// channel.
    x::json::json channel;
    /// @brief the scale of the channel, or nullopt when it has none.
    std::optional<synnax::scale::Scale> scale = std::nullopt;
    /// @brief whether the task saves the readings of the channel to raw_channel.
    bool raw = false;
};

/// @brief a read task of one data channel on an NI device, which reads samples of type
/// T from mock hardware.
template<typename T>
class MockReadTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to each start.
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client;
    synnax::task::Task task;
    std::unique_ptr<ni::ReadTaskConfig> cfg;
    std::shared_ptr<task::MockContext> ctx;
    std::shared_ptr<pipeline::testutil::WriterFactory> mock_factory;
    std::shared_ptr<hardware::mock::Reader<T>> mock_hw;
    std::atomic<std::size_t> make_hw_calls = 0;
    synnax::channel::Channel data_channel;
    /// @brief takes the readings of data_channel when the spec of the task says so.
    synnax::channel::Channel raw_channel;

    MockReadTest(const std::string &data_name, const x::telem::DataType &data_type):
        data_channel{
            .name = make_unique_channel_name(data_name),
            .data_type = data_type,
        },
        raw_channel{
            .name = make_unique_channel_name(data_name + "_raw"),
            .data_type = x::telem::FLOAT64_T,
        } {}

    void parse_config(const MockReadSpec &spec) {
        client = std::make_shared<synnax::Synnax>(new_test_client());
        ASSERT_NIL(client->channels.create(data_channel));
        auto rack = ASSERT_NIL_P(client->racks.create(spec.rack_name));
        auto dev = synnax::ni::device::Device{
            .rack = rack.key,
            .name = make_unique_name(spec.device_name),
            .resource_name = x::uuid::create().to_string(),
            .alias = spec.alias,
            .model = spec.model,
        };
        ASSERT_NIL(client->ni.devices.create(dev));
        task = synnax::task::Task{
            .rack = rack.key,
            .name = spec.task_name,
            .type = spec.task_type,
        };
        auto channel = spec.channel;
        channel["device"] = dev.key.to_string();
        channel["channel"] = data_channel.key;
        if (spec.scale.has_value()) {
            client->scales = synnax::scale::testutil::client({*spec.scale});
            channel["scale"] = spec.scale->key.to_string();
        }
        if (spec.raw) {
            ASSERT_NIL(client->channels.create(raw_channel));
            channel["raw"] = {{"channel", raw_channel.key}};
        }
        x::json::json j{
            {"data_saving_disabled", spec.data_saving_disabled},
            {"sample_rate", 25},
            {"stream_rate", 25},
            {"channels", x::json::json::array({channel})}
        };
        auto p = x::json::Parser(j);
        cfg = std::make_unique<ni::ReadTaskConfig>(client, p, spec.task_type);
        ASSERT_NIL(p.error());
        ctx = std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        mock_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    }

    std::unique_ptr<common::ReadTask>
    create_task(std::unique_ptr<hardware::mock::Reader<T>> hw) {
        this->mock_hw = std::move(hw);
        typename ni::ReadTaskSource<T>::MakeHardware make_hw =
            [this](
                const ni::ReadTaskConfig &
            ) -> std::pair<std::unique_ptr<hardware::Reader<T>>, x::errors::Error> {
            ++this->make_hw_calls;
            return {
                std::make_unique<hardware::mock::SharedReader<T>>(this->mock_hw),
                x::errors::NIL
            };
        };
        return this->create_task(std::move(make_hw));
    }

    std::unique_ptr<common::ReadTask>
    create_task(ni::ReadTaskSource<T>::MakeHardware make_hw) {
        return std::make_unique<common::ReadTask>(
            task,
            ctx,
            x::breaker::default_config(task.name),
            std::make_unique<ni::ReadTaskSource<T>>(
                std::move(*cfg),
                std::move(make_hw)
            ),
            mock_factory
        );
    }
};

class AnalogReadTest : public MockReadTest<double> {
protected:
    AnalogReadTest(): MockReadTest("data_channel", x::telem::FLOAT64_T) {}

    void parse_config(
        std::optional<synnax::scale::Scale> scale = std::nullopt,
        const bool raw = false
    ) {
        MockReadTest::parse_config({
            .rack_name = "cat",
            .device_name = "my_device",
            .alias = "dev1",
            .model = "PXI-6255",
            .task_name = "my_task",
            .task_type = "ni_analog_read",
            .data_saving_disabled = true,
            .channel = base_analog_config()["channels"][0],
            .scale = std::move(scale),
            .raw = raw,
        });
    }
};

/// @brief it should run a basic analog read task using a mock hardware implementation.
TEST_F(AnalogReadTest, testBasicAnalogRead) {
    parse_config();
    auto rt = create_task(std::make_unique<hardware::mock::Reader<double>>());

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto first_state = ctx->snapshot()[0];
    EXPECT_EQ(first_state.details.cmd, "start_cmd");
    EXPECT_EQ(first_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(first_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(first_state.message, "Started task");
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    rt->stop("stop_cmd", true);
    ASSERT_EQ(ctx->snapshot().size(), 2);
    const auto second_state = ctx->snapshot()[1];
    EXPECT_EQ(second_state.details.cmd, "stop_cmd");
    EXPECT_EQ(second_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(second_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(second_state.message, "Stopped task");
    ASSERT_GE(mock_factory->writes->size(), 1);
    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 1);
    ASSERT_EQ(fr.length(), 1);
    ASSERT_EQ(fr.contains(data_channel.key), true);
    ASSERT_EQ(fr.times->size(), 1);
    EXPECT_EQ(fr.times->at(0).group, 0);
    EXPECT_EQ(fr.times->at(0).series.size(), 1);
    ASSERT_EQ(fr.at<double>(data_channel.key, 0), 0.5);
}

/// @brief it should communicate an error when the hardware fails to start.
TEST_F(AnalogReadTest, testErrorOnStart) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(std::vector{x::errors::Error(
            errors::CRITICAL_HARDWARE_ERROR,
            "Failed to start hardware"
        )})
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto state = ctx->snapshot()[0];
    EXPECT_EQ(state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(state.details.cmd, "start_cmd");
    EXPECT_EQ(state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(state.message, "Failed to start task");
    EXPECT_EQ(state.description, "Failed to start hardware");
}

/// @brief it should communicate an error when the hardware fails to stop.
TEST_F(AnalogReadTest, testErrorOnStop) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::Error(
                errors::CRITICAL_HARDWARE_ERROR,
                "Failed to stop hardware"
            )}
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto start_state = ctx->snapshot()[0];
    EXPECT_EQ(start_state.variant, synnax::status::VARIANT_SUCCESS);
    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto stop_state = ctx->snapshot()[1];
    EXPECT_EQ(stop_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stop_state.message, "Failed to stop task");
    EXPECT_EQ(stop_state.description, "Failed to stop hardware");
}

/// @brief it should communicate an error when the hardware fails to read.
TEST_F(AnalogReadTest, testErrorOnRead) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {{},
                 x::errors::Error(
                     errors::CRITICAL_HARDWARE_ERROR,
                     "Failed to read hardware"
                 )}
            }
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto start_state = ctx->snapshot()[0];
    EXPECT_EQ(start_state.variant, synnax::status::VARIANT_SUCCESS);

    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto read_err_state = ctx->snapshot()[1];
    EXPECT_EQ(read_err_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(read_err_state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(read_err_state.message, "Failed to read data");
    EXPECT_EQ(read_err_state.description, "Failed to read hardware");
    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 3);
    const auto stop_state = ctx->snapshot()[2];
    EXPECT_EQ(stop_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stop_state.message, "Failed to read data");
    EXPECT_EQ(stop_state.description, "Failed to read hardware");
}

/// @brief it should abort a read that waits for samples when the task stops, and report
/// a successful stop.
TEST_F(AnalogReadTest, testStopAbortsBlockedRead) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{{
                .error = x::errors::Error(daqmx::DEVICE_DISCONNECTED, "aborted"),
                .waits_for_abort = true,
            }}
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_TRUE(mock_hw->wait_until_blocked(std::chrono::seconds(5)));
    const auto stopping = std::chrono::steady_clock::now();
    rt->stop("stop_cmd", true);
    EXPECT_LT(std::chrono::steady_clock::now() - stopping, std::chrono::seconds(1));
    EXPECT_EQ(mock_hw->abort_call_count.load(), 1);
    EXPECT_EQ(make_hw_calls.load(), 1);
    ASSERT_EQ(ctx->snapshot().size(), 2);
    const auto stop_state = ctx->snapshot()[1];
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");
}

/// @brief it should correctly coerce read data types to the channel data type.
TEST_F(AnalogReadTest, testDataTypeCoercion) {
    data_channel.data_type = x::telem::FLOAT32_T;
    parse_config();

    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {{1.23456789}, x::errors::NIL}
            }
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto start_state = ctx->snapshot()[0];
    EXPECT_EQ(start_state.variant, synnax::status::VARIANT_SUCCESS);

    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto stop_state = ctx->snapshot()[1];
    EXPECT_EQ(stop_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);

    ASSERT_GE(mock_factory->writes->size(), 1);

    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 1);
    ASSERT_EQ(fr.length(), 1);
    ASSERT_EQ(fr.contains(data_channel.key), true);

    // Verify that the data was properly coerced to float32
    // The value should be stored as float32 and show some precision loss
    const auto value = fr.at<float>(data_channel.key, 0);
    ASSERT_EQ(sizeof(value), sizeof(float)); // Verify it's actually float32
    EXPECT_FLOAT_EQ(value, 1.23456789f); // Should match float32 precision

    // Optional: Verify that the original double value and the float value are different
    // due to precision loss
    EXPECT_NE(static_cast<double>(value), 1.23456789);
}

/// @brief it should write the scaled value of each reading in the type of the channel,
/// and save the reading itself.
TEST_F(AnalogReadTest, testScalesReadings) {
    data_channel.data_type = x::telem::FLOAT32_T;
    parse_config(synnax::scale::testutil::line(100, 1), true);
    const auto rt = create_task(std::make_unique<hardware::mock::Reader<double>>());
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    rt->stop("stop_cmd", true);
    EXPECT_FLOAT_EQ(mock_factory->writes->at(0).at<float>(data_channel.key, 0), 51);
    EXPECT_EQ(mock_factory->writes->at(0).at<double>(raw_channel.key, 0), 0.5);
}

/// @brief it should restart the task if start is called twice.
TEST_F(AnalogReadTest, testDoubleStart) {
    parse_config();
    const auto rt = create_task(std::make_unique<hardware::mock::Reader<double>>());

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    rt->start("start_cmd", this->cancel);

    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot().size(), 2);
    for (auto &state: ctx->snapshot()) {
        EXPECT_EQ(state.owner, synnax::task::resource_id(task.key));
        EXPECT_EQ(state.details.cmd, "start_cmd");
        EXPECT_EQ(state.variant, synnax::status::VARIANT_SUCCESS);
        EXPECT_EQ(state.message, "Started task");
    }
}

/// @brief it should not double communicate state if the task is already stopped.
TEST_F(AnalogReadTest, testDoubleStop) {
    parse_config();
    const auto rt = create_task(std::make_unique<hardware::mock::Reader<double>>());

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd1", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    rt->stop("stop_cmd1", true);
    rt->stop("stop_cmd2", true); // Second stop should be ignored

    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 3);
    EXPECT_EQ(ctx->snapshot().size(), 3);
    // Should only have two state messages (start + stop)
    const auto stop_state = ctx->snapshot()[1];
    EXPECT_EQ(stop_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd1");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");
    const auto stop_state_2 = ctx->snapshot()[2];
    EXPECT_EQ(stop_state_2.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state_2.details.cmd, "stop_cmd2");
    EXPECT_EQ(stop_state_2.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state_2.message, "Stopped task");
}

/// @brief every start should claim fresh hardware and every stop should release
/// it, so a device that disconnects and returns between runs gets a new DAQmx
/// task on the next start.
TEST_F(AnalogReadTest, testStartClaimsFreshHardware) {
    parse_config();
    const auto rt = create_task(std::make_unique<hardware::mock::Reader<double>>());

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    EXPECT_EQ(make_hw_calls.load(), 1);
    // The fixture and the running source both hold the mock.
    EXPECT_EQ(mock_hw.use_count(), 2);

    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    // The stop released the source's claim on the hardware.
    EXPECT_EQ(mock_hw.use_count(), 1);

    rt->start("start_cmd_2", this->cancel);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 3);
    EXPECT_EQ(make_hw_calls.load(), 2);
    EXPECT_EQ(ctx->snapshot()[2].variant, synnax::status::VARIANT_SUCCESS);
    rt->stop("stop_cmd_2", true);
}

/// @brief a start whose hardware build fails should report the error and leave
/// the task able to start once the hardware comes back.
TEST_F(AnalogReadTest, testHardwareBuildFailureRetriesOnNextStart) {
    parse_config();
    mock_hw = std::make_shared<hardware::mock::Reader<double>>();
    size_t calls = 0;
    const auto rt = create_task(
        [&](
            const ni::ReadTaskConfig &
        ) -> std::pair<std::unique_ptr<hardware::Reader<double>>, x::errors::Error> {
            if (++calls == 1)
                return {
                    nullptr,
                    x::errors::Error(
                        errors::CRITICAL_HARDWARE_ERROR,
                        "device not found"
                    )
                };
            return {
                std::make_unique<hardware::mock::SharedReader<double>>(mock_hw),
                x::errors::NIL
            };
        }
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto failed = ctx->snapshot()[0];
    EXPECT_EQ(failed.details.cmd, "start_cmd");
    EXPECT_EQ(failed.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(failed.message, "Failed to start task");
    EXPECT_EQ(failed.description, "device not found");

    rt->start("start_cmd_2", this->cancel);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto recovered = ctx->snapshot()[1];
    EXPECT_EQ(recovered.details.cmd, "start_cmd_2");
    EXPECT_EQ(recovered.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(recovered.message, "Started task");
    EXPECT_EQ(calls, 2);
}

/// @brief a failed in-loop restart should claim fresh hardware on the next read
/// attempt instead of dereferencing released hardware.
TEST_F(AnalogReadTest, testFailedInLoopRestartReclaimsOnNextRead) {
    parse_config();
    mock_hw = std::make_shared<hardware::mock::Reader<double>>(
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector<hardware::mock::Reader<double>::ReadResponse>{
            {.error = daqmx::RESOURCE_RESERVED},
            {.data = {0.5}}
        }
    );
    std::atomic<size_t> calls = 0;
    const auto rt = create_task(
        [&](
            const ni::ReadTaskConfig &
        ) -> std::pair<std::unique_ptr<hardware::Reader<double>>, x::errors::Error> {
            if (++calls == 2) return {nullptr, daqmx::TEMPORARILY_UNREACHABLE};
            return {
                std::make_unique<hardware::mock::SharedReader<double>>(mock_hw),
                x::errors::NIL
            };
        }
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    // Read 1 hits RESOURCE_RESERVED and triggers an in-loop restart whose build
    // fails, releasing the hardware. The retried read claims build 3 and recovers.
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        calls.load(),
        3,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        mock_factory->writes->size(),
        1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
}

/// @brief it should build the hardware again after a temporary read error, such as a
/// device that disconnects and comes back, since a read does not start a stopped task.
TEST_F(AnalogReadTest, testTemporaryReadErrorRebuildsHardware) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {.error = daqmx::DEVICE_DISCONNECTED},
                {.data = {0.5}}
            }
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        mock_factory->writes->size(),
        1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    rt->stop("stop_cmd", true);
    EXPECT_EQ(make_hw_calls.load(), 2);
}

/// @brief it should write no frame for a temporary read error, so the first frame
/// written holds the samples of the read after the backoff.
TEST_F(AnalogReadTest, testTemporaryReadErrorWritesNoFrame) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {.error = daqmx::DEVICE_DISCONNECTED},
                {.data = {0.5}}
            }
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        mock_factory->writes->size(),
        1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    rt->stop("stop_cmd", true);
    const auto &first = mock_factory->writes->at(0);
    ASSERT_FALSE(first.empty());
    EXPECT_GT(first.series->at(0).size(), 0);
}

/// @brief it should write nothing for the read after a temporary error that keeps the
/// hardware, since the clock restarts and that read has no reliable times.
TEST_F(AnalogReadTest, testReadAfterErrorWritesNoFrame) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {.error = x::errors::Error(errors::TEMPORARY_HARDWARE_ERROR, "glitch")},
                {.data = {0.5}},
                {.data = {0.7}}
            }
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        mock_factory->writes->size(),
        1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    rt->stop("stop_cmd", true);
    EXPECT_EQ(make_hw_calls.load(), 1);
    const auto &first = mock_factory->writes->at(0);
    ASSERT_EQ(first.size(), 1);
    ASSERT_EQ(first.length(), 1);
    EXPECT_EQ(first.at<double>(data_channel.key, 0), 0.7);
    ASSERT_EQ(first.times->size(), 1);
    EXPECT_EQ(first.times->at(0).series.size(), 1);
}

/// @brief it should show a read error that a restart does not fix, instead of
/// restarting the hardware again and again with no warning.
TEST_F(AnalogReadTest, testRestartReportsReadError) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {.error = daqmx::ADC_CONVERSION_ERROR}
            }
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        ctx->snapshot().size(),
        2,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto read_err_state = ctx->snapshot()[1];
    EXPECT_EQ(read_err_state.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(read_err_state.message, "Failed to read data");
    rt->stop("stop_cmd", true);
    EXPECT_LE(make_hw_calls.load(), 3);
}

/// @brief it should stop the hardware on a read error that needs a restart and
/// rebuild it only after the breaker wait, so the hardware does not acquire unread
/// samples during the wait.
TEST_F(AnalogReadTest, testRestartErrorStopsHardwareDuringWait) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {.error = daqmx::DEVICE_DISCONNECTED},
                {.data = {0.5}}
            }
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot()[1].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(make_hw_calls.load(), 1);
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        mock_factory->writes->size(),
        1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(make_hw_calls.load(), 2);
}

/// @brief it should make no read with hardware that a read rebuilt after the task
/// stopped, since the stop found no hardware to abort.
TEST_F(AnalogReadTest, testStopDuringRebuildSkipsRead) {
    parse_config();
    mock_hw = std::make_shared<hardware::mock::Reader<double>>(
        std::vector{x::errors::NIL},
        std::vector{x::errors::NIL},
        std::vector<hardware::mock::Reader<double>::ReadResponse>{
            {.error = daqmx::RESOURCE_RESERVED},
            {.data = {0.5}}
        }
    );
    std::atomic<size_t> calls = 0;
    std::atomic<bool> rebuilding = false;
    const auto rt = create_task(
        [&](
            const ni::ReadTaskConfig &
        ) -> std::pair<std::unique_ptr<hardware::Reader<double>>, x::errors::Error> {
            const auto call = ++calls;
            if (call == 2) return {nullptr, daqmx::TEMPORARILY_UNREACHABLE};
            if (call == 3) {
                rebuilding = true;
                std::this_thread::sleep_for(std::chrono::milliseconds(300));
            }
            return {
                std::make_unique<hardware::mock::SharedReader<double>>(mock_hw),
                x::errors::NIL
            };
        }
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        rebuilding.load(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    rt->stop("stop_cmd", true);
    EXPECT_EQ(mock_hw->read_call_count, 1);
    const auto stop_state = ctx->last_status();
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");
}

/// @brief a reader that counts the instances currently alive.
template<typename T>
class CountingReader final : public hardware::Reader<T> {
    std::shared_ptr<std::atomic<int>> live;

public:
    explicit CountingReader(std::shared_ptr<std::atomic<int>> live):
        live(std::move(live)) {
        this->live->fetch_add(1);
    }

    ~CountingReader() override { this->live->fetch_sub(1); }

    x::errors::Error start() override { return x::errors::NIL; }
    x::errors::Error stop() override { return x::errors::NIL; }
    x::errors::Error abort() override { return x::errors::NIL; }

    hardware::ReadResult read(size_t, std::vector<T> &) override {
        hardware::ReadResult res;
        return res;
    }
};

/// @brief a start must never build hardware over a live claim: DAQmx names each task
/// after the Synnax task and rejects a duplicate name.
TEST_F(AnalogReadTest, testStartNeverBuildsOverALiveClaim) {
    parse_config();
    const auto live = std::make_shared<std::atomic<int>>(0);
    size_t builds = 0;
    int live_at_build = 0;
    const std::unique_ptr<common::Source> source = std::make_unique<
        ni::ReadTaskSource<double>>(
        std::move(*cfg),
        [&](const ni::ReadTaskConfig &)
            -> std::pair<std::unique_ptr<hardware::Reader<double>>, x::errors::Error> {
            ++builds;
            live_at_build = std::max(live_at_build, live->load());
            return {std::make_unique<CountingReader<double>>(live), x::errors::NIL};
        }
    );

    ASSERT_NIL(source->start("start_cmd", this->cancel));
    EXPECT_EQ(live->load(), 1);
    ASSERT_NIL(source->start("start_cmd", this->cancel));
    EXPECT_EQ(builds, 2);
    EXPECT_EQ(live_at_build, 0);
    EXPECT_EQ(live->load(), 1);
    ASSERT_NIL(source->stop());
    EXPECT_EQ(live->load(), 0);
}

class DigitalReadTest : public MockReadTest<uint8_t> {
protected:
    DigitalReadTest(): MockReadTest("digital_channel", x::telem::UINT8_T) {}

    void parse_config() {
        MockReadTest::parse_config({
            .rack_name = "digital_rack",
            .device_name = "digital_device",
            .alias = "dev1",
            .model = "PXI-6255",
            .task_name = "digital_task",
            .task_type = "ni_digital_read",
            .data_saving_disabled = false,
            .channel =
                {{"key", "output_key"}, {"port", 0}, {"disabled", false}, {"line", 1}},
        });
    }
};

/// @brief it should run a basic digital read task using a mock hardware implementation.
TEST_F(DigitalReadTest, testBasicDigitalRead) {
    parse_config();
    auto rt = create_task(
        std::make_unique<hardware::mock::Reader<uint8_t>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<uint8_t>::ReadResponse>{
                {{1}, x::errors::NIL}
            } // Digital high
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto first_state = ctx->snapshot()[0];
    EXPECT_EQ(first_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(first_state.details.cmd, "start_cmd");
    EXPECT_EQ(first_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(first_state.message, "Started task");
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);

    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto second_state = ctx->snapshot()[1];
    EXPECT_EQ(second_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(second_state.details.cmd, "stop_cmd");
    EXPECT_EQ(second_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(second_state.message, "Stopped task");

    ASSERT_GE(mock_factory->writes->size(), 1);
    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 1);
    ASSERT_EQ(fr.length(), 1);
    ASSERT_TRUE(fr.contains(data_channel.key));
    ASSERT_EQ(fr.times->size(), 1);
    EXPECT_EQ(fr.times->at(0).group, 0);
    EXPECT_EQ(fr.times->at(0).series.size(), 1);
    ASSERT_EQ(fr.at<uint8_t>(data_channel.key, 0), 1); // Verify digital high
}

/// @brief digital read tasks without a timing source are software-timed. On real
/// hardware, DigitalReader does not use SkewTrackingReader, so skew is always 0.
/// Verify that no spurious warnings are emitted during normal operation.
TEST_F(DigitalReadTest, testNoSkewWarningsDuringNormalOperation) {
    parse_config();
    auto rt = create_task(
        std::make_unique<hardware::mock::Reader<uint8_t>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<uint8_t>::ReadResponse>{{.data = {1}}}
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    EXPECT_EQ(ctx->snapshot()[0].variant, synnax::status::VARIANT_SUCCESS);

    // Let a few read cycles execute
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 3);

    // Digital reads don't track skew (DigitalReader doesn't extend
    // SkewTrackingReader), so no warnings should be emitted.
    for (const auto &s: ctx->snapshot()) {
        if (s.variant == synnax::status::VARIANT_WARNING) {
            FAIL() << "Unexpected warning for digital read task: " << s.message;
        }
    }
}

/// @brief Verify device locations are extracted from channels after configuration
TEST(ReadTaskConfigTest, testDeviceLocationsFromChannels) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));

    auto dev = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("test_device"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "cDAQ1Mod1",
        .model = "NI 9229",
    };
    ASSERT_NIL(client->ni.devices.create(dev));
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("test_ch"),
        x::telem::FLOAT64_T,
        true
    ));

    auto j = base_analog_config();
    j["channels"][0]["device"] = dev.key.to_string();
    j["channels"][0]["channel"] = ch.key;

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_NIL(p.error());

    // Verify that channels have dev_loc populated after configuration
    ASSERT_EQ(cfg->channels.size(), 1);
    EXPECT_EQ(cfg->channels[0]->dev_loc, "cDAQ1Mod1");
}

class CounterReadTest : public MockReadTest<double> {
protected:
    CounterReadTest(): MockReadTest("counter_channel", x::telem::FLOAT64_T) {}

    void parse_config(std::optional<synnax::scale::Scale> scale = std::nullopt) {
        MockReadTest::parse_config({
            .rack_name = "counter_rack",
            .device_name = "counter_device",
            .alias = "Dev1",
            .model = "PCIe-6343",
            .task_name = "counter_task",
            .task_type = "ni_counter_read",
            .data_saving_disabled = false,
            .channel =
                {
                    {"type", "ci_frequency"},
                    {"key", "counter_freq_key"},
                    {"port", 0},
                    {"disabled", false},
                    {"range", {{"lower", 2}, {"upper", 10000}}},
                    {"units", "Hz"},
                    {"edge", "Rising"},
                    {"meas_method", "DynamicAvg"},
                    {"meas_time", 1000000},
                    {"divisor", 4},
                    {"terminal", ""},
                },
            .scale = std::move(scale),
        });
    }
};

/// @brief it should run a basic counter frequency read task using a mock hardware
/// implementation.
TEST_F(CounterReadTest, testBasicCounterFrequencyRead) {
    parse_config();
    auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {{100.5}, x::errors::NIL} // 100.5 Hz frequency reading
            }
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto first_state = ctx->snapshot()[0];
    EXPECT_EQ(first_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(first_state.details.cmd, "start_cmd");
    EXPECT_EQ(first_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(first_state.message, "Started task");
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);

    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto second_state = ctx->snapshot()[1];
    EXPECT_EQ(second_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(second_state.details.cmd, "stop_cmd");
    EXPECT_EQ(second_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(second_state.message, "Stopped task");

    ASSERT_GE(mock_factory->writes->size(), 1);
    const auto &fr = mock_factory->writes->at(0);
    ASSERT_EQ(fr.size(), 1);
    ASSERT_EQ(fr.length(), 1);
    ASSERT_TRUE(fr.contains(data_channel.key));
    ASSERT_EQ(fr.times->size(), 1);
    EXPECT_EQ(fr.times->at(0).group, 0);
    EXPECT_EQ(fr.times->at(0).series.size(), 1);
    ASSERT_DOUBLE_EQ(
        fr.at<double>(data_channel.key, 0),
        100.5
    ); // Verify frequency value
}

/// @brief it should communicate an error when the counter hardware fails to start.
TEST_F(CounterReadTest, testCounterErrorOnStart) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(std::vector{
            x::errors::Error(errors::CRITICAL_HARDWARE_ERROR, "Counter failed to start")
        })
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto state = ctx->snapshot()[0];
    EXPECT_EQ(state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(state.details.cmd, "start_cmd");
    EXPECT_EQ(state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(state.message, "Failed to start task");
    EXPECT_EQ(state.description, "Counter failed to start");
}

/// @brief it should communicate an error when the counter hardware fails to stop.
TEST_F(CounterReadTest, testCounterErrorOnStop) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::Error(
                errors::CRITICAL_HARDWARE_ERROR,
                "Counter failed to stop"
            )}
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto start_state = ctx->snapshot()[0];
    EXPECT_EQ(start_state.variant, synnax::status::VARIANT_SUCCESS);
    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto stop_state = ctx->snapshot()[1];
    EXPECT_EQ(stop_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stop_state.message, "Failed to stop task");
    EXPECT_EQ(stop_state.description, "Counter failed to stop");
}

/// @brief it should communicate an error when the counter hardware fails to read.
TEST_F(CounterReadTest, testCounterErrorOnRead) {
    parse_config();
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {{},
                 x::errors::Error(
                     errors::CRITICAL_HARDWARE_ERROR,
                     "Counter read failed"
                 )}
            }
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto start_state = ctx->snapshot()[0];
    EXPECT_EQ(start_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(start_state.details.cmd, "start_cmd");
    EXPECT_EQ(start_state.variant, synnax::status::VARIANT_SUCCESS);

    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto read_err_state = ctx->snapshot()[1];
    EXPECT_EQ(read_err_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(read_err_state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(read_err_state.message, "Failed to read data");
    EXPECT_EQ(read_err_state.description, "Counter read failed");
    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 3);
    const auto stop_state = ctx->snapshot()[2];
    EXPECT_EQ(stop_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stop_state.message, "Failed to read data");
    EXPECT_EQ(stop_state.description, "Counter read failed");
}

/// @brief it should write the scaled value of each reading of a counter.
TEST_F(CounterReadTest, testScalesReadings) {
    parse_config(synnax::scale::testutil::line(60));
    const auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {{100}, x::errors::NIL}
            }
        )
    );
    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 1);
    rt->stop("stop_cmd", true);
    EXPECT_EQ(mock_factory->writes->at(0).at<double>(data_channel.key, 0), 6000);
}

/// @brief it should correctly handle multiple counter frequency readings.
TEST_F(CounterReadTest, testMultipleCounterReadings) {
    parse_config();
    auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {{100.0}, x::errors::NIL},
                {{150.5}, x::errors::NIL},
                {{200.75}, x::errors::NIL}
            }
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop("stop_cmd", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    const auto start_state = ctx->snapshot()[0];
    EXPECT_EQ(start_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(start_state.details.cmd, "start_cmd");
    EXPECT_EQ(start_state.variant, synnax::status::VARIANT_SUCCESS);

    // Wait for multiple writes
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 3);

    // Verify all three readings
    for (size_t i = 0; i < 3; i++) {
        const auto &fr = mock_factory->writes->at(i);
        ASSERT_EQ(fr.size(), 1);
        ASSERT_EQ(fr.length(), 1);
        ASSERT_TRUE(fr.contains(data_channel.key));
        ASSERT_EQ(fr.times->size(), 1);
        EXPECT_EQ(fr.times->at(0).group, 0);
        EXPECT_EQ(fr.times->at(0).series.size(), 1);
    }

    EXPECT_DOUBLE_EQ(
        mock_factory->writes->at(0).at<double>(data_channel.key, 0),
        100.0
    );
    EXPECT_DOUBLE_EQ(
        mock_factory->writes->at(1).at<double>(data_channel.key, 0),
        150.5
    );
    EXPECT_DOUBLE_EQ(
        mock_factory->writes->at(2).at<double>(data_channel.key, 0),
        200.75
    );

    rt->stop("stop_cmd", true);
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto stop_state = ctx->snapshot()[1];
    EXPECT_EQ(stop_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state.details.cmd, "stop_cmd");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should correctly parse a counter edge count task configuration.
TEST(ReadTaskConfigTest, testCounterEdgeCountConfig) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));

    auto dev = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("test_counter_device"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "Dev1",
        .model = "USB-6343",
    };
    ASSERT_NIL(client->ni.devices.create(dev));
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("edge_count"),
        x::telem::UINT32_T,
        true
    ));

    x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels",
         x::json::json::array({{
             {"type", "ci_edge_count"},
             {"device", dev.key.to_string()},
             {"key", "edge_count_key"},
             {"port", 0},
             {"disabled", false},
             {"channel", ch.key},
             {"active_edge", "Rising"},
             {"count_direction", "CountUp"},
             {"initial_count", 0},
             {"terminal", ""},
         }})}
    };

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_counter_read");
    ASSERT_NIL(p.error());

    // Verify channel configuration
    ASSERT_EQ(cfg->channels.size(), 1);
    EXPECT_EQ(cfg->channels[0]->dev_loc, "Dev1");
}

/// @brief it should correctly parse a counter period task configuration.
TEST(ReadTaskConfigTest, testCounterPeriodConfig) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));

    auto dev = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("test_period_device"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "Dev2",
        .model = "PCIe-6343",
    };
    ASSERT_NIL(client->ni.devices.create(dev));
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("period"),
        x::telem::FLOAT64_T,
        true
    ));

    x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels",
         x::json::json::array({{
             {"type", "ci_period"},
             {"device", dev.key.to_string()},
             {"key", "period_key"},
             {"port", 0},
             {"disabled", false},
             {"channel", ch.key},
             {"range", {{"lower", 0.000001}, {"upper", 0.1}}},
             {"units", "Seconds"},
             {"starting_edge", "Rising"},
             {"meas_method", "DynamicAvg"},
             {"meas_time", 1000000},
             {"divisor", 4},
             {"terminal", ""},
         }})}
    };

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_counter_read");
    ASSERT_NIL(p.error());

    // Verify channel configuration
    ASSERT_EQ(cfg->channels.size(), 1);
    EXPECT_EQ(cfg->channels[0]->dev_loc, "Dev2");
}

/// @brief Verify cross-device task has multiple device locations in channels
TEST(ReadTaskConfigTest, testCrossDeviceChannelLocations) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));

    auto dev1 = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("dev1"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "cDAQ1Mod1",
        .model = "NI 9229",
    };
    ASSERT_NIL(client->ni.devices.create(dev1));

    auto dev2 = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("dev2"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "cDAQ1Mod2",
        .model = "NI 9205",
    };
    ASSERT_NIL(client->ni.devices.create(dev2));

    auto ch1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ch1"),
        x::telem::FLOAT64_T,
        true
    ));
    auto ch2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ch2"),
        x::telem::FLOAT64_T,
        true
    ));
    auto ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("period"),
        x::telem::FLOAT64_T,
        true
    ));

    x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels",
         x::json::json::array(
             {{{"type", "ai_voltage"},
               {"key", "key1"},
               {"port", 0},
               {"disabled", false},
               {"channel", ch1.key},
               {"terminal_config", "Cfg_Default"},
               {"range", {{"lower", -10}, {"upper", 10}}},
               {"device", dev1.key.to_string()}},
              {{"type", "ai_voltage"},
               {"key", "key2"},
               {"port", 0},
               {"disabled", false},
               {"channel", ch2.key},
               {"terminal_config", "Cfg_Default"},
               {"range", {{"lower", -10}, {"upper", 10}}},
               {"device", dev2.key.to_string()}}}
         )}
    };

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_NIL(p.error());

    // Verify both channels have their respective device locations
    ASSERT_EQ(cfg->channels.size(), 2);
    EXPECT_EQ(cfg->channels[0]->dev_loc, "cDAQ1Mod1");
    EXPECT_EQ(cfg->channels[1]->dev_loc, "cDAQ1Mod2");

    // Verify we can extract unique locations (what the validation code does)
    std::set<std::string> unique_locs;
    for (const auto &channel: cfg->channels)
        if (!channel->dev_loc.empty()) { unique_locs.insert(channel->dev_loc); }
    EXPECT_EQ(unique_locs.size(), 2);
    EXPECT_TRUE(unique_locs.contains("cDAQ1Mod1"));
    EXPECT_TRUE(unique_locs.contains("cDAQ1Mod2"));
}

/// @brief Verify a cross-device task fails to parse when a channel's device is missing.
TEST(ReadTaskConfigTest, testCrossDeviceMissingDevice) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));
    auto dev = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("dev1"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "cDAQ1Mod1",
        .model = "NI 9229",
    };
    ASSERT_NIL(client->ni.devices.create(dev));
    auto ch1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ch1"),
        x::telem::FLOAT64_T,
        true
    ));
    auto ch2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ch2"),
        x::telem::FLOAT64_T,
        true
    ));
    const auto voltage_channel = [](const synnax::channel::Key key,
                                    const std::string &device) {
        return x::json::json{
            {"type", "ai_voltage"},
            {"key", "key" + std::to_string(key)},
            {"port", 0},
            {"disabled", false},
            {"channel", key},
            {"terminal_config", "Cfg_Default"},
            {"range", {{"lower", -10}, {"upper", 10}}},
            {"device", device},
        };
    };
    x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels",
         x::json::json::array(
             {voltage_channel(ch1.key, dev.key.to_string()),
              voltage_channel(ch2.key, x::uuid::create().to_string())}
         )}
    };
    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
}

/// @brief it should fail to parse a task when a channel names no device.
TEST(ReadTaskConfigTest, testCrossDeviceChannelWithoutDevice) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));
    auto dev = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("dev1"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "cDAQ1Mod1",
        .model = "NI 9229",
    };
    ASSERT_NIL(client->ni.devices.create(dev));
    auto ch1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ch1"),
        x::telem::FLOAT64_T,
        true
    ));
    auto ch2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ch2"),
        x::telem::FLOAT64_T,
        true
    ));
    const auto voltage_channel = [](const synnax::channel::Key key) {
        return x::json::json{
            {"type", "ai_voltage"},
            {"key", "key" + std::to_string(key)},
            {"port", 0},
            {"disabled", false},
            {"channel", key},
            {"terminal_config", "Cfg_Default"},
            {"range", {{"lower", -10}, {"upper", 10}}},
        };
    };
    x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels",
         x::json::json::array(
             {[&] {
                  auto ch = voltage_channel(ch1.key);
                  ch["device"] = dev.key.to_string();
                  return ch;
              }(),
              voltage_channel(ch2.key)}
         )}
    };
    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    EXPECT_NE(
        p.error().message().find("every channel must name a device"),
        std::string::npos
    );
}

/// @brief it should bind each counter channel to the location of its own device.
TEST(ReadTaskConfigTest, testCounterReadCrossDeviceChannelLocations) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));

    auto dev1 = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("ci_dev1"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "cDAQ2Mod1",
        .model = "NI 9361",
    };
    ASSERT_NIL(client->ni.devices.create(dev1));

    auto dev2 = synnax::ni::device::Device{
        .rack = rack.key,
        .name = make_unique_name("ci_dev2"),
        .resource_name = x::uuid::create().to_string(),
        .alias = "cDAQ2Mod2",
        .model = "NI 9361",
    };
    ASSERT_NIL(client->ni.devices.create(dev2));

    auto ch1 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ci_ch1"),
        x::telem::FLOAT64_T,
        true
    ));
    auto ch2 = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ci_ch2"),
        x::telem::FLOAT64_T,
        true
    ));

    x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels",
         x::json::json::array(
             {{{"type", "ci_frequency"},
               {"key", "ci_key1"},
               {"port", 0},
               {"disabled", false},
               {"channel", ch1.key},
               {"range", {{"lower", 2}, {"upper", 10000}}},
               {"units", "Hz"},
               {"edge", "Rising"},
               {"meas_method", "DynamicAvg"},
               {"meas_time", 1000000},
               {"divisor", 4},
               {"terminal", ""},
               {"device", dev1.key.to_string()}},
              {{"type", "ci_frequency"},
               {"key", "ci_key2"},
               {"port", 1},
               {"disabled", false},
               {"channel", ch2.key},
               {"range", {{"lower", 2}, {"upper", 10000}}},
               {"units", "Hz"},
               {"edge", "Rising"},
               {"meas_method", "DynamicAvg"},
               {"meas_time", 1000000},
               {"divisor", 4},
               {"terminal", ""},
               {"device", dev2.key.to_string()}}}
         )}
    };

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_counter_read");
    ASSERT_NIL(p.error());

    ASSERT_EQ(cfg->channels.size(), 2);
    EXPECT_EQ(cfg->channels[0]->dev_loc, "cDAQ2Mod1");
    EXPECT_EQ(cfg->channels[1]->dev_loc, "cDAQ2Mod2");
}

/// Regression test to ensure enable_auto_commit is set to true in WriterConfig.
/// This prevents data from being written but not committed, making it unavailable for
/// reads.
/// @brief skew warnings should fire for analog read tasks when hardware reports
/// significant skew.
TEST_F(AnalogReadTest, testSkewWarningFiresForAnalogRead) {
    parse_config();
    auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {.data = {0.5}, .skew = 1000}
            }
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    EXPECT_EQ(ctx->snapshot()[0].variant, synnax::status::VARIANT_SUCCESS);

    // Wait for a read cycle to produce the skew warning
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    bool found_warning = false;
    for (const auto &s: ctx->snapshot()) {
        if (s.variant == synnax::status::VARIANT_WARNING &&
            s.message == common::SKEW_WARNING.message) {
            found_warning = true;
            break;
        }
    }
    EXPECT_TRUE(found_warning) << "Expected skew warning for analog read task";
}

/// @brief skew warnings should NOT fire for counter read tasks since they use
/// software timing and skew tracking is meaningless.
TEST_F(CounterReadTest, testSkewWarningSuppressedForCounterRead) {
    parse_config();
    auto rt = create_task(
        std::make_unique<hardware::mock::Reader<double>>(
            std::vector{x::errors::NIL},
            std::vector{x::errors::NIL},
            std::vector<hardware::mock::Reader<double>::ReadResponse>{
                {.data = {100.5}, .skew = 1000}
            }
        )
    );

    rt->start("start_cmd", this->cancel);
    x::defer::defer stop([&] { rt->stop(false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    EXPECT_EQ(ctx->snapshot()[0].variant, synnax::status::VARIANT_SUCCESS);

    // Let a few read cycles execute
    ASSERT_EVENTUALLY_GE(mock_factory->writes->size(), 3);

    // Verify no skew warnings were emitted
    for (const auto &s: ctx->snapshot()) {
        if (s.variant == synnax::status::VARIANT_WARNING) {
            FAIL() << "Unexpected skew warning for counter read task: " << s.message;
        }
    }
}

TEST(ReadTaskConfigTest, testNIDriverSetsAutoCommitTrue) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    j["data_saving_disabled"] = false;

    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ni::ReadTaskConfig>(client, p, "ni_analog_read");
    ASSERT_NIL(p.error());

    // Verify that writer_config has enable_auto_commit set to true
    auto writer_cfg = cfg->writer();
    ASSERT_TRUE(writer_cfg.enable_auto_commit);
}

/// @brief returns the analog config of create_analog_config with one channel for each
/// of keys, on ports 0 to n - 1.
x::json::json analog_config_reading(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::vector<synnax::channel::Key> &keys
) {
    auto j = create_analog_config(client);
    const auto base = j["channels"][0];
    j["channels"] = x::json::json::array();
    for (size_t i = 0; i < keys.size(); i++) {
        auto ch = base;
        ch["key"] = "ch" + std::to_string(i);
        ch["port"] = i;
        ch["channel"] = keys[i];
        j["channels"].push_back(ch);
    }
    return j;
}

/// @brief it should open the writer on the channels of the task, with the stored ones
/// in one time group and the virtual one in none.
TEST(ReadTaskConfigTest, testWriterGroupsStoredChannels) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto a = create_stored_channel(*client, x::telem::FLOAT64_T);
    const auto virt = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("virtual"),
        x::telem::FLOAT64_T,
        true
    ));
    const auto b = create_stored_channel(*client, x::telem::FLOAT64_T);
    auto p = x::json::Parser(analog_config_reading(client, {a.key, virt.key, b.key}));
    const ni::ReadTaskConfig cfg(client, p, "ni_analog_read");
    ASSERT_NIL(p.error());
    const auto writer = cfg.writer();
    EXPECT_EQ(
        writer.channels,
        (std::vector<synnax::channel::Key>{a.key, virt.key, b.key})
    );
    ASSERT_EQ(writer.time_groups.size(), 1);
    EXPECT_EQ(writer.time_groups[0], (std::vector<synnax::channel::Key>{a.key, b.key}));
}

/// @brief it should declare no time group for a task of only virtual channels.
TEST(ReadTaskConfigTest, testWriterOfVirtualChannelsHasNoGroup) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto p = x::json::Parser(create_analog_config(client));
    const ni::ReadTaskConfig cfg(client, p, "ni_analog_read");
    ASSERT_NIL(p.error());
    const auto writer = cfg.writer();
    ASSERT_EQ(writer.channels.size(), 1);
    EXPECT_TRUE(writer.time_groups.empty());
}

/// @brief it should refuse a channel on two enabled ports, since one time group holds
/// each channel once.
TEST(ReadTaskConfigTest, testRejectsChannelOnTwoPorts) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    const auto key = j["channels"][0]["channel"].get<synnax::channel::Key>();
    j = analog_config_reading(client, {key, key});
    auto p = x::json::Parser(j);
    const ni::ReadTaskConfig cfg(client, p, "ni_analog_read");
    ASSERT_OCCURRED_AS(p.error(), x::errors::VALIDATION);
    const auto errors = p.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "channels.1.channel");
    const auto ch = ASSERT_NIL_P(client->channels.retrieve(key));
    EXPECT_EQ(
        errors[0]["message"],
        "dev1/ai0 and dev1/ai1 both use channel " + ch.name +
            ". Give each its own channel, or switch one off, then deploy the task."
    );
}

/// @brief it should accept a channel on two ports when one of them is disabled.
TEST(ReadTaskConfigTest, testAcceptsADisabledEntryOnASharedChannel) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto ch = create_virtual_channel(*client, x::telem::FLOAT64_T);
    auto j = analog_config_reading(client, {ch.key, ch.key});
    j["channels"][1]["disabled"] = true;
    auto p = x::json::Parser(j);
    const ni::ReadTaskConfig cfg(client, p, "ni_analog_read");
    ASSERT_NIL(p.error());
    EXPECT_EQ(cfg.channels.size(), 1);
}

/// @brief a reader that blocks for one sample period, as DAQmx does. A reader that
/// returns at once stamps samples ahead of the clock.
class PacedReader final : public hardware::Reader<double> {
public:
    x::errors::Error start() override { return x::errors::NIL; }
    x::errors::Error stop() override { return x::errors::NIL; }
    x::errors::Error abort() override { return x::errors::NIL; }
    hardware::ReadResult read(size_t, std::vector<double> &) override {
        std::this_thread::sleep_for(std::chrono::milliseconds(40));
        return {};
    }
};

/// @brief runs read tasks on one device that read into one channel, each writing to a
/// live Core.
class SharedChannelReadTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to each start.
    x::breaker::Breaker cancel;
    struct Run {
        std::shared_ptr<task::MockContext> ctx;
        std::shared_ptr<pipeline::testutil::CoreWriterFactory> writers;
        std::unique_ptr<common::ReadTask> read_task;
    };

    std::shared_ptr<synnax::Synnax> client;
    synnax::rack::Rack rack;
    synnax::ni::device::Device dev;
    synnax::channel::Channel data;

    void SetUp() override {
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->data = create_stored_channel(*this->client, x::telem::FLOAT64_T);
        this->rack = ASSERT_NIL_P(this->client->racks.create("cat"));
        this->dev = synnax::ni::device::Device{
            .rack = this->rack.key,
            .name = make_unique_name("my_device"),
            .resource_name = x::uuid::create().to_string(),
            .alias = "dev1",
            .model = "PXI-6255",
        };
        ASSERT_NIL(this->client->ni.devices.create(this->dev));
    }

    void create_task(
        const std::string &name,
        const int port,
        Run &run,
        const bool data_saving_disabled = false
    ) {
        auto task = synnax::task::Task{
            .name = make_unique_channel_name(name),
            .type = "ni_analog_read"
        };
        ASSERT_NIL(this->rack.tasks.create(task));
        auto j = base_analog_config();
        j["data_saving_disabled"] = data_saving_disabled;
        j["channels"][0]["port"] = port;
        j["channels"][0]["device"] = this->dev.key.to_string();
        j["channels"][0]["channel"] = this->data.key;
        auto p = x::json::Parser(j);
        ni::ReadTaskConfig cfg(this->client, p, "ni_analog_read");
        ASSERT_NIL(p.error());
        ni::ReadTaskSource<double>::MakeHardware make_hw =
            [](const ni::ReadTaskConfig &)
            -> std::pair<std::unique_ptr<hardware::Reader<double>>, x::errors::Error> {
            return {std::make_unique<PacedReader>(), x::errors::NIL};
        };
        run.ctx = std::make_shared<task::MockContext>(
            this->client,
            ::driver::outbox::testutil::open(this->client->statuses)
        );
        run.writers = std::make_shared<pipeline::testutil::CoreWriterFactory>(
            this->client
        );
        run.read_task = std::make_unique<common::ReadTask>(
            task,
            run.ctx,
            x::breaker::default_config(task.name),
            std::make_unique<ni::ReadTaskSource<double>>(
                std::move(cfg),
                std::move(make_hw)
            ),
            run.writers
        );
    }

    /// @brief starts first, then asserts that second fails and names first.
    static void assert_second_task_fails(Run &first, Run &second) {
        x::breaker::Breaker cancel;
        first.read_task->start("start_first", cancel);
        x::defer::defer stop([&] { first.read_task->stop("stop_first", true); });
        ASSERT_EVENTUALLY_EQ(
            first.writers->writers_open.load(std::memory_order_acquire),
            1
        );
        second.read_task->start("start_second", cancel);
        x::defer::defer stop_second([&] {
            second.read_task->stop("stop_second", true);
        });
        ASSERT_EVENTUALLY_GE(second.ctx->snapshot().size(), 2);
        const auto failed = second.ctx->snapshot().back();
        EXPECT_EQ(failed.variant, synnax::status::VARIANT_ERROR);
        EXPECT_FALSE(failed.details.running);
        EXPECT_TRUE(failed.description.contains("first_task"));
        EXPECT_TRUE(failed.description.contains("no control authority"));
        EXPECT_EQ(second.writers->writers_open.load(), 0);
        for (const auto &status: first.ctx->snapshot())
            EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR);
        first.read_task->stop("stop_first", true);
    }
};

/// @brief a second task on a running task's channel should fail and name that task.
TEST_F(SharedChannelReadTest, testSecondTaskFails) {
    Run first, second;
    this->create_task("first_task", 0, first);
    this->create_task("second_task", 1, second);
    assert_second_task_fails(first, second);
}

/// @brief a second task should fail when neither task saves data.
TEST_F(SharedChannelReadTest, testSecondTaskFailsWithDataSavingDisabled) {
    Run first, second;
    this->create_task("first_task", 0, first, true);
    this->create_task("second_task", 1, second, true);
    assert_second_task_fails(first, second);
}

/// @brief a task should reopen its writer after a stop, and a stopped task should
/// leave the channel free for another task.
TEST_F(SharedChannelReadTest, testRestartIgnoresReleasedWriter) {
    Run first, second;
    this->create_task("first_task", 0, first);
    this->create_task("second_task", 1, second);
    for (size_t i = 1; i <= 3; i++) {
        first.read_task->start("start_first", this->cancel);
        x::defer::defer stop([&] { first.read_task->stop("stop_first", true); });
        ASSERT_EVENTUALLY_EQ(
            first.writers->writers_open.load(std::memory_order_acquire),
            i
        );
    }
    second.read_task->start("start_second", this->cancel);
    x::defer::defer stop_second([&] { second.read_task->stop("stop_second", true); });
    ASSERT_EVENTUALLY_EQ(
        second.writers->writers_open.load(std::memory_order_acquire),
        1
    );
    second.read_task->stop("stop_second", true);
    for (const auto &status: first.ctx->snapshot())
        EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR) << status.description;
    for (const auto &status: second.ctx->snapshot())
        EXPECT_NE(status.variant, synnax::status::VARIANT_ERROR) << status.description;
}

namespace {
/// @brief a DAQmx API that rejects the sample clock or Verify with DAQmx error text.
class RejectingAPI final : public testutil::ErrorTextAPI {
public:
    /// @brief the error text for configuring the sample clock, when not empty.
    std::string timing_error;
    /// @brief the error text for Verify, when not empty.
    std::string verify_error;

    int32 CfgSampClkTiming(
        TaskHandle task,
        const char source[],
        const float64 rate,
        const int32 activeEdge,
        const int32 sampleMode,
        const uInt64 sampsPerChan
    ) override {
        MockAPI::CfgSampClkTiming(
            task,
            source,
            rate,
            activeEdge,
            sampleMode,
            sampsPerChan
        );
        return this->fail(this->timing_error);
    }

    int32 TaskControl(TaskHandle task, const int32 action) override {
        MockAPI::TaskControl(task, action);
        return this->fail(this->verify_error);
    }
};

/// @brief parses the analog config of create_analog_config at the sample rate.
std::unique_ptr<ReadTaskConfig> parse_analog_config(const double sample_rate = 25) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto j = create_analog_config(client);
    j["sample_rate"] = sample_rate;
    auto p = x::json::Parser(j);
    auto cfg = std::make_unique<ReadTaskConfig>(client, p, "ni_analog_read");
    EXPECT_NIL(p.error());
    return cfg;
}

/// @brief applies an analog read config at the sample rate to a sample clock that runs
/// at rate from timebase. A non-zero rate_status or timebase_status fails that read.
x::errors::Error apply_at_rate(
    const double sample_rate,
    const float64 rate,
    const float64 timebase,
    const int32 rate_status = 0,
    const int32 timebase_status = 0
) {
    const auto cfg = parse_analog_config(sample_rate);
    auto api = std::make_shared<testutil::ClockAPI>();
    api->rate = rate;
    api->timebase = timebase;
    api->rate_status = rate_status;
    api->timebase_status = timebase_status;
    return cfg->apply(std::make_shared<daqmx::SugaredAPI>(api), nullptr, {0});
}

/// @brief applies cfg to the rejecting API and returns its field errors.
x::json::json apply_field_errors(
    const ReadTaskConfig &cfg,
    const std::shared_ptr<RejectingAPI> &api
) {
    const auto err = cfg.apply(std::make_shared<daqmx::SugaredAPI>(api), nullptr, {0});
    EXPECT_TRUE(err.matches(x::errors::VALIDATION)) << err;
    return x::json::json::parse(err.data())["errors"];
}

using SplitReadTest = testutil::SplitTest;
using testutil::args_per_task;
using testutil::ci_frequency;
using testutil::task_names;
}

/// @brief it should put a Verify error on the field of the channel that DAQmx names.
TEST(ReadTaskConfigTest, testApplyPutsVerifyErrorOnChannel) {
    const auto cfg = parse_analog_config();
    auto api = std::make_shared<RejectingAPI>();
    api->verify_error = "Requested value is not a supported value for this property."
                        "\n\nProperty: DAQmx_AI_Max\nValue Must Be Greater Than: -5.0"
                        "\nValue Must Be Less Than: 5.0\nChannel Name: channels_0\n";
    const auto fields = apply_field_errors(*cfg, api);
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["path"], "channels.0.range.upper");
    EXPECT_EQ(fields[0]["message"], "Must be between -5 and 5");
}

/// @brief it should put a sample clock source error on the timing source field.
TEST(ReadTaskConfigTest, testApplyPutsTimingSourceError) {
    const auto cfg = parse_analog_config();
    auto api = std::make_shared<RejectingAPI>();
    api->timing_error = "Source terminal to be routed could not be found on the "
                        "device.\n\nProperty: DAQmx_SampClk_Src\n";
    const auto fields = apply_field_errors(*cfg, api);
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["path"], "timing_source");
    EXPECT_EQ(
        fields[0]["message"],
        "Source terminal to be routed could not be found on the device."
    );
    EXPECT_TRUE(api->calls_to("TaskControl").empty());
}

/// @brief it should fail with a sample rate field error when DAQmx moves the rate by
/// more than one step of the timebase, as an NI 9229 runs 1000 Hz at 1612.9 Hz.
TEST(ReadTaskConfigTest, testApplyFailsOnMovedSampleRate) {
    const auto err = apply_at_rate(1000, 1612.903226, 12.8e6);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    const auto fields = x::json::json::parse(err.data())["errors"];
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["path"], "sample_rate");
    EXPECT_EQ(fields[0]["message"], "Device would run at 1612.903226 Hz");
}

/// @brief it should fail on a rate that moved by more than one step of the timebase
/// but less than 0.1 % of the rate. 10000 Hz is 50 kHz / 5, so a 12.8 MHz timebase
/// gives a 7.8 Hz step, and 9991 Hz is 9 Hz away.
TEST(ReadTaskConfigTest, testApplyFailsOnRateMovedByMoreThanOneStep) {
    const auto err = apply_at_rate(9991, 10000, 12.8e6);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    const auto fields = x::json::json::parse(err.data())["errors"];
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["path"], "sample_rate");
    EXPECT_EQ(fields[0]["message"], "Device would run at 10000 Hz");
}

/// @brief it should accept the nearest rate of the timebase, as an X Series device
/// runs 30000 Hz at 30003.0003 Hz.
TEST(ReadTaskConfigTest, testApplyAcceptsNearestTimebaseRate) {
    ASSERT_NIL(apply_at_rate(30000, 30003.0003, 100e6));
}

/// @brief it should fail on a rate one step away when the step is more than 0.1 % of
/// the rate, as an X Series device runs 1004000 Hz at 1010101.01 Hz.
TEST(ReadTaskConfigTest, testApplyFailsOnLargeTimebaseStep) {
    const auto err = apply_at_rate(1004000, 1010101.0101, 100e6);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    const auto fields = x::json::json::parse(err.data())["errors"];
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["message"], "Device would run at 1010101.01 Hz");
}

/// @brief it should start when DAQmx cannot report the sample rate, as the old minimum
/// rate check did when it could not read the minimum.
TEST(ReadTaskConfigTest, testApplySkipsRateCheckWhenRateIsUnreadable) {
    ASSERT_NIL(apply_at_rate(1000, 1612.903226, 12.8e6, DAQmxErrorAttrNotSupported));
}

/// @brief it should accept a rate within 0.1 % when DAQmx cannot report the timebase,
/// though one step of the timebase would fail it.
TEST(ReadTaskConfigTest, testApplyAcceptsSmallMoveWhenTimebaseIsUnreadable) {
    ASSERT_NIL(apply_at_rate(9991, 10000, 12.8e6, 0, DAQmxErrorAttrNotSupported));
}

/// @brief it should fail on a rate more than 0.1 % away when DAQmx cannot report the
/// timebase.
TEST(ReadTaskConfigTest, testApplyFailsOnLargeMoveWhenTimebaseIsUnreadable) {
    const auto
        err = apply_at_rate(1000, 1612.903226, 12.8e6, 0, DAQmxErrorAttrNotSupported);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    const auto fields = x::json::json::parse(err.data())["errors"];
    ASSERT_EQ(fields.size(), 1);
    EXPECT_EQ(fields[0]["path"], "sample_rate");
}

/// @brief it should accept a rate that DAQmx reads back with rounding, as a PXIe-4303
/// reads 1000 Hz back as 1000.0000003 Hz.
TEST(ReadTaskConfigTest, testApplyAcceptsRoundedRate) {
    ASSERT_NIL(apply_at_rate(1000, 1000.0000003, 16.384e6));
}

/// @brief it should give each counter channel a DAQmx task of its own, as DAQmx
/// allows one counter channel per task.
TEST_F(SplitReadTest, testCounterReadRunsOneDAQmxTaskPerCounter) {
    const auto dev = this->create_device("dev1");
    synnax::channel::Channel ch_0;
    synnax::channel::Channel ch_1;
    ASSERT_NO_FATAL_FAILURE(this->create_virtual_channel(ch_0));
    ASSERT_NO_FATAL_FAILURE(this->create_virtual_channel(ch_1));
    const x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels",
         x::json::json::array(
             {ci_frequency(0, ch_0.key, dev.key.to_string()),
              ci_frequency(1, ch_1.key, dev.key.to_string())}
         )},
    };
    auto p = x::json::Parser(j);
    const ReadTaskConfig cfg(this->client, p, "ni_counter_read");
    ASSERT_NIL(p.error());
    const auto hw = ASSERT_NIL_P(
        (make_hardware<hardware::daqmx::CounterReader, ReadTaskSource<double>>(
            this->dmx,
            "my_task",
            cfg
        ))
    );
    EXPECT_NE(dynamic_cast<hardware::SplitReader<double> *>(hw.get()), nullptr);
    EXPECT_EQ(
        task_names(*this->mock),
        (std::vector<std::string>{"my_task [0]", "my_task [1]"})
    );
    EXPECT_EQ(
        args_per_task(*this->mock, "CreateCIFreqChan", "counter"),
        (std::vector<std::vector<std::string>>{{"dev1/ctr0"}, {"dev1/ctr1"}})
    );
}

/// @brief it should keep a hardware-timed analog read across two devices in one
/// DAQmx task, so its channels share one sample clock.
TEST_F(SplitReadTest, testHardwareTimedAnalogReadRunsOneDAQmxTask) {
    const auto dev_1 = this->create_device("dev1");
    const auto dev_2 = this->create_device("dev2");
    synnax::channel::Channel ch_0;
    synnax::channel::Channel ch_1;
    ASSERT_NO_FATAL_FAILURE(this->create_virtual_channel(ch_0));
    ASSERT_NO_FATAL_FAILURE(this->create_virtual_channel(ch_1));
    x::json::json channel{
        {"type", "ai_voltage"},
        {"key", "ai0"},
        {"port", 0},
        {"disabled", false},
        {"terminal_config", "Cfg_Default"},
        {"range", {{"lower", -10}, {"upper", 10}}},
        {"channel", ch_0.key},
        {"device", dev_1.key.to_string()},
    };
    auto second = channel;
    second["key"] = "ai1";
    second["channel"] = ch_1.key;
    second["device"] = dev_2.key.to_string();
    const x::json::json j{
        {"data_saving_disabled", true},
        {"sample_rate", 25},
        {"stream_rate", 25},
        {"channels", x::json::json::array({channel, second})},
    };
    auto p = x::json::Parser(j);
    const ReadTaskConfig cfg(this->client, p, "ni_analog_read");
    ASSERT_NIL(p.error());
    const auto hw = ASSERT_NIL_P(
        (make_hardware<hardware::daqmx::AnalogReader, ReadTaskSource<double>>(
            this->dmx,
            "my_task",
            cfg
        ))
    );
    EXPECT_EQ(dynamic_cast<hardware::SplitReader<double> *>(hw.get()), nullptr);
    EXPECT_EQ(task_names(*this->mock), (std::vector<std::string>{"my_task"}));
    EXPECT_EQ(
        args_per_task(*this->mock, "CreateAIVoltageChan", "physicalChannel"),
        (std::vector<std::vector<std::string>>{{"dev1/ai0", "dev2/ai0"}})
    );
    EXPECT_EQ(this->mock->calls_to("CfgSampClkTiming").size(), 1);
}
}
