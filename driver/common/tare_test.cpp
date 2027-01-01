// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cmath>
#include <limits>
#include <memory>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/task/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/curve/curve.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/tare.h"
#include "driver/errors/errors.h"

namespace driver::common {
namespace {
/// @returns an input with a channel of type dt whose readings settings make.
Input input(
    const synnax::channel::Key key,
    const x::telem::DataType &dt = x::telem::FLOAT64_T,
    x::json::json settings = {{"port", "AIN0"}}
) {
    return {
        .ch = {.key = key, .name = "ch" + std::to_string(key), .data_type = dt},
        .settings = std::move(settings),
    };
}

/// @returns a frame with the samples of one channel.
template<typename T>
x::telem::Frame frame(const synnax::channel::Key key, const std::vector<T> &samples) {
    return {key, x::telem::Series(samples)};
}

/// @returns the entry that the Core holds for the tare of in.
synnax::task::Tare stored(const Input &in, const double offset) {
    return {
        .channel = in.ch.key,
        .offset = offset,
        .input = hash(in),
        .time = x::telem::Timestamp::now(),
    };
}
}

/// @brief runs a tare against a task that a store holds in memory.
class TestTare : public testing::Test {
protected:
    std::shared_ptr<synnax::task::testutil::Store> store;
    std::shared_ptr<task::MockContext> ctx;
    std::unique_ptr<StatusHandler> state;
    std::unique_ptr<Tare> tare;
    /// @brief how long a tare waits for values.
    std::chrono::milliseconds max_wait = MAX_TARE_WAIT;

    void TearDown() override {
        // The writer of the tare waits for the store.
        if (this->store != nullptr) this->store->release();
    }

    /// @brief makes a running tare for a task with the given inputs.
    /// @param tares the tares that the task holds before its deploy.
    void open(
        const std::vector<Input> &inputs,
        const std::vector<synnax::task::Tare> &tares = {}
    ) {
        synnax::task::Task t{.key = x::uuid::create(), .name = "Read", .tares = tares};
        this->store = std::make_shared<synnax::task::testutil::Store>(t);
        this->deploy(inputs);
        this->tare->installed(false);
        this->tare->begin_run();
    }

    /// @brief replaces the instance of the task with a stopped one.
    void deploy(const std::vector<Input> &inputs) {
        auto client = std::make_shared<synnax::Synnax>(new_test_client());
        client->tasks = synnax::task::testutil::client(this->store);
        this->tare.reset();
        this->ctx = std::make_shared<task::MockContext>(client);
        this->state = std::make_unique<StatusHandler>(
            this->ctx,
            this->store->retrieve().first
        );
        this->tare = std::make_unique<Tare>(
            this->ctx,
            inputs,
            *this->state,
            this->max_wait
        );
    }

    /// @returns the first answer to a command, or nullopt before it.
    [[nodiscard]] std::optional<synnax::task::Status>
    answer(const std::string &cmd) const {
        for (const auto &status: this->ctx->snapshot())
            if (status.details.cmd == cmd) return status;
        return std::nullopt;
    }

    /// @returns the variant of the first answer to a command, or an empty string before
    /// it.
    [[nodiscard]] std::string answered(const std::string &cmd) const {
        const auto status = this->answer(cmd);
        return status.has_value() ? status->variant : "";
    }

