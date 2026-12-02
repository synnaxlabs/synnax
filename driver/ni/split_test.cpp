// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/ni/daqmx/mock.h"
#include "driver/ni/hardware/hardware.h"
#include "driver/ni/ni.h"
#include "driver/ni/read_task.h"
#include "driver/ni/write_task.h"

namespace driver::ni {
/// @brief returns the arg of each call to fn, grouped by the DAQmx task it follows.
std::vector<std::vector<std::string>> args_per_task(
    const daqmx::MockAPI &mock,
    const std::string &fn,
    const std::string &arg
) {
    std::vector<std::vector<std::string>> tasks;
    for (const auto &call: mock.calls)
        if (call["fn"] == "CreateTask")
            tasks.emplace_back();
        else if (call["fn"] == fn)
            tasks.back().push_back(call["args"][arg]);
    return tasks;
}

/// @brief returns the session name of each DAQmx task, in creation order.
std::vector<std::string> task_names(const daqmx::MockAPI &mock) {
    std::vector<std::string> names;
    for (const auto &call: mock.calls_to("CreateTask"))
        names.push_back(call["args"]["sessionName"]);
    return names;
}

class SplitTest : public ::testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client;
    synnax::rack::Rack rack;
    std::shared_ptr<daqmx::MockAPI> mock = std::make_shared<daqmx::MockAPI>();
    std::shared_ptr<daqmx::SugaredAPI> dmx = std::make_shared<daqmx::SugaredAPI>(
        this->mock
    );

    void SetUp() override {
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->rack = ASSERT_NIL_P(this->client->racks.create("ni_split"));
    }

    synnax::device::Device create_device(const std::string &location) {
        auto dev = synnax::device::Device{
            .key = make_unique_channel_name("ni_split_device"),
            .rack = this->rack.key,
            .location = location,
            .make = "ni",
            .model = "PXI-6255",
            .name = location,
        };
        EXPECT_NIL(this->client->devices.create(dev));
        return dev;
    }

    void create_virtual_channel(synnax::channel::Channel &ch) {
        ch = ASSERT_NIL_P(this->client->channels.create(
            make_unique_channel_name("ni_split"),
            x::telem::FLOAT64_T,
            true
        ));
    }
};

/// @brief returns a counter frequency channel on the given port and device.
x::json::json ci_frequency(
    const int port,
    const synnax::channel::Key channel,
    const std::string &device
) {
    return {
        {"type", "ci_frequency"},
        {"key", "ci" + std::to_string(port)},
        {"port", port},
        {"disabled", false},
        {"channel", channel},
        {"range", {{"lower", 2}, {"upper", 10000}}},
        {"units", "Hz"},
        {"edge", "Rising"},
        {"meas_method", "DynamicAvg"},
        {"meas_time", 1000000},
        {"divisor", 4},
        {"terminal", ""},
        {"custom_scale", {{"type", "none"}}},
        {"device", device},
    };
}

