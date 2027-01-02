// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cmath>
#include <cstdint>
#include <memory>
#include <set>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/logix/controller/controller.h"
#include "client/cpp/logix/controller/proto.gen.h"
#include "client/cpp/scale/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/testutil.h"
#include "driver/errors/errors.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/logix.h"
#include "driver/logix/read_task.h"
#include "driver/logix/testutil/controller.h"
#include "driver/logix/testutil/record.h"
#include "driver/outbox/testutil/testutil.h"

namespace driver::logix {
namespace {
using ::api::logix_controller::pb::RetrieveRequest;
using ::api::logix_controller::pb::RetrieveResponse;

/// @brief what a Core answers when a task retrieves its controller.
struct CoreAnswer {
    synnax::logix::controller::Controller controller;
    x::errors::Error err;
};

/// @brief a transport that sends each retrieve of a controller the same answer, which a
/// test may change between two reads.
class AnswerClient final : public synnax::logix::controller::RetrieveClient {
    std::shared_ptr<const CoreAnswer> answer;

public:
    explicit AnswerClient(std::shared_ptr<const CoreAnswer> answer):
        answer(std::move(answer)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<RetrieveResponse, x::errors::Error> send_with(
        const std::string &,
        RetrieveRequest &,
        const freighter::SendOptions &
    ) override {
        if (this->answer->err) return {RetrieveResponse(), this->answer->err};
        auto [pb, err] = this->answer->controller.to_proto();
        RetrieveResponse res;
        *res.add_controllers() = std::move(pb);
        return {std::move(res), err};
    }
};
}

/// @brief a simulated controller, its record in the Core, and sources that read it.
class LogixReadTest : public testing::Test {
protected:
    x::breaker::Breaker breaker;
    std::shared_ptr<synnax::Synnax> client;
    synnax::rack::Rack rack;
    testutil::Controller controller;
    synnax::logix::controller::Controller record;
    connection::Groups groups;
    x::json::json config;

    void SetUp() override {
        this->breaker.start();
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->rack = ASSERT_NIL_P(
            testutil::create_rack(*this->client, "logix_read_rack")
        );
        this->controller.start();
        this->record = ASSERT_NIL_P(
            testutil::create_record(*this->client, this->rack.key, this->controller)
        );
        this->config = {
            {"device", this->record.key.to_string()},
            {"sample_rate", 50},
            {"stream_rate", 50},
            {"channels", x::json::json::array()},
        };
    }

    void TearDown() override { this->breaker.stop(); }

    /// @brief reads tag into ch in the config.
    void bind(const std::string &tag, const synnax::channel::Channel &ch) {
        this->config["channels"].push_back({{"tag", tag}, {"channel", ch.key}});
    }

    /// @returns the text of the error at path of the config, or nothing when the path
    /// has no error.
    std::string config_error(const std::string &path) {
        x::json::Parser parser(this->config);
        const ReadTaskConfig cfg(this->client, parser);
        const auto errors = parser.error_json();
        for (const auto &err: errors.at("errors"))
            if (err["path"] == path) return err["message"];
        return "";
    }

    /// @brief takes the retrieves of controllers from the Core.
    /// @returns the answer to each later retrieve, which starts as the stored record.
    std::shared_ptr<CoreAnswer> replace_retrieves() {
        auto answer = std::make_shared<CoreAnswer>(CoreAnswer{.controller = record});
        this->client->logix.controllers = synnax::logix::controller::Client(
            nullptr,
            std::make_unique<AnswerClient>(answer)
        );
        return answer;
    }