    /// @returns the first value of key in a frame with one sample after the tare.
    [[nodiscard]] double
    after(const synnax::channel::Key key, const double sample) const {
        const auto fr = frame<double>(key, {sample});
        this->tare->transform(fr);
        return fr.at<double>(key, 0);
    }
};

/// @brief it should change no value before a tare.
TEST_F(TestTare, testChangesNothingBeforeATare) {
    this->open({input(1)});
    EXPECT_EQ(this->after(1, 20), 20);
    EXPECT_EQ(this->store->requests(), 0);
}

/// @brief it should store the average of the next samples in the Core, answer the
/// command, and subtract the average from later values.
TEST_F(TestTare, testStoresThenApplies) {
    const auto in = input(1);
    this->open({in, input(2)});
    this->tare->tare("tare_cmd", {{"keys", {1}}});
    this->tare->transform(frame<double>(1, {10, 20}));
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    const auto tares = this->store->tares();
    ASSERT_EQ(tares.size(), 1);
    EXPECT_EQ(tares[0].channel, 1);
    EXPECT_EQ(tares[0].offset, 15);
    EXPECT_EQ(tares[0].input, hash(in));
    EXPECT_GT(tares[0].time, x::telem::Timestamp(0));
    EXPECT_EQ(this->after(1, 25), 10);
    EXPECT_EQ(this->after(2, 25), 25);
}

/// @brief it should pass each frame through while the Core is slow, and apply the tare
/// only once the Core stored it.
TEST_F(TestTare, testDoesNotWaitForASlowCore) {
    this->open({input(1)});
    this->store->hold();
    this->tare->tare("tare_cmd", {});
    EXPECT_EQ(this->after(1, 15), 15);
    ASSERT_EVENTUALLY_EQ(this->store->requests(), 1);
    EXPECT_EQ(this->after(1, 25), 25);
    EXPECT_EQ(this->answered("tare_cmd"), "");
    this->store->release();
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->after(1, 25), 10);
}

/// @brief it should answer with the error of the Core and keep the old tare when the
/// write of a second tare fails.
TEST_F(TestTare, testKeepsTheOldTareWhenAWriteFails) {
    const auto in = input(1);
    this->open({in}, {stored(in, 5)});
    this->store->fail(x::errors::Error(x::errors::VALIDATION, "no space"));
    this->tare->tare("tare_cmd", {});
    EXPECT_EQ(this->after(1, 15), 10);
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_ERROR);
    const auto status = this->answer("tare_cmd").value();
    EXPECT_EQ(status.message, "Failed to tare");
    EXPECT_EQ(status.description, "no space");
    EXPECT_EQ(this->after(1, 15), 10);
    EXPECT_EQ(this->store->tares()[0].offset, 5);
}

/// @brief it should answer with an error when no value comes in time, keep the old
/// tare, and not measure a value that comes later.
TEST_F(TestTare, testGivesUpOnASilentChannel) {
    const auto in = input(1);
    this->max_wait = std::chrono::milliseconds(1);
    this->open({in}, {stored(in, 5)});
    this->tare->tare("tare_cmd", {});
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_ERROR);
    const auto status = this->answer("tare_cmd").value();
    EXPECT_EQ(status.message, "Failed to tare");
    EXPECT_EQ(
        status.description,
        "No value came from channel ch1 in time. Check that the device sends values, "
        "then tare again."
    );
    EXPECT_EQ(this->after(1, 25), 20);
    EXPECT_EQ(this->after(1, 25), 20);
    EXPECT_EQ(this->store->requests(), 0);
}

/// @brief it should not measure a value that comes after the time is up while the Core
/// is slow with the command before.
TEST_F(TestTare, testDoesNotMeasureOnceTheTimeIsUp) {
    this->max_wait = std::chrono::milliseconds(1);
    this->open({input(1)});
    this->store->hold();
    this->tare->clear("clear_cmd", {});
    ASSERT_EVENTUALLY_EQ(this->store->requests(), 1);
    this->tare->tare("tare_cmd", {});
    std::this_thread::sleep_for(this->max_wait);
    EXPECT_EQ(this->after(1, 15), 15);
    this->store->release();
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_ERROR);
    EXPECT_EQ(this->store->requests(), 1);
    EXPECT_EQ(this->after(1, 15), 15);
}

/// @brief it should give the Core a limited time to store a tare, and say that the tare
/// may be saved when the Core does not answer before it.
TEST_F(TestTare, testLimitsTheTimeOfTheCore) {
    this->open({input(1)});
    this->store->fail(freighter::TIMEOUT);
    this->tare->tare("tare_cmd", {});
    const auto latest = std::chrono::system_clock::now() + MAX_TARE_WAIT +
                        MAX_TARE_STORE;
    EXPECT_EQ(this->after(1, 15), 15);
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_ERROR);
    EXPECT_EQ(
        this->answer("tare_cmd").value().description,
        "The Core did not answer, so the change may or may not be saved. Try again once "
        "the Core answers."
    );
    ASSERT_TRUE(this->store->deadline().has_value());
    EXPECT_LE(this->store->deadline().value(), latest);
    EXPECT_GT(this->store->deadline().value(), std::chrono::system_clock::now());
}

