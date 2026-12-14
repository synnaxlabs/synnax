// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <filesystem>
#include <future>
#include <mutex>
#include <thread>

#include "gtest/gtest.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bypass/pipeline/forwarder.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::bypass::pipeline {
namespace {
x::telem::Frame frame(const float value) {
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(value));
    return fr;
}

/// @brief opens Core writers that take a frame only once the test allows it.
class GatedFactory final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    size_t credits = 0;
    bool unreachable = false;

    class Writer final : public ::driver::pipeline::Writer {
        GatedFactory &factory;

    public:
        explicit Writer(GatedFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            std::unique_lock lock(this->factory.mu);
            this->factory.started++;
            this->factory.cv.wait(lock, [this] {
                return this->factory.credits > 0 || this->factory.unreachable;
            });
            if (this->factory.unreachable) return freighter::UNREACHABLE;
            this->factory.credits--;
            this->factory.written++;
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    /// @brief the writes that began, including one that waits.
    std::atomic<size_t> started = 0;
    std::atomic<size_t> written = 0;

    void allow(const size_t frames) {
        {
            std::lock_guard lock(this->mu);
            this->credits += frames;
        }
        this->cv.notify_all();
    }

    /// @brief fails the write that waits and every later open as unreachable.
    void lose() {
        {
            std::lock_guard lock(this->mu);
            this->unreachable = true;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        std::lock_guard lock(this->mu);
        if (this->unreachable) return {nullptr, freighter::UNREACHABLE};
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @brief opens one Core writer whose stream the test ends while a write blocks, and
/// records where the forwarder closes it. Later opens find the Core unreachable.
class RacingFactory final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    bool released = false;
    bool ended = false;
    bool closed = false;

    class Writer final : public ::driver::pipeline::Writer {
        RacingFactory &factory;

    public:
        explicit Writer(RacingFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            std::unique_lock lock(this->factory.mu);
            this->factory.write_thread = std::this_thread::get_id();
            this->factory.writing = true;
            this->factory.cv.wait(lock, [this] { return this->factory.released; });
            this->factory.writing = false;
            return x::errors::NIL;
        }

        x::errors::Error close() override {
            {
                std::lock_guard lock(this->factory.mu);
                this->factory.close_thread = std::this_thread::get_id();
                this->factory.closed_while_writing = this->factory.writing.load();
                this->factory.closed = true;
            }
            this->factory.cv.notify_all();
            return freighter::UNREACHABLE;
        }

        bool wait() override {
            std::unique_lock lock(this->factory.mu);
            this->factory.cv.wait(lock, [this] {
                return this->factory.ended || this->factory.closed;
            });
            return true;
        }
    };

public:
    std::atomic<bool> writing = false;
    std::atomic<bool> closed_while_writing = false;
    std::thread::id write_thread;
    std::thread::id close_thread;
    std::atomic<size_t> opens = 0;

    void end() {
        {
            std::lock_guard lock(this->mu);
            this->ended = true;
        }
        this->cv.notify_all();
    }

    void release() {
        {
            std::lock_guard lock(this->mu);
            this->released = true;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        if (this->opens++ > 0) return {nullptr, freighter::UNREACHABLE};
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @brief opens Core writers that block until the forwarder cancels the open.
class StuckOpenFactory final : public ::driver::pipeline::WriterFactory {
public:
    std::atomic<size_t> cancelled = 0;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        std::promise<void> ended;
        const auto hold = canceler->hold([&ended] { ended.set_value(); });
        if (hold) ended.get_future().wait();
        this->cancelled++;
        return {nullptr, x::errors::CANCELLED};
    }
};

/// @brief how long a spec waits to see that a write still blocks.
constexpr auto BLOCKED = std::chrono::milliseconds(50);

using Warnings = x::sync::List<std::pair<std::string, std::string>>;

Warn record(const std::shared_ptr<Warnings> &warnings) {
    return [warnings](const std::string &message, const std::string &description) {
        warnings->push_back({message, description});
    };
}

constexpr size_t FRAME_SIZE = FRAME_OVERHEAD + SERIES_OVERHEAD + sizeof(float);

/// @brief a drain timeout short enough that a stop against an unreachable Core ends
/// soon, since the forwarder tries the Core until the timeout passes.
const x::telem::TimeSpan SHORT_DRAIN = 10 * x::telem::MILLISECOND;
/// @brief a stall floor that a fake Core on a loaded machine never reaches, for specs
/// of pacing that a false stall would break.
const x::telem::TimeSpan NO_STALL = x::telem::SECOND;

std::shared_ptr<::driver::pipeline::testutil::WriterFactory>
factory(std::vector<x::errors::Error> open_errors = {}) {
    return std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::move(open_errors)
    );
}
}

/// @brief it should count the memory each queued frame holds, so a stream of
/// one-sample frames fills its queue cap at the expected count while the Core is
/// unreachable.
TEST(ForwarderTest, DropsFramesPastTheQueueCap) {
    const auto server = factory(
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    constexpr size_t frame_size = FRAME_OVERHEAD + SERIES_OVERHEAD + sizeof(float);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(10 * frame_size),
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    for (int i = 0; i < 15; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_EQ(forwarder.dropped().full, 5);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().full, 5);
    ASSERT_EQ(forwarder.dropped().stopped, 10);
    ASSERT_EQ(server->writes->size(), 0);
}

/// @brief it should accept a frame larger than its budget when the queue is empty.
TEST(ForwarderTest, AcceptsALargeFrameIntoAnEmptyQueue) {
    const auto server = factory();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2)}
    );
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 1);
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should drop the frames of one forwarder once another fills the budget
/// that they share.
TEST(ForwarderTest, SharesItsBudgetWithOtherForwarders) {
    const auto unreachable = [] {
        return factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE));
    };
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    const ForwarderConfig cfg{
        .budget = budget,
        .drain_timeout = SHORT_DRAIN,
        .breaker = {.base_interval = x::telem::MILLISECOND},
    };
    Forwarder first(unreachable(), {.channels = {1}}, cfg);
    Forwarder second(unreachable(), {.channels = {1}}, cfg);
    for (int i = 0; i < 4; i++)
        ASSERT_NIL(first.write(frame(static_cast<float>(i))));
    ASSERT_EQ(budget->used(), 4 * FRAME_SIZE);
    ASSERT_NIL(second.write(frame(0)));
    ASSERT_EQ(first.dropped().full, 0);
    ASSERT_EQ(second.dropped().full, 1);
    ASSERT_NIL(first.close());
    ASSERT_EQ(budget->used(), 0);
    ASSERT_NIL(second.write(frame(1)));
    ASSERT_EQ(second.dropped().full, 1);
    ASSERT_EQ(budget->used(), FRAME_SIZE);
    ASSERT_NIL(second.close());
}

/// @brief it should stop warning that it falls behind once its own queue empties, even
/// while another forwarder holds most of the budget.
TEST(ForwarderTest, ClearsItsLagWarningOnceItsQueueEmpties) {
    const auto budget = std::make_shared<Budget>(8 * FRAME_SIZE);
    Forwarder other(
        factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)),
        {.channels = {1}},
        {.budget = budget,
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    for (int i = 0; i < 4; i++)
        ASSERT_NIL(other.write(frame(static_cast<float>(i))));
    const auto server = std::make_shared<GatedFactory>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget, .warn = record(warnings)}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(1);
    ASSERT_EVENTUALLY_EQ(warnings->size(), 1);
    EXPECT_EQ(warnings->at(0).first, "Falling behind the Core");
    server->allow(2);
    ASSERT_EVENTUALLY_EQ(warnings->size(), 2);
    EXPECT_EQ(warnings->at(1).first, "");
    ASSERT_EQ(budget->used(), 4 * FRAME_SIZE);
    ASSERT_NIL(forwarder.close());
    ASSERT_NIL(other.close());
}

/// @brief it should not warn that it falls behind while it keeps up and another
/// forwarder holds most of the budget.
TEST(ForwarderTest, DoesNotLagWhileItKeepsUpWithAFullBudget) {
    const auto budget = std::make_shared<Budget>(8 * FRAME_SIZE);
    Forwarder other(
        factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)),
        {.channels = {1}},
        {.budget = budget,
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    for (int i = 0; i < 6; i++)
        ASSERT_NIL(other.write(frame(static_cast<float>(i))));
    const auto server = std::make_shared<GatedFactory>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget, .warn = record(warnings)}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    for (int i = 0; i < 3; i++) {
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
        server->allow(1);
        ASSERT_EVENTUALLY_EQ(server->written.load(), static_cast<size_t>(i + 1));
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
    for (const auto &[message, description]: warnings->snapshot())
        EXPECT_NE(message, "Falling behind the Core");
    ASSERT_NIL(forwarder.close());
    ASSERT_NIL(other.close());
}

