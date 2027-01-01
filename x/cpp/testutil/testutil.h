// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <functional>
#include <span>
#include <sstream>
#include <string>
#include <string_view>
#include <thread>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

/// @brief testutil extends Google Test with eventual assertions, which check a
/// condition until it holds or a timeout elapses. Use them to test asynchronous code.
///
/// Each assertion comes as ASSERT_EVENTUALLY_* and EXPECT_EVENTUALLY_*. As with
/// ASSERT_* and EXPECT_*, a timed-out ASSERT_EVENTUALLY_* ends the test, and a
/// timed-out EXPECT_EVENTUALLY_* lets the test go on. ASSERT_EVENTUALLY_* is valid only
/// in a function that returns void.
///
/// The basic form waits DEFAULT_TIMEOUT and checks every DEFAULT_INTERVAL. The
/// _WITH_TIMEOUT form takes a custom timeout and interval:
/// @code
///     ASSERT_EVENTUALLY_EQ(slow_counter.get_value(), 10);
///     ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
///         slow_counter.get_value(),
///         10,
///         std::chrono::seconds(5),
///         std::chrono::milliseconds(100)
///     );
/// @endcode
namespace x::testutil {
/// @brief returns the bytes of text.
inline std::span<const std::uint8_t> bytes(const std::string_view text) {
    return {reinterpret_cast<const std::uint8_t *>(text.data()), text.size()};
}

/// @brief the time that an eventual assertion waits by default.
constexpr std::chrono::milliseconds DEFAULT_TIMEOUT = std::chrono::seconds(1);
/// @brief the time between the checks of an eventual assertion by default.
constexpr std::chrono::milliseconds DEFAULT_INTERVAL{1};

/// @brief the most that one sleep of an eventual assertion counts toward its timeout
/// beyond its interval. A longer sleep means the process stalled, so the code under
/// test did not run either. It is above the 15.6 ms sleep granularity of Windows.
constexpr std::chrono::milliseconds MAX_SLEEP_OVERSHOOT{50};

/// @brief the clock that an eventual assertion reads and sleeps on.
struct Clock {
    /// @brief returns the current time.
    std::function<std::chrono::steady_clock::time_point()> now = [] {
        return std::chrono::steady_clock::now();
    };
    /// @brief blocks the calling thread for at least the given time.
    std::function<void(std::chrono::milliseconds)> sleep =
        [](const std::chrono::milliseconds d) { std::this_thread::sleep_for(d); };
};

/// @brief checks condition every interval until it returns true or timeout elapses.
/// Time that the process stalls in a sleep does not count toward timeout. The time
/// that condition takes counts in full, because a stall in it looks the same as a slow
/// condition, and a slow condition must still time out.
/// @returns success if condition returned true, or a failure that holds
/// failure_message() if timeout elapsed first.
inline ::testing::AssertionResult eventually(
    const std::function<bool()> &condition,
    const std::function<std::string()> &failure_message,
    const std::chrono::milliseconds timeout = DEFAULT_TIMEOUT,
    const std::chrono::milliseconds interval = DEFAULT_INTERVAL,
    const Clock &clock = {}
) {
    std::chrono::steady_clock::duration elapsed{0};
    auto polled = clock.now();
    while (!condition()) {
        const auto checked = clock.now();
        elapsed += checked - polled;
        if (elapsed >= timeout)
            return ::testing::AssertionFailure() << failure_message();
        clock.sleep(interval);
        polled = clock.now();
        elapsed += std::min<std::chrono::steady_clock::duration>(
            polled - checked,
            interval + MAX_SLEEP_OVERSHOOT
        );
    }
    return ::testing::AssertionSuccess();
}

/// @brief checks that compare(actual(), expected) eventually returns true.
template<typename T>
::testing::AssertionResult eventually_compare(
    const std::function<T()> &actual,
    const T &expected,
    const std::function<bool(const T &, const T &)> &compare,
    const std::string_view op_name,
    const std::string_view op_sep,
    const std::chrono::milliseconds timeout,
    const std::chrono::milliseconds interval
) {
    T last_actual_value;
    return eventually(
        [&]() {
            last_actual_value = actual();
            return compare(last_actual_value, expected);
        },
        [&]() {
            std::stringstream ss;
            ss << "EVENTUALLY_" << op_name << " timed out after " << timeout.count()
               << "ms. Expected \n"
               << expected << " \n"
               << op_sep << " \n"
               << last_actual_value;
            return ss.str();
        },
        timeout,
        interval
    );
}

/// @brief checks that actual() eventually equals expected.
template<typename T>
::testing::AssertionResult eventually_eq(
    const std::function<T()> &actual,
    const T &expected,
    const std::chrono::milliseconds timeout,
    const std::chrono::milliseconds interval
) {
    return eventually_compare<T>(
        actual,
        expected,
        [](const T &a, const T &b) { return a == b; },
        "EQ",
        "==",
        timeout,
        interval
    );
}

/// @brief checks that actual() eventually becomes less than or equal to expected.
template<typename T>
::testing::AssertionResult eventually_le(
    const std::function<T()> &actual,
    const T &expected,
    const std::chrono::milliseconds timeout,
    const std::chrono::milliseconds interval
) {
    return eventually_compare<T>(
        actual,
        expected,
        [](const T &a, const T &b) { return a <= b; },
        "LE",
        "<=",
        timeout,
        interval
    );
}

/// @brief checks that actual() eventually becomes greater than or equal to expected.
template<typename T>
::testing::AssertionResult eventually_ge(
    const std::function<T()> &actual,
    const T &expected,
    const std::chrono::milliseconds timeout,
    const std::chrono::milliseconds interval
) {
    return eventually_compare<T>(
        actual,
        expected,
        [](const T &a, const T &b) { return a >= b; },
        "GE",
        ">=",
        timeout,
        interval
    );
}

/// @brief checks that actual() eventually returns a nil error.
inline ::testing::AssertionResult eventually_nil(
    const std::function<errors::Error()> &actual,
    const std::chrono::milliseconds timeout,
    const std::chrono::milliseconds interval
) {
    errors::Error last_error;
    return eventually(
        [&]() {
            last_error = actual();
            return !last_error;
        },
        [&]() {
            std::stringstream ss;
            ss << "EVENTUALLY_NIL timed out after " << timeout.count()
               << "ms. Expected NIL, but got " << last_error;
            return ss.str();
        },
        timeout,
        interval
    );
}

/// @brief checks that condition() eventually returns expected.
inline ::testing::AssertionResult eventually_bool(
    const std::function<bool()> &condition,
    const bool expected,
    const std::chrono::milliseconds timeout,
    const std::chrono::milliseconds interval
) {
    return eventually(
        [&]() { return condition() == expected; },
        [&]() {
            const std::string_view want = expected ? "TRUE" : "FALSE";
            const std::string_view got = expected ? "FALSE" : "TRUE";
            std::stringstream ss;
            ss << "EVENTUALLY_" << want << " timed out after " << timeout.count()
               << "ms. Expected " << want << ", but got " << got;
            return ss.str();
        },
        timeout,
        interval
    );
}
}

