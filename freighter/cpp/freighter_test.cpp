// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <stdexcept>
#include <string>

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

/// @brief it should call every function that a canceler holds when it cancels, and
/// none whose Hold was destroyed.
TEST(testFreighter, testCancelerEndsEveryHeldRequest) {
    Canceler canceler;
    int first = 0;
    int second = 0;
    int released = 0;
    const auto first_hold = canceler.hold([&] { first++; });
    ASSERT_TRUE(first_hold.has_value());
    const auto second_hold = canceler.hold([&] { second++; });
    ASSERT_TRUE(second_hold.has_value());
    ASSERT_TRUE(canceler.hold([&] { released++; }).has_value());
    canceler.cancel();
    ASSERT_EQ(first, 1);
    ASSERT_EQ(second, 1);
    ASSERT_EQ(released, 0);
    ASSERT_TRUE(canceler.is_cancelled());
    ASSERT_FALSE(canceler.hold([] {}).has_value());
}

/// @brief it should release a held function when a throw leaves the scope of its Hold.
TEST(testFreighter, testCancelerReleasesOnThrow) {
    Canceler canceler;
    int called = 0;
    ASSERT_THROW(
        {
            const auto held = canceler.hold([&] { called++; });
            ASSERT_TRUE(held.has_value());
            throw std::runtime_error("early exit");
        },
        std::runtime_error
    );
    canceler.cancel();
    ASSERT_EQ(called, 0);
}

/// @brief it should release only the function of the Hold that a move replaced.
TEST(testFreighter, testCancelerHoldMoveAssign) {
    Canceler canceler;
    int replaced = 0;
    int kept = 0;
    auto held = canceler.hold([&] { replaced++; });
    held = canceler.hold([&] { kept++; });
    canceler.cancel();
    ASSERT_EQ(replaced, 0);
    ASSERT_EQ(kept, 1);
}

/// @brief it should fail a send_cancellable whose canceler cancelled without sending,
/// and send otherwise, for a client that keeps the default send_cancellable.
TEST(testFreighter, testDefaultSendCancellable) {
    class Client final : public UnaryClient<int, int> {
    public:
        int sent = 0;

        void use(std::shared_ptr<Middleware>) override {}

        std::pair<int, x::errors::Error> send(const std::string &, int &req) override {
            this->sent++;
            return {req, x::errors::NIL};
        }
    };
    Client client;
    int req = 1;
    const auto cancelled = std::make_shared<Canceler>();
    cancelled->cancel();
    ASSERT_OCCURRED_AS_P(
        client.send_cancellable("", req, cancelled),
        x::errors::CANCELLED
    );
    ASSERT_EQ(client.sent, 0);
    ASSERT_EQ(ASSERT_NIL_P(client.send_cancellable("", req, nullptr)), 1);
}

/// @brief it should fail a stream_cancellable whose canceler cancelled without opening,
/// and open otherwise, for a client that keeps the default stream_cancellable.
TEST(testFreighter, testDefaultStreamCancellable) {
    class Client final : public StreamClient<int, int> {
    public:
        int opened = 0;

        void use(std::shared_ptr<Middleware>) override {}

        std::pair<std::unique_ptr<Stream<int, int>>, x::errors::Error>
        stream(const std::string &) override {
            this->opened++;
            return {nullptr, x::errors::NIL};
        }
    };
    Client client;
    const auto cancelled = std::make_shared<Canceler>();
    cancelled->cancel();
    ASSERT_OCCURRED_AS_P(
        client.stream_cancellable("", cancelled),
        x::errors::CANCELLED
    );
    ASSERT_EQ(client.opened, 0);
    ASSERT_NIL_P(client.stream_cancellable("", nullptr));
    ASSERT_EQ(client.opened, 1);
}
}

/// @brief it should decode an interrupted request into the interrupted type.
TEST(testFreighter, testDecodeInterrupted) {
    const x::errors::Error err("freighter.interrupted---server stopped");
    ASSERT_TRUE(err.matches(freighter::INTERRUPTED));
    ASSERT_EQ(err.data(), "server stopped");
}