/// @brief it should warn that it falls behind once its writes wait for space, even
/// while other live forwarders hold most of the budget.
TEST(ForwarderTest, LagsOnceItsWritesWaitForSpace) {
    const auto budget = std::make_shared<Budget>(10 * FRAME_SIZE);
    const auto other_server = std::make_shared<GatedFactory>();
    Forwarder other(other_server, {.channels = {1}}, {.budget = budget});
    x::defer::defer release_other([&other_server] { other_server->allow(1000); });
    ASSERT_NIL(other.opened());
    for (int i = 0; i < 8; i++)
        ASSERT_NIL(other.write(frame(static_cast<float>(i))));
    const auto server = std::make_shared<GatedFactory>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = budget, .warn = record(warnings)}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 2; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    auto blocked = std::async(std::launch::async, [&] {
        return forwarder.write(frame(2));
    });
    ASSERT_EQ(blocked.wait_for(BLOCKED), std::future_status::timeout);
    server->allow(1);
    ASSERT_NIL(blocked.get());
    ASSERT_EVENTUALLY_TRUE(std::ranges::any_of(warnings->snapshot(), [](const auto &w) {
        return w.first == "Falling behind the Core";
    }));
    server->allow(2);
    ASSERT_EVENTUALLY_EQ(warnings->snapshot().back().first, "");
    ASSERT_NIL(forwarder.close());
    other_server->allow(1000);
    ASSERT_NIL(other.close());
}

/// @brief it should block a write to a full queue while the Core is reachable, and
/// resume it with no loss once the Core takes a frame.
TEST(ForwarderTest, BlocksAWriteToAFullQueueUntilTheCoreTakesAFrame) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE)}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 2; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    auto blocked = std::async(std::launch::async, [&] {
        return forwarder.write(frame(2));
    });
    ASSERT_EQ(blocked.wait_for(BLOCKED), std::future_status::timeout);
    server->allow(1);
    ASSERT_EQ(blocked.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_NIL(blocked.get());
    server->allow(2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written, 3);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should resume a write to a mostly full queue as soon as the Core takes one
/// frame.
TEST(ForwarderTest, ResumesABlockedWriteOnceItsFrameFits) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(8 * FRAME_SIZE)}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 8; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    auto blocked = std::async(std::launch::async, [&] {
        return forwarder.write(frame(8));
    });
    ASSERT_EQ(blocked.wait_for(BLOCKED), std::future_status::timeout);
    server->allow(1);
    ASSERT_EQ(blocked.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_NIL(blocked.get());
    server->allow(8);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written, 9);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should send each copy of a const frame with only that frame's channels and
/// data once it reuses frames that already went to the Core, and leave the caller's
/// frame unchanged.
TEST(ForwarderTest, ReusesSentFramesForCopies) {
    const auto server = factory();
    Forwarder forwarder(server, {.channels = {1, 2}});
    for (int i = 0; i < 3; i++) {
        const auto fr = frame(static_cast<float>(i));
        ASSERT_NIL(forwarder.write(fr));
    }
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 3);
    x::telem::Frame two;
    two.emplace(2, x::telem::Series(20.0f));
    two.emplace(1, x::telem::Series(10.0f));
    for (int i = 0; i < 3; i++) {
        const auto &fr = two;
        ASSERT_NIL(forwarder.write(fr));
    }
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 6);
    const auto last = frame(30);
    ASSERT_NIL(forwarder.write(last));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writes->size(), 7);
    for (size_t i = 0; i < 3; i++) {
        ASSERT_EQ(server->writes->at(i).size(), 1);
        EXPECT_EQ(server->writes->at(i).at<float>(1, 0), static_cast<float>(i));
    }
    for (size_t i = 3; i < 6; i++) {
        const auto &written = server->writes->at(i);
        ASSERT_EQ(written.size(), 2);
        EXPECT_EQ(*written.channels, (std::vector<std::uint32_t>{2, 1}));
        EXPECT_EQ(written.at<float>(2, 0), 20.0f);
        EXPECT_EQ(written.at<float>(1, 0), 10.0f);
    }
    ASSERT_EQ(server->writes->at(6).size(), 1);
    EXPECT_EQ(server->writes->at(6).at<float>(1, 0), 30.0f);
    ASSERT_EQ(two.size(), 2);
    EXPECT_EQ(two.at<float>(2, 0), 20.0f);
}

/// @brief it should give a frame that it takes the cleared vectors of a frame that
/// went to the Core, and send each frame with only its own channels and data.
TEST(ForwarderTest, GivesBackSentFramesOnAMoveWrite) {
    const auto server = factory();
    Forwarder forwarder(server, {.channels = {1, 2}});
    auto fr = frame(0);
    ASSERT_NIL(forwarder.write(fr));
    ASSERT_EQ(fr.size(), 0);
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 1);
    // The forwarder thread gives back a sent frame after the Core takes it, so a
    // write can come before that and get an empty frame.
    int written = 1;
    const auto write = [&] {
        fr.emplace(1, x::telem::Series(static_cast<float>(written)));
        fr.emplace(2, x::telem::Series(static_cast<float>(10 * written)));
        written++;
        EXPECT_NIL(forwarder.write(fr));
        EXPECT_EQ(fr.size(), 0);
        return fr.channels != nullptr;
    };
    ASSERT_EVENTUALLY_TRUE(write());
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writes->size(), static_cast<size_t>(written));
    ASSERT_EQ(server->writes->at(0).size(), 1);
    EXPECT_EQ(server->writes->at(0).at<float>(1, 0), 0.0f);
    for (size_t i = 1; i < server->writes->size(); i++) {
        const auto &sent = server->writes->at(i);
        ASSERT_EQ(sent.size(), 2);
        EXPECT_EQ(sent.at<float>(1, 0), static_cast<float>(i));
        EXPECT_EQ(sent.at<float>(2, 0), static_cast<float>(10 * i));
    }
}

/// @brief it should not wait for space that another forwarder holds through a Core
/// outage.
TEST(ForwarderTest, IgnoresTheBytesOfAnOutageWhenItWaits) {
    const auto budget = std::make_shared<Budget>(4 * FRAME_SIZE);
    Forwarder stranded(
        factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)),
        {.channels = {1}},
        {.budget = budget,
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    for (int i = 0; i < 4; i++)
        ASSERT_NIL(stranded.write(frame(static_cast<float>(i))));
    ASSERT_EQ(budget->used(), 4 * FRAME_SIZE);
    const auto server = std::make_shared<GatedFactory>();
    Forwarder live(server, {.channels = {1}}, {.budget = budget});
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(live.opened());
    auto wrote = std::async(std::launch::async, [&] {
        for (int i = 0; i < 4; i++)
            if (auto err = live.write(frame(static_cast<float>(i)))) return err;
        return x::errors::NIL;
    });
    ASSERT_EQ(wrote.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_NIL(wrote.get());
    ASSERT_EQ(stranded.dropped().full, 0);
    server->allow(4);
    ASSERT_NIL(live.close());
    ASSERT_EQ(server->written, 4);
    ASSERT_EQ(live.dropped().total(), 0);
    ASSERT_NIL(stranded.close());
}

/// @brief it should end a write that waits for space on interrupt, and still deliver
/// the frame.
TEST(ForwarderTest, EndsABlockedWriteOnInterrupt) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE)}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 2; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    auto blocked = std::async(std::launch::async, [&] {
        return forwarder.write(frame(2));
    });
    ASSERT_EQ(blocked.wait_for(BLOCKED), std::future_status::timeout);
    forwarder.interrupt();
    ASSERT_EQ(blocked.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_NIL(blocked.get());
    server->allow(3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written, 3);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should end a write that waits for space once the Core becomes
/// unreachable, and drop the frame as the outage path does.
TEST(ForwarderTest, EndsABlockedWriteWhenTheCoreIsLost) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 2; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    auto blocked = std::async(std::launch::async, [&] {
        return forwarder.write(frame(2));
    });
    ASSERT_EQ(blocked.wait_for(BLOCKED), std::future_status::timeout);
    server->lose();
    ASSERT_EQ(blocked.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_NIL(blocked.get());
    ASSERT_EQ(forwarder.dropped().full, 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should give back the bytes of each op it sends to the Core.
TEST(ForwarderTest, ReleasesItsBudgetOnSend) {
    const auto server = std::make_shared<GatedFactory>();
    const auto budget = std::make_shared<Budget>(8 * FRAME_SIZE);
    Forwarder forwarder(server, {.channels = {1}}, {.budget = budget});
    x::defer::defer release([&server] { server->allow(1000); });
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {200}}));
    const auto held = budget->used();
    ASSERT_GT(held, 3 * FRAME_SIZE);
    server->allow(1);
    ASSERT_EVENTUALLY_EQ(budget->used(), held - FRAME_SIZE);
    server->allow(2);
    ASSERT_EVENTUALLY_EQ(budget->used(), 0);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should give back the bytes of the frames it drops when it stops or a Core
/// error stops it.
TEST(ForwarderTest, ReleasesItsBudgetOnDrop) {
    const auto budget = std::make_shared<Budget>(8 * FRAME_SIZE);
    const auto unreachable = factory(
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    Forwarder stopped(
        unreachable,
        {.channels = {1}},
        {.budget = budget,
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(stopped.write(frame(static_cast<float>(i))));
    ASSERT_EQ(budget->used(), 3 * FRAME_SIZE);
    ASSERT_NIL(stopped.close());
    ASSERT_EQ(stopped.dropped().stopped, 3);
    ASSERT_EQ(budget->used(), 0);

    const auto failing = factory();
    std::promise<void> gate;
    failing->open_gate = gate.get_future().share();
    failing->open_errors = {x::errors::VALIDATION};
    Forwarder failed(failing, {.channels = {1}}, {.budget = budget});
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(failed.write(frame(static_cast<float>(i))));
    ASSERT_EQ(budget->used(), 3 * FRAME_SIZE);
    gate.set_value();
    ASSERT_OCCURRED_AS(failed.opened(), x::errors::VALIDATION);
    ASSERT_EQ(failed.dropped().failed, 3);
    ASSERT_EQ(budget->used(), 0);
    ASSERT_OCCURRED_AS(failed.close(), x::errors::VALIDATION);
}

/// @brief it should send what it holds to a reachable Core before close returns.
TEST(ForwarderTest, SendsItsQueueOnClose) {
    const auto server = factory();
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    Forwarder forwarder(server, {.channels = {1}});
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {200}}));
    gate.set_value();
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writes->size(), 3);
    ASSERT_EQ(server->authority_changes->size(), 1);
}