/// @brief it should replace the tare of a channel with a second one, measured before
/// the first.
TEST_F(TestTare, testReplacesATare) {
    const auto in = input(1);
    this->open({in}, {stored(in, 5)});
    this->tare->tare("tare_cmd", {});
    this->tare->transform(frame<double>(1, {15}));
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->after(1, 15), 0);
    ASSERT_EQ(this->store->tares().size(), 1);
    EXPECT_EQ(this->store->tares()[0].offset, 15);
}

/// @brief it should tare each channel as soon as it has a value, and answer once all
/// of them have a tare.
TEST_F(TestTare, testTaresEachChannelOnItsOwn) {
    this->open({input(1), input(2)});
    this->tare->tare("tare_cmd", {});
    this->tare->transform(frame<double>(1, {10}));
    ASSERT_EVENTUALLY_EQ(this->store->tares().size(), 1);
    ASSERT_EVENTUALLY_EQ(this->after(1, 10), 0);
    EXPECT_EQ(this->answered("tare_cmd"), "");
    this->tare->transform(frame<double>(2, {7}));
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->after(2, 7), 0);
}

/// @brief it should store the value of a channel that comes in while the Core stores
/// the tare of another channel of the command.
TEST_F(TestTare, testStoresAValueThatComesDuringAWrite) {
    this->open({input(1), input(2)});
    this->store->hold();
    this->tare->tare("tare_cmd", {});
    this->tare->transform(frame<double>(1, {10}));
    ASSERT_EVENTUALLY_EQ(this->store->requests(), 1);
    this->tare->transform(frame<double>(2, {7}));
    this->store->release();
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->store->tares().size(), 2);
    EXPECT_EQ(this->after(2, 7), 0);
}

/// @brief it should measure only finite samples, and wait for a frame that has one.
TEST_F(TestTare, testMeasuresFiniteSamples) {
    constexpr auto NAN_F = std::numeric_limits<float>::quiet_NaN();
    constexpr auto NAN_D = std::numeric_limits<double>::quiet_NaN();
    constexpr auto INF = std::numeric_limits<double>::infinity();
    this->open({input(1), input(2, x::telem::FLOAT32_T)});
    this->tare->tare("tare_cmd", {});
    this->tare->transform(frame<double>(1, {}));
    this->tare->transform(frame<double>(1, {NAN_D, INF}));
    this->tare->transform(frame<double>(1, {10, NAN_D, 20}));
    this->tare->transform(frame<float>(2, {1, NAN_F, 2}));
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    const auto doubles = frame<double>(1, {NAN_D, 25});
    this->tare->transform(doubles);
    EXPECT_TRUE(std::isnan(doubles.at<double>(1, 0)));
    EXPECT_EQ(doubles.at<double>(1, 1), 10);
    const auto floats = frame<float>(2, {2.5F});
    this->tare->transform(floats);
    EXPECT_EQ(floats.at<float>(2, 0), 1);
}

/// @brief it should subtract the whole offset from an integer, and write the closest
/// value that the type holds.
TEST_F(TestTare, testTaresIntegers) {
    this->open({input(1, x::telem::INT16_T), input(2, x::telem::UINT16_T)});
    this->tare->tare("tare_cmd", {{"keys", {1, 2}}});
    this->tare->transform(frame<std::int16_t>(1, {10, 10, 10, 11}));
    this->tare->transform(frame<std::uint16_t>(2, {10, 10, 10, 11}));
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    const auto ints = frame<std::int16_t>(1, {13, 11, 10, -20, -32768});
    this->tare->transform(ints);
    EXPECT_EQ(ints.at<std::int16_t>(1, 0), 3);
    EXPECT_EQ(ints.at<std::int16_t>(1, 1), 1);
    EXPECT_EQ(ints.at<std::int16_t>(1, 2), 0);
    EXPECT_EQ(ints.at<std::int16_t>(1, 3), -30);
    EXPECT_EQ(ints.at<std::int16_t>(1, 4), -32768);
    const auto unsigned_ints = frame<std::uint16_t>(2, {13, 4});
    this->tare->transform(unsigned_ints);
    EXPECT_EQ(unsigned_ints.at<std::uint16_t>(2, 0), 3);
    EXPECT_EQ(unsigned_ints.at<std::uint16_t>(2, 1), 0);
}