#define X_TESTUTIL_EVENTUALLY_CMP_(                                                    \
    op,                                                                                \
    actual,                                                                            \
    expected,                                                                          \
    timeout,                                                                           \
    interval,                                                                          \
    on_failure                                                                         \
)                                                                                      \
    GTEST_ASSERT_(                                                                     \
        x::testutil::eventually_##op<decltype(actual)>(                                \
            [&]() { return (actual); },                                                \
            (expected),                                                                \
            (timeout),                                                                 \
            (interval)                                                                 \
        ),                                                                             \
        on_failure                                                                     \
    )

#define X_TESTUTIL_EVENTUALLY_NIL_(expr, timeout, interval, on_failure)                \
    GTEST_ASSERT_(                                                                     \
        x::testutil::eventually_nil([&]() { return (expr); }, (timeout), (interval)),  \
        on_failure                                                                     \
    )

#define X_TESTUTIL_EVENTUALLY_BOOL_(expr, expected, timeout, interval, on_failure)     \
    GTEST_ASSERT_(                                                                     \
        x::testutil::eventually_bool(                                                  \
            [&]() { return (expr); },                                                  \
            (expected),                                                                \
            (timeout),                                                                 \
            (interval)                                                                 \
        ),                                                                             \
        on_failure                                                                     \
    )

/// @brief asserts that actual eventually equals expected.
#define ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(actual, expected, timeout, interval)         \
    X_TESTUTIL_EVENTUALLY_CMP_(                                                        \
        eq,                                                                            \
        actual,                                                                        \
        expected,                                                                      \
        timeout,                                                                       \
        interval,                                                                      \
        GTEST_FATAL_FAILURE_                                                           \
    )
