// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <functional>
#include <mutex>
#include <stdexcept>
#include <string>
#include <utility>

#include "gtest/gtest.h"

#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/pipeline/base.h"

namespace driver::pipeline {
/// @brief a pipeline whose run() calls throws.
class ThrowingPipeline final : public Base {
    std::function<void()> throws;

public:
    explicit ThrowingPipeline(std::function<void()> throws):
        Base(x::breaker::Config{}), throws(std::move(throws)) {}

    std::mutex mu;
    x::errors::Error err;

    void run() override { this->throws(); }

    void stopped_with_err(const x::errors::Error &err) override {
        std::lock_guard lock(this->mu);
        this->err = err;
    }
};

namespace {
/// @brief expects a pipeline to catch the exception that throws raises in run() as an
/// error with message, and to stay stopped, so a later start() runs it again.
void expect_catches(const std::function<void()> &throws, const std::string &message) {
    ThrowingPipeline pipeline(throws);
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    {
        std::lock_guard lock(pipeline.mu);
        ASSERT_MATCHES(pipeline.err, x::errors::INTERNAL);
        ASSERT_EQ(pipeline.err.data(), message);
    }
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_FALSE(pipeline.running());
    ASSERT_FALSE(pipeline.stop());
}
}

class SelfStoppingPipeline final : public Base {
    std::atomic<int> run_count{0};

public:
    explicit SelfStoppingPipeline(const x::breaker::Config &config): Base(config) {}

    int runs() const { return this->run_count.load(); }

    void run() override {
        this->run_count.fetch_add(1);
        this->stop();
    }

    void stopped_with_err(const x::errors::Error &) override {}
};

/// @brief it should catch an unknown exception in run() and leave the pipeline
/// stopped, so a later start() runs it again instead of doing nothing.
TEST(BasePipeline, testUnknownExceptionHandling) {
    // NOLINTNEXTLINE(bugprone-std-exception-baseclass): tests a non-std exception.
    expect_catches([] { throw 1; }, "unknown exception");
}

/// @brief it should catch a std::exception in run() and leave the pipeline stopped,
/// so a later start() runs it again instead of doing nothing.
TEST(BasePipeline, testStdExceptionHandling) {
    expect_catches(
        [] { throw std::out_of_range("test std::exception"); },
        "test std::exception"
    );
}

/// @brief calling start() after run() self-stops must not abort or deadlock.
/// Before the fix, the old std::thread was still joinable when start() assigned
/// a new one, triggering std::terminate(). The fix joins the old thread before
/// restarting the breaker to also prevent the old thread from seeing the new
/// breaker state and re-entering its loop.
TEST(BasePipeline, testStartAfterSelfStop) {
    auto pipeline = SelfStoppingPipeline(x::breaker::Config{});
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_EQ(pipeline.runs(), 1);
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_EQ(pipeline.runs(), 2);
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_EQ(pipeline.runs(), 3);
}
}