/// @brief it should tare only the float channels when a command names none, so that a
/// digital input that is on does not read as off.
TEST_F(TestTare, testTaresFloatsByDefault) {
    this->open({input(1), input(2, x::telem::UINT8_T)});
    this->tare->tare("tare_cmd", {});
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(std::vector<double>{4}));
    fr.emplace(2, x::telem::Series(std::vector<std::uint8_t>{1}));
    this->tare->transform(fr);
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    this->tare->transform(fr);
    EXPECT_EQ(fr.at<std::uint8_t>(2, 0), 1);
    ASSERT_EQ(this->store->tares().size(), 1);
    EXPECT_EQ(this->store->tares()[0].channel, 1);
}

/// @brief it should refuse a command that names no channel when the task has no float
/// channel.
TEST_F(TestTare, testRefusesToTareNothing) {
    this->open({input(1, x::telem::UINT8_T)});
    this->tare->tare("tare_cmd", {});
    const auto status = this->answer("tare_cmd").value();
    EXPECT_EQ(status.message, "Failed to tare");
    EXPECT_NE(status.description.find("Name each channel to tare."), std::string::npos);
    EXPECT_EQ(this->store->requests(), 0);
}

/// @brief it should tare all channels without the ones that hold no numbers.
TEST_F(TestTare, testSkipsChannelsWithoutNumbers) {
    this->open({
        input(1),
        input(2, x::telem::STRING_T),
        input(3, x::telem::TIMESTAMP_T),
    });
    this->tare->tare("tare_cmd", {});
    x::telem::Frame fr(3);
    fr.emplace(1, x::telem::Series(std::vector<double>{4}));
    fr.emplace(2, x::telem::Series(std::vector<std::string>{"a"}));
    fr.emplace(3, x::telem::Series(x::telem::Timestamp(100)));
    this->tare->transform(fr);
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    ASSERT_EQ(this->store->tares().size(), 1);
    this->tare->transform(fr);
    EXPECT_EQ(fr.at<x::telem::Timestamp>(3, 0), x::telem::Timestamp(100));
}

/// @brief it should refuse a command for a channel that it cannot tare.
TEST_F(TestTare, testRefusesOtherChannels) {
    this->open({input(1), input(2, x::telem::STRING_T)});
    this->tare->tare("tare_cmd", {{"keys", {2}}});
    this->tare->clear("clear_cmd", {{"keys", {9}}});
    EXPECT_EQ(this->answer("tare_cmd").value().message, "Failed to tare");
    EXPECT_EQ(this->answer("clear_cmd").value().message, "Failed to clear the tare");
    EXPECT_EQ(this->store->requests(), 0);
}

/// @brief it should refuse a tare before the first run and after the last one.
TEST_F(TestTare, testRefusesATareWithNoRun) {
    const std::string why = "The task is not running, so its channels have no values. "
                            "Start the task, then tare again.";
    this->open({input(1)});
    this->tare->end_run();
    this->tare->tare("tare_cmd", {});
    ASSERT_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_ERROR);
    EXPECT_EQ(this->answer("tare_cmd").value().description, why);
    this->tare->begin_run();
    EXPECT_EQ(this->after(1, 5), 5);
    EXPECT_EQ(this->store->requests(), 0);
}