/// @brief it should back off on a missing license and send once the Core has one.
TEST(ForwarderTest, BacksOffOnALicenseError) {
    const auto server = factory({synnax::errors::LICENSE_MISSING});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writer_opens.load(), 2);
}

/// @brief it should keep its queue and reopen while the Core refuses the writer for its
/// control subject, then send the queue once the Core takes it.
TEST(ForwarderTest, ReopensWhileSubjectTaken) {
    const auto server = factory({x::errors::SUBJECT_TAKEN, x::errors::SUBJECT_TAKEN});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writer_opens.load(), 3);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should stop with the refusal and count what it holds once the Core
/// refuses the writer for its control subject for longer than the subject wait.
TEST(ForwarderTest, StopsWhenSubjectStaysTaken) {
    const auto server = factory(
        std::vector<x::errors::Error>(1000, x::errors::SUBJECT_TAKEN)
    );
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .subject_wait = 20 * x::telem::MILLISECOND}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_EVENTUALLY_EQ(forwarder.dropped().failed, 3);
    ASSERT_OCCURRED_AS(forwarder.write(frame(3)), x::errors::SUBJECT_TAKEN);
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::SUBJECT_TAKEN);
    ASSERT_GT(server->writer_opens.load(), 1);
    ASSERT_TRUE(server->writes->empty());
}

/// @brief it should count the frames it holds when a permanent error stops it.
TEST(ForwarderTest, CountsHeldFramesOnAPermanentError) {
    const auto server = factory();
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    server->open_errors = {x::errors::VALIDATION};
    Forwarder forwarder(server, {.channels = {1}});
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    gate.set_value();
    ASSERT_OCCURRED_AS(forwarder.opened(), x::errors::VALIDATION);
    ASSERT_EQ(forwarder.dropped().failed, 3);
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::VALIDATION);
}

/// @brief it should send frames and authority changes in queue order, on one writer
/// and on the writer it reopens after the Core becomes unreachable.
TEST(ForwarderTest, SendsOpsInQueueOrderAcrossAReopen) {
    const auto server = factory();
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    server->return_false_ok_on = {1};
    server->close_errors = {freighter::UNREACHABLE};
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {200}}));
    ASSERT_NIL(forwarder.write(frame(2)));
    gate.set_value();
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writer_opens.load(), 2);
    using ::driver::pipeline::testutil::OpType;
    const std::vector expected_ops = {
        OpType::Write,
        OpType::SetAuthority,
        OpType::Write,
        OpType::Write,
        OpType::SetAuthority,
        OpType::Write,
    };
    ASSERT_EQ(server->ops->size(), expected_ops.size());
    for (size_t i = 0; i < expected_ops.size(); i++)
        EXPECT_EQ(server->ops->at(i), expected_ops[i]);
    ASSERT_EQ(server->writes->size(), 3);
    for (size_t i = 0; i < 3; i++)
        EXPECT_EQ(server->writes->at(i).at<float>(1, 0), static_cast<float>(i));
    ASSERT_EQ(server->authority_changes->size(), 2);
    EXPECT_EQ(server->authority_changes->at(0).authorities[0], 100);
    EXPECT_EQ(server->authority_changes->at(1).authorities[0], 200);
    EXPECT_EQ(server->config.authorities, std::vector<x::control::Authority>{100});
}

/// @brief it should call on_close once for each Core writer it opens, a failed one
/// included.
TEST(ForwarderTest, ClosesEachWriterItOpens) {
    const auto server = factory();
    server->return_false_ok_on = {1};
    server->close_errors = {freighter::UNREACHABLE};
    std::atomic<size_t> opens = 0;
    std::atomic<size_t> closes = 0;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {
            .on_open = [&opens] { opens++; },
            .on_close = [&closes] { closes++; },
            .breaker = {.base_interval = x::telem::MILLISECOND},
        }
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_EQ(opens.load(), 2);
    ASSERT_EQ(closes.load(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(closes.load(), 2);
}

/// @brief it should close, back off from, and reopen an idle Core writer whose stream
/// fails, with no write to show the failure.
TEST(ForwarderTest, ReopensAnIdleWriterWhoseStreamFails) {
    const auto server = factory();
    std::atomic<size_t> opens = 0;
    std::atomic<size_t> closes = 0;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {
            .on_open = [&opens] { opens++; },
            .on_close = [&closes] { closes++; },
            .breaker = {.base_interval = x::telem::MILLISECOND},
        }
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_EQ(opens.load(), 1);
    server->end_stream(freighter::UNREACHABLE);
    ASSERT_EVENTUALLY_EQ(opens.load(), 2);
    ASSERT_EQ(closes.load(), 1);
    ASSERT_EQ(server->writer_opens.load(), 2);
    ASSERT_EQ(server->ops->size(), 0);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(closes.load(), 2);
}

/// @brief it should close a Core writer on its own thread, after a write in progress
/// returns, when the writer's stream ends during that write.
TEST(ForwarderTest, ClosesAfterAWriteInProgressWhenTheStreamEnds) {
    const auto server = std::make_shared<RacingFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_TRUE(server->writing.load());
    server->end();
    server->release();
    ASSERT_EVENTUALLY_GE(server->opens.load(), 2);
    ASSERT_FALSE(server->closed_while_writing.load());
    ASSERT_EQ(server->close_thread, server->write_thread);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should stop with the error that ends the stream of an idle Core writer
/// when the Core is reachable.
TEST(ForwarderTest, StopsWhenTheStreamFailsWithAnotherError) {
    const auto server = factory();
    Forwarder forwarder(server, {.channels = {1}});
    ASSERT_NIL(forwarder.opened());
    server->end_stream(x::errors::VALIDATION);
    ASSERT_EVENTUALLY_TRUE(forwarder.write(frame(1)).matches(x::errors::VALIDATION));
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::VALIDATION);
    ASSERT_EQ(server->writer_opens.load(), 1);
}

/// @brief it should warn once when the queue passes half its cap, stop warning once it
/// drains below a quarter, and warn again when it passes half again.
TEST(ForwarderTest, WarnsWhileFallingBehindTheCore) {
    const auto server = std::make_shared<GatedFactory>();
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(8 * FRAME_SIZE),
         .warn = record(warnings),
         .paced_lag = x::telem::TimeSpan(0)}
    );
    // A failed assertion must not leave the forwarder waiting on the Core forever.
    x::defer::defer release([&server] { server->allow(1000); });
    // A write after the open waits for the queue, so the lag of that wait must end
    // before the spec checks that the warning clears.
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(1);
    ASSERT_EVENTUALLY_EQ(warnings->size(), 1);
    EXPECT_EQ(warnings->at(0).first, "Falling behind the Core");
    server->allow(2);
    ASSERT_EVENTUALLY_EQ(server->written.load(), 3);
    EXPECT_EQ(warnings->size(), 1);
    server->allow(1);
    ASSERT_EVENTUALLY_EQ(warnings->size(), 2);
    EXPECT_EQ(warnings->at(1).first, "");
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->allow(1);
    ASSERT_EVENTUALLY_EQ(warnings->size(), 3);
    EXPECT_EQ(warnings->at(2).first, "Falling behind the Core");
    server->allow(100);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(warnings->size(), 4);
    EXPECT_EQ(warnings->at(3).first, "");
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should report the count of dropped frames at most once per interval, and
/// leave the final count when it closes.
TEST(ForwarderTest, ReportsDroppedFramesAtMostOncePerInterval) {
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)),
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(4 * FRAME_SIZE),
         .drop_report_interval = x::telem::HOUR,
         .drain_timeout = SHORT_DRAIN,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    const auto last = [&] {
        if (warnings->empty()) return std::pair<std::string, std::string>{};
        return warnings->at(warnings->size() - 1);
    };
    ASSERT_EVENTUALLY_EQ(
        last().second,
        "Dropped 1 frame because the Driver's queue for the Core was full."
    );
    const auto reports = warnings->size();
    for (int i = 0; i < 2; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_EQ(forwarder.dropped().full, 3);
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
    EXPECT_EQ(warnings->size(), reports);
    ASSERT_NIL(forwarder.close());
    EXPECT_EQ(
        last().second,
        "Dropped 3 frames because the Driver's queue for the Core was full. Dropped 4 "
        "frames because the task stopped before delivery to the Core."
    );
}

