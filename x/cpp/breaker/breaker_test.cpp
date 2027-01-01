// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <string>
#include <thread>
#include <vector>

#include "absl/log/log_entry.h"
#include "absl/log/log_sink.h"
#include "absl/log/log_sink_registry.h"
#include "gtest/gtest.h"

#include "x/cpp/breaker/breaker.h"

namespace x::breaker {
void helper(Breaker &b) {
    while (b.wait("testBreakRetries breaker"))
        ;
}

/// @brief it should correctly wait for an expended number of requests.
TEST(BreakerTests, testBreaker) {
    auto b = Breaker(Config{"my-breaker", 10 * telem::MILLISECOND, 1, 1});
    EXPECT_TRUE(b.start());
    EXPECT_TRUE(b.running());
    EXPECT_TRUE(b.wait("testBreaker breaker"));
    EXPECT_FALSE(b.wait("testBreaker breaker"));
    EXPECT_TRUE(b.running());
    EXPECT_TRUE(b.stop());
    EXPECT_FALSE(b.running());
}

/// @brief it should correctly expend max number of requests
TEST(BreakerTests, testBreakRetries) {
    auto b = Breaker(Config{"my-breaker", 10 * telem::MILLISECOND, 10, 1.1});
    EXPECT_TRUE(b.start());
    EXPECT_TRUE(b.running());
    while (b.wait("testBreakRetries breaker")) {}
    EXPECT_TRUE(b.stop());
    EXPECT_FALSE(b.running());
}

/// @brief it should correctly shut down before expending the max number of requests
TEST(BreakerTests, testBreakerPrematureShutdown) {
    auto b = Breaker(Config{"my-breaker", 10 * telem::MILLISECOND, 10, 1});
    EXPECT_TRUE(b.start());
    std::thread t(&helper, std::ref(b));
    std::this_thread::sleep_for(std::chrono::milliseconds(40));
    EXPECT_TRUE(b.stop());
    t.join();
}

/// @brief it should correctly shut down before expending the max number of requests
TEST(BreakerTests, testDestructorShuttingDown) {
    const auto b = std::make_unique<Breaker>(
        Config{"my-breaker", 10 * telem::MILLISECOND, 10, 1}
    );
    EXPECT_TRUE(b->start());
    EXPECT_TRUE(b->running());
    std::thread t(&helper, std::ref(*b));
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    EXPECT_TRUE(b->stop());
    EXPECT_FALSE(b->running());
    t.join();
}

/// @brief it should retry past the default maximum retry count when the breaker is
/// configured to retry infinitely.
TEST(BreakerTests, testInfiniteRetries) {
    auto b = Breaker(
        Config{"my-breaker", telem::TimeSpan::ZERO(), RETRY_INFINITELY, 1}
    );
    const auto past_default_max = static_cast<size_t>(Config{}.max_retries) + 10;
    EXPECT_TRUE(b.start());
    EXPECT_TRUE(b.running());
    size_t retries = 0;
    while (retries < past_default_max && b.wait("testInfiniteRetries breaker"))
        retries++;
    EXPECT_EQ(retries, past_default_max);
    EXPECT_TRUE(b.stop());
    EXPECT_FALSE(b.running());
}

/// @brief it should retry past the maximum retry count on an unlimited wait, and keep
/// the full retry limit for the limited waits that follow.
TEST(BreakerTests, UnlimitedWaitIgnoresTheRetryLimit) {
    auto b = Breaker(Config{"my-breaker", telem::TimeSpan::ZERO(), 2, 1});
    ASSERT_TRUE(b.start());
    for (int i = 0; i < 5; i++)
        EXPECT_TRUE(b.wait_unlimited(errors::UNKNOWN));
    EXPECT_EQ(b.retry_count(), 0);
    EXPECT_TRUE(b.wait("limited"));
    EXPECT_TRUE(b.wait("limited"));
    EXPECT_FALSE(b.wait("limited"));
    EXPECT_TRUE(b.stop());
}

/// @brief it should restart the back-off of unlimited waits on reset_unlimited(), and
/// keep the retry count of limited waits.
TEST(BreakerTests, ResetUnlimitedKeepsTheRetryCount) {
    auto b = Breaker(Config{"my-breaker", telem::MILLISECOND, 2, 1000, telem::MINUTE});
    ASSERT_TRUE(b.start());
    EXPECT_TRUE(b.wait("limited"));
    EXPECT_TRUE(b.wait_unlimited(errors::UNKNOWN));
    b.reset_unlimited();
    const auto start = std::chrono::steady_clock::now();
    EXPECT_TRUE(b.wait_unlimited(errors::UNKNOWN));
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(500));
    EXPECT_EQ(b.retry_count(), 1);
    EXPECT_TRUE(b.stop());
}