/// @brief it should answer a tare that still waits for a value when the task stops,
/// and drop it.
TEST_F(TestTare, testAnswersAWaitingTareOnStop) {
    this->open({input(1), input(2)});
    this->tare->tare("tare_cmd", {});
    this->tare->end_run();
    ASSERT_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_ERROR);
    EXPECT_EQ(
        this->answer("tare_cmd").value().description,
        "The task stopped before channels ch1, ch2 had a value to tare. Start the "
        "task, then tare again."
    );
    this->tare->begin_run();
    EXPECT_EQ(this->after(1, 5), 5);
    this->tare->tare("next_cmd", {{"keys", {1}}});
    this->tare->transform(frame<double>(1, {5}));
    ASSERT_EVENTUALLY_EQ(this->answered("next_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->store->tares().size(), 1);
}

/// @brief it should remove the tares of the channels that a clear names, with the task
/// stopped too.
TEST_F(TestTare, testClears) {
    const auto first = input(1), second = input(2);
    this->open({first, second}, {stored(first, 5), stored(second, 6)});
    this->tare->clear("clear_cmd", {{"keys", {1}}});
    ASSERT_EVENTUALLY_EQ(this->answered("clear_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->after(1, 15), 15);
    EXPECT_EQ(this->after(2, 15), 9);
    this->tare->end_run();
    this->tare->clear("clear_all", {});
    ASSERT_EVENTUALLY_EQ(this->answered("clear_all"), synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(this->store->tares().empty());
}

/// @brief it should keep the tare that runs when the Core does not remove it.
TEST_F(TestTare, testKeepsATareWhenAClearFails) {
    const auto in = input(1);
    this->open({in}, {stored(in, 5)});
    this->store->fail(x::errors::Error(x::errors::VALIDATION, "no space"));
    this->tare->clear("clear_cmd", {});
    ASSERT_EVENTUALLY_EQ(this->answered("clear_cmd"), synnax::status::VARIANT_ERROR);
    EXPECT_EQ(this->answer("clear_cmd").value().message, "Failed to clear the tare");
    EXPECT_EQ(this->after(1, 15), 10);
}

/// @brief it should not bring back a tare that waited for a value when its channel is
/// cleared.
TEST_F(TestTare, testClearsAWaitingTare) {
    this->open({input(1)});
    this->tare->tare("tare_cmd", {});
    this->tare->clear("clear_cmd", {});
    ASSERT_EVENTUALLY_EQ(this->answered("clear_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->after(1, 15), 15);
    EXPECT_EQ(this->after(1, 15), 15);
    EXPECT_TRUE(this->store->tares().empty());
}

/// @brief it should apply a stored tare to the first sample after a deploy.
TEST_F(TestTare, testRestoresAStoredTare) {
    const auto in = input(1);
    this->open({in}, {stored(in, 5)});
    EXPECT_EQ(this->after(1, 15), 10);
    EXPECT_EQ(this->store->tares().size(), 1);
}

/// @brief it should restore a tare that the instance before it stored after the task
/// was read for the deploy.
TEST_F(TestTare, testRestoresATareOfTheInstanceBefore) {
    this->open({input(1)});
    const auto before = this->store->retrieve().first;
    this->tare->tare("tare_cmd", {});
    this->tare->transform(frame<double>(1, {5}));
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    StatusHandler next_state(this->ctx, before);
    Tare next(this->ctx, {input(1)}, next_state);
    next.installed(true);
    const auto fr = frame<double>(1, {15});
    next.transform(fr);
    EXPECT_EQ(fr.at<double>(1, 0), 10);
}

/// @brief it should apply the tares that the deploy read when the Core does not give
/// them again, and warn until the task stops.
TEST_F(TestTare, testWarnsWhenItCannotReadTheTaresAgain) {
    const auto in = input(1);
    this->open({in}, {stored(in, 5)});
    this->deploy({in});
    this->store->fail(x::errors::Error(freighter::UNREACHABLE, "no route to the Core"));
    this->tare->installed(true);
    this->tare->begin_run();
    EXPECT_EQ(this->after(1, 15), 10);
    this->state->send_start("start_cmd");
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        this->ctx->last_status().message,
        "Failed to read the tares",
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    EXPECT_EQ(
        this->ctx->last_status().description,
        "A tare or a clear from during the deploy may not apply. Check the tares of the "
        "task, and tare again if one is wrong. The Core answered: no route to the Core"
    );
    this->tare->end_run();
    this->tare->begin_run();
    // The status changes at most once per second.
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        this->ctx->last_status().message != "Failed to read the tares",
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
}

/// @brief it should remove the tare of an input whose settings changed, and warn from
/// the next start until the channel has a tare again.
TEST_F(TestTare, testDropsTheTareOfAChangedInput) {
    const auto kept = input(1), old = input(2);
    this->open(
        {kept, input(2, x::telem::FLOAT64_T, {{"port", "AIN7"}})},
        {stored(kept, 5), stored(old, 6)}
    );
    EXPECT_EQ(this->after(1, 15), 10);
    EXPECT_EQ(this->after(2, 15), 15);
    ASSERT_EVENTUALLY_EQ(this->store->tares().size(), 1);
    EXPECT_EQ(this->store->tares()[0].channel, 1);
    this->state->send_start("start_cmd");
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        this->ctx->last_status().message,
        "Tare cleared",
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    EXPECT_EQ(
        this->ctx->last_status().description,
        "The settings or the scale of channel ch2 changed, so the old tare no longer "
        "applies. Tare again if you need it."
    );
    this->tare->tare("tare_cmd", {{"keys", {2}}});
    this->tare->transform(frame<double>(2, {15}));
    ASSERT_EVENTUALLY_EQ(this->answered("tare_cmd"), synnax::status::VARIANT_SUCCESS);
    // The status changes at most once per second.
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        this->ctx->last_status().message != "Tare cleared",
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
}

/// @brief it should remove the tare of a changed input when the task stays stopped, but
/// not before the task is installed, because its build can still fail.
TEST_F(TestTare, testDropsATareWhileTheTaskIsStopped) {
    this->open({input(1)}, {stored(input(1), 6)});
    this->tare->end_run();
    this->deploy({input(1, x::telem::FLOAT64_T, {{"port", "AIN7"}})});
    EXPECT_EQ(this->store->requests(), 0);
    this->tare->installed(true);
    ASSERT_EVENTUALLY_TRUE(this->store->tares().empty());
}

/// @brief it should run with no error when the Core does not remove the tare of a
/// changed input.
TEST_F(TestTare, testRunsWhenTheCoreKeepsAnOldTare) {
    this->open({input(1)});
    this->store->fail(x::errors::Error(x::errors::VALIDATION, "no space"));
    auto old = stored(input(1), 6);
    old.input = "changed";
    synnax::task::Task t{.key = x::uuid::create(), .name = "Read", .tares = {old}};
    StatusHandler next_state(this->ctx, t);
    Tare next(this->ctx, {input(1)}, next_state);
    next.installed(false);
    next.begin_run();
    ASSERT_EVENTUALLY_EQ(this->store->requests(), 1);
    next.clear("clear_cmd", {});
    ASSERT_EVENTUALLY_EQ(this->answered("clear_cmd"), synnax::status::VARIANT_ERROR);
    const auto statuses = this->ctx->snapshot();
    EXPECT_EQ(
        std::ranges::count_if(
            statuses,
            [](const auto &s) { return s.variant == synnax::status::VARIANT_ERROR; }
        ),
        1
    );
    const auto fr = frame<double>(1, {15});
    next.transform(fr);
    EXPECT_EQ(fr.at<double>(1, 0), 15);
}

/// @brief it should remove the tare of a channel that the task no longer reads, with
/// no warning.
TEST_F(TestTare, testDropsTheTareOfAnUnreadChannel) {
    this->open({input(1)}, {stored(input(2), 6)});
    ASSERT_EVENTUALLY_TRUE(this->store->tares().empty());
    this->state->send_start("start_cmd");
    // The answer to a stop lists the warnings that the task shows.
    this->state->send_stop("stop_cmd");
    EXPECT_EQ(this->answer("stop_cmd").value().description, "");
}

/// @brief it should give an input another hash when its settings or its curve change,
/// and only then.
TEST(TestHash, testCoversWhatMakesTheValue) {
    const auto in = input(1);
    auto renamed = in;
    renamed.ch.name = "other";
    renamed.scale = x::uuid::create();
    renamed.raw = {{7}};
    EXPECT_EQ(hash(renamed), hash(in));
    EXPECT_EQ(hash(in).size(), 16);
    auto moved = in;
    moved.settings["port"] = "AIN1";
    EXPECT_NE(hash(moved), hash(in));
    auto scaled = in;
    scaled.curve = x::curve::LinearCurve{.slope = 2, .offset = 0};
    EXPECT_NE(hash(scaled), hash(in));
    auto edited = scaled;
    edited.curve = x::curve::LinearCurve{.slope = 3, .offset = 0};
    EXPECT_NE(hash(edited), hash(scaled));
}
}