/// @brief it should leave the count of the frames it drops on close for the stop
/// status.
TEST(ForwarderTest, ReportsFramesDroppedOnClose) {
    const auto server = factory(
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(warnings->size(), 1);
    EXPECT_EQ(warnings->at(0).first, "Dropped frames");
    EXPECT_EQ(
        warnings->at(0).second,
        "Dropped 3 frames because the task stopped before delivery to the Core."
    );
}

/// @brief it should report the frames it drops when a permanent error stops it.
TEST(ForwarderTest, ReportsFramesDroppedOnAPermanentError) {
    const auto server = factory();
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    server->open_errors = {x::errors::VALIDATION};
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(server, {.channels = {1}}, {.warn = record(warnings)});
    ASSERT_NIL(forwarder.write(frame(0)));
    gate.set_value();
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::VALIDATION);
    ASSERT_EQ(warnings->size(), 1);
    EXPECT_EQ(
        warnings->at(0).second,
        "Dropped 1 frame because a Core error stopped delivery."
    );
}

/// @brief a steady clock that moves only when a spec moves it.
class TestClock {
    std::atomic<int64_t> ns{0};

public:
    [[nodiscard]] std::chrono::steady_clock::time_point now() const {
        return std::chrono::steady_clock::time_point(
            std::chrono::nanoseconds(this->ns)
        );
    }

    void advance(const std::chrono::nanoseconds span) { this->ns += span.count(); }
};

/// @brief opens Core writers that take each frame after a delay.
class SlowFactory final : public ::driver::pipeline::WriterFactory {
    class Writer final : public ::driver::pipeline::Writer {
        SlowFactory &factory;

    public:
        explicit Writer(SlowFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            const auto delay = this->factory.delay.load();
            if (this->factory.clock == nullptr)
                std::this_thread::sleep_for(delay);
            else if (delay < std::chrono::milliseconds(1))
                this->factory.clock->advance(delay);
            else
                // The clock moves while the frame is in flight, as a real clock does,
                // so a paced write sees the Core take time. Each step also sleeps, so
                // frames queue when writes do not wait.
                for (auto left = delay; left.count() > 0;
                     left -= std::chrono::milliseconds(1)) {
                    const auto step = std::min<std::chrono::nanoseconds>(
                        left,
                        std::chrono::milliseconds(1)
                    );
                    this->factory.clock->advance(step);
                    std::this_thread::sleep_for(step);
                }
            this->factory.written++;
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    /// @brief how long the Core takes each frame.
    std::atomic<std::chrono::nanoseconds> delay;
    /// @brief when set, each frame moves this clock by delay, so the forwarder times
    /// the Core by it and not by the scheduler.
    std::shared_ptr<TestClock> clock;
    std::atomic<size_t> written = 0;

    /// @brief false while opens fail as if the Core is unreachable.
    std::atomic<bool> reachable = true;

    explicit SlowFactory(const std::chrono::milliseconds delay): delay(delay) {}

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        if (!this->reachable) return {nullptr, freighter::UNREACHABLE};
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @brief it should stop sending its queue to a slow Core once the drain timeout
/// passes, and count what is left as dropped by the stop.
TEST(ForwarderTest, StopsDrainingASlowCoreAtTheDrainTimeout) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(20));
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = 100 * x::telem::MILLISECOND, .warn = record(warnings)}
    );
    constexpr size_t frames = 500;
    for (size_t i = 0; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    const auto start = std::chrono::steady_clock::now();
    ASSERT_NIL(forwarder.close());
    ASSERT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(2));
    const auto dropped = forwarder.dropped();
    ASSERT_GT(dropped.stopped, 0);
    ASSERT_EQ(dropped.full, 0);
    ASSERT_EQ(server->written.load() + dropped.stopped, frames);
    EXPECT_EQ(
        warnings->at(warnings->size() - 1).second,
        "Dropped " + std::to_string(dropped.stopped) +
            " frames because the task stopped before delivery to the Core."
    );
}

/// @brief it should report new drops at the report interval while it waits out a long
/// backoff from an unreachable Core.
TEST(ForwarderTest, ReportsDropsDuringALongBackoff) {
    const auto server = factory(
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drop_report_interval = 10 * x::telem::MILLISECOND,
         .drain_timeout = SHORT_DRAIN,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR}}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    const auto last = [&] {
        if (warnings->empty()) return std::pair<std::string, std::string>{};
        return warnings->at(warnings->size() - 1);
    };
    ASSERT_EVENTUALLY_EQ(
        last().second,
        "Dropped 3 frames because the Driver's queue for the Core was full."
    );
    ASSERT_EQ(server->writer_opens.load(), 1);
    ASSERT_NIL(forwarder.close());
    EXPECT_EQ(
        warnings->at(warnings->size() - 1).second,
        "Dropped 3 frames because the Driver's queue for the Core was full. Dropped 2 frames "
        "because the task stopped before delivery to the Core."
    );
}

/// @brief it should send a lone frame at once, without waiting for others to go with
/// it.
TEST(ForwarderTest, SendsALoneFrameAtOnce) {
    const auto server = factory();
    Forwarder forwarder(server, {.channels = {1}});
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should make writes wait for a Core that takes frames more slowly than the
/// task writes them, so the queue holds only a few milliseconds of frames.
TEST(ForwarderTest, PacesWritesToACoreSlowerThanTheTask) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(1));
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .warn = record(warnings),
         .stall_floor = NO_STALL}
    );
    ASSERT_NIL(forwarder.opened());
    size_t frames = 0;
    size_t most_queued = 0;
    while (server->written < 300) {
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(frames))));
        frames++;
        // The first frames can take the Core longer than the frames after them.
        if (server->written >= 100)
            most_queued = std::max(most_queued, frames - server->written.load());
    }
    EXPECT_LT(most_queued, 20);
    bool lagged = false;
    for (size_t i = 0; i < warnings->size(); i++)
        lagged = lagged || warnings->at(i).first == "Falling behind the Core";
    EXPECT_TRUE(lagged);
    // The warning clears once the queue empties.
    ASSERT_EVENTUALLY_EQ(warnings->at(warnings->size() - 1).first, "");
    ASSERT_NIL(forwarder.close());
}

/// @brief it should send each frame to the Core at once, and end the wait of the next
/// write as soon as the Core takes that frame, not at the stall bound.
TEST(ForwarderTest, EndsTheWaitOfAPacedWriteOnceTheCoreTakesTheFrameBefore) {
    const auto server = std::make_shared<GatedFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN, .stall_floor = 3600 * x::telem::SECOND}
    );
    x::defer::defer release([&server] { server->allow(1000); });
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_EVENTUALLY_EQ(server->started.load(), 1);
    for (size_t i = 1; i < 10; i++) {
        auto paced = std::async(std::launch::async, [&] {
            return forwarder.write(frame(static_cast<float>(i)));
        });
        ASSERT_EQ(paced.wait_for(BLOCKED), std::future_status::timeout);
        server->allow(1);
        ASSERT_EQ(paced.wait_for(std::chrono::seconds(5)), std::future_status::ready);
        ASSERT_NIL(paced.get());
        ASSERT_EVENTUALLY_EQ(server->started.load(), i + 1);
    }
    server->allow(1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->written, 10);
}

