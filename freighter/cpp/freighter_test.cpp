// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <optional>

#include "gtest/gtest.h"

#include "freighter/cpp/freighter.h"
#include "x/cpp/testutil/testutil.h"

namespace freighter {
class BasicMiddleware final : public PassthroughMiddleware {
    std::string value;

public:
    explicit BasicMiddleware(std::string value): value(std::move(value)) {}

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        context.set("test", value);
        return next(context);
    }
};

class BasicFinalizer final : public Finalizer<int, int> {
public:
    freighter::FinalizerReturn<int>
    operator()(const freighter::Context context, int &req) override {
        return {context, x::errors::NIL, req + 1};
    }
};

/// @brief it should execute middleware chain and return incremented result.
TEST(testFreighter, testMiddlewareCollector) {
    auto collector = MiddlewareCollector<int, int>();
    const auto mw1 = std::make_shared<BasicMiddleware>("5");
    const auto mw2 = std::make_shared<BasicMiddleware>("6");
    auto f = BasicFinalizer();
    collector.use(mw1);
    collector.use(mw2);
    const auto ctx = freighter::Context("test", x::url::URL("1"), freighter::UNARY);
    auto req = 1;
    const auto res = ASSERT_NIL_P(collector.exec(ctx, &f, req));
    ASSERT_EQ(res, 2);
}

/// @brief calls the next middleware twice, as a middleware that retries does.
class RetryMiddleware final : public PassthroughMiddleware {
public:
    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        next(context);
        return next(context);
    }
};

/// @brief counts the times it runs.
class CountMiddleware final : public PassthroughMiddleware {
public:
    int calls = 0;

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        ++this->calls;
        return next(context);
    }
};

/// @brief it should run the rest of the chain each time a middleware calls next.
TEST(testFreighter, testMiddlewareCollectorRepeatedNext) {
    auto collector = MiddlewareCollector<int, int>();
    const auto count = std::make_shared<CountMiddleware>();
    auto f = BasicFinalizer();
    collector.use(std::make_shared<RetryMiddleware>());
    collector.use(count);
    const auto ctx = freighter::Context("test", x::url::URL("1"), freighter::UNARY);
    auto req = 1;
    const auto res = ASSERT_NIL_P(collector.exec(ctx, &f, req));
    ASSERT_EQ(res, 2);
    ASSERT_EQ(count->calls, 2);
}

/// @brief it should replace the params of the target when assigning a context.
TEST(testFreighter, testContextAssignReplacesParams) {
    auto target = freighter::Context("test", x::url::URL("1"), freighter::UNARY);
    target.set("stale", "1");
    auto source = freighter::Context("test", x::url::URL("1"), freighter::UNARY);
    source.set("fresh", "2");
    target = source;
    ASSERT_FALSE(target.has("stale"));
    ASSERT_TRUE(target.has("fresh"));
}

/// @brief records the deadline of the context it gets.
class DeadlineFinalizer final : public Finalizer<int, int> {
public:
    std::optional<std::chrono::system_clock::time_point> deadline;

    freighter::FinalizerReturn<int>
    operator()(const freighter::Context context, int &req) override {
        this->deadline = context.deadline;
        return {context, x::errors::NIL, req};
    }
};

/// @brief it should give each request a deadline the timeout after it starts.
TEST(testFreighter, testDeadline) {
    auto collector = MiddlewareCollector<int, int>();
    collector.use(std::make_shared<Deadline>(std::chrono::seconds(10)));
    auto f = DeadlineFinalizer();
    const auto ctx = freighter::Context("test", x::url::URL("1"), freighter::UNARY);
    auto req = 1;
    const auto start = std::chrono::system_clock::now();
    ASSERT_NIL_P(collector.exec(ctx, &f, req));
    ASSERT_TRUE(f.deadline.has_value());
    EXPECT_GE(f.deadline.value(), start + std::chrono::seconds(10));
    EXPECT_LE(f.deadline.value(), start + std::chrono::seconds(11));
}
}

/// @brief it should decode an interrupted request into the interrupted type.
TEST(testFreighter, testDecodeInterrupted) {
    const x::errors::Error err("freighter.interrupted---server stopped");
    ASSERT_TRUE(err.matches(freighter::INTERRUPTED));
    ASSERT_EQ(err.data(), "server stopped");
}