/// @brief it should return false from an unlimited wait on a stopped breaker.
TEST(BreakerTests, UnlimitedWaitReturnsFalseWhenStopped) {
    auto b = Breaker(Config{"my-breaker", telem::TimeSpan::ZERO(), 2, 1});
    EXPECT_FALSE(b.wait_unlimited(errors::UNKNOWN));
}

/// @brief it should return false when attempting to start a breaker that was
/// already running.
TEST(BreakerTests, testStartAlreadyRunning) {
    Breaker b;
    EXPECT_TRUE(b.start());
    EXPECT_FALSE(b.start());
    EXPECT_TRUE(b.stop());
}

/// @brief it should return false when attempting to stop a breaker that was
/// already stopped.
TEST(BreakerTests, testStopAlreadyStopped) {
    Breaker b;
    EXPECT_TRUE(b.start());
    EXPECT_TRUE(b.stop());
    EXPECT_FALSE(b.stop());
}

/// @brief it should increment the retry count when the breaker is triggered, starting
/// at 0.
TEST(BreakerTest, testRetryCount) {
    auto b = Breaker(Config{"my-breaker", 10 * telem::MILLISECOND, 5, 1});
    EXPECT_TRUE(b.start());
    EXPECT_EQ(b.retry_count(), 0);
    EXPECT_TRUE(b.wait("first retry"));
    EXPECT_EQ(b.retry_count(), 1);
    EXPECT_TRUE(b.wait("second retry"));
    EXPECT_EQ(b.retry_count(), 2);
    b.reset();
    EXPECT_EQ(b.retry_count(), 0);
    EXPECT_TRUE(b.stop());
}

/// @brief it should describe the retry number and interval of the next call to wait().
TEST(BreakerTest, testNextRetry) {
    auto b = Breaker(Config{"my-breaker", 100 * telem::MILLISECOND, 2, 2});
    EXPECT_TRUE(b.start());
    EXPECT_EQ(b.next_retry(), "retry 1/2 in 0.1 s");
    EXPECT_TRUE(b.wait("first retry"));
    EXPECT_EQ(b.next_retry(), "retry 2/2 in 0.2 s");
    EXPECT_TRUE(b.wait("second retry"));
    EXPECT_EQ(b.next_retry(), "");
    b.reset();
    EXPECT_EQ(b.next_retry(), "retry 1/2 in 0.1 s");
    EXPECT_TRUE(b.stop());
}

