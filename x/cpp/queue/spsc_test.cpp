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
#include <functional>
#include <random>
#include <thread>

#include "gtest/gtest.h"

#include "x/cpp/notify/notify.h"
#include "x/cpp/queue/spsc.h"

namespace x::queue {
namespace {
/// @brief counts the signals and waits on a real notifier.
class CountingNotifier final : public notify::Notifier {
    std::unique_ptr<notify::Notifier> inner = notify::create();

public:
    std::atomic<int> signals{0};
    std::atomic<int> waits{0};

    void signal() override {
        this->signals.fetch_add(1, std::memory_order_relaxed);
        this->inner->signal();
    }

    bool wait(const telem::TimeSpan timeout) override {
        this->waits.fetch_add(1, std::memory_order_relaxed);
        return this->inner->wait(timeout);
    }

    bool poll() override { return this->inner->poll(); }

    [[nodiscard]] int fd() const override { return this->inner->fd(); }

    [[nodiscard]] void *native_handle() const override {
        return this->inner->native_handle();
    }
};

constexpr int STRESS_ITEMS = 100000;
constexpr auto STRESS_DEADLINE = std::chrono::seconds(60);

/// @brief pushes STRESS_ITEMS in random bursts with random pauses, so that the
/// consumer drains the queue, blocks, and wakes many times. pop_one blocks until it
/// pops a value and returns false if the queue closes first. Returns the number of
/// times the consumer blocked.
int stress(
    SPSC<int> &queue,
    const CountingNotifier &notifier,
    const std::function<bool(int &)> &pop_one
) {
    const auto seed = std::random_device{}();
    std::atomic<bool> done{false};
    std::thread producer([&] {
        std::mt19937 rng(seed);
        int i = 0;
        while (i < STRESS_ITEMS) {
            const int burst = static_cast<int>(rng() % 64) + 1;
            for (int b = 0; b < burst && i < STRESS_ITEMS; b++, i++)
                while (!queue.push(i)) {
                    if (done.load()) return;
                    std::this_thread::yield();
                }
            if (rng() % 4 == 0)
                std::this_thread::sleep_for(std::chrono::microseconds(rng() % 100));
            else
                std::this_thread::yield();
        }
    });
    int received = 0;
    std::thread consumer([&] {
        for (; received < STRESS_ITEMS; received++) {
            int value = -1;
            if (!pop_one(value)) break;
            if (value != received) {
                ADD_FAILURE() << "popped " << value << ", want " << received
                              << " (seed " << seed << ")";
                break;
            }
        }
        done.store(true);
    });
    const auto deadline = std::chrono::steady_clock::now() + STRESS_DEADLINE;
    while (!done.load() && std::chrono::steady_clock::now() < deadline)
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    // A stuck consumer never wakes on its own, so close the queue to release it.
    if (!done.load()) queue.close();
    consumer.join();
    producer.join();
    EXPECT_EQ(received, STRESS_ITEMS) << "consumer stopped early (seed " << seed << ")";
    EXPECT_TRUE(queue.empty());
    return notifier.waits.load();
}

std::unique_ptr<CountingNotifier> counting_notifier(CountingNotifier *&out) {
    auto notifier = std::make_unique<CountingNotifier>();
    out = notifier.get();
    return notifier;
}
}

/// @brief it should push and pop a single element.
TEST(SPSCQueueTest, BasicPushPop) {
    SPSC<int> queue;
    EXPECT_TRUE(queue.push(42));
    int value = 0;
    EXPECT_TRUE(queue.pop(value));
    EXPECT_EQ(value, 42);
}

/// @brief it should report empty correctly.
TEST(SPSCQueueTest, Empty) {
    SPSC<int> queue;
    EXPECT_TRUE(queue.empty());
    queue.push(1);
    EXPECT_FALSE(queue.empty());
    int value = 0;
    queue.pop(value);
    EXPECT_TRUE(queue.empty());
}

/// @brief it should return false on try_pop when empty.
TEST(SPSCQueueTest, TryPopEmpty) {
    SPSC<int> queue;
    int value = 0;
    EXPECT_FALSE(queue.try_pop(value));
    queue.push(42);
    EXPECT_TRUE(queue.try_pop(value));
    EXPECT_EQ(value, 42);
    EXPECT_FALSE(queue.try_pop(value));
}

/// @brief it should correctly move unique_ptr through the queue.
TEST(SPSCQueueTest, MoveSemantics) {
    SPSC<std::unique_ptr<int>> queue;
    auto ptr = std::make_unique<int>(42);
    EXPECT_TRUE(queue.push(std::move(ptr)));
    EXPECT_EQ(ptr, nullptr);
    std::unique_ptr<int> result;
    EXPECT_TRUE(queue.pop(result));
    EXPECT_NE(result, nullptr);
    EXPECT_EQ(*result, 42);
}

/// @brief it should reject pushes after close.
TEST(SPSCQueueTest, CloseQueue) {
    SPSC<int> queue;
    EXPECT_FALSE(queue.closed());
    EXPECT_TRUE(queue.push(1));
    queue.close();
    EXPECT_TRUE(queue.closed());
    EXPECT_FALSE(queue.push(2));
    int value = 0;
    EXPECT_TRUE(queue.pop(value));
    EXPECT_EQ(value, 1);
    EXPECT_FALSE(queue.pop(value));
}

/// @brief it should unblock waiting pop when closed.
TEST(SPSCQueueTest, CloseUnblocksWaitingPop) {
    SPSC<int> queue;

    std::thread consumer([&]() {
        int value = 0;
        EXPECT_FALSE(queue.pop(value));
    });

    std::this_thread::sleep_for(std::chrono::milliseconds(10));
    queue.close();
    consumer.join();
}

/// @brief it should handle multiple push/pop rounds.
TEST(SPSCQueueTest, MultipleRounds) {
    SPSC<int> queue;

    for (int round = 0; round < 10; round++) {
        for (int i = 0; i < 7; i++) {
            EXPECT_TRUE(queue.push(round * 100 + i));
        }
        for (int i = 0; i < 7; i++) {
            int value = 0;
            EXPECT_TRUE(queue.pop(value));
            EXPECT_EQ(value, round * 100 + i);
        }
        EXPECT_TRUE(queue.empty());
    }
}

/// @brief it should handle concurrent producer and consumer threads.
TEST(SPSCQueueTest, ProducerConsumerThreads) {
    SPSC<int> queue;
    constexpr int num_items = 10000;

    std::thread producer([&]() {
        for (int i = 0; i < num_items; i++) {
            while (!queue.push(i))
                std::this_thread::yield();
        }
    });

    std::thread consumer([&]() {
        for (int i = 0; i < num_items; i++) {
            int value = 0;
            EXPECT_TRUE(queue.pop(value));
            EXPECT_EQ(value, i);
        }
    });
    producer.join();
    consumer.join();
    EXPECT_TRUE(queue.empty());
}

/// @brief it should honor explicit capacity.
TEST(SPSCQueueTest, ExplicitCapacity) {
    SPSC<int> queue(16);
    EXPECT_GE(queue.capacity(), 16);
    size_t pushed = 0;
    while (queue.push(static_cast<int>(pushed)))
        pushed++;
    EXPECT_GE(pushed, 16);
    int value = 0;
    while (queue.try_pop(value)) {}
    EXPECT_TRUE(queue.empty());
}

/// @brief it should return false when queue is full.
TEST(SPSCQueueTest, FullQueueReturnsFalse) {
    SPSC<int> queue(4);
    size_t pushed = 0;
    while (queue.push(static_cast<int>(pushed)))
        pushed++;
    EXPECT_FALSE(queue.push(999));
    int value = 0;
    EXPECT_TRUE(queue.pop(value));
    EXPECT_TRUE(queue.push(999));
}

/// @brief it should expose the notifier for external integration.
TEST(SPSCQueueTest, NotifierAccess) {
    SPSC<int> queue;
    notify::Notifier &notif = queue.notifier();
    notif.signal();
    EXPECT_TRUE(notif.poll());
}

/// @brief it should track size correctly.
TEST(SPSCQueueTest, SizeTracking) {
    SPSC<int> queue(16);
    EXPECT_EQ(queue.size(), 0);
    queue.push(1);
    EXPECT_EQ(queue.size(), 1);
    queue.push(2);
    queue.push(3);
    EXPECT_EQ(queue.size(), 3);
    int value = 0;
    queue.pop(value);
    EXPECT_EQ(queue.size(), 2);
    queue.pop(value);
    queue.pop(value);
    EXPECT_EQ(queue.size(), 0);
}

/// @brief it should handle high-throughput lock-free operations.
TEST(SPSCQueueTest, LockFreeStressTest) {
    SPSC<int> queue(1024);
    constexpr int num_items = 100000;
    std::atomic<int> items_received{0};

    std::thread producer([&]() {
        for (int i = 0; i < num_items; i++) {
            while (!queue.push(i))
                std::this_thread::yield();
        }
    });

    std::thread consumer([&]() {
        int expected = 0;
        while (expected < num_items) {
            int value = 0;
            if (queue.try_pop(value)) {
                EXPECT_EQ(value, expected);
                expected++;
                items_received.fetch_add(1, std::memory_order_relaxed);
            } else {
                std::this_thread::yield();
            }
        }
    });

    producer.join();
    consumer.join();
    EXPECT_EQ(items_received.load(), num_items);
    EXPECT_TRUE(queue.empty());
}

/// @brief it should drain items and reopen after reset.
TEST(SPSCQueueTest, ResetDrainsAndReopens) {
    SPSC<int> queue;
    EXPECT_TRUE(queue.push(1));
    EXPECT_TRUE(queue.push(2));
    EXPECT_TRUE(queue.push(3));
    queue.close();
    EXPECT_TRUE(queue.closed());
    EXPECT_FALSE(queue.push(4));

    queue.reset();

    EXPECT_FALSE(queue.closed());
    EXPECT_TRUE(queue.empty());
    EXPECT_TRUE(queue.push(10));
    int value = 0;
    EXPECT_TRUE(queue.pop(value));
    EXPECT_EQ(value, 10);
}

/// @brief it should allow multiple reset cycles.
TEST(SPSCQueueTest, MultipleResetCycles) {
    SPSC<int> queue;

    for (int cycle = 0; cycle < 3; cycle++) {
        EXPECT_TRUE(queue.push(cycle * 10 + 1));
        EXPECT_TRUE(queue.push(cycle * 10 + 2));
        queue.close();
        queue.reset();
        EXPECT_TRUE(queue.empty());
        EXPECT_FALSE(queue.closed());
    }

    EXPECT_TRUE(queue.push(100));
    int value = 0;
    EXPECT_TRUE(queue.pop(value));
    EXPECT_EQ(value, 100);
}

/// @brief it should not signal the notifier when the consumer does not wait.
TEST(SPSCQueueTest, PushWithoutWaiterDoesNotSignal) {
    CountingNotifier *notifier = nullptr;
    SPSC<int> queue(SPSC<int>::Config{.notifier = counting_notifier(notifier)});
    for (int i = 0; i < 100; i++) {
        ASSERT_TRUE(queue.push(i));
        int value = 0;
        ASSERT_TRUE(queue.pop(value));
    }
    EXPECT_EQ(notifier->signals.load(), 0);
}

/// @brief it should signal once for the first push after prepare_wait.
TEST(SPSCQueueTest, PrepareWaitSignalsFirstPushOnly) {
    CountingNotifier *notifier = nullptr;
    SPSC<int> queue(SPSC<int>::Config{.notifier = counting_notifier(notifier)});
    ASSERT_TRUE(queue.prepare_wait());
    ASSERT_TRUE(queue.push(1));
    ASSERT_TRUE(queue.push(2));
    EXPECT_EQ(notifier->signals.load(), 1);
    EXPECT_TRUE(queue.notifier().poll());
}

/// @brief it should refuse to let the consumer block while the queue holds items.
TEST(SPSCQueueTest, PrepareWaitFalseWhenNotEmpty) {
    CountingNotifier *notifier = nullptr;
    SPSC<int> queue(SPSC<int>::Config{.notifier = counting_notifier(notifier)});
    ASSERT_TRUE(queue.push(1));
    EXPECT_FALSE(queue.prepare_wait());
    ASSERT_TRUE(queue.push(2));
    EXPECT_EQ(notifier->signals.load(), 0);
}

/// @brief it should never lose a wake when a consumer blocked in pop sleeps and wakes
/// many times.
TEST(SPSCQueueTest, StressPopSleepsAndWakes) {
    CountingNotifier *notifier = nullptr;
    SPSC<int> queue(
        SPSC<int>::Config{.capacity = 128, .notifier = counting_notifier(notifier)}
    );
    const int waits = stress(queue, *notifier, [&](int &value) {
        return queue.pop(value);
    });
    EXPECT_GT(waits, 100);
}

/// @brief it should never lose a wake when a consumer blocks on the notifier outside
/// of pop, as an event loop does.
TEST(SPSCQueueTest, StressExternalWaitSleepsAndWakes) {
    CountingNotifier *notifier = nullptr;
    SPSC<int> queue(
        SPSC<int>::Config{.capacity = 128, .notifier = counting_notifier(notifier)}
    );
    const int waits = stress(queue, *notifier, [&](int &value) {
        while (!queue.try_pop(value)) {
            if (queue.closed()) return false;
            if (queue.prepare_wait()) queue.notifier().wait();
        }
        return true;
    });
    EXPECT_GT(waits, 100);
}
}