/// @brief it should not make a write wait for the frames that queued during an outage
/// to reach the Core once it returns.
TEST(ForwarderTest, DoesNotPaceWritesOnTheBacklogOfAnOutage) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(1));
    server->reachable = false;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    constexpr size_t backlog = 2000;
    for (size_t i = 0; i < backlog; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->reachable = true;
    ASSERT_EVENTUALLY_TRUE(server->written > 10);
    for (int i = 0; i < 10; i++)
        ASSERT_NIL(forwarder.write(frame(0)));
    EXPECT_LT(server->written.load(), backlog / 2);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should make writes wait again for a Core slower than the task once the
/// backlog of an outage and the frames that queued behind it reach the Core.
TEST(ForwarderTest, PacesWritesAgainOnceTheBacklogOfAnOutageDrains) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(1));
    server->reachable = false;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(200 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .stall_floor = NO_STALL}
    );
    for (int i = 0; i < 50; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    server->reachable = true;
    ASSERT_EVENTUALLY_TRUE(server->written > 0);
    size_t frames = 50;
    size_t most_queued = 0;
    while (server->written < 600) {
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(frames))));
        frames++;
        // The backlog and the at most 200 frames that queue behind it reach the Core
        // before frame 400.
        if (server->written >= 400)
            most_queued = std::max(most_queued, frames - server->written.load());
    }
    EXPECT_LT(most_queued, 20);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should stop a write that waits behind frames that queued while the Core
/// stalled after about the stall bound, even while the Core takes frames again.
TEST(ForwarderTest, BoundsTheWaitOfAWriteBehindAStall) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(0));
    Forwarder forwarder(server, {.channels = {1}}, {.drain_timeout = SHORT_DRAIN});
    ASSERT_NIL(forwarder.opened());
    while (server->written < 200)
        ASSERT_NIL(forwarder.write(frame(0)));
    server->delay = std::chrono::milliseconds(30);
    for (int i = 0; i < 500; i++)
        ASSERT_NIL(forwarder.write(frame(0)));
    server->delay = std::chrono::microseconds(1500);
    ASSERT_EVENTUALLY_TRUE(server->written > 205);
    size_t most_taken = 0;
    for (int i = 0; i < 20; i++) {
        const size_t before = server->written;
        ASSERT_NIL(forwarder.write(frame(0)));
        most_taken = std::max(most_taken, server->written - before);
    }
    // The stall bound is a few frames of the Core's cost, however long the sleep of a
    // frame takes. Without it, a write would wait for the hundreds of frames ahead.
    EXPECT_LT(most_taken, 50);
    server->delay = std::chrono::milliseconds(0);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should learn the cost of a Core that becomes slower than the stall bound
/// and stays slow, so writes keep waiting for it.
TEST(ForwarderTest, PacesWritesToACoreThatStaysSlowerThanTheStallBound) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(0));
    // The Core moves the clock, so a slow scheduler does not look like a stall.
    const auto clock = std::make_shared<TestClock>();
    server->clock = clock;
    // A cost far under the stall floor keeps the bound at the floor, so the slower
    // Core below takes longer than the bound until the forwarder learns its cost.
    server->delay = std::chrono::microseconds(100);
    // The budget bounds the frames that queue while the Core looks stalled.
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(40 * FRAME_SIZE),
         .drain_timeout = SHORT_DRAIN,
         .clock = [clock] { return clock->now(); }}
    );
    ASSERT_NIL(forwarder.opened());
    size_t frames = 0;
    while (server->written < 200) {
        ASSERT_NIL(forwarder.write(frame(0)));
        frames++;
    }
    server->delay = std::chrono::milliseconds(3);
    const size_t slow_from = server->written;
    size_t most_queued = 0;
    while (server->written < slow_from + 200) {
        ASSERT_NIL(forwarder.write(frame(0)));
        frames++;
        if (server->written >= slow_from + 100)
            most_queued = std::max(most_queued, frames - server->written.load());
    }
    // A Core that still looked stalled would keep the budget full.
    EXPECT_LT(most_queued, 10);
    server->delay = std::chrono::milliseconds(0);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should not learn the cost of the first frame a Core writer takes, which
/// can be much slower than the frames after it, so a later stall still ends a wait.
TEST(ForwarderTest, DoesNotLearnTheCostOfTheFirstFrame) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(100));
    Forwarder forwarder(server, {.channels = {1}}, {.drain_timeout = SHORT_DRAIN});
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_EVENTUALLY_EQ(server->written.load(), 1);
    server->delay = std::chrono::milliseconds(0);
    while (server->written < 100)
        ASSERT_NIL(forwarder.write(frame(0)));
    server->delay = std::chrono::milliseconds(60);
    const size_t before = server->written;
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(0)));
    // A stall bound learned from the first frame would hold each write until the Core
    // took the slow frame ahead of it.
    EXPECT_LE(server->written - before, 1);
    server->delay = std::chrono::milliseconds(0);
    ASSERT_NIL(forwarder.close());
}

/// @brief opens Core writers that take each of the first frames slowly, and then stop
/// taking frames until the test loses the Core.
class SlowThenStuckFactory final : public ::driver::pipeline::WriterFactory {
    class Writer final : public ::driver::pipeline::Writer {
        SlowThenStuckFactory &factory;

    public:
        explicit Writer(SlowThenStuckFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            if (this->factory.written < this->factory.slow) {
                std::this_thread::sleep_for(std::chrono::milliseconds(1));
                this->factory.written++;
                return x::errors::NIL;
            }
            std::unique_lock lock(this->factory.mu);
            this->factory.stuck = true;
            this->factory.cv.wait(lock, [this] { return this->factory.lost; });
            return freighter::UNREACHABLE;
        }

        x::errors::Error close() override { return x::errors::NIL; }

        void cancel() override { this->factory.lose(); }
    };

public:
    const size_t slow;
    std::mutex mu;
    std::condition_variable cv;
    std::atomic<size_t> written = 0;
    std::atomic<bool> stuck = false;
    bool lost = false;

    explicit SlowThenStuckFactory(const size_t slow): slow(slow) {}

    void lose() {
        {
            std::lock_guard lock(this->mu);
            this->lost = true;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        std::lock_guard lock(this->mu);
        if (this->lost) return {nullptr, freighter::UNREACHABLE};
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @brief it should cost a write no wait while the Core takes no frames.
TEST(ForwarderTest, DoesNotWaitOnAStalledCore) {
    const auto server = std::make_shared<SlowThenStuckFactory>(100);
    Forwarder forwarder(server, {.channels = {1}}, {.drain_timeout = SHORT_DRAIN});
    x::defer::defer release([&server] { server->lose(); });
    ASSERT_NIL(forwarder.opened());
    while (!server->stuck)
        ASSERT_NIL(forwarder.write(frame(0)));
    // Lets the stall bound pass once, so the writes below see a stalled Core.
    ASSERT_NIL(forwarder.write(frame(0)));
    const auto start = std::chrono::steady_clock::now();
    for (int i = 0; i < 2000; i++)
        ASSERT_NIL(forwarder.write(frame(0)));
    // A write that polls for the Core first would take 50 us each.
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(40));
}

/// @brief it should stop making writes wait once a slow Core stops taking frames, so
/// the queue absorbs the writes of the task.
TEST(ForwarderTest, StopsPacingWritesOnceTheCoreStalls) {
    const auto server = std::make_shared<SlowThenStuckFactory>(300);
    Forwarder forwarder(server, {.channels = {1}}, {.drain_timeout = SHORT_DRAIN});
    x::defer::defer release([&server] { server->lose(); });
    ASSERT_NIL(forwarder.opened());
    auto task = std::async(std::launch::async, [&] {
        while (!server->stuck)
            if (auto err = forwarder.write(frame(0))) return err;
        for (int i = 0; i < 10000; i++)
            if (auto err = forwarder.write(frame(0))) return err;
        return x::errors::NIL;
    });
    ASSERT_EQ(task.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_NIL(task.get());
}

/// @brief it should stop at once when it closes during a backoff, and drop its queue
/// without another Core open.
TEST(ForwarderTest, DropsItsQueueWhenItStopsDuringABackoff) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR}}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    const auto start = std::chrono::steady_clock::now();
    ASSERT_NIL(forwarder.close());
    ASSERT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(1));
    ASSERT_EQ(server->writer_opens.load(), 1);
    ASSERT_EQ(server->writes->size(), 0);
    ASSERT_EQ(forwarder.dropped().stopped, 3);
}

/// @brief it should stop at once when it closes during an outage with nothing queued.
TEST(ForwarderTest, StopsAtOnceDuringAnOutageWithAnEmptyQueue) {
    const auto server = factory(
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR}}
    );
    ASSERT_NIL(forwarder.opened());
    const auto start = std::chrono::steady_clock::now();
    ASSERT_NIL(forwarder.close());
    ASSERT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(1));
    ASSERT_EQ(server->writer_opens.load(), 1);
}