/// @brief it should wait the base interval after the first failure, scale the wait
/// after each next one, and stop at the maximum interval.
TEST(BreakerTest, IntervalScalesUpToTheMaximum) {
    const Config cfg{
        .base_interval = 100 * telem::MILLISECOND,
        .scale = 2,
        .max_interval = telem::SECOND,
    };
    EXPECT_EQ(cfg.interval(1), 100 * telem::MILLISECOND);
    EXPECT_EQ(cfg.interval(2), 200 * telem::MILLISECOND);
    EXPECT_EQ(cfg.interval(4), 800 * telem::MILLISECOND);
    EXPECT_EQ(cfg.interval(5), telem::SECOND);
    EXPECT_EQ(cfg.interval(10'000), telem::SECOND);
}

/// @brief it should wait the base interval first even when it is longer than the
/// maximum interval.
TEST(BreakerTest, IntervalStartsAtABaseAboveTheMaximum) {
    const Config cfg{
        .base_interval = 2 * telem::SECOND,
        .scale = 2,
        .max_interval = telem::SECOND,
    };
    EXPECT_EQ(cfg.interval(1), 2 * telem::SECOND);
    EXPECT_EQ(cfg.interval(2), telem::SECOND);
}

/// @brief captures each error line while in scope.
class ErrorLines final : public absl::LogSink {
public:
    std::vector<std::string> lines;

    ErrorLines() { absl::AddLogSink(this); }
    ~ErrorLines() override { absl::RemoveLogSink(this); }
    void Send(const absl::LogEntry &entry) override {
        if (entry.log_severity() == absl::LogSeverity::kError)
            this->lines.emplace_back(entry.text_message());
    }
};

/// @returns a breaker that retries at once with no limit.
Breaker instant_breaker(const bool sparse_logs) {
    return Breaker(
        Config{
            .name = "my-breaker",
            .base_interval = telem::TimeSpan::ZERO(),
            .max_retries = RETRY_INFINITELY,
            .scale = 1,
            .sparse_logs = sparse_logs,
        }
    );
}

/// @brief it should log retries 1, 2, 4, 8, and so on when its logs are sparse, and
/// start again after a reset.
TEST(BreakerTest, SparseLogsThinOut) {
    auto b = instant_breaker(true);
    ASSERT_TRUE(b.start());
    const ErrorLines log;
    for (int i = 0; i < 1000; i++)
        ASSERT_TRUE(b.wait_unlimited(errors::UNKNOWN));
    ASSERT_EQ(log.lines.size(), 10);
    EXPECT_TRUE(log.lines[2].contains("retry 4 in"));
    EXPECT_TRUE(log.lines[9].contains("retry 512 in"));
    b.reset();
    EXPECT_TRUE(b.wait_unlimited(errors::UNKNOWN));
    EXPECT_EQ(log.lines.size(), 11);
    EXPECT_TRUE(b.stop());
}

/// @brief it should log a retry whose error has another type when its logs are sparse.
TEST(BreakerTest, SparseLogsShowAChangedError) {
    auto b = instant_breaker(true);
    ASSERT_TRUE(b.start());
    const ErrorLines log;
    for (int i = 0; i < 6; i++)
        ASSERT_TRUE(b.wait(errors::UNKNOWN));
    ASSERT_EQ(log.lines.size(), 3);
    EXPECT_TRUE(b.wait(errors::VALIDATION));
    ASSERT_EQ(log.lines.size(), 4);
    EXPECT_TRUE(log.lines[3].contains("retry 7/"));
    EXPECT_TRUE(b.stop());
}

/// @brief it should log each retry by default.
TEST(BreakerTest, LogsEachRetryByDefault) {
    auto b = instant_breaker(false);
    ASSERT_TRUE(b.start());
    const ErrorLines log;
    for (int i = 0; i < 6; i++)
        ASSERT_TRUE(b.wait_unlimited(errors::UNKNOWN));
    EXPECT_EQ(log.lines.size(), 6);
    EXPECT_TRUE(b.stop());
}

/// @brief it should show an unbounded retry count when the breaker retries infinitely.
TEST(BreakerTest, testNextRetryInfinite) {
    auto b = Breaker(Config{"my-breaker", telem::SECOND, RETRY_INFINITELY, 1});
    EXPECT_EQ(b.next_retry(), "retry 1/∞ in 1.0 s");
}

/// @brief it should allow reads and resets of the retry state while another thread
/// waits on the breaker.
TEST(BreakerTest, testConcurrentRetryState) {
    auto b = Breaker(
        Config{"my-breaker", telem::TimeSpan::ZERO(), RETRY_INFINITELY, 1}
    );
    EXPECT_TRUE(b.start());
    std::thread t(&helper, std::ref(b));
    for (int i = 0; i < 1000; i++) {
        EXPECT_TRUE(b.next_retry().starts_with("retry "));
        static_cast<void>(b.retry_count());
        b.reset();
    }
    EXPECT_TRUE(b.stop());
    t.join();
}

/// @brief it should end wait_for() when stop() runs while wait_for() starts.
TEST(BreakerTest, StopEndsAWaitForThatIsStarting) {
    for (int i = 0; i < 2000; i++) {
        auto b = Breaker(Config{"my-breaker"});
        ASSERT_TRUE(b.start());
        std::atomic stopped = false;
        // Contends for the lock of the breaker, so that wait_for() often stops between
        // its check of running() and its wait. The spin loops yield, so that on a busy
        // machine they do not starve the threads that they wait for.
        std::thread contender([&] {
            while (!stopped) {
                static_cast<void>(b.retry_count());
                std::this_thread::yield();
            }
        });
        auto elapsed = std::chrono::steady_clock::duration::zero();
        std::atomic starting = false;
        std::thread waiter([&] {
            starting = true;
            const auto start = std::chrono::steady_clock::now();
            b.wait_for(telem::SECOND * 10);
            elapsed = std::chrono::steady_clock::now() - start;
        });
        while (!starting)
            std::this_thread::yield();
        b.stop();
        stopped = true;
        waiter.join();
        contender.join();
        ASSERT_LT(elapsed, std::chrono::seconds(5)) << "iteration " << i;
    }
}
}