/// @brief expects that actual eventually equals expected.
#define EXPECT_EVENTUALLY_EQ_WITH_TIMEOUT(actual, expected, timeout, interval)         \
    X_TESTUTIL_EVENTUALLY_CMP_(                                                        \
        eq,                                                                            \
        actual,                                                                        \
        expected,                                                                      \
        timeout,                                                                       \
        interval,                                                                      \
        GTEST_NONFATAL_FAILURE_                                                        \
    )
/// @brief asserts that actual eventually becomes less than or equal to expected.
#define ASSERT_EVENTUALLY_LE_WITH_TIMEOUT(actual, expected, timeout, interval)         \
    X_TESTUTIL_EVENTUALLY_CMP_(                                                        \
        le,                                                                            \
        actual,                                                                        \
        expected,                                                                      \
        timeout,                                                                       \
        interval,                                                                      \
        GTEST_FATAL_FAILURE_                                                           \
    )
/// @brief expects that actual eventually becomes less than or equal to expected.
#define EXPECT_EVENTUALLY_LE_WITH_TIMEOUT(actual, expected, timeout, interval)         \
    X_TESTUTIL_EVENTUALLY_CMP_(                                                        \
        le,                                                                            \
        actual,                                                                        \
        expected,                                                                      \
        timeout,                                                                       \
        interval,                                                                      \
        GTEST_NONFATAL_FAILURE_                                                        \
    )
/// @brief asserts that actual eventually becomes greater than or equal to expected.
#define ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(actual, expected, timeout, interval)         \
    X_TESTUTIL_EVENTUALLY_CMP_(                                                        \
        ge,                                                                            \
        actual,                                                                        \
        expected,                                                                      \
        timeout,                                                                       \
        interval,                                                                      \
        GTEST_FATAL_FAILURE_                                                           \
    )
/// @brief expects that actual eventually becomes greater than or equal to expected.
#define EXPECT_EVENTUALLY_GE_WITH_TIMEOUT(actual, expected, timeout, interval)         \
    X_TESTUTIL_EVENTUALLY_CMP_(                                                        \
        ge,                                                                            \
        actual,                                                                        \
        expected,                                                                      \
        timeout,                                                                       \
        interval,                                                                      \
        GTEST_NONFATAL_FAILURE_                                                        \
    )
/// @brief asserts that the error expr eventually becomes nil.
#define ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(expr, timeout, interval)                    \
    X_TESTUTIL_EVENTUALLY_NIL_(expr, timeout, interval, GTEST_FATAL_FAILURE_)
/// @brief expects that the error expr eventually becomes nil.
#define EXPECT_EVENTUALLY_NIL_WITH_TIMEOUT(expr, timeout, interval)                    \
    X_TESTUTIL_EVENTUALLY_NIL_(expr, timeout, interval, GTEST_NONFATAL_FAILURE_)
/// @brief asserts that expr eventually becomes true.
#define ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(expr, timeout, interval)                   \
    X_TESTUTIL_EVENTUALLY_BOOL_(expr, true, timeout, interval, GTEST_FATAL_FAILURE_)
/// @brief expects that expr eventually becomes true.
#define EXPECT_EVENTUALLY_TRUE_WITH_TIMEOUT(expr, timeout, interval)                   \
    X_TESTUTIL_EVENTUALLY_BOOL_(expr, true, timeout, interval, GTEST_NONFATAL_FAILURE_)
/// @brief asserts that expr eventually becomes false.
#define ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(expr, timeout, interval)                  \
    X_TESTUTIL_EVENTUALLY_BOOL_(expr, false, timeout, interval, GTEST_FATAL_FAILURE_)
/// @brief expects that expr eventually becomes false.
#define EXPECT_EVENTUALLY_FALSE_WITH_TIMEOUT(expr, timeout, interval)                  \
    X_TESTUTIL_EVENTUALLY_BOOL_(expr, false, timeout, interval, GTEST_NONFATAL_FAILURE_)