    /// @returns a source of the config, which has started.
    std::unique_ptr<ReadTaskSource> start_source() {
        x::json::Parser parser(this->config);
        ReadTaskConfig cfg(this->client, parser);
        EXPECT_NIL(parser.error());
        auto source = std::make_unique<ReadTaskSource>(
            this->client,
            std::move(cfg),
            this->groups.take(4)
        );
        EXPECT_NIL(source->start("", this->breaker));
        return source;
    }
};

/// @brief it should read each tag into its channel, stamped with the time of the read.
TEST_F(LogixReadTest, Reads) {
    this->controller.set<float>("Rate", 2.5F);
    this->controller.set<std::int32_t>("Program:Main.Count", 7);
    const auto rate = create_stored_channel(*this->client);
    const auto count = create_virtual_channel(*this->client, x::telem::INT32_T);
    this->bind("Rate", rate);
    this->bind("Program:Main.Count", count);
    const auto source = this->start_source();
    x::telem::Frame fr;
    const auto before = x::telem::Timestamp::now();
    const auto res = source->read(this->breaker, fr);
    const auto after = x::telem::Timestamp::now();
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty());
    EXPECT_EQ(fr.at<float>(rate.key, 0), 2.5F);
    EXPECT_EQ(fr.at<std::int32_t>(count.key, 0), 7);
    const auto *const time = fr.time(0);
    ASSERT_NE(time, nullptr);
    ASSERT_EQ(time->size(), 1);
    EXPECT_GE(time->at<x::telem::Timestamp>(0), before);
    EXPECT_LE(time->at<x::telem::Timestamp>(0), after);
}

/// @brief it should read as many samples at once as the rates ask for.
TEST_F(LogixReadTest, SamplesPerRead) {
    this->controller.set<float>("Rate", 2.5F);
    this->config["sample_rate"] = 100;
    this->config["stream_rate"] = 25;
    const auto rate = create_stored_channel(*this->client);
    this->bind("Rate", rate);
    const auto source = this->start_source();
    x::telem::Frame fr;
    ASSERT_NIL(source->read(this->breaker, fr).error);
    ASSERT_EQ(fr.length(), 4);
    const auto *const time = fr.time(0);
    ASSERT_NE(time, nullptr);
    for (int i = 1; i < 4; i++)
        EXPECT_GT(
            time->at<x::telem::Timestamp>(i),
            time->at<x::telem::Timestamp>(i - 1)
        );
}

/// @brief it should convert a value to the type of its channel, and warn when the type
/// cannot hold it.
TEST_F(LogixReadTest, Converts) {
    this->controller.set<std::int32_t>("Count", 300);
    const auto wide = create_virtual_channel(*this->client, x::telem::FLOAT64_T);
    const auto narrow = create_virtual_channel(
        *this->client,
        x::telem::UINT8_T,
        "narrow"
    );
    this->bind("Count", wide);
    this->bind("Count", narrow);
    const auto source = this->start_source();
    x::telem::Frame fr;
    const auto res = source->read(this->breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.at<double>(wide.key, 0), 300);
    EXPECT_FALSE(fr.contains(narrow.key));
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_EQ(
        res.warning.description,
        "Channel " + narrow.name +
            " (Count): its value does not fit in a uint8 channel."
    );
}

/// @brief it should name an integer channel that drops the fraction of a REAL, in each
/// read, and still write its value.
TEST_F(LogixReadTest, NamesChannelsThatDropFractions) {
    this->controller.set<float>("Rate", 2.75F);
    const auto whole = create_virtual_channel(*this->client, x::telem::INT32_T);
    const auto real = create_virtual_channel(*this->client, x::telem::FLOAT64_T);
    this->bind("Rate", whole);
    this->bind("Rate", real);
    const auto source = this->start_source();
    x::telem::Frame fr;
    for (int i = 0; i < 2; i++) {
        const auto res = source->read(this->breaker, fr);
        ASSERT_NIL(res.error);
        EXPECT_EQ(fr.at<std::int32_t>(whole.key, 0), 2);
        EXPECT_TRUE(res.warning.empty());
        EXPECT_EQ(res.truncated, std::set{whole.name + " (int32)"});
    }
}

/// @brief it should not name an integer channel when the value does not fit in it.
TEST_F(LogixReadTest, NamesNoChannelOfABadValue) {
    this->controller.set<float>("Rate", 1e12F);
    const auto whole = create_virtual_channel(*this->client, x::telem::INT32_T);
    this->bind("Rate", whole);
    const auto source = this->start_source();
    x::telem::Frame fr;
    const auto res = source->read(this->breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_FALSE(fr.contains(whole.key));
    EXPECT_EQ(res.warning.message, "Received bad values");
    EXPECT_TRUE(res.truncated.empty());
}

/// @brief it should read a BOOL and one bit of an integer into boolean channels.
TEST_F(LogixReadTest, ReadsBooleans) {
    this->controller.set<bool>("Run", true);
    this->controller.set<std::int32_t>("Faults", 0b0100);
    const auto on = create_virtual_channel(*this->client, x::telem::BOOLEAN_T, "on");
    const auto low = create_virtual_channel(*this->client, x::telem::BOOLEAN_T, "low");
    const auto high = create_virtual_channel(
        *this->client,
        x::telem::BOOLEAN_T,
        "high"
    );
    this->bind("Run", on);
    this->bind("Faults.1", low);
    this->bind("Faults.2", high);
    const auto source = this->start_source();
    x::telem::Frame fr;
    const auto res = source->read(this->breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty());
    EXPECT_EQ(fr.at<std::uint8_t>(on.key, 0), 1);
    EXPECT_EQ(fr.at<std::uint8_t>(low.key, 0), 0);
    EXPECT_EQ(fr.at<std::uint8_t>(high.key, 0), 1);
}

/// @brief it should skip every stored channel when one of them has a bad value, keep
/// the virtual ones, and warn once for the bad channel, not once for each sample.
TEST_F(LogixReadTest, BadValueSkips) {
    this->controller.set<float>("Rate", 2.5F);
    this->config["sample_rate"] = 100;
    this->config["stream_rate"] = 25;
    const auto stored = create_stored_channel(*this->client);
    const auto missing = create_stored_channel(*this->client);
    const auto live = create_virtual_channel(*this->client);
    this->bind("Rate", stored);
    this->bind("Missing", missing);
    this->bind("Rate", live);
    const auto source = this->start_source();
    x::telem::Frame fr;
    const auto res = source->read(this->breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_FALSE(fr.contains(stored.key));
    EXPECT_FALSE(fr.contains(missing.key));
    EXPECT_EQ(fr.at<float>(live.key, 0), 2.5F);
    EXPECT_EQ(
        res.warning.description,
        "Channel " + missing.name +
            " (Missing): the controller has no tag or array element of this name."
    );
}

/// @brief it should write NaN for a bad value of a float channel when the task asks for
/// it.
TEST_F(LogixReadTest, FillsNaN) {
    this->controller.set<float>("Rate", 2.5F);
    this->config["nan_fill_enabled"] = true;
    const auto stored = create_stored_channel(*this->client);
    const auto missing = create_stored_channel(*this->client);
    this->bind("Rate", stored);
    this->bind("Missing", missing);
    const auto source = this->start_source();
    x::telem::Frame fr;
    const auto res = source->read(this->breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.at<float>(stored.key, 0), 2.5F);
    EXPECT_TRUE(std::isnan(fr.at<float>(missing.key, 0)));
    EXPECT_FALSE(res.warning.empty());
}

/// @brief it should read a scaled tag as float64 and give its curve and the channel of
/// its raw readings to the task, and
/// write NaN for a bad value only when the channel itself holds floats.
TEST_F(LogixReadTest, ReadsScaledTags) {
    this->controller.set<std::int32_t>("Count", 300);
    const auto scale = synnax::scale::testutil::line(0.5);
    this->client->scales = synnax::scale::testutil::client({scale});
    this->config["nan_fill_enabled"] = true;
    const auto narrow = create_virtual_channel(*this->client, x::telem::UINT8_T);
    const auto real = create_virtual_channel(*this->client);
    const auto whole = create_virtual_channel(*this->client, x::telem::INT16_T);
    this->bind("Count", narrow);
    this->bind("Missing", real);
    this->bind("Missing", whole);
    for (auto &ch: this->config["channels"])
        ch["scale"] = scale.key.to_string();
    const auto raw = create_virtual_channel(*this->client);
    this->config["channels"][0]["raw"] = {{"channel", raw.key}};
    const auto source = this->start_source();
    for (const auto &input: source->inputs())
        EXPECT_TRUE(input.curve.has_value());
    EXPECT_EQ(source->inputs().at(0).raw_ch.value().key, raw.key);
    x::telem::Frame fr;
    ASSERT_NIL(source->read(this->breaker, fr).error);
    EXPECT_EQ(fr.at<double>(narrow.key, 0), 300);
    EXPECT_TRUE(std::isnan(fr.at<double>(real.key, 0)));
    EXPECT_FALSE(fr.contains(whole.key));
}

/// @brief it should end the tare of a channel when a setting that changes its readings
/// changes, and keep it for a new name.
TEST_F(LogixReadTest, TareEndsWithTheSettings) {
    this->bind("Rate", create_virtual_channel(*this->client));
    const auto other = ASSERT_NIL_P(
        testutil::create_record(*this->client, this->rack.key, this->controller)
    );
    common::expect_tare_ends(
        this->config,
        [&](const x::json::json &j) {
            x::json::Parser parser(j);
            const ReadTaskConfig cfg(this->client, parser);
            EXPECT_NIL(parser.error());
            return cfg.inputs.at(0);
        },
        {{"/channels/0/tag", "Speed"}, {"/device", other.key.to_string()}},
        {{"/channels/0/key", "other"},
         {"/channels/0/name", "PT-1"},
         {"/sample_rate", 100}}
    );
}

/// @brief it should refuse a channel whose scale the Core does not hold.
TEST_F(LogixReadTest, RefusesMissingScale) {
    this->client->scales = synnax::scale::testutil::client({});
    this->bind("Rate", create_virtual_channel(*this->client));
    this->config["channels"][0]["scale"] = x::uuid::create().to_string();
    EXPECT_FALSE(this->config_error("channels").empty());
}

/// @brief it should warn while the controller answers slower than the sample rate, but
/// not for one late sample.
TEST_F(LogixReadTest, WarnsWhenSlow) {
    this->controller.set<float>("Rate", 2.5F);
    const auto rate = create_stored_channel(*this->client);
    this->bind("Rate", rate);
    const auto source = this->start_source();
    x::telem::Frame fr;
    ASSERT_NIL(source->read(this->breaker, fr).error);
    this->controller.set_delay(std::chrono::milliseconds(50));
    const auto late = source->read(this->breaker, fr);
    ASSERT_NIL(late.error);
    EXPECT_TRUE(late.warning.empty());
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        source->read(this->breaker, fr).warning == SLOW_WARNING,
        SLOW_WARNING_DELAY * 10,
        x::testutil::DEFAULT_INTERVAL
    );
    EXPECT_EQ(fr.at<float>(rate.key, 0), 2.5F);
    this->controller.set_delay(std::chrono::milliseconds(0));
    ASSERT_EVENTUALLY_TRUE(source->read(this->breaker, fr).warning.empty());
}

/// @brief it should start while the controller is off, and read once it is on.
TEST_F(LogixReadTest, StartsWhileOff) {
    this->controller.set<float>("Rate", 2.5F);
    this->controller.stop();
    const auto rate = create_stored_channel(*this->client);
    this->bind("Rate", rate);
    const auto source = this->start_source();
    x::telem::Frame fr;
    const auto err = source->read(this->breaker, fr).error;
    ASSERT_OCCURRED_AS(err, errors::UNREACHABLE);
    EXPECT_TRUE(err.matches(driver::errors::TEMPORARY_HARDWARE_ERROR));
    EXPECT_TRUE(fr.empty());
    this->controller.start();
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        source->read(this->breaker, fr).error,
        std::chrono::seconds(20),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(fr.at<float>(rate.key, 0), 2.5F);
}

/// @brief it should find a controller whose address changed in the Core while the task
/// could not reach it.
TEST_F(LogixReadTest, ControllerMoves) {
    testutil::Controller moved;
    moved.set<float>("Rate", 7.5F);
    moved.start();
    this->controller.set<float>("Rate", 2.5F);
    const auto rate = create_stored_channel(*this->client);
    this->bind("Rate", rate);
    const auto answer = this->replace_retrieves();
    const auto source = this->start_source();
    x::telem::Frame fr;
    ASSERT_NIL(source->read(this->breaker, fr).error);
    answer->controller.address.port = moved.port();
    ASSERT_NIL(source->read(this->breaker, fr).error);
    EXPECT_EQ(fr.at<float>(rate.key, 0), 2.5F);
    this->controller.stop();
    ASSERT_OCCURRED_AS(source->read(this->breaker, fr).error, errors::UNREACHABLE);
    ASSERT_NIL(source->read(this->breaker, fr).error);
    EXPECT_EQ(fr.at<float>(rate.key, 0), 7.5F);
}

/// @brief it should reach the controller again at its last address while the Core is
/// unavailable, and stop at any other error of the Core.
TEST_F(LogixReadTest, CoreUnavailable) {
    this->controller.set<float>("Rate", 2.5F);
    const auto rate = create_stored_channel(*this->client);
    this->bind("Rate", rate);
    const auto answer = this->replace_retrieves();
    const auto source = this->start_source();
    x::telem::Frame fr;
    ASSERT_NIL(source->read(this->breaker, fr).error);
    answer->err = freighter::UNREACHABLE;
    this->controller.stop();
    ASSERT_OCCURRED_AS(source->read(this->breaker, fr).error, errors::UNREACHABLE);
    this->controller.start();
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        source->read(this->breaker, fr).error,
        std::chrono::seconds(20),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(fr.at<float>(rate.key, 0), 2.5F);
    answer->err = x::errors::NOT_FOUND;
    this->controller.stop();
    ASSERT_OCCURRED_AS(source->read(this->breaker, fr).error, errors::UNREACHABLE);
    ASSERT_OCCURRED_AS(source->read(this->breaker, fr).error, x::errors::NOT_FOUND);
}

/// @brief it should close its connections when it stops, and read again after another
/// start.
TEST_F(LogixReadTest, Restarts) {
    this->controller.set<float>("Rate", 2.5F);
    const auto rate = create_stored_channel(*this->client);
    this->bind("Rate", rate);
    const auto source = this->start_source();
    x::telem::Frame fr;
    ASSERT_NIL(source->read(this->breaker, fr).error);
    EXPECT_EQ(this->controller.connections(), 1);
    source->interrupt();
    ASSERT_NIL(source->stop());
    ASSERT_EVENTUALLY_EQ(this->controller.connections(), 0);
    ASSERT_NIL(source->start("", this->breaker));
    ASSERT_NIL(source->read(this->breaker, fr).error);
}

/// @brief it should end a read that waits for the controller when the task stops.
TEST_F(LogixReadTest, Interrupts) {
    this->controller.set_silent(true);
    this->bind("Rate", create_stored_channel(*this->client));
    const auto source = this->start_source();
    std::thread other([&] {
        std::this_thread::sleep_for(std::chrono::milliseconds(20));
        source->interrupt();
    });
    x::telem::Frame fr;
    EXPECT_TRUE(source->read(this->breaker, fr)
                    .error.matches(driver::errors::NOMINAL_SHUTDOWN_ERROR));
    other.join();
}

/// @brief it should accept the channel of another tag that is disabled.
TEST_F(LogixReadTest, AcceptsADisabledEntryOnASharedChannel) {
    const auto rate = create_stored_channel(*this->client);
    this->bind("Rate", rate);
    this->bind("Rate", rate);
    this->config["channels"][1]["disabled"] = true;
    x::json::Parser parser(this->config);
    const ReadTaskConfig cfg(this->client, parser);
    ASSERT_NIL(parser.error());
}

/// @brief it should name the field of each mistake in a config.
TEST_F(LogixReadTest, ConfigErrors) {
    EXPECT_EQ(
        this->config_error("channels"),
        "task must have at least one enabled channel"
    );
    const auto rate = create_stored_channel(*this->client);
    const auto text = create_virtual_channel(*this->client, x::telem::STRING_T);
    this->bind("Rate", rate);
    EXPECT_EQ(this->config_error("channels"), "");
    this->bind("Rate", text);
    EXPECT_EQ(
        this->config_error("channels.1.channel"),
        "must be a numeric channel, not a string channel"
    );
    this->config["channels"][1]["channel"] = rate.key;
    EXPECT_EQ(
        this->config_error("channels.1.channel"),
        "Two entries for Rate use channel " + rate.name +
            ". Give each its own channel, or switch one off, then deploy the task."
    );
    this->config["channels"][1]["channel"] = 0;
    EXPECT_EQ(this->config_error("channels.1.channel"), "channel must be specified");
    this->config["channels"][1]["tag"] = "1Rate";
    EXPECT_NE(this->config_error("channels.1.tag"), "");
    this->config["channels"][1]["disabled"] = true;
    EXPECT_EQ(this->config_error("channels.1.tag"), "");
    this->config.erase("device");
    EXPECT_EQ(this->config_error("device"), "this field is required");
}

/// @brief it should configure each type of task, and leave other integrations alone.
TEST_F(LogixReadTest, Factory) {
    const auto ctx = std::make_shared<task::MockContext>(
        this->client,
        ::driver::outbox::testutil::open(this->client->statuses)
    );
    const auto live = create_virtual_channel(*this->client);
    this->bind("Rate", live);
    auto write = this->config;
    write["channels"][0]["cmd_channel"] = live.key;
    Factory factory;
    const auto configure = [&](const std::string &type, const x::json::json &cfg) {
        synnax::task::Task task{
            .rack = this->rack.key,
            .name = type,
            .type = type,
            .config = cfg,
        };
        const auto [configured, handled] = factory.configure_task(
            ctx,
            task,
            "cmd",
            this->breaker
        );
        return std::pair{configured != nullptr, handled};
    };
    const std::pair both{true, true};
    EXPECT_EQ(configure(READ_TASK_TYPE, this->config), both);
    EXPECT_EQ(configure(WRITE_TASK_TYPE, write), both);
    EXPECT_EQ(configure(SCAN_TASK_TYPE, x::json::json::object()), both);
    const std::pair neither{false, false};
    EXPECT_EQ(configure("modbus_read", this->config), neither);
}
}