/// @brief opens Core writers whose writes block until the writer is cancelled.
class StuckFactory final : public ::driver::pipeline::WriterFactory {
    class Writer final : public ::driver::pipeline::Writer {
        StuckFactory &factory;

    public:
        explicit Writer(StuckFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            std::unique_lock lock(this->factory.mu);
            this->factory.cv.wait(lock, [this] { return this->factory.cancelled; });
            return freighter::STREAM_CLOSED;
        }

        x::errors::Error close() override { return x::errors::NIL; }

        void cancel() override {
            {
                std::lock_guard lock(this->factory.mu);
                this->factory.cancelled = true;
            }
            this->factory.cv.notify_all();
        }
    };

public:
    std::mutex mu;
    std::condition_variable cv;
    bool cancelled = false;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @brief it should cancel a Core write that blocks past the drain timeout, and count
/// what is left as dropped by the stop.
TEST(ForwarderTest, CancelsABlockedWriteAtTheDrainTimeout) {
    const auto server = std::make_shared<StuckFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = 100 * x::telem::MILLISECOND}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.write(frame(1)));
    const auto start = std::chrono::steady_clock::now();
    ASSERT_NIL(forwarder.close());
    ASSERT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(2));
    ASSERT_TRUE(server->cancelled);
    ASSERT_EQ(forwarder.dropped().stopped, 2);
}

/// @brief opens Core writers that fail with an unreachable Core until the last open,
/// and keeps the canceler of each open.
class CancelerFactory final : public ::driver::pipeline::WriterFactory {
public:
    std::mutex mu;
    std::vector<std::shared_ptr<freighter::Canceler>> cancelers;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        std::lock_guard lock(this->mu);
        this->cancelers.push_back(canceler);
        if (this->cancelers.size() < 2) return {nullptr, freighter::UNREACHABLE};
        return {
            std::make_unique<::driver::pipeline::testutil::Writer>(
                std::make_shared<x::sync::List<x::telem::Frame>>()
            ),
            x::errors::NIL,
        };
    }

    size_t opens() {
        std::lock_guard lock(this->mu);
        return this->cancelers.size();
    }
};

/// @brief it should give its open canceler to the first Core open only.
TEST(ForwarderTest, CancelsOnlyTheFirstOpen) {
    const auto server = std::make_shared<CancelerFactory>();
    const auto canceler = std::make_shared<freighter::Canceler>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN,
         .breaker = {.base_interval = x::telem::MILLISECOND}},
        canceler
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_EVENTUALLY_EQ(server->opens(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->cancelers[0], canceler);
    ASSERT_NE(server->cancelers[1], canceler);
}

namespace {
/// @brief opens Core writers only once their canceler is cancelled, as a Core that
/// never answers does.
class SilentFactory final : public ::driver::pipeline::WriterFactory {
public:
    std::atomic<size_t> opens = 0;

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        this->opens++;
        std::promise<void> cancelled;
        auto done = cancelled.get_future();
        auto hold = canceler->hold([&cancelled] { cancelled.set_value(); });
        if (hold) done.wait();
        return {nullptr, x::errors::CANCELLED};
    }
};
}

/// @brief it should cancel a Core open that does not answer once its drain timeout
/// passes, so a stop never waits on it longer.
TEST(ForwarderTest, CancelsAnOpenAtTheDrainDeadline) {
    const auto server = std::make_shared<SilentFactory>();
    Forwarder forwarder(server, {.channels = {1}}, {.drain_timeout = SHORT_DRAIN});
    ASSERT_EVENTUALLY_EQ(server->opens.load(), 1);
    ASSERT_NIL(forwarder.write(frame(1)));
    auto closed = std::async(std::launch::async, [&] { return forwarder.close(); });
    ASSERT_EQ(closed.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_NIL(closed.get());
    ASSERT_EQ(forwarder.dropped().stopped, 1);
}

/// @brief it should name the budget in the unit that fits it.
TEST(ForwarderTest, FormatsSizes) {
    EXPECT_EQ(format_size(512), "512 B");
    EXPECT_EQ(format_size(2048), "2 KB");
    EXPECT_EQ(format_size(size_t{256} * 1024 * 1024), "256 MB");
    EXPECT_EQ(format_size(size_t{3} * 1024 * 1024 * 1024), "3 GB");
}

/// @brief it should end a long backoff from an unreachable Core at once on retry.
TEST(ForwarderTest, RetryEndsTheBackoff) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR}}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_EQ(server->writer_opens.load(), 1);
    forwarder.retry();
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 1);
    ASSERT_EQ(server->writer_opens.load(), 2);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should report the open of a Core writer only once the writer sends the
/// authority changes queued before the open, since it opens without them.
TEST(ForwarderTest, ReportsTheOpenOnceQueuedAuthoritiesAreSent) {
    const auto server = factory();
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    std::atomic<size_t> sent_at_open = 1000;
    Forwarder forwarder(server, {.channels = {1}}, {.on_open = [&] {
                            sent_at_open = server->authority_changes->size();
                        }});
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_NIL(forwarder.write(frame(1)));
    gate.set_value();
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 2);
    ASSERT_EQ(sent_at_open.load(), 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should back off after the next loss of the Core when a retry came while
/// its writer was open.
TEST(ForwarderTest, RetryWhileOpenKeepsTheNextBackoff) {
    const auto server = factory();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN, .breaker = {.base_interval = x::telem::HOUR}}
    );
    ASSERT_NIL(forwarder.opened());
    forwarder.retry();
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 1);
    server->end_stream(freighter::UNREACHABLE);
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    ASSERT_EQ(server->writer_opens.load(), 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should call on_close when a Core writer fails to open, so the writers
/// after it can reopen.
TEST(ForwarderTest, ReportsAFailedOpenAsAClose) {
    const auto server = factory({freighter::UNREACHABLE});
    std::atomic<size_t> opens = 0;
    std::atomic<size_t> closes = 0;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {
            .drain_timeout = SHORT_DRAIN,
            .on_open = [&opens] { opens++; },
            .on_close = [&closes] { closes++; },
            .breaker = {.base_interval = x::telem::MILLISECOND},
        }
    );
    ASSERT_EVENTUALLY_EQ(opens.load(), 1);
    ASSERT_EQ(closes.load(), 1);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(closes.load(), 2);
}

/// @brief it should report that it will not reopen once a Core error stopped it.
TEST(ForwarderTest, RetryReportsAStoppedForwarder) {
    const auto server = factory({x::errors::VALIDATION});
    Forwarder forwarder(server, {.channels = {1}});
    ASSERT_OCCURRED_AS(forwarder.opened(), x::errors::VALIDATION);
    ASSERT_FALSE(forwarder.retry());
    ASSERT_OCCURRED_AS(forwarder.close(), x::errors::VALIDATION);
}

class ForwarderSpoolTest : public ::testing::Test {
protected:
    std::filesystem::path dir;
    std::shared_ptr<spool::Spool> spool;

    void SetUp() override {
        this->dir = std::filesystem::temp_directory_path() /
                    ("forwarder_test_" + x::uuid::create().to_string());
        this->spool = ASSERT_NIL_P(spool::Spool::open({.dir = this->dir}));
    }

    void TearDown() override {
        this->spool = nullptr;
        std::filesystem::remove_all(this->dir);
    }

    [[nodiscard]] OpenSegment open_segment() const {
        return [spool = this->spool] {
            return spool->open_writer({
                .cluster = x::uuid::create(),
                .channels = {1},
                .indexes = {0},
                .data_types = {x::telem::FLOAT32_T},
            });
        };
    }

    /// @returns the values of the frames in the closed segments, oldest first.
    [[nodiscard]] std::vector<float> spooled() const {
        std::vector<float> values;
        for (const auto key: this->spool->segments()) {
            const auto [reader, err] = this->spool->open_reader(key);
            EXPECT_NIL(err);
            if (err) return values;
            while (true) {
                auto [fr, read_err] = reader->read();
                EXPECT_NIL(read_err);
                if (read_err || !fr.has_value()) break;
                values.push_back(fr.value().at<float>(1, 0));
            }
        }
        return values;
    }
};

/// @brief it should store its queue in the spool when it stops during a backoff.
TEST_F(ForwarderSpoolTest, SpoolsItsQueueWhenItStopsDuringABackoff) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment()}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_EQ(server->writes->size(), 0);
}

/// @brief it should keep its queue for the Core while the spool cannot start a
/// segment, as before the Driver gets the channels of the task.
TEST_F(ForwarderSpoolTest, KeepsItsQueueWhileTheSpoolCannotStartASegment) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR}, .open_segment = [] {
             return std::pair<std::unique_ptr<spool::Writer>, x::errors::Error>{
                 nullptr,
                 x::errors::Error(SPOOL_UNREADY, "no channels yet")
             };
         }}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should show on the task status that a spool segment failed to sync, as