#define ASSERT_EVENTUALLY_EQ(actual, expected)                                         \
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(                                                 \
        actual,                                                                        \
        expected,                                                                      \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define EXPECT_EVENTUALLY_EQ(actual, expected)                                         \
    EXPECT_EVENTUALLY_EQ_WITH_TIMEOUT(                                                 \
        actual,                                                                        \
        expected,                                                                      \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define ASSERT_EVENTUALLY_LE(actual, expected)                                         \
    ASSERT_EVENTUALLY_LE_WITH_TIMEOUT(                                                 \
        actual,                                                                        \
        expected,                                                                      \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define EXPECT_EVENTUALLY_LE(actual, expected)                                         \
    EXPECT_EVENTUALLY_LE_WITH_TIMEOUT(                                                 \
        actual,                                                                        \
        expected,                                                                      \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define ASSERT_EVENTUALLY_GE(actual, expected)                                         \
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(                                                 \
        actual,                                                                        \
        expected,                                                                      \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define EXPECT_EVENTUALLY_GE(actual, expected)                                         \
    EXPECT_EVENTUALLY_GE_WITH_TIMEOUT(                                                 \
        actual,                                                                        \
        expected,                                                                      \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define ASSERT_EVENTUALLY_NIL(expr)                                                    \
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(                                                \
        expr,                                                                          \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define EXPECT_EVENTUALLY_NIL(expr)                                                    \
    EXPECT_EVENTUALLY_NIL_WITH_TIMEOUT(                                                \
        expr,                                                                          \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define ASSERT_EVENTUALLY_TRUE(expr)                                                   \
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(                                               \
        expr,                                                                          \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define EXPECT_EVENTUALLY_TRUE(expr)                                                   \
    EXPECT_EVENTUALLY_TRUE_WITH_TIMEOUT(                                               \
        expr,                                                                          \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define ASSERT_EVENTUALLY_FALSE(expr)                                                  \
    ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(                                              \
        expr,                                                                          \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )
#define EXPECT_EVENTUALLY_FALSE(expr)                                                  \
    EXPECT_EVENTUALLY_FALSE_WITH_TIMEOUT(                                              \
        expr,                                                                          \
        x::testutil::DEFAULT_TIMEOUT,                                                  \
        x::testutil::DEFAULT_INTERVAL                                                  \
    )

/// @brief the _F forms take a function fn and check the value that fn() returns.
#define ASSERT_EVENTUALLY_EQ_F(fn, expected) ASSERT_EVENTUALLY_EQ((fn) (), expected)
#define EXPECT_EVENTUALLY_EQ_F(fn, expected) EXPECT_EVENTUALLY_EQ((fn) (), expected)
#define ASSERT_EVENTUALLY_LE_F(fn, expected) ASSERT_EVENTUALLY_LE((fn) (), expected)
#define EXPECT_EVENTUALLY_LE_F(fn, expected) EXPECT_EVENTUALLY_LE((fn) (), expected)
#define ASSERT_EVENTUALLY_GE_F(fn, expected) ASSERT_EVENTUALLY_GE((fn) (), expected)
#define EXPECT_EVENTUALLY_GE_F(fn, expected) EXPECT_EVENTUALLY_GE((fn) (), expected)
#define ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(fn, expected, timeout, interval)           \
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT((fn) (), expected, timeout, interval)
#define EXPECT_EVENTUALLY_EQ_F_WITH_TIMEOUT(fn, expected, timeout, interval)           \
    EXPECT_EVENTUALLY_EQ_WITH_TIMEOUT((fn) (), expected, timeout, interval)
#define ASSERT_EVENTUALLY_LE_F_WITH_TIMEOUT(fn, expected, timeout, interval)           \
    ASSERT_EVENTUALLY_LE_WITH_TIMEOUT((fn) (), expected, timeout, interval)
#define EXPECT_EVENTUALLY_LE_F_WITH_TIMEOUT(fn, expected, timeout, interval)           \
    EXPECT_EVENTUALLY_LE_WITH_TIMEOUT((fn) (), expected, timeout, interval)
#define ASSERT_EVENTUALLY_GE_F_WITH_TIMEOUT(fn, expected, timeout, interval)           \
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT((fn) (), expected, timeout, interval)
#define EXPECT_EVENTUALLY_GE_F_WITH_TIMEOUT(fn, expected, timeout, interval)           \
    EXPECT_EVENTUALLY_GE_WITH_TIMEOUT((fn) (), expected, timeout, interval)

namespace x::testutil {
/// @brief implements ASSERT_NIL_P in a form that works with MSVC.
/// @tparam Pair The pair type (automatically deduced)
/// @param pair_result The pair to check
/// @param file The source filename
/// @param line The source line number
/// @return The first element of the pair (the result value) if successful
template<typename Pair>
auto assert_nil_p(Pair &&pair_result, const char *file, const int line)
    -> std::remove_reference_t<decltype(pair_result.first)> {
    if (pair_result.second) {
        ADD_FAILURE_AT(file, line)
            << "Expected operation to succeed, but got error: " << pair_result.second;
    }
    return std::forward<Pair>(pair_result).first;
}

/// @brief macro for asserting that an operation returning a pair<T, errors::Error>
/// succeeded and returning the result value
/// @param pair_expr The expression returning the pair to evaluate
/// @return The first element of the pair (the result value) if successful
#define ASSERT_NIL_P(pair_expr)                                                        \
    x::testutil::assert_nil_p((pair_expr), __FILE__, __LINE__)

/// @brief implements ASSERT_OCCURRED_AS_P.
/// @tparam Pair The pair type (automatically deduced)
/// @param pair_result The pair to check
/// @param expected The expected error
/// @param file The source filename
/// @param line The source line number
/// @return The first element of the pair (the result value) if error matches
template<typename Pair>
auto assert_occurred_as_p(
    Pair &&pair_result,
    const errors::Error &expected,
    const char *file,
    const int line
) -> std::remove_reference_t<decltype(pair_result.first)> {
    if (!pair_result.second) {
        ADD_FAILURE_AT(file, line) << "Expected operation to fail with error "
                                   << expected << ", but it succeeded";
    } else if (!pair_result.second.matches(expected)) {
        ADD_FAILURE_AT(file, line) << "Expected error to match " << expected
                                   << ", but got " << pair_result.second;
    }
    return std::forward<Pair>(pair_result).first;
}

/// @brief macro asserting that the provided errors::Error is NIL.
#define ASSERT_NIL(expr)                                                               \
    do {                                                                               \
        const auto &_xtest_err = (expr);                                               \
        ASSERT_FALSE(_xtest_err) << _xtest_err;                                        \
    } while (0)

/// @brief macro expecting that the provided errors::Error is NIL. Unlike ASSERT_NIL, it
/// does not return, so it works in a function that returns a value.
#define EXPECT_NIL(expr)                                                               \
    do {                                                                               \
        const auto &_xtest_err = (expr);                                               \
        EXPECT_FALSE(_xtest_err) << _xtest_err;                                        \
    } while (0)

/// @brief macro asserting that the provided errors::Error is the same as the
/// provided error.
#define ASSERT_OCCURRED_AS(expr, err)                                                  \
    do {                                                                               \
        const auto &_xtest_err = (expr);                                               \
        ASSERT_TRUE(_xtest_err) << _xtest_err;                                         \
        ASSERT_MATCHES(_xtest_err, err);                                               \
    } while (0)

/// @brief macro asserting that the error return as the second item in the pair is the
/// same as the provided error and returning the result value
/// @param pair_expr The expression returning the pair to evaluate
/// @param err The expected error
/// @return The first element of the pair (the result value) if error matches
#define ASSERT_OCCURRED_AS_P(pair_expr, err)                                           \
    x::testutil::assert_occurred_as_p((pair_expr), (err), __FILE__, __LINE__)

/// @brief expects v to come back from protobuf unchanged, comparing the JSON of each.
template<typename T>
void expect_proto_round_trip(const T &v) {
    const auto pb = ASSERT_NIL_P(v.to_proto());
    const auto parsed = ASSERT_NIL_P(T::from_proto(pb));
    EXPECT_EQ(parsed.to_json(), v.to_json());
}

/// @brief expects v to come back from JSON unchanged, comparing the JSON of each.
/// @returns the value parsed from the JSON of v.
template<typename T>
T expect_json_round_trip(const T &v) {
    x::json::Parser parser(v.to_json());
    auto parsed = T::parse(parser);
    EXPECT_NIL(parser.error());
    EXPECT_EQ(parsed.to_json(), v.to_json());
    return parsed;
}

/// @brief macro asserting that the provided error matches the expected err via a call
/// to err.matches(expect).
#define ASSERT_MATCHES(err, expected)                                                  \
    ASSERT_TRUE((err).matches(expected))                                               \
        << "Expected error to match " << (expected) << ", but got " << (err);

}
