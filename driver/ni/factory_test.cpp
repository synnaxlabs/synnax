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
#include <utility>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/ni/daqmx/mock.h"
#include "driver/ni/hardware/hardware.h"
#include "driver/ni/ni.h"
#include "driver/ni/read_task.h"
#include "driver/outbox/testutil/testutil.h"

namespace driver::ni {
/// @brief the description of a configure that fails because DAQmx does not load.
const std::string DAQMX_MISSING = "National Instruments NI-DAQmx shared library is not "
                                  "installed. Download here: "
                                  "https://www.ni.com/en/support/downloads/drivers/"
                                  "download.ni-daq-mx.html.";

/// @brief an NI factory whose NI-DAQmx library fails to load once, then loads.
class FactoryTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to configure_task and exec.
    x::breaker::Breaker cancel;

    std::shared_ptr<task::MockContext> ctx;
    synnax::task::Task task;
    int dmx_loads = 0;
    Factory factory = Factory(
        [this]() -> std::pair<std::shared_ptr<daqmx::SugaredAPI>, x::errors::Error> {
            if (this->dmx_loads++ == 0)
                return {nullptr, driver::errors::missing_lib(daqmx::LIBRARY_INFO)};
            return {
                std::make_shared<daqmx::SugaredAPI>(std::make_shared<daqmx::MockAPI>()),
                x::errors::NIL
            };
        },
        []() -> std::pair<std::shared_ptr<syscfg::SugaredAPI>, x::errors::Error> {
            return {nullptr, driver::errors::missing_lib(syscfg::LIBRARY_INFO)};
        }
    );

    void SetUp() override {
        this->cancel.start();
        const auto client = std::make_shared<synnax::Synnax>(new_test_client());
        this->ctx = std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        const auto rack = ASSERT_NIL_P(client->racks.create("ni_factory"));
        auto dev = synnax::ni::device::Device{
            .rack = rack.key,
            .name = "my_device",
            .resource_name = x::uuid::create().to_string(),
            .alias = "dev1",
            .model = "PXI-6255",
        };
        ASSERT_NIL(client->ni.devices.create(dev));
        const auto ch = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("ni_factory"),
            x::telem::FLOAT64_T,
            true
        ));
        this->task = synnax::task::Task{
            .rack = rack.key,
            .name = "my_task",
            .type = ANALOG_READ_TASK_TYPE,
            .config = {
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
                     {"channel", ch.key},
                     {"terminal_config", "Cfg_Default"},
                     {"range", {{"lower", 0}, {"upper", 1}}},
                     {"sensitivity", 0},
                     {"current_excit_source", "Internal"},
                     {"current_excit_val", 0},
                     {"custom_scale", {{"type", "none"}}},
                     {"units", "g"},
                     {"sensitivity_units", "mVoltsPerG"},
                     {"device", dev.key.to_string()},
                 }})},
            },
        };
    }

    void TearDown() override { this->cancel.stop(); }
};

/// @brief it should fail to configure a read task while NI-DAQmx does not load, and
/// configure it once NI-DAQmx loads.
TEST_F(FactoryTest, ConfigureFailsUntilDAQmxLoads) {
    const auto [failed, failed_handled] = this->factory.configure_task(
        this->ctx,
        this->task,
        "configure_cmd",
        this->cancel
    );
    EXPECT_TRUE(failed_handled);
    EXPECT_EQ(failed, nullptr);
    ASSERT_EQ(this->ctx->statuses.size(), 1);
    const auto &status = this->ctx->statuses[0];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(status.description, DAQMX_MISSING);
    EXPECT_EQ(status.details.cmd, "configure_cmd");
    const auto [configured, handled] = this->factory.configure_task(
        this->ctx,
        this->task,
        "configure_cmd",
        this->cancel
    );
    EXPECT_TRUE(handled);
    EXPECT_NE(configured, nullptr);
    EXPECT_EQ(this->dmx_loads, 2);
}

/// @brief it should report the missing NI-DAQmx library at boot for a task that starts
/// on its own.
TEST_F(FactoryTest, AutoStartReportsMissingDAQmxAtBoot) {
    this->task.config["auto_start"] = true;
    const auto [tsk, handled] = this->factory.configure_task(
        this->ctx,
        this->task,
        task::NO_COMMAND,
        this->cancel
    );
    EXPECT_TRUE(handled);
    EXPECT_EQ(tsk, nullptr);
    ASSERT_EQ(this->ctx->statuses.size(), 1);
    const auto &status = this->ctx->statuses[0];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(status.description, DAQMX_MISSING);
    EXPECT_EQ(status.details.cmd, task::NO_COMMAND);
}

namespace {
class MakeHardwareTest : public ::testing::Test {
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

    synnax::ni::device::Device create_device(const std::string &alias) {
        auto dev = synnax::ni::device::Device{
            .rack = this->rack.key,
            .name = alias,
            .resource_name = x::uuid::create().to_string(),
            .alias = alias,
            .model = "PXI-6255",
        };
        EXPECT_NIL(this->client->ni.devices.create(dev));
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
}

/// @brief it should clear every DAQmx task it created when a later one fails to
/// configure, so the next start can claim their names again.
TEST_F(MakeHardwareTest, FailedConfigureClearsCreatedTasks) {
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
}