/// spooled frames can then be lost.
TEST_F(ForwarderSpoolTest, ShowsAFailedSpoolSync) {
    const auto failing_dir = this->dir / "failing";
    const std::shared_ptr<spool::Spool> failing = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = failing_dir,
            .on_sync = [](const x::errors::Error &) {
                return x::errors::Error("test.disk", "disk failed");
            },
        })
    );
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        factory({freighter::UNREACHABLE}),
        {.channels = {1}},
        {.warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .open_segment = [failing] {
             return failing->open_writer({
                 .cluster = x::uuid::create(),
                 .channels = {1},
                 .indexes = {0},
                 .data_types = {x::telem::FLOAT32_T},
             });
         }}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.close());
    const auto shown = warnings->snapshot();
    ASSERT_FALSE(shown.empty());
    EXPECT_EQ(shown.back().first, "Failed to store spooled frames");
    EXPECT_NE(shown.back().second.find("disk failed"), std::string::npos);
}

/// @brief it should count a frame that the spool kept but failed to sync as spooled,
/// and show the failed sync on the task status, also after an earlier refusal.
TEST_F(ForwarderSpoolTest, ShowsASyncThatFailsInAWrite) {
    // Below 0 fails every sync. From 0 on, it counts the syncs and fails from the
    // fourth: the start of a segment, then the syncs of its first three frames.
    auto syncs = std::make_shared<std::atomic<int>>(-1);
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir,
            .sync_bytes = 1,
            .on_sync = [syncs](const x::errors::Error &err) {
                if (syncs->load() < 0 || (*syncs)++ >= 3)
                    return x::errors::Error("test.disk", "disk failed");
                return err;
            },
        })
    );
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)),
        {.channels = {1}},
        {.warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment()}
    );
    ASSERT_NIL(forwarder.opened());
    // The spool cannot start a segment, so the first frame stays in the queue.
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_EVENTUALLY_GE(this->spool->refused(), 1);
    *syncs = 0;
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_EVENTUALLY_GE(syncs->load(), 4);
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto shown = warnings->snapshot();
        return !shown.empty() && shown.back().first == "Failed to store spooled frames";
    }());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    *syncs = 0;
    static_cast<void>(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1, 2}));
}

/// @brief it should clear a failed spool sync from the task status once
/// drop_report_interval passes, so the status does not keep it for good.
TEST_F(ForwarderSpoolTest, ClearsAFailedSpoolSyncAfterTheReportInterval) {
    // Each record syncs, so the sync of the header passes and the sync of the frame
    // fails, whatever the time between them.
    auto syncs = std::make_shared<std::atomic<int>>(0);
    const std::shared_ptr<spool::Spool> failing = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir / "failing",
            .sync_interval = x::telem::HOUR,
            .sync_bytes = 1,
            .on_sync = [syncs](const x::errors::Error &err) {
                if ((*syncs)++ == 0) return err;
                return x::errors::Error("test.disk", "disk failed");
            },
        })
    );
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)),
        {.channels = {1}},
        {.drop_report_interval = 50 * x::telem::MILLISECOND,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .open_segment = [failing] {
             return failing->open_writer({
                 .cluster = x::uuid::create(),
                 .channels = {1},
                 .indexes = {0},
                 .data_types = {x::telem::FLOAT32_T},
             });
         }}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto shown = warnings->snapshot();
        return std::ranges::any_of(shown, [](const auto &w) {
            return w.first == "Failed to store spooled frames";
        });
    }());
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto shown = warnings->snapshot();
        return !shown.empty() && shown.back().first != "Failed to store spooled frames";
    }());
    static_cast<void>(forwarder.close());
}

/// @brief it should clear a failed spool sync from the task status once the segment
/// of a later outage syncs and closes.
TEST_F(ForwarderSpoolTest, ClearsAFailedSpoolSyncOnceALaterSegmentSyncs) {
    auto syncs = std::make_shared<std::atomic<int>>(0);
    const std::shared_ptr<spool::Spool> failing = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir / "failing",
            .on_sync = [syncs](const x::errors::Error &err) {
                if ((*syncs)++ == 0)
                    return x::errors::Error("test.disk", "disk failed");
                return err;
            },
        })
    );
    const auto server = factory({freighter::UNREACHABLE});
    // A failed open takes the first entry of each queue too.
    server->return_false_ok_on = {-1, 1};
    server->close_errors = {x::errors::NIL, freighter::UNREACHABLE};
    const auto warnings = std::make_shared<Warnings>();
    auto stored = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .open_segment =
             [failing] {
                 return failing->open_writer({
                     .cluster = x::uuid::create(),
                     .channels = {1},
                     .indexes = {0},
                     .data_types = {x::telem::FLOAT32_T},
                 });
             },
         .filter =
             [stored](const x::telem::Frame &fr) {
                 (*stored)++;
                 return fr.shallow_copy();
             }}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_EVENTUALLY_EQ(stored->load(), 1);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_EVENTUALLY_EQ(server->writer_opens.load(), 2);
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto shown = warnings->snapshot();
        return !shown.empty() && shown.back().first == "Failed to store spooled frames";
    }());
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_EVENTUALLY_EQ(server->ops->size(), 2);
    ASSERT_NIL(forwarder.write(frame(3)));
    ASSERT_EVENTUALLY_GE(stored->load(), 2);
    ASSERT_TRUE(forwarder.retry());
    ASSERT_EVENTUALLY_EQ(server->writer_opens.load(), 3);
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto shown = warnings->snapshot();
        return !shown.empty() && shown.back().first.empty();
    }());
    ASSERT_NIL(forwarder.close());
}

/// @brief it should store its queue in the spool when it stops while a Core open
/// blocks past the drain timeout.
TEST_F(ForwarderSpoolTest, SpoolsItsQueueWhenItCancelsAStuckOpen) {
    const auto server = std::make_shared<StuckOpenFactory>();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = SHORT_DRAIN, .open_segment = this->open_segment()}
    );
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->cancelled.load(), 1);
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should spool each write of a backoff at once.
TEST_F(ForwarderSpoolTest, SpoolsEachWriteOfABackoffAtOnce) {
    const auto server = factory({freighter::UNREACHABLE});
    std::atomic<size_t> stored = 0;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drop_report_interval = x::telem::HOUR,
         .breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment(),
         .filter = [&stored](const x::telem::Frame &fr) {
             stored++;
             return fr.shallow_copy();
         }}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_EVENTUALLY_EQ(stored.load(), 1);
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_EQ(stored.load(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1}));
}

/// @brief it should spool the frames of an outage, and close their segment before the
/// next live writer takes newer frames.
TEST_F(ForwarderSpoolTest, SpoolsAnOutageBeforeTheNextLiveWriter) {
    const auto server = factory({freighter::UNREACHABLE});
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .open_segment = this->open_segment()}
    );
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    gate.set_value();
    ASSERT_EVENTUALLY_EQ(this->spool->segments().size(), 1);
    ASSERT_EVENTUALLY_EQ(server->writer_opens.load(), 2);
    for (int i = 3; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 2);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 1, 2}));
    ASSERT_EQ(server->writes->at(0).at<float>(1, 0), 3);
    ASSERT_EQ(server->writes->at(1).at<float>(1, 0), 4);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep its queue for the Core while the spool is full.
TEST_F(ForwarderSpoolTest, KeepsItsQueueWhileTheSpoolIsFull) {
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir,
            .min_free = 0,
            .available = [](const std::filesystem::path &) {
                return std::pair<std::uint64_t, x::errors::Error>{0, x::errors::NIL};
            },
        })
    );
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment()}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writes->at(0).at<float>(1, 0), 0);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should keep its queue for the Core while the disk of the spool fails.
TEST_F(ForwarderSpoolTest, KeepsItsQueueWhileTheSpoolDiskFails) {
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir,
            .available = [](const std::filesystem::path &) {
                return std::pair<std::uint64_t, x::errors::Error>{
                    0,
                    x::errors::Error(spool::BASE_ERROR, "no disk")
                };
            },
        })
    );
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment()}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_TRUE(forwarder.retry());
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(server->writes->at(0).at<float>(1, 0), 0);
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should show on the task status that the spool refuses frames, and why,
/// so the operator can free disk before the queue fills and drops them.
TEST_F(ForwarderSpoolTest, ShowsASpoolThatRefusesFrames) {
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        factory({freighter::UNREACHABLE}),
        {.channels = {1}},
        {.warn = record(warnings),
         .breaker = {.base_interval = x::telem::HOUR},
         .open_segment = [] {
             return std::pair<std::unique_ptr<spool::Writer>, x::errors::Error>{
                 nullptr,
                 spool::FULL,
             };
         }}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto shown = warnings->snapshot();
        return std::ranges::any_of(shown, [](const auto &w) {
            return w.first == "Failed to spool frames" &&
                   w.second.find("Free disk space") != std::string::npos;
        });
    }());
    static_cast<void>(forwarder.close());
}