/// @brief it should give each counter channel a DAQmx task of its own, as DAQmx
/// allows one counter channel per task.
TEST_F(SplitTest, CounterReadRunsOneDAQmxTaskPerCounter) {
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
             {ci_frequency(0, ch_0.key, dev.key), ci_frequency(1, ch_1.key, dev.key)}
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

/// @brief a mock NI-DAQmx API that fails the second counter channel it creates.
class FailSecondCounterAPI final : public daqmx::MockAPI {
    int counters = 0;

public:
    int32 CreateCIFreqChan(
        TaskHandle task,
        const char counter[],
        const char nameToAssignToChannel[],
        const float64 minVal,
        const float64 maxVal,
        const int32 units,
        const int32 edge,
        const int32 measMethod,
        const float64 measTime,
        const uInt32 divisor,
        const char customScaleName[]
    ) override {
        MockAPI::CreateCIFreqChan(
            task,
            counter,
            nameToAssignToChannel,
            minVal,
            maxVal,
            units,
            edge,
            measMethod,
            measTime,
            divisor,
            customScaleName
        );
        return ++this->counters == 2 ? DAQmxErrorInvalidPhysChanName : 0;
    }

    int32 GetExtendedErrorInfo(char errorString[], const uInt32 bufferSize) override {
        if (bufferSize == 0) return 1;
        errorString[0] = '\0';
        return 0;
    }
};

/// @brief it should clear every DAQmx task it created when a later one fails to
/// configure, so the next start can claim their names again.
TEST_F(SplitTest, FailedConfigureClearsCreatedTasks) {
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
             {ci_frequency(0, ch_0.key, dev.key), ci_frequency(1, ch_1.key, dev.key)}
         )},
    };
    auto p = x::json::Parser(j);
    const ReadTaskConfig cfg(this->client, p, "ni_counter_read");
    ASSERT_NIL(p.error());
    const auto mock = std::make_shared<FailSecondCounterAPI>();
    ASSERT_OCCURRED_AS_P(
        (make_hardware<hardware::daqmx::CounterReader, ReadTaskSource<double>>(
            std::make_shared<daqmx::SugaredAPI>(mock),
            "my_task",
            cfg
        )),
        daqmx::CRITICAL_ERROR
    );
    EXPECT_EQ(mock->calls_to("CreateTask").size(), 2);
    EXPECT_EQ(mock->calls_to("ClearTask").size(), 2);
}

/// @brief it should keep a hardware-timed analog read across two devices in one
/// DAQmx task, so its channels share one sample clock.
TEST_F(SplitTest, HardwareTimedAnalogReadRunsOneDAQmxTask) {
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
        {"custom_scale", {{"type", "none"}}},
        {"channel", ch_0.key},
        {"device", dev_1.key},
    };
    auto second = channel;
    second["key"] = "ai1";
    second["channel"] = ch_1.key;
    second["device"] = dev_2.key;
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

/// @brief it should give each device of a write a DAQmx task of its own, and write
/// each DAQmx task the values of its outputs.
TEST_F(SplitTest, WriteRunsOneDAQmxTaskPerDevice) {
    const auto dev = this->create_device("dev1");
    auto state_idx = synnax::channel::Channel{
        .name = make_unique_channel_name("ni_split_state_idx"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(this->client->channels.create(state_idx));
    std::vector<synnax::channel::Channel> states;
    std::vector<synnax::channel::Channel> cmds;
    for (int i = 0; i < 2; i++) {
        auto state = synnax::channel::Channel{
            .name = make_unique_channel_name("ni_split_state"),
            .data_type = x::telem::FLOAT64_T,
            .index = state_idx.key,
        };
        ASSERT_NIL(this->client->channels.create(state));
        states.push_back(state);
        synnax::channel::Channel cmd;
        ASSERT_NO_FATAL_FAILURE(this->create_virtual_channel(cmd));
        cmds.push_back(cmd);
    }
    auto channels = x::json::json::array();
    for (int i = 0; i < 2; i++)
        channels.push_back({
            {"type", "ao_voltage"},
            {"key", "ao" + std::to_string(i)},
            {"port", i},
            {"disabled", false},
            {"range", {{"lower", 0}, {"upper", 1}}},
            {"state_channel", states[i].key},
            {"cmd_channel", cmds[i].key},
            {"custom_scale", {{"type", "none"}}},
        });
    const x::json::json j{
        {"data_saving_disabled", true},
        {"state_rate", 25},
        {"device", dev.key},
        {"channels", channels},
    };
    auto p = x::json::Parser(j);
    WriteTaskConfig cfg(this->client, p, "ni_analog_write");
    ASSERT_NIL(p.error());
    // Output channels hold no device yet, so move the second output to a second
    // device by hand.
    cfg.channels.at(cmds[1].key)->dev_loc = "dev2";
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
}
