// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/write_task.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/testutil/controller.h"
#include "driver/logix/testutil/record.h"
#include "driver/logix/write_task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::logix {
/// @brief a simulated controller, its record in the Core, and sinks that write to it.
class LogixWriteTest : public testing::Test {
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
            testutil::create_rack(*this->client, "logix_write_rack")
        );
        this->controller.start();
        this->record = ASSERT_NIL_P(
            testutil::create_record(*this->client, this->rack.key, this->controller)
        );
        this->config = {
            {"device", this->record.key.to_string()},
            {"channels", x::json::json::array()},
        };
    }

    void TearDown() override { this->breaker.stop(); }

    /// @brief writes the commands of a new channel of dt to tag in the config.
    synnax::channel::Channel
    bind(const std::string &tag, const x::telem::DataType &dt = x::telem::FLOAT32_T) {
        auto ch = create_virtual_channel(*this->client, dt, "cmd");
        this->config["channels"].push_back({{"tag", tag}, {"cmd_channel", ch.key}});
        return ch;
    }

    /// @returns the text of the error at path of the config, or nothing when the path
    /// has no error.
    std::string config_error(const std::string &path) {
        x::json::Parser parser(this->config);
        const WriteTaskConfig cfg(this->client, parser);
        const auto errors = parser.error_json();
        for (const auto &err: errors.at("errors"))
            if (err["path"] == path) return err["message"];
        return "";
    }

    /// @returns a sink of the config.
    std::unique_ptr<WriteTaskSink> create_sink() {
        x::json::Parser parser(this->config);
        WriteTaskConfig cfg(this->client, parser);
        EXPECT_NIL(parser.error());
        return std::make_unique<WriteTaskSink>(
            this->client,
            std::move(cfg),
            this->groups.take(1)
        );
    }
};

/// @brief it should write the last command of each channel to its tag.
TEST_F(LogixWriteTest, Writes) {
    this->controller.set<float>("Rate", 0);
    this->controller.set<bool>("Run", false);
    this->controller.set<std::int32_t>("Untouched", 5);
    const auto rate = this->bind("Rate", x::telem::FLOAT64_T);
    const auto on = this->bind("Run", x::telem::BOOLEAN_T);
    this->bind("Untouched");
    const auto sink = this->create_sink();
    ASSERT_NIL(sink->start("", this->breaker));
    x::telem::Frame fr(2);
    fr.emplace(rate.key, x::telem::Series(std::vector<double>{1.5, 2.5}));
    fr.emplace(
        on.key,
        x::telem::Series(static_cast<std::uint8_t>(1), x::telem::BOOLEAN_T)
    );
    ASSERT_NIL(sink->write(fr));
    EXPECT_EQ(this->controller.get<float>("Rate"), std::vector{2.5F});
    EXPECT_EQ(this->controller.get<bool>("Run"), std::vector{true});
    EXPECT_EQ(this->controller.get<std::int32_t>("Untouched"), std::vector{5});
}

/// @brief it should start while the controller is off, fail a command, and write the
/// next one once the controller is on.
TEST_F(LogixWriteTest, StartsWhileOff) {
    this->controller.set<float>("Rate", 0);
    const auto rate = this->bind("Rate");
    this->controller.stop();
    const auto sink = this->create_sink();
    ASSERT_NIL(sink->start("", this->breaker));
    x::telem::Frame fr(1);
    fr.emplace(rate.key, x::telem::Series(2.5F));
    ASSERT_OCCURRED_AS(sink->write(fr), errors::UNREACHABLE);
    EXPECT_EQ(this->controller.get<float>("Rate"), std::vector{0.0F});
    this->controller.start();
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        sink->write(fr),
        std::chrono::seconds(20),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(this->controller.get<float>("Rate"), std::vector{2.5F});
}

/// @brief it should warn about a command that the controller refuses, and write the
/// others.
TEST_F(LogixWriteTest, WarnsAboutRefusals) {
    this->controller.set<float>("Rate", 0);
    const auto missing = this->bind("Missing");
    const auto rate = this->bind("Rate");
    x::telem::Frame fr(2);
    fr.emplace(missing.key, x::telem::Series(1.0F));
    fr.emplace(rate.key, x::telem::Series(2.5F));
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(std::move(fr));
    const auto ctx = std::make_shared<task::MockContext>(
        this->client,
        ::driver::outbox::testutil::open(this->client->statuses)
    );
    const synnax::task::Task task{
        .rack = this->rack.key,
        .name = "logix_write_test",
        .type = "logix_write",
    };
    common::WriteTask write_task(
        task,
        ctx,
        x::breaker::default_config(task.name),
        this->create_sink(),
        nullptr,
        pipeline::testutil::simple_streamer_factory({missing.key, rate.key}, reads)
    );
    write_task.start("start_cmd", this->breaker);
    x::defer::defer stop([&] { write_task.stop("stop_cmd", true); });
    const auto rate_value = [&]() -> float {
        return this->controller.get<float>("Rate").at(0);
    };
    ASSERT_EVENTUALLY_EQ(rate_value(), 2.5F);
    const auto warning = [&]() -> std::string {
        for (const auto &status: ctx->snapshot())
            if (status.message == "Failed to write commands") return status.description;
        return "";
    };
    ASSERT_EVENTUALLY_EQ(
        warning(),
        "Channel " + missing.name +
            " (Missing): the controller has no tag or array element of this name."
    );
}

/// @brief it should accept the channel of another tag that is disabled.
TEST_F(LogixWriteTest, AcceptsADisabledEntryOnASharedChannel) {
    const auto rate = this->bind("Counts[3]");
    this->bind("Counts[4]");
    this->config["channels"][1]["cmd_channel"] = rate.key;
    this->config["channels"][1]["disabled"] = true;
    x::json::Parser parser(this->config);
    const WriteTaskConfig cfg(this->client, parser);
    ASSERT_NIL(parser.error());
}

/// @brief it should name the field of each mistake in a config.
TEST_F(LogixWriteTest, ConfigErrors) {
    EXPECT_EQ(
        this->config_error("channels"),
        "task must have at least one enabled channel"
    );
    const auto rate = this->bind("Counts[3]");
    EXPECT_EQ(this->config_error("channels"), "");
    this->bind("COUNTS[3]");
    EXPECT_EQ(
        this->config_error("channels.1.tag"),
        "another channel in the task writes to it"
    );
    this->config["channels"][1]["tag"] = "Counts[4]";
    EXPECT_EQ(this->config_error("channels.1.tag"), "");
    this->config["channels"][1]["cmd_channel"] = rate.key;
    EXPECT_EQ(
        this->config_error("channels.1.cmd_channel"),
        "Counts[3] and Counts[4] both use channel " + rate.name +
            ". Give each its own channel, or switch one off, then deploy the task."
    );
    this->config["channels"][1]["cmd_channel"] = 0;
    EXPECT_EQ(
        this->config_error("channels.1.cmd_channel"),
        "channel must be specified"
    );
    this->config["channels"][1]["cmd_channel"] = create_virtual_channel(
                                                     *this->client,
                                                     x::telem::STRING_T
    )
                                                     .key;
    EXPECT_EQ(
        this->config_error("channels.1.cmd_channel"),
        "must be a numeric channel, not a string channel"
    );
    this->config.erase("device");
    EXPECT_EQ(this->config_error("device"), "this field is required");
}
}