/// @brief it should show the drop count with a spool refusal once the queue fills, so
/// the operator sees both the cause and the loss.
TEST_F(ForwarderSpoolTest, ShowsTheDropCountWithASpoolRefusal) {
    const auto warnings = std::make_shared<Warnings>();
    Forwarder forwarder(
        factory(std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)),
        {.channels = {1}},
        {.budget = std::make_shared<Budget>(2 * FRAME_SIZE),
         .drop_report_interval = x::telem::MILLISECOND,
         .warn = record(warnings),
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .open_segment = [] {
             return std::pair<std::unique_ptr<spool::Writer>, x::errors::Error>{
                 nullptr,
                 spool::FULL,
             };
         }}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 5; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_EQ(forwarder.dropped().full, 3);
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto shown = warnings->snapshot();
        return !shown.empty() && shown.back().first == "Failed to spool frames" &&
               shown.back().second.find("Free disk space") != std::string::npos &&
               shown.back().second.find("Dropped 3 frames") != std::string::npos;
    }());
    static_cast<void>(forwarder.close());
}

/// @brief it should count a frame that the spool refuses once, when the frame leaves
/// the queue.
TEST_F(ForwarderSpoolTest, CountsARefusedFrameOnceWhenItLeavesTheQueue) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR}, .open_segment = [] {
             return std::pair<std::unique_ptr<spool::Writer>, x::errors::Error>{
                 nullptr,
                 spool::FULL,
             };
         }}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().stopped, 3);
    ASSERT_EQ(forwarder.dropped().total(), 3);
}

/// @brief it should spool only the frames that its filter keeps.
TEST_F(ForwarderSpoolTest, SpoolsOnlyWhatItsFilterKeeps) {
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment(),
         .filter = [](const x::telem::Frame &fr) {
             if (fr.at<float>(1, 0) == 1) return x::telem::Frame();
             return fr.shallow_copy();
         }}
    );
    ASSERT_NIL(forwarder.opened());
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 2}));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should spool the frames queued before an authority change with the
/// filter from before the change.
TEST_F(ForwarderSpoolTest, SpoolsFramesBeforeAChangeWithTheFilterBeforeIt) {
    const auto server = factory({freighter::UNREACHABLE});
    auto handed_off = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment(),
         .filter = [handed_off](const x::telem::Frame &fr) {
             if (handed_off->load()) return x::telem::Frame();
             return fr.shallow_copy();
         }}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority(
        {.keys = {1}, .authorities = {0}},
        [](const x::telem::Frame &fr) { return fr.shallow_copy(); }
    ));
    *handed_off = true;
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), std::vector<float>{0});
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should spool a batch that it took before an authority change with the
/// filter from before the change, also when the change comes while it spools.
TEST_F(ForwarderSpoolTest, SpoolsATakenBatchWithTheFilterBeforeALaterChange) {
    const auto server = factory({freighter::UNREACHABLE});
    auto handed_off = std::make_shared<std::atomic<bool>>(false);
    auto entered = std::make_shared<std::promise<void>>();
    auto release = std::make_shared<std::promise<void>>();
    auto released = release->get_future().share();
    auto calls = std::make_shared<std::atomic<int>>(0);
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment(),
         .filter = [=](const x::telem::Frame &fr) {
             if ((*calls)++ == 0) {
                 entered->set_value();
                 released.wait();
             }
             if (handed_off->load()) return x::telem::Frame();
             return fr.shallow_copy();
         }}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    entered->get_future().wait();
    ASSERT_NIL(forwarder.set_authority(
        {.keys = {1}, .authorities = {0}},
        [](const x::telem::Frame &fr) { return fr.shallow_copy(); }
    ));
    *handed_off = true;
    release->set_value();
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), std::vector<float>{0});
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should start a new segment after the spool refuses a frame, so it spools
/// the frames after it.
TEST_F(ForwarderSpoolTest, StartsANewSegmentAfterARefusedFrame) {
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        spool::Spool::open({.dir = this->dir, .max_payload = 64})
    );
    const auto server = factory({freighter::UNREACHABLE});
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::HOUR},
         .open_segment = this->open_segment()}
    );
    ASSERT_NIL(forwarder.opened());
    ASSERT_NIL(forwarder.write(frame(0)));
    x::telem::Frame large;
    large.emplace(1, x::telem::Series(std::vector<float>(100, 1)));
    ASSERT_NIL(forwarder.write(large));
    ASSERT_NIL(forwarder.write(frame(2)));
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0, 2}));
    ASSERT_EQ(this->spool->segments().size(), 2);
    ASSERT_EQ(forwarder.dropped().unspooled, 1);
}

/// @brief it should keep its queue for the Core while another writer holds its
/// control subject.
TEST_F(ForwarderSpoolTest, KeepsItsQueueWhileTheSubjectIsTaken) {
    const auto server = factory({x::errors::SUBJECT_TAKEN});
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = x::telem::MILLISECOND},
         .open_segment = this->open_segment()}
    );
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    gate.set_value();
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 3);
    ASSERT_NIL(forwarder.close());
    ASSERT_TRUE(this->spool->segments().empty());
    ASSERT_EQ(forwarder.dropped().total(), 0);
}

/// @brief it should open the next writer with an authority change that it took from
/// the queue during a spooled backoff, and report that open.
TEST_F(ForwarderSpoolTest, OpensWithTheAuthoritiesOfASpooledBackoff) {
    const auto server = factory({freighter::UNREACHABLE});
    std::promise<void> gate;
    server->open_gate = gate.get_future().share();
    std::atomic<size_t> opens = 0;
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.on_open = [&] { opens++; },
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .open_segment = this->open_segment()}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_NIL(forwarder.set_authority({.keys = {1}, .authorities = {100}}));
    gate.set_value();
    ASSERT_EVENTUALLY_EQ(opens.load(), 1);
    ASSERT_EQ(server->writer_opens.load(), 2);
    ASSERT_EQ(server->config.authorities, (std::vector<x::control::Authority>{100}));
    ASSERT_TRUE(server->authority_changes->empty());
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(this->spooled(), (std::vector<float>{0}));
}

/// @brief it should sync its segment before each reopen, also when no sync is due.
TEST_F(ForwarderSpoolTest, SyncsItsSegmentBeforeEachReopen) {
    const auto syncs = std::make_shared<std::atomic<size_t>>(0);
    this->spool = nullptr;
    this->spool = ASSERT_NIL_P(
        spool::Spool::open({
            .dir = this->dir,
            .sync_interval = x::telem::HOUR,
            .on_sync = [syncs](const x::errors::Error &err) {
                ++*syncs;
                return err;
            },
        })
    );
    const auto server = factory(
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.breaker = {.base_interval = 20 * x::telem::MILLISECOND},
         .open_segment = this->open_segment()}
    );
    ASSERT_NIL(forwarder.write(frame(0)));
    ASSERT_EVENTUALLY_GE(syncs->load(), 1);
    const auto before = syncs->load();
    ASSERT_NIL(forwarder.write(frame(1)));
    ASSERT_EVENTUALLY_GE(syncs->load(), before + 1);
    ASSERT_NIL(forwarder.close());
}

/// @brief it should spool what is left of its queue once the drain timeout passes
/// while the Core is reachable.
TEST_F(ForwarderSpoolTest, SpoolsWhatIsLeftAtTheDrainTimeout) {
    const auto server = std::make_shared<SlowFactory>(std::chrono::milliseconds(20));
    Forwarder forwarder(
        server,
        {.channels = {1}},
        {.drain_timeout = 100 * x::telem::MILLISECOND,
         .open_segment = this->open_segment()}
    );
    // Paced writes would wait for the slow Core until the stall bound, which a busy
    // scheduler may not reach, so the queue could be empty at the close.
    forwarder.interrupt();
    constexpr size_t frames = 100;
    for (size_t i = 0; i < frames; i++)
        ASSERT_NIL(forwarder.write(frame(static_cast<float>(i))));
    ASSERT_NIL(forwarder.close());
    const auto spooled = this->spooled();
    ASSERT_FALSE(spooled.empty());
    ASSERT_EQ(server->written.load() + spooled.size(), frames);
    ASSERT_EQ(spooled.back(), static_cast<float>(frames - 1));
    ASSERT_EQ(forwarder.dropped().total(), 0);
}
}
