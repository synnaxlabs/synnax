// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/ni/daqmx/mock.h"
#include "driver/ni/daqmx/sugared.h"

namespace driver::ni::testutil {
/// @brief a mock NI-DAQmx API whose extended error info is error_text.
class ErrorTextAPI : public daqmx::MockAPI {
public:
    /// @brief the text that GetExtendedErrorInfo returns.
    std::string error_text;

    ErrorTextAPI() = default;

    explicit ErrorTextAPI(std::string error_text): error_text(std::move(error_text)) {}

    int32 GetExtendedErrorInfo(char buf[], const uInt32 size) override {
        if (buf == nullptr || size == 0)
            return static_cast<int32>(this->error_text.size() + 1);
        buf[this->error_text.copy(buf, size - 1)] = '\0';
        return 0;
    }

protected:
    /// @brief sets the error text to text and returns a DAQmx error, or returns 0 when
    /// text is empty.
    int32 fail(const std::string &text) {
        if (text.empty()) return 0;
        this->error_text = text;
        return DAQmxErrorInvalidAttributeValue;
    }
};

/// @brief a mock NI-DAQmx API whose sample clock runs at the rate that the task sets,
/// as most devices do.
class ClockAPI : public ErrorTextAPI {
public:
    ClockAPI(): ErrorTextAPI("Specified property is not supported.") {}

    /// @brief the rate that the sample clock runs at in place of the rate that the task
    /// sets, as a device runs a rate that its timebase cannot divide down to.
    std::optional<float64> rate;
    /// @brief the rate of the sample clock timebase.
    float64 timebase = 100e6;
    /// @brief the status that a read of the sample clock rate returns.
    int32 rate_status = 0;
    /// @brief the status that a read of the sample clock timebase returns.
    int32 timebase_status = 0;

    int32 GetTimingAttributeDouble(
        TaskHandle task,
        const int32 attribute,
        float64 *value
    ) override {
        MockAPI::GetTimingAttributeDouble(task, attribute, value);
        if (attribute == DAQmx_SampClk_Timebase_Rate) {
            *value = this->timebase;
            return this->timebase_status;
        }
        if (attribute == DAQmx_SampClk_Rate && this->rate_status != 0)
            return this->rate_status;
        const auto set = this->calls_to("CfgSampClkTiming");
        if (attribute == DAQmx_SampClk_Rate && !set.empty())
            *value = this->rate.value_or(set.back()["args"]["rate"].get<float64>());
        return 0;
    }
};

/// @brief a fixture with a rack in a live Core and a mock NI-DAQmx API, for specs that
/// split channels across DAQmx tasks.
class SplitTest : public ::testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client;
    synnax::rack::Rack rack;
    std::shared_ptr<ClockAPI> mock = std::make_shared<ClockAPI>();
    std::shared_ptr<daqmx::SugaredAPI> dmx = std::make_shared<daqmx::SugaredAPI>(
        this->mock
    );

    void SetUp() override {
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->rack = ASSERT_NIL_P(this->client->racks.create("ni_split"));
    }

    /// @brief creates an NI device on the rack with the alias.
    synnax::ni::device::Device create_device(const std::string &alias) {
        auto dev = synnax::ni::device::Device{
            .rack = this->rack.key,
            .name = make_unique_name(alias),
            .resource_name = x::uuid::create().to_string(),
            .alias = alias,
            .model = "PXI-6255",
        };
        EXPECT_NIL(this->client->ni.devices.create(dev));
        return dev;
    }

    /// @brief creates a virtual float64 channel and assigns it to ch.
    void create_virtual_channel(synnax::channel::Channel &ch) {
        ch = ASSERT_NIL_P(this->client->channels.create(
            make_unique_channel_name("ni_split"),
            x::telem::FLOAT64_T,
            true
        ));
    }
};

/// @brief returns a counter frequency channel on the given port and device.
inline x::json::json ci_frequency(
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

/// @brief returns the arg of each call to fn, grouped by the DAQmx task it follows.
inline std::vector<std::vector<std::string>> args_per_task(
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
inline std::vector<std::string> task_names(const daqmx::MockAPI &mock) {
    std::vector<std::string> names;
    for (const auto &call: mock.calls_to("CreateTask"))
        names.push_back(call["args"]["sessionName"]);
    return names;
}
}
